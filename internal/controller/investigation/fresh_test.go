// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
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
			r := &Reconciler{Client: behind{Client: api, cache: fakeAPI(t, d, &old)}, Recorder: rec, Queue: queue, Phases: phases}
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
