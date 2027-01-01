// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// Why a review failed, in status.reason: a fixed phrase per class, never
// the model's or a server's text.
const (
	failNotReady    = "the Coach is not ready to review"
	failGateway     = "the gateway is not ready"
	failConnectors  = "the Coach's connectors could not be read from the API server"
	failConnName    = "the name of one of the Coach's connectors is not a DNS name"
	failUnknownPeak = "the review names a peak its Coach no longer declares"
	failPeakMoved   = "the peak to replay is no longer a past one: it was moved before its replay was made"
	failCollector   = "the collector did not finish within half the review's timeout"
	failNotFinished = "the review did not finish"
)

// objectsShare is the part of a review's timeout, a quarter of the
// collector's half, that the objects of a past peak's record may take once
// its series are read.
const objectsShare = 8

// Why a completed review holds the collector's facts alone: the engine
// gave no answer, and the facts never depend on the model (spec 19 §9).
const (
	onlyFacts           = ": the review holds the collector's facts alone"
	reasonNoPeak        = "no coming peak to review"
	reasonAgentNotReady = "the engine did not run the agent's current rendering in time" + onlyFacts
	reasonSuspended     = "the Coach was suspended before the review was sent" + onlyFacts
	reasonCoachUnread   = "the Coach could not be read again before the review was sent" + onlyFacts
	reasonNoTask        = "the engine took no task" + onlyFacts
	reasonSendUnknown   = "the send got no answer and the engine could not say whether it took the review, which is not sent again" + onlyFacts
	reasonQuestion      = "the agent asked a question, which no one answers during a review" + onlyFacts
	reasonEngine        = "the engine did not finish the agent's run" + onlyFacts
)

// recordKept is the condition, False, of a review whose record of a past peak
// the API server refused: written with the facts, it outlives a restart.
const (
	recordKept    = "RecordKept"
	recordRefused = "the API server refused the record of the past peak, which is not kept"
)

// Why a review has no usage.
const (
	usageNotRun  = "the review's agent did not run"
	usageNotRead = "the review was stopped before its usage was read"
	usageResumed = "the operator restarted during the review: its start was not measured"

	usageNoSource     = "the operator measures no usage"
	usageNoPrometheus = "the platform declares no Prometheus (observability.metrics.prometheusURL)"
	usageNoModel      = "the Coach's model is not resolved"
	// usageUnknown is what a message says of any other reason.
	usageUnknown = "it could not be measured"
)

// collected says whether a review holds the collector's facts: they are
// written in one go, with their counts, before the agent is asked.
func collected(st *v1alpha1.TakeCarePeakReviewStatus) bool { return st.Counts != nil }

// review collects the facts unless the review holds them already, runs the
// agent on them and reads its answer. Once they are collected, only the
// deadline or a deletion makes the review Failed.
func (w *Runner) review(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach, lvl v1alpha1.Level) (v1alpha1.TakeCarePeakReviewStatus, error) {
	timeout := timeoutOf(c)
	p, perr := platformOf(ctx, w.Client)
	gateway := p != nil && p.Status.GatewayURL != ""
	if !collected(&rv.Status) {
		failed := func(reason string) v1alpha1.TakeCarePeakReviewStatus {
			return notDone(reason, usageNotRun, rv.Generation)
		}
		if c.Spec.Suspend || !meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionReady) {
			return failed(failNotReady), nil
		}
		if movedSince(rv, c) {
			return failed(failPeakMoved), nil
		}
		if !gateway {
			return failed(failGateway), perr
		}
		if reason, err := w.collect(ctx, rv, c, p, lvl, timeout); err != nil {
			return failed(reason), err
		}
	}
	w.collectionEnded(client.ObjectKeyFromObject(rv))
	out := *rv.Status.DeepCopy()
	out.Phase, out.Reason = v1alpha1.RunCompleted, ""
	sayUsage(&out, nil, usageNotRun, rv.Generation)
	switch {
	case len(out.Peaks) == 0:
		// Nothing to order nor to explain: no run is spent on it.
		out.Reason = reasonNoPeak
		return out, nil
	case !gateway:
		out.Reason = failGateway + onlyFacts
		return out, perr
	}
	h, err := reviewsOf(ctx, w.Client, c)
	if err != nil {
		// The message says less, and the usage is not claimed exact.
		log.FromContext(ctx).Error(err, "read the Coach's earlier reviews")
	}
	kept, leftOut := lastRecords(h, rv, c.Spec.Scope.Namespaces)
	msg, err := coachagent.Message(coachagent.Request{Review: rv, Level: lvl, Previous: previous(h, rv, c.Spec.Scope.Namespaces), Records: kept, RecordsLeftOut: leftOut})
	if err != nil {
		out.Reason = reasonEngine
		return out, err
	}
	r := engine.Run{
		Namespace: w.EngineNamespace, Agent: coachagent.AgentName(c), GatewayURL: p.Status.GatewayURL,
		A2ARoute: roleagent.A2ARoute(roleOf(c)), Message: msg, ConversationID: rv.Name,
	}
	var meter *usage.Meter
	unknown := usageResumed
	if !sent(rv) {
		stray := w.tookStray(client.ObjectKeyFromObject(c))
		meter, unknown = w.meter(ctx, c, p, stray || h == nil || unfinished(h, rv))
	}
	ran, err := w.execute(ctx, rv, r, timeout)
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String(semconv.RunTaskID, ran.TaskID), attribute.String(semconv.RunOutcome, ran.Label()))
	var u *v1alpha1.Usage
	if meter != nil {
		u, unknown = meter.End(ctx, w.ScrapeWait)
	}
	if ran.TimedOut {
		// What the follow saw, never the engine's text.
		out = notDone(failNotFinished+": "+ran.Reason, unknown, rv.Generation)
	}
	sayUsage(&out, u, unknown, rv.Generation)
	switch {
	case ran.TimedOut:
	case errors.Is(err, errSuspended):
		// A person's choice, no failure.
		out.Reason, err = reasonSuspended, nil
	case errors.Is(err, errCoachUnread):
		out.Reason = reasonCoachUnread
	case errors.Is(err, runs.ErrAgentNotCurrent):
		out.Reason = reasonAgentNotReady
	case errors.Is(err, runs.ErrNoTask):
		out.Reason = reasonNoTask
	case errors.Is(err, runs.ErrSendUnknown):
		out.Reason = reasonSendUnknown
	case err == nil && ran.Reason == engine.ReasonQuestionAsked:
		out.Reason = reasonQuestion
	case err != nil || ran.Outcome != engine.OutcomeCompleted:
		out.Reason = reasonEngine
	default:
		answer, perr := coachagent.Parse(ran.Text)
		if perr != nil {
			out.Reason = coachagent.ErrUnreadable.Error() // the phrase only: never an excerpt
			log.FromContext(ctx).Info(out.Reason, "task", ran.TaskID)
			break
		}
		out.Reason = coachagent.Record(answer, &out)
	}
	return out, err
}

// movedSince says whether the peak a replay is for has not ended, as its Coach
// declares it now: the collector would look at it as a coming one.
func movedSince(rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) bool {
	return rv.Spec.Trigger == v1alpha1.PeakReviewTriggerAfter && slices.ContainsFunc(c.Spec.Peaks, func(p v1alpha1.Peak) bool {
		return slices.Contains(rv.Spec.Peaks, p.Name) && p.End.After(startedAt(rv))
	})
}

// collect reads the facts, within half the review's timeout from its start
// (a review resumed gets no new half), and writes them in its status: the
// agent is asked once they are safe, and no restart collects them again. The
// record of a past peak goes in the same write, unless the API server refuses
// it: the facts are then written without it.
// With an error it gives the reason of the review's failure.
func (w *Runner) collect(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach, p *v1alpha1.TakeCarePlatform, lvl v1alpha1.Level, timeout time.Duration) (string, error) {
	ctx, span := w.tracer().Start(ctx, spanCollect)
	defer span.End()
	reason, err := w.collectFacts(ctx, rv, c, p, lvl, timeout)
	if err != nil {
		spanFailed(span, reason)
	}
	return reason, err
}

func (w *Runner) collectFacts(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach, p *v1alpha1.TakeCarePlatform, lvl v1alpha1.Level, timeout time.Duration) (string, error) {
	start := startedAt(rv)
	in := collect.Input{Spec: c.Spec, Peaks: rv.Spec.Peaks, Now: start, Clock: w.now,
		Record: rv.Spec.Trigger == v1alpha1.PeakReviewTriggerAfter, ObjectsWithin: timeout / objectsShare}
	var err error
	if in.Clusters, err = w.clusters(ctx, c, p.Status.GatewayURL); err != nil {
		return failConnectors, err
	}
	cctx, cancel := context.WithTimeout(ctx, start.Add(timeout/2).Sub(w.now()))
	defer cancel()
	if in.Metrics, err = w.metrics(cctx, rv, c, p.Status.GatewayURL, timeout); err != nil {
		return failNotFinished, err
	}
	began := w.now()
	res, err := collect.Collect(cctx, w.Caller, in)
	if ctx.Err() == nil { // one cut short, its review gone or the operator stopping, measures nothing
		w.Metrics.collected(c, w.now().Sub(began))
	}
	switch {
	case errors.Is(err, collect.ErrUnknownPeak):
		return failUnknownPeak, err
	case errors.Is(err, collect.ErrConnectorName):
		return failConnName, err
	case err != nil:
		return failCollector, err
	}
	w.describe(ctx, res)
	rec, refused := w.pastPeak(ctx, c, lvl, &res), false
	facts := whileRunning(func(st *v1alpha1.TakeCarePeakReviewStatus) {
		st.Peaks, st.Findings, st.Verdicts, st.BlindSpots, st.Notes = res.Peaks, res.Findings, res.Verdicts, res.BlindSpots, res.Notes
		st.Plan = &v1alpha1.PeakPlan{Changes: res.Changes, Floor: res.Floor, FloorIncomplete: res.FloorIncomplete}
		st.Counts = &res.Counts
		if st.Record == nil {
			// Once: the API server refuses a change of it.
			st.Record = rec
		}
		switch {
		case rec != nil:
			meta.RemoveStatusCondition(&st.Conditions, recordKept)
		case refused:
			meta.SetStatusCondition(&st.Conditions, metav1.Condition{Type: recordKept, Status: metav1.ConditionFalse,
				Reason: "Refused", Message: recordRefused, ObservedGeneration: rv.Generation})
		}
	})
	err = w.write(ctx, rv, facts)
	if rec != nil && (apierrors.IsInvalid(err) || tooLarge(err)) {
		// The class only: a refusal quotes the values it refuses.
		log.FromContext(ctx).Error(nil, "the API server refused the record of the past peak, the facts are written without it", "class", classOf(err))
		rec, refused = nil, true
		err = w.write(ctx, rv, facts)
	}
	return failNotFinished, err
}

// clusters binds the collector to the Coach's cluster connectors, in the
// spec's order, each through its route and in the scope's namespaces it
// reads. One that is not Ready is named, and not called; one that does not
// exist, or is no cluster connector, leaves its namespaces unread, which
// the collector says.
func (w *Runner) clusters(ctx context.Context, c *v1alpha1.TakeCareCoach, gateway string) ([]collect.Cluster, error) {
	role := roleOf(c)
	route := func(name string) string { return gateway + routes.MCPPath(role, name) }
	var out []collect.Cluster
	for _, name := range c.Spec.Connectors.Cluster {
		conn, err := readConnector(ctx, w.Client, c.Namespace, name)
		if err != nil {
			return nil, err
		}
		if conn == nil || conn.Spec.Kubernetes == nil || !slices.Contains(conn.Spec.Types, v1alpha1.ConnectorCluster) {
			continue
		}
		var namespaces []string
		for _, ns := range conn.Spec.Kubernetes.Namespaces {
			if slices.Contains(c.Spec.Scope.Namespaces, ns) {
				namespaces = append(namespaces, string(ns))
			}
		}
		onBib, err := w.bibOn(ctx, c, name)
		if err != nil {
			return nil, err
		}
		ep := mcp.Endpoint{URL: route(name), Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, Coach: true,
			Namespaces: namespaces, StateTools: map[string]bool{}, Bib: onBib, CoachNodePools: conn.Spec.Kubernetes.ReadNodePools}
		for _, t := range conn.Status.Tools {
			ep.StateTools[t.Name] = t.Class == v1alpha1.ToolRead && !t.Content
		}
		out = append(out, collect.Cluster{Connector: name, Endpoint: ep, Namespaces: namespaces,
			NotReady: !meta.IsStatusConditionTrue(conn.Status.Conditions, v1alpha1.ConditionReady)})
	}
	return out, nil
}

// bibOn says whether the route's Bib policy is in force: the operator then
// presents its own token there (ADR 0030, decision 5).
func (w *Runner) bibOn(ctx context.Context, c *v1alpha1.TakeCareCoach, name string) (bool, error) {
	return roleagent.InForce(ctx, w.Client, c.Namespace, routes.MCPRouteName(roleOf(c), name))
}

// previous is, for each peak of the review, the newest completed,
// non-silent review before it that says something of the peak: a verdict,
// or findings. A finding on a namespace the scope no longer has is counted,
// and its id is not given.
func previous(h records, rv *v1alpha1.TakeCarePeakReview, scope []v1alpha1.Namespace) []coachagent.Previous {
	var out []coachagent.Previous
	for _, p := range rv.Status.Peaks {
		for _, x := range h {
			if x.UID == rv.UID || x.Status.Phase != v1alpha1.RunCompleted || x.Spec.Silent {
				continue
			}
			prev := coachagent.Previous{Peak: p.Name, Review: x.Name, Started: x.Status.StartedAt, Findings: []string{}}
			for _, v := range x.Status.Verdicts {
				if v.Peak == p.Name {
					prev.Verdict = v.Verdict
				}
			}
			for _, f := range x.Status.Findings {
				switch {
				case f.Peak != p.Name:
				case within(f, scope):
					prev.Findings = append(prev.Findings, f.ID)
				default:
					prev.LeftOut++
				}
			}
			if prev.Verdict != "" || len(prev.Findings)+prev.LeftOut > 0 {
				out = append(out, prev)
				break
			}
		}
	}
	return out
}

// within says whether a finding names no namespace but the scope's, in its
// id (<check>/<peak>/<namespace>/<kind>/<name>) or its object. One on the
// nodes names none.
func within(f v1alpha1.PeakFinding, scope []v1alpha1.Namespace) bool {
	if id := strings.Split(f.ID, "/"); len(id) > 2 && !slices.Contains(scope, v1alpha1.Namespace(id[2])) {
		return false
	}
	return f.Object == nil || f.Object.Namespace == "" || slices.Contains(scope, v1alpha1.Namespace(f.Object.Namespace))
}

// unfinished says whether the Coach's last ended review did not finish:
// the engine may still run it on the same model route, so the usage of the
// one that follows is not claimed exact.
func unfinished(h records, rv *v1alpha1.TakeCarePeakReview) bool {
	var last *v1alpha1.TakeCarePeakReview
	for _, x := range h {
		if x.UID != rv.UID && x.Status.CompletedAt != nil && (last == nil || endedAt(x).After(endedAt(last))) {
			last = x
		}
	}
	return last != nil && slices.ContainsFunc([]string{failNotFinished, reasonSendUnknown, v1alpha1.ReasonAbandoned},
		func(reason string) bool { return strings.HasPrefix(last.Status.Reason, reason) })
}

// meter measures a review on the Coach's own model route, where one runs
// at a time; without one, it says why.
func (w *Runner) meter(ctx context.Context, c *v1alpha1.TakeCareCoach, p *v1alpha1.TakeCarePlatform, approximate bool) (*usage.Meter, string) {
	if w.Usage == nil {
		return nil, usageNoSource
	}
	src := w.Usage(p)
	if src == nil {
		return nil, usageNoPrometheus
	}
	name, _, _ := roleagent.Model(p, c.Spec.Model)
	if name == "" {
		return nil, usageNoModel
	}
	var pricing *v1alpha1.Pricing
	for _, m := range p.Spec.Models {
		if m.Name == name {
			pricing = m.Pricing
		}
	}
	return usage.StartMeter(ctx, usage.ForRoute(src, routes.ModelRoute(roleOf(c), name)), pricing, approximate)
}

// notDone is a Failed review: it holds no facts, so that nothing reads a
// floor or a finding from a review that did not finish.
func notDone(reason, usageWhy string, generation int64) v1alpha1.TakeCarePeakReviewStatus {
	var out v1alpha1.TakeCarePeakReviewStatus
	out.Phase, out.Reason = v1alpha1.RunFailed, cut(reason, maxReason)
	sayUsage(&out, nil, usageWhy, generation)
	return out
}

// sayUsage writes the review's usage and UsageAttributed: measured, or why
// not.
func sayUsage(st *v1alpha1.TakeCarePeakReviewStatus, u *v1alpha1.Usage, unknown string, generation int64) {
	st.Usage = u
	cond := metav1.Condition{Type: v1alpha1.ConditionUsageAttributed, ObservedGeneration: generation,
		Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonMeasured, Message: "usage from the gateway's metrics"}
	if u == nil {
		cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, v1alpha1.ReasonNotMeasured, unknown
	}
	meta.SetStatusCondition(&st.Conditions, cond)
}
