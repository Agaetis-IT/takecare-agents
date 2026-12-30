// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// movedOn makes the worker's cache keep the record as it is, while the API
// server's copy moves on to the phase of each of to, and returns the last
// one as stored.
func movedOn(t *testing.T, w *Worker, withDoc bool, phase v1alpha1.RunPhase) v1alpha1.TakeCareInvestigation {
	t.Helper()
	ctx, api := t.Context(), w.Client
	var list v1alpha1.TakeCareInvestigationList
	if err := api.List(ctx, &list); err != nil || len(list.Items) != 1 {
		t.Fatalf("%d records, error %v", len(list.Items), err)
	}
	cached := []client.Object{list.Items[0].DeepCopy()}
	var d v1alpha1.TakeCareDoc
	if err := api.Get(ctx, client.ObjectKey{Namespace: ns, Name: docName}, &d); err != nil {
		t.Fatal(err)
	}
	if withDoc {
		cached = append(cached, &d)
	} else if err := api.Delete(ctx, &d); err != nil {
		t.Fatal(err)
	}
	stored := list.Items[0]
	at := metav1.NewTime(time.Now().Truncate(time.Second))
	stored.Status.Phase, stored.Status.StartedAt, stored.Status.Attempts = phase, &at, 1
	if phase != v1alpha1.PhaseRunning {
		stored.Status.CompletedAt, stored.Status.Diagnosis = &at, "the first run's"
		usageUnknown("said")(&stored)
	}
	if err := api.Status().Update(ctx, &stored); err != nil {
		t.Fatal(err)
	}
	if err := api.Get(ctx, client.ObjectKeyFromObject(&stored), &stored); err != nil {
		t.Fatal(err)
	}
	w.Reader = api
	w.Client = behind{Client: api, cache: fakeAPI(t, cached...)}
	return stored
}

// A record taken or ended since the cache's copy is not run again, and
// what was written stands: no send, no phase counted, no event, no span,
// and it is not queued again.
func TestARecordRunsOnce(t *testing.T) {
	t.Parallel()
	for name, withDoc := range map[string]bool{"its Doc there": true, "its Doc gone": false} {
		for _, phase := range []v1alpha1.RunPhase{v1alpha1.PhaseRunning, v1alpha1.PhaseCompleted, v1alpha1.PhaseFailed, v1alpha1.PhaseTimedOut, v1alpha1.PhaseDropped} {
			t.Run(name+"/"+string(phase), func(t *testing.T) {
				t.Parallel()
				var w *Worker
				var stored v1alpha1.TakeCareInvestigation
				er := &fakeRuns{scripts: map[string][]poll{task1: {completed}}, traces: map[string]string{}}
				rec, spans := kevents.NewFakeRecorder(10), tracetest.NewSpanRecorder()
				got := runOne(t, er, func(worker *Worker) {
					w = worker
					var err error
					if w.Phases, err = NewPhaseMetric(prometheus.NewRegistry()); err != nil {
						t.Fatal(err)
					}
					w.Recorder, w.Tracer = rec, sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test")
					stored = movedOn(t, w, withDoc, phase)
				})
				if diff := cmp.Diff(stored.Status, got.Status); diff != "" {
					t.Errorf("the record changed (-stored +got):\n%s", diff)
				}
				if n := er.starts + len(rec.Events) + testutil.CollectAndCount(w.Phases) + len(spans.Ended()); n != 0 {
					t.Errorf("%d sends, %d events, %d phases counted, %d spans, want none", er.starts, len(rec.Events), testutil.CollectAndCount(w.Phases), len(spans.Ended()))
				}
				if w.Queue.Contains(client.ObjectKeyFromObject(&got)) {
					t.Error("back in the queue")
				}
			})
		}
	}
}

// A run resumed from a cached Running copy, which the previous leader had
// ended, is not followed, sent or ended again; a completed one whose
// publication was left undone is published, as any the resume finds.
func TestAResumedRecordThatEndedStands(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		taskID string
		phase  v1alpha1.RunPhase
	}{
		"failed, no task": {"", v1alpha1.PhaseFailed}, "failed": {task1, v1alpha1.PhaseFailed}, "completed": {task1, v1alpha1.PhaseCompleted},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			er := &fakeRuns{scripts: map[string][]poll{task1: {completed}}, traces: map[string]string{}}
			var stored v1alpha1.TakeCareInvestigation
			got := runOne(t, er, func(w *Worker) {
				var list v1alpha1.TakeCareInvestigationList
				if err := w.Client.List(t.Context(), &list); err != nil {
					t.Fatal(err)
				}
				inv := &list.Items[0]
				inv.Status.Phase, inv.Status.Attempts, inv.Status.Engine = v1alpha1.PhaseRunning, 1, &v1alpha1.EngineRun{Kind: engineKind, TaskID: tc.taskID}
				if err := w.Client.Status().Update(t.Context(), inv); err != nil {
					t.Fatal(err)
				}
				stored = movedOn(t, w, true, tc.phase)
				if err := w.drive(context.Background(), run{key: client.ObjectKeyFromObject(inv), docKey: client.ObjectKey{Namespace: ns, Name: docName}, resumed: true}); err != nil {
					t.Error(err)
				}
			})
			if published := got.Status.Published != nil; published != (tc.phase == v1alpha1.PhaseCompleted) {
				t.Errorf("publication recorded: %t", published)
			}
			got.Status.Published = nil
			if diff := cmp.Diff(stored.Status, got.Status); diff != "" || er.starts != 0 {
				t.Errorf("%d sends; the record changed (-stored +got):\n%s", er.starts, diff)
			}
		})
	}
}

// The reads that decide a final end are the API server's unless the caller
// gives a reader of its own.
func TestTheDefaultReaderIsTheAPIServers(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	skip := true
	mgr, err := ctrl.NewManager(&rest.Config{Host: "http://127.0.0.1:1"}, ctrl.Options{
		Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, Controller: config.Controller{SkipNameValidation: &skip},
	})
	if err != nil {
		t.Fatal(err)
	}
	own := fakeAPI(t)
	for name, tc := range map[string]struct{ given, want client.Reader }{
		"none given": {nil, mgr.GetAPIReader()}, "one given": {own, own},
	} {
		r := &Reconciler{Client: mgr.GetClient(), Reader: tc.given}
		if err := r.SetupWithManager(mgr); err != nil {
			t.Fatal(err)
		}
		if r.Reader != tc.want {
			t.Errorf("%s: the reader is %T", name, r.Reader)
		}
	}
}
