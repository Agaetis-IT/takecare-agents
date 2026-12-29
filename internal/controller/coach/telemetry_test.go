// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

func recording() (*tracetest.SpanRecorder, *sdktrace.TracerProvider) {
	spans := tracetest.NewSpanRecorder()
	return spans, sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
}

// spansOf are the ended spans of a trace whose name starts so.
func spansOf(spans *tracetest.SpanRecorder, traceID, prefix string) []sdktrace.ReadOnlySpan {
	return slices.DeleteFunc(spans.Ended(), func(s sdktrace.ReadOnlySpan) bool {
		return s.SpanContext().TraceID().String() != traceID || !strings.HasPrefix(s.Name(), prefix)
	})
}

// attr is a span's attribute as text, empty when it has none.
func attr(s sdktrace.ReadOnlySpan, key string) string {
	for _, kv := range s.Attributes() {
		if string(kv.Key) == key {
			return kv.Value.String()
		}
	}
	return ""
}

func testMetrics(t *testing.T) *ReviewMetrics {
	t.Helper()
	m, err := NewReviewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// A review is one trace, over a restart and its publication; no span holds
// a text of the agent's (spec 19 §15).
func TestReviewSpans(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	spans, tp := recording()
	m := testMetrics(t)
	p := &poster{}
	with := func(w *Runner) {
		w.Tracer, w.Metrics, w.Poster, w.Backoff = tp.Tracer("test"), m, p, time.Millisecond
	}
	s.engine.set("")
	s.play(with)
	s.ready("a", reports)
	s.review("r", "a", nil)
	id := s.following("r").Status.TraceID
	if id == "" {
		t.Fatal("no trace in the status while it runs")
	}
	s.halt()
	s.engine.set(engine.OutcomeCompleted)
	s.play(with)
	rv := s.published("r", true, peaksTeam, "")
	s.halt()
	if rv.Status.TraceID != id {
		t.Errorf("trace %s after the restart, want %s", rv.Status.TraceID, id)
	}
	for _, sp := range spans.Ended() {
		if got := sp.SpanContext().TraceID().String(); got != id {
			t.Errorf("span %q in trace %s, want %s", sp.Name(), got, id)
		}
		if all := fmt.Sprint(sp.Name(), sp.Attributes(), sp.Status()); strings.Contains(all, goodText) || strings.Contains(all, winter) {
			t.Errorf("span %q says %s", sp.Name(), all)
		}
	}
	roots, collected := spansOf(spans, id, semconv.OperationInvokeAgent), spansOf(spans, id, spanCollect)
	layer, posted := spansOf(spans, id, "layer "), spansOf(spans, id, spanPublish)
	if len(roots) != 2 || len(collected) != 1 || len(layer) == 0 || len(posted) != 1 {
		t.Fatalf("%d roots, %d collections, %d layers, %d publications", len(roots), len(collected), len(layer), len(posted))
	}
	if collected[0].Parent().SpanID() != roots[0].SpanContext().SpanID() || layer[0].Parent().SpanID() != collected[0].SpanContext().SpanID() ||
		posted[0].Parent().SpanID() != roots[1].SpanContext().SpanID() {
		t.Error("a span is not under its parent")
	}
	for key, want := range map[string]string{
		semconv.PeakReviewName: "r", semconv.PeakReviewTrigger: string(demandBy), semconv.Level: string(v1alpha1.LevelApprentice),
		semconv.RunTaskID: firstTask, semconv.RunOutcome: strings.ToLower(string(engine.OutcomeCompleted)),
	} {
		if got := attr(roots[1], key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := attr(collected[0], semconv.PeakReviewFindings); got != "1" {
		t.Errorf("%s findings on the collection", got)
	}
	// Counted once, though two operators ran it.
	if got := testutil.ToFloat64(m.Ended.WithLabelValues("a", string(demandBy), resultCompleted)); got != 1 || testutil.CollectAndCount(m.Ended) != 1 {
		t.Errorf("counted %v", got)
	}
	if n := testutil.CollectAndCount(m.Collect); n != 1 {
		t.Errorf("%d collection series", n)
	}
}

// A failure marks its span with a fixed phrase, and counts as failed.
func TestFailedSpans(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	spans, tp := recording()
	m := testMetrics(t)
	s.play(func(w *Runner) {
		w.Tracer, w.Metrics, w.Poster, w.Backoff = tp.Tracer("test"), m, &poster{refuse: true}, time.Millisecond
	})
	s.ready("a", reports)
	s.review("r", "a", nil)
	posted := s.published("r", false, peaksTeam, "channel_not_found").Status.TraceID
	s.review("bad", "a", func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Peaks = []v1alpha1.PeakName{"undeclared"} })
	refused := s.phase("bad", v1alpha1.RunFailed, failUnknownPeak).Status.TraceID
	s.halt()
	for _, tc := range []struct{ trace, name, says string }{
		{posted, spanPublish, "the publication failed"},
		{refused, spanCollect, failUnknownPeak},
		{refused, semconv.OperationInvokeAgent, failUnknownPeak},
	} {
		got := spansOf(spans, tc.trace, tc.name)
		if len(got) != 1 || got[0].Status().Code != codes.Error || got[0].Status().Description != tc.says {
			t.Errorf("%s: %d spans, want one that says %q", tc.name, len(got), tc.says)
		}
	}
	if got := testutil.ToFloat64(m.Ended.WithLabelValues("a", string(demandBy), resultFailed)); got != 1 {
		t.Errorf("%v failed", got)
	}
}

func TestResultOf(t *testing.T) {
	for _, tc := range []struct {
		phase  v1alpha1.RunPhase
		reason string
		want   string
	}{
		{v1alpha1.RunCompleted, "", resultCompleted},
		{v1alpha1.RunCompleted, reasonNoPeak, resultCompleted},
		{v1alpha1.RunCompleted, reasonSuspended, resultCompleted},
		{v1alpha1.RunCompleted, coachagent.ErrUnreadable.Error(), resultUnreadable},
		{v1alpha1.RunCompleted, reasonEngine, resultFailed},
		{v1alpha1.RunCompleted, reasonSendUnknown, resultFailed},
		{v1alpha1.RunFailed, failCollector, resultFailed},
	} {
		st := &v1alpha1.TakeCarePeakReviewStatus{}
		st.Phase, st.Reason = tc.phase, tc.reason
		if got := resultOf(st); got != tc.want {
			t.Errorf("%s %q: %s, want %s", tc.phase, tc.reason, got, tc.want)
		}
	}
}

// The gauges are the last completed, non-silent review's, set at each
// reconcile: a new leader has them, and what is gone reads zero.
func TestGauges(t *testing.T) {
	w := ahead(winter, 60)
	d := newDesk(t, w, ahead("spring", 90))
	m := testMetrics(t)
	d.r.Metrics = m
	review := func(at time.Duration, silent bool, found []v1alpha1.PeakFinding, verdict v1alpha1.PeakVerdict) func(*v1alpha1.TakeCarePeakReview) {
		return func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Silent, rv.Spec.Peaks = silent, []v1alpha1.PeakName{winter}
			complete(rv, v1alpha1.RunCompleted, clock0.Add(at), []v1alpha1.Peak{w}, 1)
			rv.Status.Findings = found
			rv.Status.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: winter, Verdict: verdict}}
		}
	}
	gives := v1alpha1.PeakFinding{Layer: v1alpha1.LayerQuota, Severity: v1alpha1.PeakGives}
	want := func(when string, quota float64, verdicts map[v1alpha1.PeakVerdict]float64) {
		t.Helper()
		if got := testutil.ToFloat64(m.Findings.WithLabelValues(coachName, string(v1alpha1.LayerQuota), string(v1alpha1.PeakGives))); got != quota {
			t.Errorf("%s: %v quota findings, want %v", when, got, quota)
		}
		for _, v := range readinessSet {
			if got := testutil.ToFloat64(m.Readiness.WithLabelValues(coachName, string(v))); got != verdicts[v] {
				t.Errorf("%s: %v peaks %s, want %v", when, got, v, verdicts[v])
			}
		}
		if n := testutil.CollectAndCount(m.Findings); n != len(layers)*len(severities) {
			t.Errorf("%s: %d findings series", when, n)
		}
	}
	d.tick()
	want("no review", 0, map[v1alpha1.PeakVerdict]float64{v1alpha1.PeakUnknown: 2})
	d.now = clock0.Add(time.Minute)
	d.add("first", review(time.Minute, false, []v1alpha1.PeakFinding{gives, gives}, v1alpha1.PeakNotReady))
	d.tick()
	want("a review", 2, map[v1alpha1.PeakVerdict]float64{v1alpha1.PeakNotReady: 1, v1alpha1.PeakUnknown: 1})
	d.now = clock0.Add(2 * time.Minute)
	d.add("silent", review(2*time.Minute, true, nil, v1alpha1.PeakReady))
	d.tick()
	want("a silent one", 2, map[v1alpha1.PeakVerdict]float64{v1alpha1.PeakNotReady: 1, v1alpha1.PeakUnknown: 1})
	d.now = clock0.Add(3 * time.Minute)
	d.add("second", review(3*time.Minute, false, nil, v1alpha1.PeakReady))
	d.tick()
	want("a better one", 0, map[v1alpha1.PeakVerdict]float64{v1alpha1.PeakReady: 1, v1alpha1.PeakUnknown: 1})

	c := d.coach()
	other := c.DeepCopy()
	other.Name, other.UID = otherCoach, uidOther
	all := func(c *v1alpha1.TakeCareCoach) {
		m.End(unitReview("x", func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.CoachRef.Name, rv.OwnerReferences = c.Name, []metav1.OwnerReference{*ownerRef(c)}
		}), resultCompleted)
		m.collected(c, time.Second)
		m.Record(c, nil, d.now)
	}
	all(c)
	all(other)
	m.Forget(c)
	all(c) // a run and a reconcile that end late
	counts := func() [4]int {
		return [4]int{testutil.CollectAndCount(m.Ended), testutil.CollectAndCount(m.Collect), testutil.CollectAndCount(m.Findings), testutil.CollectAndCount(m.Readiness)}
	}
	alone := [4]int{1, 1, len(layers) * len(severities), len(readinessSet)}
	if got := counts(); got != alone {
		t.Errorf("series %v once the Coach went, want the other's: %v", got, alone)
	}
	// Another Coach of its name has its own.
	next := c.DeepCopy()
	next.UID = "uid-next"
	all(next)
	for i, n := range counts() {
		if n != 2*alone[i] {
			t.Errorf("series %v with another Coach of its name", counts())
		}
	}
}

// A Coach deleted while its review collects leaves no series behind,
// whether its review goes with it or a finalizer keeps it to its end.
func TestADeletedCoachLeavesNoSeries(t *testing.T) {
	t.Parallel()
	for name, kept := range map[string]bool{"its review gone": false, "its review kept": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := fakeStage(t)
			open := s.ground.close()
			defer open()
			m := testMetrics(t)
			c := s.ready("a", nil)
			s.play(func(w *Runner) { w.Metrics = m })
			s.review("r", "a", func(rv *v1alpha1.TakeCarePeakReview) {
				if kept {
					rv.Finalizers = []string{"test.example/keep"}
				}
			})
			rv := s.phase("r", v1alpha1.RunRunning, "")
			eventually(t, "the collection", func() (bool, string) { return len(s.ground.collections()) > 0, "" })
			// As the finalizer, then the garbage collector.
			m.Forget(c)
			if err := s.c.Delete(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			s.delete(rv)
			if kept {
				s.nothing(s.phase("r", v1alpha1.RunFailed, errGone.Error()))
			}
			eventually(t, "the run ended", func() (bool, string) { return !s.w.Holds(client.ObjectKeyFromObject(rv)), "" })
			s.halt()
			if ended, collect := testutil.CollectAndCount(m.Ended), testutil.CollectAndCount(m.Collect); ended+collect != 0 {
				t.Errorf("%d ends and %d collections of a Coach that is gone", ended, collect)
			}
		})
	}
}

// A collection cut short by the operator's stop measures nothing.
func TestACollectionCutShortIsNotMeasured(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	open := s.ground.close()
	defer open()
	m := testMetrics(t)
	s.ready("a", nil)
	s.play(func(w *Runner) { w.Metrics = m })
	s.review("r", "a", nil)
	eventually(t, "the collection", func() (bool, string) { return len(s.ground.collections()) > 0, "" })
	s.halt()
	if n := testutil.CollectAndCount(m.Collect); n != 0 {
		t.Errorf("%d collections measured", n)
	}
}

// Registered twice, the metrics are the same ones.
func TestMetricsRegisteredOnce(t *testing.T) {
	reg := prometheus.NewRegistry()
	a, err := NewReviewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewReviewMetrics(reg)
	if err != nil || a.Ended != b.Ended || a.Collect != b.Collect {
		t.Errorf("another set of metrics: %v", err)
	}
}
