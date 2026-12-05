// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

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
	"github.com/agaetis-it/takecare-agents/internal/mcp"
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

// A maintenance held back by its busy Mécano waits for a maintenance's
// end, a new maintenance or the gate's retry: the runner does not admit it
// again in a loop, reading the API server each time. It goes back with its
// creation, behind an older maintenance, never ahead of every one queued
// before it.
func TestRunnerWaitsQuietlyWhileItsMecanoIsBusy(t *testing.T) {
	// The held maintenance sorts first by name: only its creation keeps it
	// behind the older one.
	held := unitMaintenance("maintenance-held", v1alpha1.RunQueued, func(mt *v1alpha1.TakeCareMaintenance) {
		mt.CreationTimestamp = metav1.NewTime(unitStart.Add(time.Minute))
	})
	older := unitMaintenance("maintenance-older", v1alpha1.RunQueued, nil)
	f := newRunnerFixture(t, modeWork, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), held, older)
	reads := &keyReads{Reader: f.c, key: client.ObjectKeyFromObject(held)}
	w := f.w
	w.Reader, w.GateRetry = reads, time.Hour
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
	w.running[types.NamespacedName{Namespace: ns, Name: mecanoName}] = types.NamespacedName{Namespace: ns, Name: "maintenance-running"}
	w.mu.Unlock()
	w.Queue.Add(client.ObjectKeyFromObject(held), held.CreationTimestamp.Time)
	f.wait(t, held.Name, "held back", func(mt *v1alpha1.TakeCareMaintenance) bool {
		return strings.HasPrefix(mt.Status.Reason, ReasonMecanoBusy)
	})
	time.Sleep(200 * time.Millisecond)
	stop()
	// One admission: the maintenance read, then read again by its patch.
	if n := reads.n.Load(); n > 4 {
		t.Errorf("%d reads of the held maintenance while its Mécano is busy, want the one admission's", n)
	}
	if !w.Queue.Contains(client.ObjectKeyFromObject(held)) {
		t.Fatal("the held maintenance left the queue")
	}
	w.Queue.Add(client.ObjectKeyFromObject(older), older.CreationTimestamp.Time)
	if first, ok, err := w.Queue.NextExcept(context.Background(), nil); err != nil || !ok || first.Name != older.Name {
		t.Errorf("served %v (%t, %v) first, want the older maintenance %s", first, ok, err, older.Name)
	}
}
