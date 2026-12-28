// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package verdict

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	ns      = testenv.OperatorNamespace
	traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	actor   = "alice@example.com"
	note    = "the root cause was the proxy timeout"
)

type fixture struct {
	c     client.Client
	spans *tracetest.InMemoryExporter
	rec   *kevents.FakeRecorder
}

// start runs the verdict controller under the operator's Roles, with its
// cache scoped as cmd/operator scopes it.
func start(t *testing.T, captureContent bool) *fixture {
	t.Helper()
	env := testenv.StartOperator(t)
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c, err := client.New(env.Admin, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	p := &v1alpha1.TakeCarePlatform{Name: "main"}
	p.Spec.Models = []v1alpha1.ModelSpec{{Name: "default", Provider: "openai-compatible", Model: "gpt-x", BaseURL: "https://x/v1", APIKeySecretRef: v1alpha1.SecretKeyRef{Name: "k", Key: "k"}}}
	p.Spec.Observability.CaptureContent = captureContent
	if err := c.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	f := &fixture{c: c, spans: tracetest.NewInMemoryExporter(), rec: kevents.NewFakeRecorder(10)}
	skip := true
	mgr, err := ctrl.NewManager(env.Operator, ctrl.Options{
		Scheme: scheme, Cache: cachescope.Options(testenv.OperatorNamespace, testenv.EngineNamespace, platform.OperatorNamespaceKinds()), Client: cachescope.ClientOptions(),
		Metrics: metricsserver.Options{BindAddress: "0"}, Controller: config.Controller{SkipNameValidation: &skip},
	})
	if err != nil {
		t.Fatal(err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(f.spans))
	if err := (&Reconciler{Client: mgr.GetClient(), Recorder: f.rec, Tracer: tp.Tracer("test")}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = mgr.Start(ctx) }()
	return f
}

func (f *fixture) investigation(t *testing.T, name string, phase v1alpha1.RunPhase) *v1alpha1.TakeCareInvestigation {
	t.Helper()
	inv := &v1alpha1.TakeCareInvestigation{
		Name: name, Namespace: ns,
		Spec: v1alpha1.TakeCareInvestigationSpec{
			RoleRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareDoc, Name: "doc"},
			Alert:   v1alpha1.AlertRecord{Name: "HighErrorRate", Namespace: "demo-apps"},
			Level:   v1alpha1.LevelPractitioner,
		},
	}
	if err := f.c.Create(context.Background(), inv); err != nil {
		t.Fatal(err)
	}
	inv.Status.Phase, inv.Status.TraceID = phase, traceID
	if err := f.c.Status().Update(context.Background(), inv); err != nil {
		t.Fatal(err)
	}
	return inv
}

func (f *fixture) verdict(t *testing.T, kind v1alpha1.VerdictTargetKind, target string) *v1alpha1.TakeCareVerdict {
	t.Helper()
	v := &v1alpha1.TakeCareVerdict{
		GenerateName: "verdict-", Namespace: ns,
		Spec: v1alpha1.TakeCareVerdictSpec{TargetRef: v1alpha1.VerdictTargetRef{Kind: kind, Name: target}, Value: v1alpha1.VerdictWrong, Note: note, Actor: actor},
	}
	if err := f.c.Create(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *fixture) waitRecorded(t *testing.T, v *v1alpha1.TakeCareVerdict) *metav1.Condition {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if err := f.c.Get(context.Background(), client.ObjectKeyFromObject(v), v); err != nil {
			t.Fatal(err)
		}
		if c := meta.FindStatusCondition(v.Status.Conditions, v1alpha1.ConditionRecorded); c != nil {
			return c
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("verdict %s was never recorded", v.Name)
	return nil
}

// waitSpans returns the ended spans once there is one: the span ends
// after the status is written.
func (f *fixture) waitSpans(t *testing.T) tracetest.SpanStubs {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(f.spans.GetSpans()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	return f.spans.GetSpans()
}

func attrs(s tracetest.SpanStub) map[attribute.Key]string {
	out := map[attribute.Key]string{}
	for _, a := range s.Attributes {
		out[a.Key] = a.Value.String()
	}
	return out
}

// A verdict on an ended run counts: its status names the target's UID and
// trace, an event on the target gives the value and the actor, never the
// note, and a span of its own links the run's trace without the actor.
func TestRecorded(t *testing.T) {
	t.Parallel()
	f := start(t, false)
	inv := f.investigation(t, "inv-done", v1alpha1.PhaseCompleted)
	v := f.verdict(t, v1alpha1.VerdictOnInvestigation, inv.Name)
	c := f.waitRecorded(t, v)
	if c.Status != metav1.ConditionTrue || c.Reason != v1alpha1.ReasonRecorded {
		t.Fatalf("Recorded = %+v", c)
	}
	if v.Status.TargetUID != inv.UID || v.Status.TraceID != traceID || v.Status.ObservedGeneration != v.Generation {
		t.Errorf("status = %+v, want the target's UID %s and trace", v.Status, inv.UID)
	}
	select {
	case e := <-f.rec.Events:
		if !strings.Contains(e, EventVerdictRecorded) || !strings.Contains(e, "Wrong") || !strings.Contains(e, actor) || strings.Contains(e, note) {
			t.Errorf("event %q", e)
		}
	case <-time.After(5 * time.Second):
		t.Error("no event on the target")
	}
	spans := f.waitSpans(t)
	if len(spans) != 1 || spans[0].Name != semconv.SpanHumanAction {
		t.Fatalf("spans = %v", spans)
	}
	got := attrs(spans[0])
	for k, want := range map[attribute.Key]string{
		semconv.HumanAction: semconv.ActionVerdict, semconv.HumanActionValue: "Wrong",
		semconv.HumanActionTarget: "TakeCareInvestigation/inv-done", semconv.HumanActionTargetTrace: traceID,
	} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
	for k, val := range got {
		if strings.Contains(val, actor) || k == semconv.HumanActionNote {
			t.Errorf("the span carries %s = %q: no actor, no note without captureContent", k, val)
		}
	}
	if len(spans[0].Links) != 1 || spans[0].Links[0].SpanContext.TraceID().String() != traceID {
		t.Errorf("links = %+v, want the run's trace", spans[0].Links)
	}
	if spans[0].SpanContext.TraceID().String() == traceID {
		t.Error("the verdict's span is in the run's trace: a new trace, linked, was expected")
	}
}

// With captureContent, the note is on the span.
func TestRecordedNoteWithCaptureContent(t *testing.T) {
	t.Parallel()
	f := start(t, true)
	inv := f.investigation(t, "inv-content", v1alpha1.PhaseFailed)
	v := f.verdict(t, v1alpha1.VerdictOnInvestigation, inv.Name)
	if c := f.waitRecorded(t, v); c.Status != metav1.ConditionTrue {
		t.Fatalf("Recorded = %+v", c)
	}
	if spans := f.waitSpans(t); len(spans) != 1 || attrs(spans[0])[semconv.HumanActionNote] != note {
		t.Errorf("spans = %v", spans)
	}
}

// A verdict on a peak review is linked as the other runs' are, once the
// review has ended (spec 19 §7).
func TestRecordedOnAPeakReview(t *testing.T) {
	t.Parallel()
	f := start(t, false)
	for name, tc := range map[string]struct {
		phase  v1alpha1.RunPhase
		status metav1.ConditionStatus
		reason string
	}{
		"peak-done":   {v1alpha1.RunCompleted, metav1.ConditionTrue, v1alpha1.ReasonRecorded},
		"peak-queued": {v1alpha1.RunQueued, metav1.ConditionFalse, v1alpha1.ReasonTargetNotEnded},
	} {
		rv := &v1alpha1.TakeCarePeakReview{Name: name, Namespace: ns}
		rv.Spec.CoachRef = v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: "coach"}
		if err := f.c.Create(context.Background(), rv); err != nil {
			t.Fatal(err)
		}
		rv.Status.Phase, rv.Status.TraceID = tc.phase, traceID
		if err := f.c.Status().Update(context.Background(), rv); err != nil {
			t.Fatal(err)
		}
		v := f.verdict(t, v1alpha1.VerdictOnPeakReview, name)
		c := f.waitRecorded(t, v)
		if c.Status != tc.status || c.Reason != tc.reason {
			t.Errorf("%s: %+v", name, c)
		}
		if linked := v.Status.TargetUID == rv.UID && v.Status.TraceID == traceID; linked != (tc.status == metav1.ConditionTrue) {
			t.Errorf("%s: status %+v", name, v.Status)
		}
	}
}

// A verdict on a run that does not exist, or has not ended, counts for
// nothing, says why, and is never looked at again: its target ending
// later does not make it count.
func TestNotRecorded(t *testing.T) {
	t.Parallel()
	f := start(t, false)
	missing := f.verdict(t, v1alpha1.VerdictOnReview, "no-such-review")
	if c := f.waitRecorded(t, missing); c.Status != metav1.ConditionFalse || c.Reason != v1alpha1.ReasonTargetNotFound {
		t.Errorf("missing target: %+v", c)
	}
	inv := f.investigation(t, "inv-running", v1alpha1.PhaseRunning)
	early := f.verdict(t, v1alpha1.VerdictOnInvestigation, inv.Name)
	if c := f.waitRecorded(t, early); c.Status != metav1.ConditionFalse || c.Reason != v1alpha1.ReasonTargetNotEnded {
		t.Errorf("running target: %+v", c)
	}
	inv.Status.Phase = v1alpha1.PhaseCompleted
	if err := f.c.Status().Update(context.Background(), inv); err != nil {
		t.Fatal(err)
	}
	// A change of the verdict's own metadata reconciles it again.
	patch := client.MergeFrom(early.DeepCopy())
	early.Labels = map[string]string{"touched": "yes"}
	if err := f.c.Patch(context.Background(), early, patch); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if c := f.waitRecorded(t, early); c.Reason != v1alpha1.ReasonTargetNotEnded || early.Status.TargetUID != "" {
		t.Errorf("a verdict was recorded twice: %+v, status %+v", c, early.Status)
	}
	if n := len(f.spans.GetSpans()); n != 0 {
		t.Errorf("%d spans for verdicts that count for nothing", n)
	}
}
