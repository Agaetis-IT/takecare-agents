// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// keyReads counts the reads of one record, which go to the API server.
type keyReads struct {
	client.Reader
	key types.NamespacedName
	n   atomic.Int64
}

func (r *keyReads) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if key == r.key {
		r.n.Add(1)
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// A survey held back by its busy Intendant waits for a survey's end, a
// new survey or the gate's retry: the runner does not admit it again in a
// loop, reading the API server each time. It goes back with its creation,
// behind an older survey, never ahead of every survey queued before it.
func TestRunnerWaitsQuietlyWhileItsIntendantIsBusy(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	in := &v1alpha1.TakeCareIntendant{Name: keeper, Namespace: ns}
	survey := func(name string, created time.Time) *v1alpha1.TakeCareSurvey {
		s := &v1alpha1.TakeCareSurvey{Name: name, Namespace: ns, CreationTimestamp: metav1.NewTime(created)}
		s.Spec.IntendantRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareIntendant, Name: in.Name}
		s.Status.Phase = v1alpha1.RunQueued
		return s
	}
	// The held survey sorts first by name: only its creation keeps it
	// behind the older one.
	held, older := survey("survey-held", testStart.Add(time.Minute)), survey("survey-older", testStart)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(in, held, older).WithStatusSubresource(held, older).Build()
	reads := &keyReads{Reader: c, key: client.ObjectKeyFromObject(held)}
	w := &Runner{Client: c, Reader: reads, Queue: runs.NewQueue(8), GateRetry: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.Start(ctx)
	}()
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	defer stop()
	for deadline := time.Now().Add(10 * time.Second); !w.resumed.Load(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the runner did not resume")
		}
	}
	w.mu.Lock()
	w.running[client.ObjectKeyFromObject(in)] = types.NamespacedName{Namespace: ns, Name: "survey-running"}
	w.mu.Unlock()
	w.Queue.Add(client.ObjectKeyFromObject(held), held.CreationTimestamp.Time)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		var s v1alpha1.TakeCareSurvey
		if err := c.Get(context.Background(), client.ObjectKeyFromObject(held), &s); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(s.Status.Reason, ReasonIntendantBusy) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the survey was not held back: %+v", s.Status)
		}
	}
	time.Sleep(200 * time.Millisecond)
	stop()
	// One admission: the survey read, then read again by its writes.
	if n := reads.n.Load(); n > 5 {
		t.Errorf("%d reads of the held survey while its Intendant is busy, want the one admission's", n)
	}
	if !w.Queue.Contains(client.ObjectKeyFromObject(held)) {
		t.Fatal("the held survey left the queue")
	}
	w.Queue.Add(client.ObjectKeyFromObject(older), older.CreationTimestamp.Time)
	if first, ok, err := w.Queue.NextExcept(context.Background(), nil); err != nil || !ok || first.Name != older.Name {
		t.Errorf("served %v (%t, %v) first, want the older survey %s", first, ok, err, older.Name)
	}
}
