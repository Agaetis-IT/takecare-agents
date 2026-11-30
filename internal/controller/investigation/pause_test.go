// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// pausedFor is the pause annotation's value d from now.
func pausedFor(d time.Duration) map[string]string {
	return map[string]string{v1alpha1.AnnotationPausedUntil: time.Now().UTC().Add(d).Truncate(time.Second).Format(time.RFC3339)}
}

// A new incident while the Doc is paused is recorded Dropped with the
// reason Paused, never run (ADR 0023): it stays visible, and the Kiné
// reviews only Completed investigations.
func TestPausedDocDropsNewRecords(t *testing.T) {
	t.Parallel()
	f := startWorker(t, map[string][]poll{task1: {completed}})
	f.doc(t, true, func(d *v1alpha1.TakeCareDoc) { d.Annotations = pausedFor(time.Hour) })
	f.start()
	f.investigation(t, "doc-paused", nil)
	inv := f.waitPhase(t, "doc-paused", v1alpha1.PhaseDropped)
	if !strings.HasPrefix(inv.Status.Reason, "Paused: the Doc "+docName+" is paused until ") || inv.Status.CompletedAt == nil {
		t.Errorf("status = %+v", inv.Status.RunStatus)
	}
	if f.engine.starts != 0 {
		t.Error("a paused Doc ran")
	}
}

// A record Queued before the pause waits with the reason Paused, and runs
// once the pause is removed; a pause that is not honored holds nothing.
func TestQueuedBeforeThePauseWaits(t *testing.T) {
	t.Parallel()
	f := startWorker(t, map[string][]poll{task1: {completed}})
	f.doc(t, false, nil)
	f.start()
	f.investigation(t, "doc-before", nil)
	f.waitPhase(t, "doc-before", v1alpha1.PhaseQueued)
	f.annotate(t, pausedFor(time.Hour))
	f.setReady(t, true)
	deadline := time.Now().Add(20 * time.Second)
	for !strings.HasPrefix(f.get(t, "doc-before").Status.Reason, "Paused: ") {
		if time.Now().After(deadline) {
			t.Fatalf("the waiting reason is %q", f.get(t, "doc-before").Status.Reason)
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond) // several gate retries: nothing may start
	if inv := f.get(t, "doc-before"); inv.Status.Phase != v1alpha1.PhaseQueued || f.engine.starts != 0 {
		t.Fatalf("a paused Doc ran: phase %s, starts %d", inv.Status.Phase, f.engine.starts)
	}
	// A pause too long is ignored: the record runs.
	f.annotate(t, pausedFor(48*time.Hour))
	f.waitPhase(t, "doc-before", v1alpha1.PhaseCompleted)
}

func (f *workerFixture) annotate(t *testing.T, annotations map[string]string) {
	t.Helper()
	var d v1alpha1.TakeCareDoc
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: docName}, &d); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(d.DeepCopy())
	d.Annotations = annotations
	if err := f.c.Patch(context.Background(), &d, patch); err != nil {
		t.Fatal(err)
	}
}
