// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// behind is a client whose cache may be behind the API server: it gets
// objects from the cache, and writes to the API server.
type behind struct {
	client.Client
	cache client.Reader
}

func (b behind) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return b.cache.Get(ctx, key, obj, opts...)
}

// fakeAPI holds objs, in a cache or an API server.
func fakeAPI(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&v1alpha1.TakeCareInvestigation{}).Build()
}

func freshRecord(phase v1alpha1.RunPhase) *v1alpha1.TakeCareInvestigation {
	inv := &v1alpha1.TakeCareInvestigation{Name: "doc-fresh", Namespace: ns}
	inv.Spec.RoleRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareDoc, Name: docName}
	inv.Status.Phase = phase
	return inv
}

// A phase decided on an older copy of the record never overwrites a later
// one: the write is a conflict, said by no event and counted nowhere, and
// the retry decides on the record as it is.
func TestAPhaseFromAnOldCopyIsNotWritten(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cached v1alpha1.RunPhase
		doc    map[string]string // the Doc's annotations
		full   bool
	}{
		"to Queued":                      {},
		"to Dropped, the Doc paused":     {doc: pausedFor(time.Hour)},
		"to Dropped, the run queue full": {cached: v1alpha1.PhaseQueued, full: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			d := &v1alpha1.TakeCareDoc{Name: docName, Namespace: ns, Annotations: tc.doc}
			api := fakeAPI(t, d, freshRecord(tc.cached))
			key := client.ObjectKeyFromObject(freshRecord(""))
			var old, stored v1alpha1.TakeCareInvestigation
			if err := api.Get(ctx, key, &old); err != nil {
				t.Fatal(err)
			}
			stored = *old.DeepCopy()
			now := metav1.Now()
			stored.Status.Phase, stored.Status.StartedAt = v1alpha1.PhaseRunning, &now
			if err := api.Status().Update(ctx, &stored); err != nil {
				t.Fatal(err)
			}
			phases, err := NewPhaseMetric(prometheus.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			queue := runs.NewQueue(1)
			if tc.full {
				queue.Add(types.NamespacedName{Namespace: ns, Name: "doc-other"}, time.Now())
			}
			rec := kevents.NewFakeRecorder(10)
			r := &Reconciler{Client: behind{Client: api, cache: fakeAPI(t, d, &old)}, Reader: api, Recorder: rec, Queue: queue, Phases: phases}
			req := ctrl.Request{NamespacedName: key}
			if _, err := r.Reconcile(ctx, req); !apierrors.IsConflict(err) {
				t.Errorf("on the older copy: error %v, want a conflict, retried", err)
			}
			check := func(when string) {
				var got v1alpha1.TakeCareInvestigation
				if err := api.Get(ctx, key, &got); err != nil {
					t.Fatal(err)
				}
				if got.Status.Phase != v1alpha1.PhaseRunning || got.Status.Reason != "" || got.Status.CompletedAt != nil {
					t.Errorf("%s: status = %+v, want it still Running", when, got.Status.RunStatus)
				}
				if n := len(rec.Events) + testutil.CollectAndCount(phases); n != 0 {
					t.Errorf("%s: %d events and phases counted for a phase never written", when, n)
				}
			}
			check("on the older copy")
			r.Client = api // the cache caught up
			if _, err := r.Reconcile(ctx, req); err != nil {
				t.Errorf("on the record as it is: %v", err)
			}
			check("on the record as it is")
		})
	}
}

// docReads counts the reads of a Doc made outside the cache, and fails
// them with err, when it is set, past the first after.
type docReads struct {
	client.Reader
	n, after int
	err      error
}

func (r *docReads) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*v1alpha1.TakeCareDoc); ok {
		r.n++
		if r.err != nil && r.n > r.after {
			return r.err
		}
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// DocMissing is final: a record fails for its Doc's absence from the API
// server, never for its absence from the cache alone. A read that fails
// ends nothing: the record is back in the queue, as after any failed read.
func TestADocTheCacheMissesIsReadAgain(t *testing.T) {
	t.Parallel()
	gone := apierrors.NewNotFound(v1alpha1.GroupVersion.WithResource("takecaredocs").GroupResource(), docName)
	unanswered := errors.New("the API server does not answer")
	const missing = "DocMissing: the Doc " + docName + " no longer exists"
	for name, tc := range map[string]struct {
		err    error
		after  int // the admission reads the Doc once, then the run does
		phase  v1alpha1.RunPhase
		reason string
	}{
		"in the API server":             {phase: v1alpha1.PhaseCompleted},
		"nowhere, admitted":             {err: gone, phase: v1alpha1.PhaseFailed, reason: missing},
		"nowhere, once admitted":        {err: gone, after: 1, phase: v1alpha1.PhaseFailed, reason: missing},
		"the read fails, admitted":      {err: unanswered, phase: v1alpha1.PhaseQueued},
		"the read fails, once admitted": {err: unanswered, after: 1, phase: v1alpha1.PhaseQueued},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var w *Worker
			got := runOne(t, &fakeRuns{scripts: map[string][]poll{task1: {completed}}, traces: map[string]string{}}, func(worker *Worker) {
				w = worker
				api := w.Client
				var list v1alpha1.TakeCareInvestigationList
				if err := api.List(context.Background(), &list); err != nil || len(list.Items) != 1 {
					t.Fatalf("%d records, error %v", len(list.Items), err)
				}
				w.Client = behind{Client: api, cache: fakeAPI(t, &list.Items[0])} // no Doc
				w.Reader = &docReads{Reader: api, err: tc.err, after: tc.after}
			})
			if got.Status.Phase != tc.phase || got.Status.Reason != tc.reason {
				t.Errorf("phase %s, reason %q; want %s, %q", got.Status.Phase, got.Status.Reason, tc.phase, tc.reason)
			}
			if back := w.Queue.Contains(client.ObjectKeyFromObject(&got)); back != (tc.phase == v1alpha1.PhaseQueued) {
				t.Errorf("back in the queue: %t", back)
			}
		})
	}
}

// Dropped is final: a new record is dropped for a pause the API server's
// copy of the Doc still holds, never for one the cache alone does. A read
// that fails drops nothing.
func TestAPauseJustLiftedDropsNothing(t *testing.T) {
	t.Parallel()
	doc := func(annotations map[string]string) []client.Object {
		return []client.Object{&v1alpha1.TakeCareDoc{Name: docName, Namespace: ns, Annotations: annotations}}
	}
	paused := pausedFor(time.Hour)
	unanswered := errors.New("the API server does not answer")
	for name, tc := range map[string]struct {
		cached, live []client.Object
		err          error
		phase        v1alpha1.RunPhase
		reads        int
	}{
		"lifted":              {cached: doc(paused), live: doc(nil), phase: v1alpha1.PhaseQueued, reads: 1},
		"still paused":        {cached: doc(paused), live: doc(paused), phase: v1alpha1.PhaseDropped, reads: 1},
		"deleted":             {cached: doc(paused), phase: v1alpha1.PhaseQueued, reads: 1},
		"the read fails":      {cached: doc(paused), live: doc(nil), err: unanswered, reads: 1},
		"no pause, no reread": {cached: doc(nil), live: doc(nil), phase: v1alpha1.PhaseQueued},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			api := fakeAPI(t, append(tc.live, freshRecord(""))...)
			reader := &docReads{Reader: api, err: tc.err}
			r := &Reconciler{Client: behind{Client: api, cache: fakeAPI(t, append(tc.cached, freshRecord(""))...)}, Reader: reader,
				Recorder: kevents.NewFakeRecorder(10), Queue: runs.NewQueue(1)}
			key := client.ObjectKeyFromObject(freshRecord(""))
			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); !errors.Is(err, tc.err) {
				t.Errorf("error %v, want %v", err, tc.err)
			}
			var got v1alpha1.TakeCareInvestigation
			if err := api.Get(ctx, key, &got); err != nil {
				t.Fatal(err)
			}
			if got.Status.Phase != tc.phase || reader.n != tc.reads {
				t.Errorf("phase %q (%s) after %d reads outside the cache, want %q after %d", got.Status.Phase, got.Status.Reason, reader.n, tc.phase, tc.reads)
			}
		})
	}
}
