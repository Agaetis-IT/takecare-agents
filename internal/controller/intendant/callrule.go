// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"slices"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/callrule"
	"github.com/agaetis-it/takecare-agents/internal/discovery"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// RulesCallCEL is the gateway's rule on get_rules' arguments, on the
// metrics route itself (a route-level authorization, the one place
// agentgateway v1.6.0 shows a call's arguments: spec 10 §8). It is the
// operator's client check (mcp.Endpoint.Allowed), which stays: the
// alerting rules only, never the firing alerts, never another Prometheus.
// A request without a tool (initialize, tools/list) has no mcp.tool and
// passes, so the tool is not hidden. mcp.CanaryTool, which no server has,
// is refused so that a survey can tell the gateway's 403 from a server's;
// any other tool is left to the route's tool list. rule_name and rule_group must be
// lists: x[0] == x[0] is defined on a non-empty list only (an object's keys
// are strings, a string has no index), and size and all would accept an
// object by its keys; agentgateway v1.6.0 lists no type() function. A value
// of the wrong type (a string, an object, a list holding a number) makes
// the expression an error, which the gateway answers with a refusal: the
// chart smoke shows it on the pinned gateway.
const RulesCallCEL = `!has(mcp.tool) || mcp.tool.name != "` + mcp.CanaryTool + `" && (mcp.tool.name != "get_rules" || ` +
	`(mcp.tool.arguments.type == "alert" && mcp.tool.arguments.exclude_alerts == true && ` +
	`mcp.tool.arguments.all(k, k in ["type", "exclude_alerts", "rule_name", "rule_group"]) && ` +
	`(!has(mcp.tool.arguments.rule_name) || (size(mcp.tool.arguments.rule_name) > 0 && size(mcp.tool.arguments.rule_name) <= 100 && ` +
	`mcp.tool.arguments.rule_name[0] == mcp.tool.arguments.rule_name[0] && mcp.tool.arguments.rule_name.all(n, n.matches("^[A-Za-z][A-Za-z0-9_]*$")))) && ` +
	`(!has(mcp.tool.arguments.rule_group) || (size(mcp.tool.arguments.rule_group) > 0 && size(mcp.tool.arguments.rule_group) <= 8 && ` +
	`mcp.tool.arguments.rule_group[0] == mcp.tool.arguments.rule_group[0] && mcp.tool.arguments.rule_group.all(g, g.matches("^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$"))))))`

// CallRuleCanary sends the calls the argument rule must refuse
// (mcp.Client.CallRuleCanary).
type CallRuleCanary interface {
	CallRuleCanary(ctx context.Context, ep mcp.Endpoint) (mcp.CanaryVerdict, int)
}

// checkCallRule proves the rule on the data plane at the time of use: the
// gateway's status can say Accepted and Attached while a field is dropped
// or the proxy keeps an older configuration (spec 10 §8). One span, no
// arguments, no answer; the canary is not a survey call, so neither the
// layers nor the usage count it.
func (w *Runner) checkCallRule(ctx context.Context, in *v1alpha1.TakeCareIntendant, m *bound) mcp.CanaryVerdict {
	if w.Canary == nil {
		return mcp.CanaryPending
	}
	ctx, span := w.tracer().Start(ctx, "check call rule")
	defer span.End()
	verdict, status := w.Canary.CallRuleCanary(ctx, m.ep)
	span.SetAttributes(attribute.String(semconv.SurveyConnector, m.name), attribute.String(semconv.CallRuleVerdict, string(verdict)))
	if status != 0 { // no response came back: no status to record
		span.SetAttributes(attribute.Int(semconv.HTTPResponseStatusCode, status))
	}
	if verdict != mcp.CanaryRefused {
		span.SetStatus(codes.Error, string(verdict))
		log.FromContext(ctx).Info("the gateway's argument rule is not proven", "intendant", in.Name, "connector", m.name, "verdict", string(verdict))
	}
	return verdict
}

// proven is the alerting layer's line in the survey whose canary the rule
// refused while the route did not admit get_rules: informational, not a
// problem; the next survey reads the rules.
const proven = "the gateway's argument rule on the metrics route is proven: the rules are read from the next survey"

// rulesRouteOf reads the two inputs of the route's state (callrule.State):
// the gateway's status of the rule, and the last completed survey of the
// Intendant. A new Intendant's route is open (spec 10 §8: its first survey
// proves the rule before it reads).
func rulesRouteOf(ctx context.Context, c client.Reader, in *v1alpha1.TakeCareIntendant, connector string, indexed bool) (callrule.Route, error) {
	ok, problem, err := routes.CallRuleEnforced(ctx, c, roleOf(in), connector, RulesCallCEL)
	if err != nil {
		return callrule.Route{}, err
	}
	last, err := lastCanary(ctx, c, in, connector, indexed)
	if err != nil {
		return callrule.Route{}, err
	}
	return callrule.State(ok, problem, last), nil
}

// lastCanary is the canary line the latest completed survey of the
// Intendant left on a connector: let through, unproven, closed or proven;
// empty when its canary was refused on an open route, it sent none, or no
// survey has completed. A survey blocked by the status says so
// (callrule.NotEnforced), which the status read already reports. Read from the surveys' status, it
// survives a restart; each survey proves the rule again, so the last one
// completed counts (its completedAt, which the runner writes; surveys of
// one Intendant run one at a time). Surveys completed in the same second
// all count: a problem in any of them wins, then a proof.
func lastCanary(ctx context.Context, c client.Reader, in *v1alpha1.TakeCareIntendant, connector string, indexed bool) (callrule.Record, error) {
	list, err := surveysOf(ctx, c, in, indexed)
	if err != nil {
		return callrule.Record{}, err
	}
	var latest *metav1.Time
	done := make([]*v1alpha1.TakeCareSurvey, 0, len(list))
	for i := range list {
		s := &list[i]
		if s.Status.Phase != v1alpha1.RunCompleted || s.Status.CompletedAt == nil {
			continue
		}
		done = append(done, s)
		if latest == nil || latest.Before(s.Status.CompletedAt) {
			latest = s.Status.CompletedAt
		}
	}
	last := slices.DeleteFunc(done, func(s *v1alpha1.TakeCareSurvey) bool { return !s.Status.CompletedAt.Equal(latest) })
	slices.SortFunc(last, func(a, b *v1alpha1.TakeCareSurvey) int { return strings.Compare(a.Name, b.Name) })
	var out callrule.Record
	for _, s := range last {
		line := canaryLine(s, connector)
		r := callrule.Record{Run: "survey " + s.Name, Reason: line, Proven: line == proven}
		if r.Problem() {
			return r, nil
		}
		if r.Proven && out.Reason == "" {
			out = r
		}
	}
	return out, nil
}

// canaryLine is a survey's alerting-layer line on a connector left by its
// canary, if any.
func canaryLine(s *v1alpha1.TakeCareSurvey, connector string) string {
	for _, l := range s.Status.Layers {
		if l.Name != discovery.LayerAlerting {
			continue
		}
		for _, n := range l.NotSeen {
			switch {
			case n.Ref != connector:
			case n.Reason == callrule.LetThrough, n.Reason == callrule.NotChecked, n.Reason == callrule.CanaryClosed, n.Reason == proven:
				return n.Reason
			}
		}
	}
	return ""
}

// rulesRouteEvent says a metrics route's change of state, for a person:
// closed (Warning, with the survey and its line) or reopened (Normal).
func (r *Reconciler) rulesRouteEvent(in *v1alpha1.TakeCareIntendant, connector string, state callrule.Route) {
	if r.Recorder == nil {
		return
	}
	if state.Open {
		r.Recorder.Eventf(in, nil, corev1.EventTypeNormal, ReasonMetricsRouteReopened, "Reconcile",
			"the route to %s admits get_rules again: the gateway's argument rule is proven", connector)
		return
	}
	r.Recorder.Eventf(in, nil, corev1.EventTypeWarning, ReasonMetricsRouteClosed, "Reconcile",
		"the route to %s no longer admits get_rules: %s", connector, state.Problem)
}
