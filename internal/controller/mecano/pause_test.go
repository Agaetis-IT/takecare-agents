// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// A person's pause on the role (ADR 0023): its Paused condition, its
// status.pause and its events through a pause, ignored values and an end;
// the operator, under its own Roles, never writes the annotation.
func TestPauseCycle(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.mecano(t, "paused", nil)
	testenv.PauseCycle(t, f.c, testenv.WallClock, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareMecano), client.ObjectKey{Namespace: ns, Name: "paused"})
}

// A maintenance queued while the Mécano is paused waits Queued, saying
// so, and runs once the pause is removed (ADR 0023).
func TestRunnerWaitsForThePause(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	m := unitMecano(v1alpha1.LevelApprentice, func(m *v1alpha1.TakeCareMecano) {
		m.Annotations = map[string]string{v1alpha1.AnnotationPausedUntil: time.Now().UTC().Add(time.Hour).Truncate(time.Second).Format(time.RFC3339)}
	})
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, m, mt)
	f.start(t, mt)
	f.wait(t, mtName, "waiting for the pause", func(mt *v1alpha1.TakeCareMaintenance) bool {
		return mt.Status.Phase == v1alpha1.RunQueued && strings.HasPrefix(mt.Status.Reason, "Paused: the Mécano "+mecanoName+" is paused until ")
	})
	f.runs.mu.Lock()
	n := f.runs.starts
	f.runs.mu.Unlock()
	if n != 0 {
		t.Fatalf("a paused Mécano started %d run(s)", n)
	}
	var cur v1alpha1.TakeCareMecano
	if err := f.c.Get(context.Background(), client.ObjectKeyFromObject(m), &cur); err != nil {
		t.Fatal(err)
	}
	cur.Annotations = nil
	if err := f.c.Update(context.Background(), &cur); err != nil {
		t.Fatal(err)
	}
	f.wait(t, mtName, "ended", isEnded)
}
