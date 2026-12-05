// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kine

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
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

// A review held back by its busy Kiné waits for a review's end, a new
// review or the gate's retry: the runner does not admit it again in a
// loop, reading the API server each time. It goes back with its creation,
// behind an older review, never ahead of every review queued before it.
func TestRunnerWaitsQuietlyWhileItsKineIsBusy(t *testing.T) {
	// The held review sorts first by name: only its creation keeps it
	// behind the older one.
	held := unitReview("review-held", v1alpha1.RunQueued)
	held.CreationTimestamp = metav1.NewTime(unitStart.Add(time.Minute))
	older := unitReview("review-older", v1alpha1.RunQueued)
	c := fakeAPI(t, readyUnitKine(kineName), gatewayPlatform(), held, older)
	reads := &keyReads{Reader: c, key: client.ObjectKeyFromObject(held)}
	w := newRunner(c, reads, newRuns(modeHold, answerJSON))
	w.GateRetry = time.Hour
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
	eventually(t, "the runner resumed", func() (bool, string) { return w.resumed.Load(), "" })
	w.mu.Lock()
	w.running[types.NamespacedName{Namespace: ns, Name: kineName}] = types.NamespacedName{Namespace: ns, Name: "review-running"}
	w.mu.Unlock()
	queue(w, held)
	waitReview(t, c, held.Name, "held back", func(rv *v1alpha1.TakeCareReview) bool {
		return strings.HasPrefix(rv.Status.Reason, ReasonKineBusy)
	})
	time.Sleep(200 * time.Millisecond)
	stop()
	// One admission: the review read, then read again by its patch.
	if n := reads.n.Load(); n > 4 {
		t.Errorf("%d reads of the held review while its Kiné is busy, want the one admission's", n)
	}
	if !w.Queue.Contains(client.ObjectKeyFromObject(held)) {
		t.Fatal("the held review left the queue")
	}
	queue(w, older)
	if first, ok, err := w.Queue.NextExcept(context.Background(), nil); err != nil || !ok || first.Name != older.Name {
		t.Errorf("served %v (%t, %v) first, want the older review %s", first, ok, err, older.Name)
	}
}
