// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"encoding/json"
	"errors"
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
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/runs"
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
			if diff := cmp.Diff(stored.Status, got.Status); diff != "" || er.starts != 0 || er.polls != 0 {
				t.Errorf("%d sends, %d reads of its task; the record changed (-stored +got):\n%s", er.starts, er.polls, diff)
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
// again, counted, said by an event or published. One that moved before its
// task was recorded does not get that task, which is canceled, not followed.
func TestARecordThatMovedDuringItsRunStands(t *testing.T) {
	t.Parallel()
	failed := poll{res: engine.Result{Outcome: engine.OutcomeFailed, Reason: "boom"}, done: true}
	triedAgain := func(s *v1alpha1.TakeCareInvestigationStatus) {
		s.Attempts++
		s.Engine = &v1alpha1.EngineRun{Kind: engineKind, TaskID: taskLeft}
	}
	for name, tc := range map[string]struct {
		answer poll
		moved  func(*v1alpha1.TakeCareInvestigationStatus)
		sent   bool // it moved once sent, before its task was recorded
	}{
		"ended, then lost":            {lost, timedOut, false},
		"ended, then completed":       {completed, timedOut, false},
		"ended, then failed":          {failed, timedOut, false},
		"tried again, then lost":      {lost, triedAgain, false},
		"tried again, then completed": {completed, triedAgain, false},
		"tried again, then failed":    {failed, triedAgain, false},
		"ended, then recorded":        {completed, timedOut, true},
		"tried again, then recorded":  {completed, triedAgain, true},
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
				move := func() { stored = rewrite(t, api, tc.moved) }
				if tc.sent {
					er.onStart = move
				} else {
					er.beforeDone = move
				}
			})
			if stored.Name == "" {
				t.Fatal("the record never moved: the task was not read")
			}
			if tc.sent && (er.polls != 0 || er.cancels != 1) {
				t.Errorf("the task not recorded was read %d times and canceled %d times, want 0 and 1", er.polls, er.cancels)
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
				stored = rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) {
					if s.Phase = v1alpha1.PhaseQueued; tc.resumed {
						s.Phase, s.Attempts = v1alpha1.PhaseRunning, 1
					}
				})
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

// oldList is a client that lists an old copy of the records: none without
// old, or err when it is set.
type oldList struct {
	client.Client
	old *v1alpha1.TakeCareInvestigation
	err error
}

func (c oldList) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	l, ok := list.(*v1alpha1.TakeCareInvestigationList)
	if !ok {
		return c.Client.List(ctx, list, opts...)
	}
	if l.Items = nil; c.old != nil {
		l.Items = []v1alpha1.TakeCareInvestigation{*c.old.DeepCopy()}
	}
	return c.err
}

// ready gives the worker what Start makes, for a test that calls less.
func ready(w *Worker) {
	w.running, w.inFlightRecords, w.freed = map[types.NamespacedName]int{}, map[types.NamespacedName]bool{}, make(chan struct{}, 1)
}

// The records to resume are the API server's: one the cache still shows
// Queued is followed, or published, as the previous leader left it. Its
// list failing, the cache's is used.
func TestResumeListsTheAPIServersRecords(t *testing.T) {
	t.Parallel()
	running := func(s *v1alpha1.TakeCareInvestigationStatus) {
		s.Phase, s.Attempts, s.Engine = v1alpha1.PhaseRunning, 1, &v1alpha1.EngineRun{Kind: engineKind, TaskID: taskLeft}
	}
	for name, tc := range map[string]struct {
		left  func(*v1alpha1.TakeCareInvestigationStatus)
		err   error // of the API server's list
		polls int
	}{
		"left running": {left: running, polls: 1},
		"left unpublished": {left: func(s *v1alpha1.TakeCareInvestigationStatus) {
			s.Phase, s.Diagnosis = v1alpha1.PhaseCompleted, diagnosis
		}},
		"the list fails": {left: running, err: errors.New("the API server does not answer"), polls: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			er := &fakeRuns{scripts: map[string][]poll{taskLeft: {completed}}, traces: map[string]string{}}
			got := runOne(t, er, func(w *Worker) {
				api := w.Client
				queued := rewrite(t, api, func(*v1alpha1.TakeCareInvestigationStatus) {})
				rewrite(t, api, tc.left)
				w.Client, w.Reader = oldList{Client: api, old: &queued}, api
				if tc.err != nil {
					w.Client, w.Reader = api, oldList{Client: api, err: tc.err}
				}
				ready(w)
				if err := w.resume(t.Context()); err != nil {
					t.Error(err)
				}
				w.wg.Wait()
			})
			if got.Status.Phase != v1alpha1.PhaseCompleted || got.Status.Diagnosis != diagnosis || got.Status.Published == nil || er.starts != 0 || er.polls != tc.polls {
				t.Errorf("%d sends, %d reads of the task, status %+v; want it completed and published, %d reads", er.starts, er.polls, got.Status, tc.polls)
			}
		})
	}
}

// decoded reads as a real client does: the answer is decoded over the
// object given, and a field it leaves out keeps what the object held.
type decoded struct{ client.Reader }

func (r decoded) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	answer := obj.DeepCopyObject().(client.Object)
	if err := r.Reader.Get(ctx, key, answer, opts...); err != nil {
		return err
	}
	b, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, obj)
}

// A field gone from the stored record does not survive in the copy a
// resumed run was listed with.
func TestATakenRecordHoldsNothingOfTheListedOne(t *testing.T) {
	t.Parallel()
	runOne(t, &fakeRuns{traces: map[string]string{}}, func(w *Worker) {
		stored := rewrite(t, w.Client, func(s *v1alpha1.TakeCareInvestigationStatus) { s.Phase = v1alpha1.PhaseRunning })
		listed := stored.DeepCopy()
		listed.Status.Reason, listed.Status.Published = "gone since", &v1alpha1.Publication{OK: true}
		w.Reader = decoded{w.Client}
		ended, err := w.take(t.Context(), run{key: client.ObjectKeyFromObject(listed), resumed: true}, listed)
		if err != nil || ended {
			t.Errorf("ended %t, error %v", ended, err)
		}
		if diff := cmp.Diff(stored.Status, listed.Status); diff != "" {
			t.Errorf("the record taken is not the stored one (-stored +taken):\n%s", diff)
		}
	})
}

// onList calls then when the records are listed.
type onList struct {
	client.Client
	then func()
}

func (c onList) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	c.then()
	return c.Client.List(ctx, list, opts...)
}

// Until the resume is done the worker may take up any Running record: the
// backstop ends none. A Queued one still enters the queue meanwhile.
func TestNothingIsAbandonedBeforeTheResume(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	r, api, _ := backstopFixture(t, start, start.Add(time.Hour), false)
	queued := freshRecord(v1alpha1.PhaseQueued)
	if err := api.Create(t.Context(), queued); err != nil {
		t.Fatal(err)
	}
	reconcile := func(name string) v1alpha1.RunPhase {
		key := client.ObjectKey{Namespace: ns, Name: name}
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		return phaseOf(t, api, name)
	}
	ctx, cancel := context.WithCancel(t.Context())
	listed := false
	w := &Worker{Queue: runs.NewQueue(0)}
	w.Client = onList{Client: fakeAPI(t), then: func() {
		listed = true
		if got := reconcile("doc-running"); got != v1alpha1.PhaseRunning {
			t.Errorf("during the resume the record is %s, want it still Running", got)
		}
		reconcile(queued.Name)
		if !r.Queue.Contains(client.ObjectKeyFromObject(queued)) {
			t.Error("during the resume a Queued record does not enter the queue")
		}
		cancel()
	}}
	r.Runs = w
	if err := w.Start(ctx); err != nil || !listed {
		t.Fatalf("listed %t, error %v", listed, err)
	}
	if got := reconcile("doc-running"); got != v1alpha1.PhaseTimedOut {
		t.Errorf("after the resume, held by nobody, the record is %s, want TimedOut", got)
	}
}

// lostWrites is a client whose first n writes of a record's end fail, once
// applied or not.
type lostWrites struct {
	client.Client
	n       *int
	applied bool
	after   func() // called once the first one failed
}

func (c lostWrites) Status() client.SubResourceWriter {
	return lostStatus{c.Client.Status(), c}
}

type lostStatus struct {
	client.SubResourceWriter
	c lostWrites
}

func (s lostStatus) Patch(ctx context.Context, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
	inv, ok := obj.(*v1alpha1.TakeCareInvestigation)
	if !ok || inv.Status.CompletedAt == nil || *s.c.n == 0 {
		return s.SubResourceWriter.Patch(ctx, obj, p, opts...)
	}
	*s.c.n--
	if s.c.applied {
		if err := s.SubResourceWriter.Patch(ctx, obj, p, opts...); err != nil {
			return err
		}
	}
	if s.c.after != nil {
		s.c.after()
	}
	return errors.New("the API server did not answer")
}

// A run's end whose write got no answer is looked at again: applied, the
// run goes on with it; not applied, it is written again. Either way it is
// counted, said and published once. An end another wrote meanwhile stands.
func TestAnEndWhoseWriteGotNoAnswer(t *testing.T) {
	t.Parallel()
	failed := poll{res: engine.Result{Outcome: engine.OutcomeFailed, Reason: "boom"}, done: true}
	for name, tc := range map[string]struct {
		answer  poll
		lost    int
		applied bool
		ended   bool // by another, once the first write failed
		phase   v1alpha1.RunPhase
	}{
		"completed, applied":           {completed, 1, true, false, v1alpha1.PhaseCompleted},
		"completed, not applied":       {completed, 2, false, false, v1alpha1.PhaseCompleted},
		"completed, ended by another":  {completed, 1, false, true, v1alpha1.PhaseTimedOut},
		"failed, applied":              {failed, 1, true, false, v1alpha1.PhaseFailed},
		"failed, not applied":          {failed, 2, false, false, v1alpha1.PhaseFailed},
		"failed, ended by another":     {failed, 1, false, true, v1alpha1.PhaseTimedOut},
		"completed, never written":     {completed, 1 << 20, false, false, v1alpha1.PhaseRunning},
		"failed, never written at all": {failed, 1 << 20, false, false, v1alpha1.PhaseRunning},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var w *Worker
			rec := kevents.NewFakeRecorder(10)
			left := tc.lost
			got := runOne(t, &fakeRuns{scripts: map[string][]poll{task1: {tc.answer}}, traces: map[string]string{}}, func(worker *Worker) {
				w = worker
				var err error
				if w.Phases, err = NewPhaseMetric(prometheus.NewRegistry()); err != nil {
					t.Fatal(err)
				}
				api := w.Client
				c := lostWrites{Client: api, n: &left, applied: tc.applied}
				if tc.ended {
					c.after = func() { rewrite(t, api, timedOut) }
				}
				w.Client, w.Reader, w.Recorder = c, api, rec
			})
			ours := tc.phase == v1alpha1.PhaseCompleted || tc.phase == v1alpha1.PhaseFailed
			counted, events := 1, 0 // the start alone
			if ours {
				counted = 2
			}
			if tc.phase == v1alpha1.PhaseFailed {
				events = 1
			}
			if n := testutil.CollectAndCount(w.Phases); got.Status.Phase != tc.phase || n != counted || len(rec.Events) != events {
				t.Errorf("phase %s, %d phases counted, %d events; want %s, %d, %d", got.Status.Phase, n, len(rec.Events), tc.phase, counted, events)
			}
			if ours && testutil.ToFloat64(w.Phases.WithLabelValues(v1alpha1.KindTakeCareDoc, string(tc.phase))) != 1 {
				t.Errorf("%s is counted more than once", tc.phase)
			}
			if published := got.Status.Published != nil; published != (tc.phase == v1alpha1.PhaseCompleted) {
				t.Errorf("publication recorded: %t", published)
			}
			if tc.lost > endTries && tc.lost-left != endTries {
				t.Errorf("%d writes, want %d", tc.lost-left, endTries)
			}
		})
	}
}

// hookPoster is a report server that calls then before it answers.
type hookPoster struct {
	fakePoster
	then func()
}

func (p *hookPoster) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	if p.then != nil {
		p.then()
	}
	return p.fakePoster.Call(ctx, ep, tool, args)
}

// A diagnosis published since the copy at hand is not posted again; one
// published during the post keeps the publication recorded first. Neither
// says or measures a publication of its own.
func TestAPublicationMadeMeanwhileStands(t *testing.T) {
	t.Parallel()
	elsewhere := func(s *v1alpha1.TakeCareInvestigationStatus) {
		s.Usage = &v1alpha1.Usage{ModelCalls: 7}
		s.Published = &v1alpha1.Publication{Connector: reportConn, Destination: "review", OK: true}
	}
	for name, tc := range map[string]struct {
		before, during, fail bool
		posts                int
	}{
		"nobody else":                  {posts: 1},
		"before the post":              {before: true},
		"during the post":              {during: true, posts: 1},
		"during the post, which fails": {during: true, fail: true, posts: 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec, spans := kevents.NewFakeRecorder(10), tracetest.NewSpanRecorder()
			poster := &hookPoster{fakePoster: fakePoster{fail: tc.fail}}
			duration, err := NewDurationMetric(prometheus.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			var stored v1alpha1.TakeCareInvestigation
			got := runOne(t, &fakeRuns{traces: map[string]string{}}, func(w *Worker) {
				api := w.Client
				conn := &v1alpha1.TakeCareConnector{Name: reportConn, Namespace: ns}
				conn.Spec.Types, conn.Spec.MCP.URL = []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}, reportURL
				conn.Spec.Report = &v1alpha1.ReportSpec{Adapter: "log", Destinations: []v1alpha1.Destination{{Name: onCall, Target: "#on-call"}}}
				if err := api.Create(t.Context(), conn); err != nil {
					t.Fatal(err)
				}
				stale := rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) {
					s.Phase, s.Diagnosis = v1alpha1.PhaseCompleted, diagnosis
				})
				write := func() { stored, poster.then = rewrite(t, api, elsewhere), nil }
				if tc.before {
					write()
				} else if tc.during {
					poster.then = write
				}
				var d v1alpha1.TakeCareDoc
				if err := api.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: docName}, &d); err != nil {
					t.Fatal(err)
				}
				d.Spec.Connectors.Report, d.Spec.Report = reportConn, v1alpha1.ReportDestinations{Apprentice: onCall, Practitioner: onCall}
				w.Recorder, w.Accounting = rec, Accounting{Poster: poster, Backoff: time.Millisecond, Duration: duration}
				ctx, span := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test").Start(t.Context(), "run")
				w.publish(ctx, &stale, &d, span, nil)
				span.End()
			})
			said := testutil.CollectAndCount(duration) + len(rec.Events) + len(spans.Ended()[0].Events())
			if len(poster.calls) != tc.posts {
				t.Errorf("%d posts, want %d", len(poster.calls), tc.posts)
			}
			if !tc.before && !tc.during {
				if said != 2 || got.Status.Published == nil || got.Status.Published.Destination != onCall {
					t.Errorf("publication %+v, %d measures and events; want %s, 2", got.Status.Published, said, onCall)
				}
				return
			}
			if diff := cmp.Diff(stored.Status, got.Status); diff != "" || said != 0 {
				t.Errorf("%d measures and events, want none; the record changed (-stored +got):\n%s", said, diff)
			}
		})
	}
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
		"nothing written":                   {nothing, nothing, false, true, true},
		"usage written":                     {nothing, usageRead, false, true, false},
		"published":                         {nothing, published, false, false, false},
		"published, usage listed":           {usageRead, published, false, false, false},
		"usage written meanwhile":           {nothing, usageRead, true, true, false},
		"published meanwhile":               {nothing, published, true, false, false},
		"published meanwhile, usage listed": {usageRead, published, true, false, false},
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
				w.Reader = oldList{Client: reader, old: &old}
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
