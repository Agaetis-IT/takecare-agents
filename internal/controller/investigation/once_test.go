// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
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

// onRead calls then once, after the first read of a record (or of a Doc,
// with doc) it lets through: what is written there is written between the
// worker's read and what it decides on it.
type onRead struct {
	client.Client
	doc  bool
	then func()
}

func (c *onRead) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	err := c.Client.Get(ctx, key, obj, opts...)
	if _, isDoc := obj.(*v1alpha1.TakeCareDoc); isDoc == c.doc && c.then != nil {
		then := c.then
		c.then = nil
		then()
	}
	return err
}

// rewrite changes the only record's status in api, and returns it as
// stored.
func rewrite(t *testing.T, api client.Client, change func(*v1alpha1.TakeCareInvestigationStatus)) v1alpha1.TakeCareInvestigation {
	t.Helper()
	var list v1alpha1.TakeCareInvestigationList
	if err := api.List(t.Context(), &list); err != nil || len(list.Items) != 1 {
		t.Fatalf("%d records, error %v", len(list.Items), err)
	}
	inv := &list.Items[0]
	change(&inv.Status)
	if err := api.Status().Update(t.Context(), inv); err != nil {
		t.Fatal(err)
	}
	if err := api.Get(t.Context(), client.ObjectKeyFromObject(inv), inv); err != nil {
		t.Fatal(err)
	}
	return *inv
}

func timedOut(s *v1alpha1.TakeCareInvestigationStatus) {
	at := metav1.NewTime(time.Now().Truncate(time.Second))
	s.Phase, s.Reason, s.CompletedAt = v1alpha1.PhaseTimedOut, "ended meanwhile", &at
}

// What is written on a record while its task runs stands, whatever the task
// then answers: a record ended, or tried again, is not sent again, ended
// again, counted, said by an event or published.
func TestARecordThatMovedDuringItsRunStands(t *testing.T) {
	t.Parallel()
	failed := poll{res: engine.Result{Outcome: engine.OutcomeFailed, Reason: "boom"}, done: true}
	triedAgain := func(s *v1alpha1.TakeCareInvestigationStatus) { s.Attempts++ }
	for name, tc := range map[string]struct {
		answer poll
		moved  func(*v1alpha1.TakeCareInvestigationStatus)
	}{
		"ended, then lost":       {lost, timedOut},
		"ended, then completed":  {completed, timedOut},
		"ended, then failed":     {failed, timedOut},
		"tried again, then lost": {lost, triedAgain},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var w *Worker
			var stored v1alpha1.TakeCareInvestigation
			er := &fakeRuns{scripts: map[string][]poll{task1: {tc.answer}, task2: {completed}}, traces: map[string]string{}}
			rec := kevents.NewFakeRecorder(10)
			got := runOne(t, er, func(worker *Worker) {
				w = worker
				var err error
				if w.Phases, err = NewPhaseMetric(prometheus.NewRegistry()); err != nil {
					t.Fatal(err)
				}
				w.Recorder = rec
				api := w.Client
				er.beforeDone = func() { stored = rewrite(t, api, tc.moved) }
			})
			if stored.Name == "" {
				t.Fatal("the record never moved: the task was not read")
			}
			if diff := cmp.Diff(stored.Status, got.Status); diff != "" {
				t.Errorf("the record changed (-stored +got):\n%s", diff)
			}
			// The start alone is counted.
			if n := testutil.CollectAndCount(w.Phases); n != 1 || testutil.ToFloat64(w.Phases.WithLabelValues(v1alpha1.KindTakeCareDoc, string(v1alpha1.PhaseRunning))) != 1 {
				t.Errorf("%d phases counted, want Running once", n)
			}
			if er.starts != 1 || len(rec.Events) != 0 {
				t.Errorf("%d sends and %d events, want 1 and none", er.starts, len(rec.Events))
			}
		})
	}
}

// A run whose Doc is gone ends its record in the phase the run took it in:
// Running when resumed, Queued otherwise. One that moved since stands.
func TestARunWithoutItsDocEndsWhatItTook(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		resumed, moved bool
	}{
		"resumed": {resumed: true}, "resumed, ended meanwhile": {resumed: true, moved: true},
		"queued": {}, "queued, ended meanwhile": {moved: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			er := &fakeRuns{traces: map[string]string{}}
			rec := kevents.NewFakeRecorder(10)
			var stored v1alpha1.TakeCareInvestigation
			got := runOne(t, er, func(w *Worker) {
				api := w.Client
				if err := api.Delete(t.Context(), &v1alpha1.TakeCareDoc{Namespace: ns, Name: docName}); err != nil {
					t.Fatal(err)
				}
				r := run{docKey: client.ObjectKey{Namespace: ns, Name: docName}, resumed: tc.resumed}
				stored = rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) { s.Phase = r.phase() })
				r.key = client.ObjectKeyFromObject(&stored)
				c := &onRead{Client: api, doc: true}
				if tc.moved {
					c.then = func() { stored = rewrite(t, api, timedOut) }
				}
				w.Client, w.Reader, w.Recorder = c, api, rec
				if err := w.drive(t.Context(), r); err != nil {
					t.Error(err)
				}
			})
			if er.starts != 0 {
				t.Errorf("%d sends, want none", er.starts)
			}
			if tc.moved {
				if diff := cmp.Diff(stored.Status, got.Status); diff != "" || len(rec.Events) != 0 {
					t.Errorf("%d events; the record changed (-stored +got):\n%s", len(rec.Events), diff)
				}
				return
			}
			if got.Status.Phase != v1alpha1.PhaseFailed || !strings.HasPrefix(got.Status.Reason, ReasonDocMissing) || len(rec.Events) != 1 {
				t.Errorf("phase %q, reason %q, %d events; want Failed, %s, 1", got.Status.Phase, got.Status.Reason, len(rec.Events), ReasonDocMissing)
			}
		})
	}
}

// oldList is a client whose cache lists an old copy of the records.
type oldList struct {
	client.Client
	old v1alpha1.TakeCareInvestigation
}

func (c oldList) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if l, ok := list.(*v1alpha1.TakeCareInvestigationList); ok {
		l.Items = []v1alpha1.TakeCareInvestigation{*c.old.DeepCopy()}
		return nil
	}
	return c.Client.List(ctx, list, opts...)
}

// The resume lists a completed record without its publication, or its usage:
// it does only what the API server's copy still lacks, whether the rest was
// written before the resume read it or right after.
func TestResumeDoesOnlyWhatIsLeft(t *testing.T) {
	t.Parallel()
	usageRead := func(s *v1alpha1.TakeCareInvestigationStatus) {
		s.Usage = &v1alpha1.Usage{ModelCalls: 7}
		meta.SetStatusCondition(&s.Conditions, metav1.Condition{Type: ConditionUsageAttributed, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonMeasured})
	}
	published := func(s *v1alpha1.TakeCareInvestigationStatus) {
		usageRead(s)
		s.Published = &v1alpha1.Publication{Connector: reportConn, Destination: onCall, OK: true}
	}
	nothing := func(*v1alpha1.TakeCareInvestigationStatus) {}
	for name, tc := range map[string]struct {
		listed, written  func(*v1alpha1.TakeCareInvestigationStatus)
		after            bool // written after the resume's first read
		publishes, usage bool // what the resume writes
	}{
		"nothing written":         {nothing, nothing, false, true, true},
		"usage written":           {nothing, usageRead, false, true, false},
		"published":               {nothing, published, false, false, false},
		"published, usage listed": {usageRead, published, false, false, false},
		"usage written meanwhile": {nothing, usageRead, true, true, false},
		"published meanwhile":     {nothing, published, true, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var stored v1alpha1.TakeCareInvestigation
			got := runOne(t, &fakeRuns{traces: map[string]string{}}, func(w *Worker) {
				api := w.Client
				old := rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) {
					at := metav1.NewTime(time.Now().Truncate(time.Second))
					s.Phase, s.CompletedAt, s.Diagnosis = v1alpha1.PhaseCompleted, &at, diagnosis
					tc.listed(s)
				})
				reader := &onRead{Client: api}
				write := func() { stored = rewrite(t, api, tc.written) }
				if tc.after {
					reader.then = write
				} else {
					write()
				}
				w.Client, w.Reader = oldList{Client: api, old: old}, reader
				if err := w.resume(t.Context()); err != nil {
					t.Error(err)
				}
				w.wg.Wait()
			})
			if stored.Name == "" {
				t.Fatal("nothing was written: the resume did not read the record")
			}
			if tc.publishes {
				if got.Status.Published == nil {
					t.Error("not published")
				}
				got.Status.Published = nil
			}
			if tc.usage {
				if c := meta.FindStatusCondition(got.Status.Conditions, ConditionUsageAttributed); c == nil || c.Message != usageRestartedBeforeRead {
					t.Errorf("UsageAttributed %+v, want %q", c, usageRestartedBeforeRead)
				}
				got.Status.Conditions = nil
			}
			if diff := cmp.Diff(stored.Status, got.Status); diff != "" {
				t.Errorf("the record changed (-stored +got):\n%s", diff)
			}
		})
	}
}
