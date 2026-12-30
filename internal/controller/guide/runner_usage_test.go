// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

const answered = "Restart it.\n\n```json\n" + `{"sources":[]}` + "\n```"

var testPricing = &v1alpha1.Pricing{InputPerMTok: "3", CachedInputPerMTok: "0.3", OutputPerMTok: "15", Currency: "usd"}

// priced gives the platform's model a pricing and the runner its usage
// counters.
func (f *runnerFixture) priced(t *testing.T) *usage.Metrics {
	t.Helper()
	var p v1alpha1.TakeCarePlatform
	if err := f.c.Get(context.Background(), client.ObjectKey{Name: platformFixture().Name}, &p); err != nil {
		t.Fatal(err)
	}
	p.Spec.Models[0].Pricing = testPricing
	if err := f.c.Update(context.Background(), &p); err != nil {
		t.Fatal(err)
	}
	m, err := usage.NewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	f.runner.UsageMetrics = m
	return m
}

func attributed(t *testing.T, c *v1alpha1.TakeCareConversation) *metav1.Condition {
	t.Helper()
	cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionUsageAttributed)
	if cond == nil {
		t.Fatalf("no UsageAttributed: %+v", c.Status.Conditions)
	}
	return cond
}

// A turn's record carries its run's usage as the engine's task reports
// it, priced, with UsageAttributed, in the end's own write; the counters
// add it once, under the Guide's kind (spec 16 §12).
func TestRunnerRecordsTheTurnsUsage(t *testing.T) {
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: answered,
		Usage: &engine.Usage{ModelCalls: 2, InputTokens: 4700, CachedInputTokens: 600, OutputTokens: 230}},
		readyGuide(), queuedTurn("guide-platform-00000020", "q"))
	m := f.priced(t)
	c := f.run(t, "guide-platform-00000020")
	if !f.engine.asked[0].ReadUsage {
		t.Error("the turn's run does not ask for its usage")
	}
	// (4100 × 3 + 600 × 0.3 + 230 × 15) / 1e6 = 0.01593
	want := &v1alpha1.Usage{ModelCalls: 2, InputTokens: 4700, CachedInputTokens: 600, OutputTokens: 230, EstimatedCost: "0.0159 USD"}
	if diff := cmp.Diff(want, c.Status.Usage); diff != "" {
		t.Errorf("usage (-want +got):\n%s", diff)
	}
	if cond := attributed(t, &c); cond.Status != metav1.ConditionTrue || cond.Reason != v1alpha1.ReasonMeasured || cond.Message != usageMeasured {
		t.Errorf("UsageAttributed = %+v", cond)
	}
	for typ, v := range map[string]float64{usage.TokensInput: 4100, usage.TokensCachedInput: 600, usage.TokensOutput: 230} {
		if got := testutil.ToFloat64(m.Tokens.WithLabelValues(v1alpha1.KindTakeCareGuide, guideName, typ)); got != v {
			t.Errorf("%s tokens %v, want %v", typ, got, v)
		}
	}
	if got := testutil.ToFloat64(m.Cost.WithLabelValues(v1alpha1.KindTakeCareGuide, guideName, "USD")); got != 0.0159 {
		t.Errorf("cost %v", got)
	}
}

// A full-mode record's usage is the sum of its turns: the new turn's
// added to the record's, approximate when either is; the counters add the
// turn's alone.
func TestRunnerFullTurnAddsItsUsage(t *testing.T) {
	c := personTurn("guide-platform-00000021", 2)
	c.Status.Usage = &v1alpha1.Usage{ModelCalls: 2, InputTokens: 4700, CachedInputTokens: 600, OutputTokens: 230, EstimatedCost: "0.0159 USD", Approximate: true}
	c.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionUsageAttributed, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonMeasured, Message: usageMeasured, LastTransitionTime: metav1.Now()}}
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: answered,
		Usage: &engine.Usage{ModelCalls: 1, InputTokens: 2900, OutputTokens: 90}}, readyGuide(), c)
	m := f.priced(t)
	got := f.run(t, c.Name)
	// (7000 × 3 + 600 × 0.3 + 320 × 15) / 1e6 = 0.02598
	want := &v1alpha1.Usage{ModelCalls: 3, InputTokens: 7600, CachedInputTokens: 600, OutputTokens: 320, EstimatedCost: "0.0260 USD", Approximate: true}
	if diff := cmp.Diff(want, got.Status.Usage); diff != "" {
		t.Errorf("usage (-want +got):\n%s", diff)
	}
	if cond := attributed(t, &got); cond.Status != metav1.ConditionTrue {
		t.Errorf("UsageAttributed = %+v", cond)
	}
	if n := testutil.ToFloat64(m.Tokens.WithLabelValues(v1alpha1.KindTakeCareGuide, guideName, usage.TokensInput)); n != 2900 {
		t.Errorf("input tokens counted %v, want the turn's 2900", n)
	}
}

// A turn whose run reported no usage leaves the record's unknown, never
// zero nor the earlier turns' sum, and counts nothing.
func TestRunnerTurnWithoutUsage(t *testing.T) {
	c := personTurn("guide-platform-00000022", 2)
	c.Status.Usage = &v1alpha1.Usage{ModelCalls: 2, InputTokens: 4700, OutputTokens: 230}
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: answered}, readyGuide(), c)
	m := f.priced(t)
	got := f.run(t, c.Name)
	if got.Status.Usage != nil {
		t.Errorf("usage %+v, want none", got.Status.Usage)
	}
	if cond := attributed(t, &got); cond.Status != metav1.ConditionFalse || cond.Reason != v1alpha1.ReasonNotMeasured || cond.Message != "turn 2: the engine reported no usage" {
		t.Errorf("UsageAttributed = %+v", cond)
	}
	if n := testutil.CollectAndCount(m.Tokens); n != 0 {
		t.Errorf("%d token series counted", n)
	}
}

func TestAttributeUsage(t *testing.T) {
	cond := func(status metav1.ConditionStatus, message string) []metav1.Condition {
		return []metav1.Condition{{Type: v1alpha1.ConditionUsageAttributed, Status: status, Message: message, LastTransitionTime: metav1.Now()}}
	}
	turn := &engine.Usage{ModelCalls: 1, InputTokens: 100, OutputTokens: 10}
	earlier := &v1alpha1.Usage{ModelCalls: 2, InputTokens: 300, OutputTokens: 20}
	tests := []struct {
		name      string
		conds     []metav1.Condition
		prior     *v1alpha1.Usage
		e         ending
		want      *v1alpha1.Usage
		status    metav1.ConditionStatus
		message   string
		turnCount bool
		// first: the record holds one turn, else two.
		first bool
	}{
		{name: "the first turn", first: true, e: ending{ran: true, usage: turn}, want: &v1alpha1.Usage{ModelCalls: 1, InputTokens: 100, OutputTokens: 10}, status: metav1.ConditionTrue, message: usageMeasured, turnCount: true},
		{name: "a later turn adds", conds: cond(metav1.ConditionTrue, usageMeasured), prior: earlier, e: ending{ran: true, usage: turn},
			want: &v1alpha1.Usage{ModelCalls: 3, InputTokens: 400, OutputTokens: 30}, status: metav1.ConditionTrue, message: usageMeasured, turnCount: true},
		{name: "after turns that never ran", first: true, conds: cond(metav1.ConditionFalse, usageNotRun), e: ending{ran: true, usage: turn},
			want: &v1alpha1.Usage{ModelCalls: 1, InputTokens: 100, OutputTokens: 10}, status: metav1.ConditionTrue, message: usageMeasured, turnCount: true},
		{name: "an unknown turn makes the sum unknown", conds: cond(metav1.ConditionTrue, usageMeasured), prior: earlier, e: ending{ran: true, unknown: "the engine reported no usage"},
			status: metav1.ConditionFalse, message: "turn 2: the engine reported no usage"},
		{name: "after an unknown turn the sum stays unknown", first: true, conds: cond(metav1.ConditionFalse, "turn 1: the engine reported no usage"), e: ending{ran: true, usage: turn},
			status: metav1.ConditionFalse, message: "turn 1: the engine reported no usage", turnCount: true},
		{name: "a turn that never ran keeps the sum", conds: cond(metav1.ConditionTrue, usageMeasured), prior: earlier, e: ending{},
			want: earlier, status: metav1.ConditionTrue, message: usageMeasured},
		{name: "the first turn never ran", first: true, e: ending{}, status: metav1.ConditionFalse, message: usageNotRun},
		{name: "a pricing that is not a number", e: ending{ran: true, usage: turn, pricing: &v1alpha1.Pricing{InputPerMTok: "x", OutputPerMTok: "1", Currency: "EUR"}},
			status: metav1.ConditionFalse, message: `turn 2: not priced: price "x" is not a decimal: strconv.ParseFloat: parsing "x": invalid syntax`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := &v1alpha1.TakeCareConversationStatus{Turns: make([]v1alpha1.ConversationTurn, 2)}
			if tt.first {
				st.Turns = st.Turns[:1]
			}
			st.Conditions, st.Usage = tt.conds, tt.prior
			counted := attributeUsage(st, tt.e, 1)
			if diff := cmp.Diff(tt.want, st.Usage); diff != "" {
				t.Errorf("usage (-want +got):\n%s", diff)
			}
			c := meta.FindStatusCondition(st.Conditions, v1alpha1.ConditionUsageAttributed)
			if c == nil || c.Status != tt.status || c.Message != tt.message {
				t.Errorf("UsageAttributed = %+v, want %s %q", c, tt.status, tt.message)
			}
			if (counted != nil) != tt.turnCount {
				t.Errorf("counted %+v, want counted: %v", counted, tt.turnCount)
			}
		})
	}
}

// A turn the operator abandoned may have used the model: its record's
// usage is unknown; one the endpoint never wrote never ran.
func TestFailAttributesUsage(t *testing.T) {
	now := metav1.Now()
	st := &v1alpha1.TakeCareConversationStatus{Turns: make([]v1alpha1.ConversationTurn, 1)}
	st.Phase, st.Usage = v1alpha1.RunRunning, &v1alpha1.Usage{ModelCalls: 1}
	st.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionUsageAttributed, Status: metav1.ConditionTrue, Message: usageMeasured, LastTransitionTime: now}}
	fail(v1alpha1.RunRunning, reasonAbandoned, now, 3)(st)
	if c := meta.FindStatusCondition(st.Conditions, v1alpha1.ConditionUsageAttributed); st.Usage != nil || c.Status != metav1.ConditionFalse || c.Message != "turn 1: its end was not recorded" || c.ObservedGeneration != 3 {
		t.Errorf("abandoned: usage %+v, condition %+v", st.Usage, c)
	}
	st = &v1alpha1.TakeCareConversationStatus{Turns: make([]v1alpha1.ConversationTurn, 1)}
	fail("", reasonUnwritten, now, 3)(st)
	if c := meta.FindStatusCondition(st.Conditions, v1alpha1.ConditionUsageAttributed); st.Usage != nil || c.Status != metav1.ConditionFalse || c.Message != usageNotRun || c.ObservedGeneration != 3 {
		t.Errorf("unwritten: usage %+v, condition %+v", st.Usage, c)
	}
}

// Ending a conversation writes its phase only: the record's usage and
// UsageAttributed stay what its last turn's end wrote (spec 16 §6.3, §12).
func TestQueuerEndKeepsTheUsage(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	g := readyGuide()
	g.Spec.Rope.Conversation = v1alpha1.GuideConversation{MaxTurns: 3, IdleHours: 24}
	c := personTurn("guide-platform-00000023", 3)
	c.Status.Phase, c.Status.Turns[2].Outcome = v1alpha1.RunCompleted, v1alpha1.TurnAnswered
	c.Status.LastTurnTime = &metav1.Time{Time: now.Add(-time.Minute)}
	wantUsage := &v1alpha1.Usage{ModelCalls: 3, InputTokens: 7600, CachedInputTokens: 600, OutputTokens: 320, EstimatedCost: "0.0260 USD", Approximate: true}
	wantCond := metav1.Condition{Type: v1alpha1.ConditionUsageAttributed, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonMeasured, Message: usageMeasured, LastTransitionTime: metav1.NewTime(now.Add(-time.Minute))}
	c.Status.Usage, c.Status.Conditions = wantUsage.DeepCopy(), []metav1.Condition{wantCond}
	f := newRunner(t, engine.Result{}, g, c)
	q := &Queuer{Client: f.c, Reader: f.c, Turns: f.runner.Turns, Metrics: f.metrics, Now: func() time.Time { return now }}
	if _, err := q.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: c.Name}); err != nil {
		t.Fatal(err)
	}
	var got v1alpha1.TakeCareConversation
	if err := f.c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: c.Name}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != v1alpha1.ConversationEnded {
		t.Fatalf("phase %s, want Ended", got.Status.Phase)
	}
	if diff := cmp.Diff(wantUsage, got.Status.Usage); diff != "" {
		t.Errorf("usage (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantCond, *attributed(t, &got)); diff != "" {
		t.Errorf("UsageAttributed (-want +got):\n%s", diff)
	}
}
