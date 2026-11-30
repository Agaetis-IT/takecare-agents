// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kine

import (
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// A person's pause on the role (ADR 0023): its Paused condition, its
// status.pause and its events through a pause, ignored values and an end;
// the operator, under its own Roles, never writes the annotation.
func TestPauseCycle(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.kine(t, "paused", nil)
	testenv.PauseCycle(t, f.c, testenv.WallClock, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareKine), client.ObjectKey{Namespace: ns, Name: "paused"})
}

// A review made by hand while the Kiné is paused waits Queued, saying
// so, and runs once the pause is removed (ADR 0023).
func TestReviewWaitsForThePause(t *testing.T) {
	t.Parallel()
	er := newRuns(modeComplete, answerJSON)
	f := readyKineWith(t, startQueue(er), func(k *v1alpha1.TakeCareKine) {
		k.Annotations = map[string]string{v1alpha1.AnnotationPausedUntil: time.Now().UTC().Add(time.Hour).Truncate(time.Second).Format(time.RFC3339)}
	})
	f.createReview(t, "while-paused")
	waitReview(t, f.c, "while-paused", "waiting for the pause", func(rv *v1alpha1.TakeCareReview) bool {
		return rv.Status.Phase == v1alpha1.RunQueued && strings.HasPrefix(rv.Status.Reason, "Paused: the Kiné "+kineName+" is paused until ")
	})
	f.update(t, kineName, func(k *v1alpha1.TakeCareKine) { delete(k.Annotations, v1alpha1.AnnotationPausedUntil) })
	if got := waitReview(t, f.c, "while-paused", "ended", ended); got.Status.Phase != v1alpha1.RunCompleted {
		t.Errorf("after the pause: %+v", got.Status.RunStatus)
	}
}
