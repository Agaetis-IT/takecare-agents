// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"cmp"
	"context"
	"slices"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/callrule"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

const (
	// maxProofWait bounds the canaries, then the wait for the route they
	// opened, each; an eighth of the review's timeout does too, so that a
	// short review keeps time to collect.
	maxProofWait = time.Minute
	// defaultRoutePoll is the pause between two looks at the route.
	defaultRoutePoll = time.Second
	// probeTimeout bounds one call on the route that is opening.
	probeTimeout = 10 * time.Second
)

// Canary sends the calls the rule on a metrics route must refuse:
// *mcp.Client's QueryCanaries.
type Canary interface {
	QueryCanaries(ctx context.Context, ep mcp.Endpoint, admitted map[string]any, gone []string) (mcp.CanaryVerdict, int)
}

// verdicts are the canaries' in a review's status; any other says nothing
// of the rule.
var verdicts = map[mcp.CanaryVerdict]v1alpha1.MetricsRouteVerdict{
	mcp.CanaryRefused:    v1alpha1.MetricsRouteProven,
	mcp.CanaryLetThrough: v1alpha1.MetricsRouteLetThrough,
	mcp.CanaryClosed:     v1alpha1.MetricsRouteToolListRefused,
	mcp.CanaryPending:    v1alpha1.MetricsRouteNotChecked,
}

// metricsPath is a Coach's metrics route as one review proves it.
type metricsPath struct {
	coach     *v1alpha1.TakeCareCoach
	connector string
	scope     []string
	rule      *callrule.Rule
	ep        mcp.Endpoint
	// admitted is a call the rule admits, which reads nothing.
	admitted map[string]any
}

// metrics is the metrics connector the review may query: nil when it has
// not proven its route, which the collector says in a blind spot. The
// review proves the rule, writes the proof, and waits for the controller
// to open the route on it (spec 19 §11). An error only when the review no
// longer runs, or the proof could not be written.
func (w *Runner) metrics(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach, gateway string, timeout time.Duration) (*collect.Metrics, error) {
	logger := log.FromContext(ctx)
	name := c.Spec.Connectors.Metrics
	if w.Canary == nil || name == "" {
		return nil, nil
	}
	conn, err := readConnector(ctx, w.Client, c.Namespace, name)
	if err != nil {
		logger.Error(nil, "read the metrics connector", "connector", name, "class", classOf(err))
		return nil, nil
	}
	if conn == nil || !slices.Contains(conn.Spec.Types, v1alpha1.ConnectorMetrics) || !queryable(conn) {
		return nil, nil
	}
	if !meta.IsStatusConditionTrue(conn.Status.Conditions, v1alpha1.ConditionReady) {
		return &collect.Metrics{NotReady: true}, nil
	}
	p, err := w.metricsPath(ctx, c, name, gateway)
	if err != nil {
		logger.Error(nil, "bind the metrics route", "connector", name, "class", classOf(err))
		return nil, nil
	}
	bound := min(maxProofWait, timeout/8)
	proof, err := w.prove(ctx, p, bound)
	switch {
	case err != nil:
		logger.Error(nil, "read the metrics route's policies", "connector", name, "class", classOf(err))
		return nil, nil
	case proof == nil || ctx.Err() != nil:
		return nil, nil
	}
	if err := w.write(ctx, rv, whileRunning(func(st *v1alpha1.TakeCarePeakReviewStatus) { st.MetricsRoute = proof })); err != nil {
		return nil, err
	}
	if proof.Verdict != v1alpha1.MetricsRouteProven {
		logger.Info("the gateway's argument rule on the metrics route is not proven", "connector", name, "verdict", string(proof.Verdict))
		return nil, nil
	}
	if !w.opened(ctx, p, proof.RuleDigest, bound) {
		logger.Info("the metrics route did not open in time on the review's proof", "connector", name)
		return nil, nil
	}
	return &collect.Metrics{Endpoint: p.ep}, nil
}

func (w *Runner) metricsPath(ctx context.Context, c *v1alpha1.TakeCareCoach, name, gateway string) (*metricsPath, error) {
	p := &metricsPath{coach: c, connector: name, scope: scopeOf(c)}
	var err error
	if p.rule, err = collect.CallRule(p.scope); err != nil {
		return nil, err
	}
	if p.admitted, err = collect.CanaryArgs(p.scope[0]); err != nil {
		return nil, err
	}
	onBib, err := w.bibOn(ctx, c, name)
	if err != nil {
		return nil, err
	}
	url := gateway + routes.MCPPath(roleOf(c), name)
	p.ep = mcp.Endpoint{URL: url, Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics}, Coach: true,
		CoachQueries: p.rule, StateTools: map[string]bool{collect.QueryTool: true}, Bib: onBib}
	return p, nil
}

// inForce reads the route's three policies on the API server: the argument
// rule, the tool list and the operator alone as its caller, each accepted
// and attached at its generation. open says whether the tool list admits
// the query tool. The problem says which is not in force.
func (w *Runner) inForce(ctx context.Context, p *metricsPath) (rule routes.CallRuleState, open bool, problem string, err error) {
	role := roleOf(p.coach)
	rule, problem, err = routes.ReadCallRule(ctx, w.Reader, role, p.connector, p.rule.CEL())
	if err != nil || problem != "" {
		return rule, false, problem, err
	}
	if len(rule.Namespaces) == 0 {
		return rule, false, "the namespaces the route admitted are not known", nil
	}
	open, _, err = routes.ToolListEnforced(ctx, w.Reader, role, p.connector, []string{collect.QueryTool})
	if err != nil {
		return rule, false, "", err
	}
	if !open {
		closed := false
		if closed, problem, err = routes.ToolListEnforced(ctx, w.Reader, role, p.connector, nil); err != nil || !closed {
			return rule, false, problem, err
		}
	}
	problem, err = w.Bib.OperatorAlone(ctx, w.Reader, p.coach.Namespace, routes.MCPRouteName(role, p.connector))
	return rule, open, problem, err
}

// prove sends the canaries once the route's policies are in force, and
// reads the policies again: one that changed meanwhile, whatever the
// canaries met, is not proven. Nil when no canary was sent.
func (w *Runner) prove(ctx context.Context, p *metricsPath, bound time.Duration) (*v1alpha1.MetricsRouteProof, error) {
	before, _, problem, err := w.inForce(ctx, p)
	if err != nil {
		return nil, err
	}
	if problem != "" {
		log.FromContext(ctx).Info("the metrics route is not proven: a policy is not in force", "connector", p.connector, "problem", problem)
		return nil, nil
	}
	cctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	cctx, span := w.tracer().Start(cctx, spanCanary, trace.WithAttributes(attribute.String(semconv.PeakReviewConnector, p.connector)))
	defer span.End()
	got, code := w.Canary.QueryCanaries(cctx, p.ep, p.admitted, goneFrom(p.scope, before.Namespaces))
	span.SetAttributes(attribute.String(semconv.CallRuleVerdict, string(got)))
	if code != 0 {
		span.SetAttributes(attribute.Int(semconv.HTTPResponseStatusCode, code))
	}
	verdict := cmp.Or(verdicts[got], v1alpha1.MetricsRouteNotChecked)
	if verdict == v1alpha1.MetricsRouteProven {
		after, _, problem, err := w.inForce(ctx, p)
		if err != nil || problem != "" || after.Digest != before.Digest || !slices.Equal(after.Namespaces, before.Namespaces) {
			verdict = v1alpha1.MetricsRouteNotChecked
		}
	}
	if verdict != v1alpha1.MetricsRouteProven {
		spanFailed(span, "the rule was not proven")
	}
	return &v1alpha1.MetricsRouteProof{Connector: p.connector, RuleDigest: before.Digest, Verdict: verdict, CheckedAt: metav1.NewTime(w.now())}, nil
}

// opened waits, at most bound, until the route admits the query tool under
// the rule that was proven, and until the gateway lets one admitted call
// through: its status may be ahead of what it enforces.
func (w *Runner) opened(ctx context.Context, p *metricsPath, digest string, bound time.Duration) bool {
	clock := w.Clock
	if clock == nil {
		clock = runs.WallClock
	}
	deadline := w.now().Add(bound)
	for {
		rule, open, problem, err := w.inForce(ctx, p)
		if err == nil && problem == "" && open && rule.Digest == digest && w.answers(ctx, p) {
			return true
		}
		if !w.now().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-clock.After(cmp.Or(w.RoutePoll, defaultRoutePoll)):
		}
	}
}

// answers says whether the admitted call gets through to the server.
func (w *Runner) answers(ctx context.Context, p *metricsPath) bool {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	_, err := w.Caller.Call(ctx, p.ep, collect.QueryTool, p.admitted)
	return err == nil
}
