// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// The spans of a review under its root (spec 19 §15).
const (
	spanCollect = "coach collect"
	spanCanary  = "check call rule"
	spanPublish = "publish peak review"
)

// The results of takecare_peak_reviews_total (spec 19 §9, §15).
const (
	resultCompleted = "completed"
	// resultUnreadable: Completed, but the answer could not be read.
	resultUnreadable = "unreadable"
	// resultFailed: Failed, or Completed with no answer from the engine.
	resultFailed    = "failed"
	resultAbandoned = "abandoned"
)

// labelCoach is every metric's Coach label: its name, never an id.
const labelCoach = "coach"

// The closed sets of the gauges' labels: every value is set each time, so
// that what is gone reads zero.
var (
	layers = []v1alpha1.PeakLayer{v1alpha1.LayerPast, v1alpha1.LayerAutoscaling, v1alpha1.LayerVertical, v1alpha1.LayerQuota,
		v1alpha1.LayerDisruption, v1alpha1.LayerNodes, v1alpha1.LayerRequests, v1alpha1.LayerDependencies}
	severities   = []v1alpha1.PeakSeverity{v1alpha1.PeakGives, v1alpha1.PeakTight, v1alpha1.PeakWatch, v1alpha1.PeakGave, v1alpha1.PeakWouldHaveGiven}
	readinessSet = []v1alpha1.PeakVerdict{v1alpha1.PeakReady, v1alpha1.PeakAtRisk, v1alpha1.PeakNotReady, v1alpha1.PeakUnknown}
)

// ReviewMetrics are the Coach's metrics (spec 19 §15). Every label is a
// Coach's name or a closed set; a Coach's series go with it.
type ReviewMetrics struct {
	Ended     *prometheus.CounterVec
	Findings  *prometheus.GaugeVec
	Readiness *prometheus.GaugeVec
	Collect   *prometheus.HistogramVec

	// gone are the Coaches forgotten, by UID: a run of theirs may still end,
	// and another Coach may take the name. One small entry per Coach deleted
	// while this operator runs. mu orders them with the writes.
	mu   sync.Mutex
	gone map[types.UID]bool
}

// of runs a write of a Coach's series, unless that Coach is gone.
func (m *ReviewMetrics) of(coach types.UID, write func()) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.gone[coach] {
		write()
	}
}

// NewReviewMetrics registers the Coach's metrics, or returns the ones
// already registered.
func NewReviewMetrics(reg prometheus.Registerer) (*ReviewMetrics, error) {
	m := &ReviewMetrics{
		Ended: prometheus.NewCounterVec(prometheus.CounterOpts{Name: semconv.MetricPeakReviews,
			Help: "Peak reviews ended, counted once, per Coach, by trigger and result: completed, unreadable (completed, the answer not read), failed (no answer from the engine, or no facts), abandoned (ended by the operator at its bound)."},
			[]string{labelCoach, "trigger", "result"}),
		Findings: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: semconv.MetricPeakFindings,
			Help: "Findings recorded by each Coach's last completed, non-silent review, by layer and severity."},
			[]string{labelCoach, "layer", "severity"}),
		Readiness: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: semconv.MetricPeakReadiness,
			Help: "Coming peaks of each Coach by the verdict of the review that covers them: Ready, AtRisk, NotReady, Unknown. A peak with no such review is Unknown."},
			[]string{labelCoach, "verdict"}),
		Collect: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: semconv.MetricCoachCollect,
			Help:    "Time a review's collection takes, per Coach, in seconds.",
			Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 600}},
			[]string{labelCoach}),
	}
	var errs [4]error
	m.Ended, errs[0] = register(reg, m.Ended)
	m.Findings, errs[1] = register(reg, m.Findings)
	m.Readiness, errs[2] = register(reg, m.Readiness)
	m.Collect, errs[3] = register(reg, m.Collect)
	return m, errors.Join(errs[:]...)
}

// register registers c, or returns the collector of its kind already
// registered in its place.
func register[T prometheus.Collector](reg prometheus.Registerer, c T) (T, error) {
	err := reg.Register(c)
	if err == nil {
		return c, nil
	}
	if already, ok := errors.AsType[prometheus.AlreadyRegisteredError](err); ok {
		if existing, ok := already.ExistingCollector.(T); ok {
			return existing, nil
		}
	}
	return c, fmt.Errorf("register the Coach's metrics: %w", err)
}

// End counts a review that ended. Each writer of an end calls it only when
// its own patch ended the review, so that a review counts once. One whose
// Coach, its controller, is gone counts for nobody.
func (m *ReviewMetrics) End(rv *v1alpha1.TakeCarePeakReview, result string) {
	var coach types.UID
	if ref := metav1.GetControllerOf(rv); ref != nil {
		coach = ref.UID
	}
	trigger := cmp.Or(rv.Spec.Trigger, v1alpha1.PeakReviewTriggerOnDemand)
	m.of(coach, func() { m.Ended.WithLabelValues(rv.Spec.CoachRef.Name, string(trigger), result).Inc() })
}

// resultOf is the result of an outcome the runner wrote.
func resultOf(st *v1alpha1.TakeCarePeakReviewStatus) string {
	reason := strings.TrimSuffix(st.Reason, "; "+recordRefused)
	switch {
	case st.Phase != v1alpha1.RunCompleted:
		return resultFailed
	case reason == coachagent.ErrUnreadable.Error():
		return resultUnreadable
	case strings.HasSuffix(reason, onlyFacts) && reason != reasonSuspended:
		return resultFailed
	}
	return resultCompleted
}

// Record sets the Coach's gauges from its records, the newest first: at a
// leader's start too, since every Coach is reconciled then.
func (m *ReviewMetrics) Record(c *v1alpha1.TakeCareCoach, h records, now time.Time) {
	m.of(c.UID, func() { m.record(c, h, now) })
}

func (m *ReviewMetrics) record(c *v1alpha1.TakeCareCoach, h records, now time.Time) {
	found := map[[2]string]int{}
	if i := slices.IndexFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool {
		return rv.Status.Phase == v1alpha1.RunCompleted && !rv.Spec.Silent
	}); i >= 0 {
		for _, f := range h[i].Status.Findings {
			found[[2]string{string(f.Layer), string(f.Severity)}]++
		}
	}
	for _, l := range layers {
		for _, s := range severities {
			m.Findings.WithLabelValues(c.Name, string(l), string(s)).Set(float64(found[[2]string{string(l), string(s)}]))
		}
	}
	peaks := map[v1alpha1.PeakVerdict]int{}
	for _, p := range futurePeaks(c, now) {
		verdict := v1alpha1.PeakUnknown
		if rv, _ := h.covering(p); rv != nil {
			for _, v := range rv.Status.Verdicts {
				if v.Peak == p.Name {
					verdict = v.Verdict
				}
			}
		}
		peaks[verdict]++
	}
	for _, v := range readinessSet {
		m.Readiness.WithLabelValues(c.Name, string(v)).Set(float64(peaks[v]))
	}
}

func (m *ReviewMetrics) collected(c *v1alpha1.TakeCareCoach, d time.Duration) {
	m.of(c.UID, func() { m.Collect.WithLabelValues(c.Name).Observe(d.Seconds()) })
}

// Forget removes a Coach's series, when it goes: no review of its that ends
// later brings one back.
func (m *ReviewMetrics) Forget(c *v1alpha1.TakeCareCoach) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gone == nil {
		m.gone = map[types.UID]bool{}
	}
	m.gone[c.UID] = true
	of := prometheus.Labels{labelCoach: c.Name}
	m.Ended.DeletePartialMatch(of)
	m.Findings.DeletePartialMatch(of)
	m.Readiness.DeletePartialMatch(of)
	m.Collect.DeletePartialMatch(of)
}

func (w *Runner) tracer() trace.Tracer {
	if w.Tracer != nil {
		return w.Tracer
	}
	return noop.NewTracerProvider().Tracer("")
}

// startSpan opens the review's root span. One that resumes goes on in the
// trace its status names: one trace per review.
func (w *Runner) startSpan(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach, lvl v1alpha1.Level) (context.Context, trace.Span) {
	return w.tracer().Start(trace.ContextWithSpanContext(ctx, recordedParent(rv.Status.TraceID)), semconv.OperationInvokeAgent+" "+Kind, trace.WithAttributes(
		attribute.String(semconv.GenAIOperationName, semconv.OperationInvokeAgent),
		attribute.String(semconv.GenAIAgentName, Kind), attribute.String(semconv.GenAIAgentID, string(c.UID)),
		attribute.String(semconv.GenAIConversationID, rv.Name),
		attribute.String(semconv.Role, Kind), attribute.String(semconv.Level, string(lvl)),
		attribute.String(semconv.PeakReviewName, rv.Name),
		attribute.String(semconv.PeakReviewTrigger, string(cmp.Or(rv.Spec.Trigger, v1alpha1.PeakReviewTriggerOnDemand)))))
}

// traceOf is the span's trace, empty when nothing is traced.
func traceOf(span trace.Span) string {
	if sc := span.SpanContext(); sc.HasTraceID() {
		return sc.TraceID().String()
	}
	return ""
}

// recordedParent stands for a review's root span after a restart: the
// recorded trace ID, and a span ID derived from it.
func recordedParent(traceID string) trace.SpanContext {
	tid, err := trace.TraceIDFromHex(traceID)
	if err != nil {
		return trace.SpanContext{}
	}
	sum := sha256.Sum256([]byte("root/" + traceID))
	var sid trace.SpanID
	copy(sid[:], sum[:8])
	return trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled, Remote: true})
}

// describe writes what a collection did under its span: a child per layer
// with what it found and could not see, and one per query of the catalog
// with how many were asked and answered. Never an answer.
func (w *Runner) describe(ctx context.Context, res collect.Result) {
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int(semconv.PeakReviewFindings, int(res.Counts.Findings)),
		attribute.Int(semconv.PeakReviewBlindSpots, len(res.BlindSpots)+int(res.Counts.BlindSpotsOmitted)))
	child := func(name string, attrs ...attribute.KeyValue) {
		_, span := w.tracer().Start(ctx, name, trace.WithAttributes(attrs...))
		span.End()
	}
	for _, l := range layers {
		found, blind := 0, 0
		for _, f := range res.Findings {
			if f.Layer == l {
				found++
			}
		}
		for _, b := range res.BlindSpots {
			if slices.ContainsFunc(b.Checks, func(c v1alpha1.PeakCheck) bool { return collect.LayerOf(c) == l }) {
				blind++
			}
		}
		if found+blind > 0 {
			child("layer "+string(l), attribute.String(semconv.PeakReviewLayer, string(l)),
				attribute.Int(semconv.PeakReviewFindings, found), attribute.Int(semconv.PeakReviewBlindSpots, blind))
		}
	}
	for _, q := range res.Queries {
		child("query "+string(q.ID), attribute.String(semconv.PeakReviewQuery, string(q.ID)),
			attribute.Int(semconv.PeakReviewAsked, q.Asked), attribute.Int(semconv.PeakReviewAnswered, q.Answered))
	}
}

// spanFailed marks a span with a fixed phrase, never an error's text.
func spanFailed(span trace.Span, reason string) { span.SetStatus(codes.Error, reason) }
