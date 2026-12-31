// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

type heldNone struct{}

func (heldNone) Holds(types.NamespacedName) bool { return false }

func bumpAttempts(st *v1alpha1.TakeCareMaintenanceStatus) bool { st.Attempts++; return true }

// A run's send and task and a maintenance's end are written on that very
// maintenance, at the attempt that was decided on; nothing is sent for one
// that is not.
func TestAWriteIsOfItsAttempt(t *testing.T) {
	start := metav1.NewTime(unitStart)
	now := unitMaintenance(mtName, v1alpha1.RunRunning, func(mt *v1alpha1.TakeCareMaintenance) {
		mt.UID, mt.Status.Attempts, mt.Status.StartedAt = "uid-now", 2, &start
	})
	first, before := now.DeepCopy(), now.DeepCopy()
	first.Status.Attempts, before.UID = 1, "uid-before"
	f := newRunnerFixture(t, modeWork, mcp.CanaryRefused, now)
	f.w.Now = func() time.Time { return unitStart }
	for name, mt := range map[string]*v1alpha1.TakeCareMaintenance{"another attempt": first, "another maintenance": before} {
		if _, err := f.w.execute(t.Context(), mt, engine.Run{Agent: agentMecano}, time.Minute); !errors.Is(err, errNotRunning) && !apierrors.IsNotFound(err) {
			t.Errorf("%s: error %v", name, err)
		}
		q := &MaintenanceQueuer{Client: f.c, Queue: runs.NewQueue(4), Runs: heldNone{}, Now: func() time.Time { return unitStart.Add(24 * time.Hour) }}
		if _, err := q.backstop(t.Context(), mt); err != nil {
			t.Errorf("%s: the backstop: %v", name, err)
		}
	}
	if starts, _, _ := f.runs.seen(); starts != 0 {
		t.Errorf("%d sends", starts)
	}
	if _, err := f.w.patch(t.Context(), before, requeueResumed); !apierrors.IsNotFound(err) {
		t.Errorf("another maintenance's write: %v", err)
	}
	var got v1alpha1.TakeCareMaintenance
	if err := f.c.Get(t.Context(), client.ObjectKeyFromObject(now), &got); err != nil || !equality.Semantic.DeepEqual(got.Status, now.Status) {
		t.Errorf("status %+v (%v)", got.Status, err)
	}
	// Taken up again between the send and its answer: the task is not
	// recorded over the other run's.
	f.runs.onStart = func(engine.Run) {
		if _, err := patchStatus(context.Background(), f.c, f.c, client.ObjectKeyFromObject(now), bumpAttempts); err != nil {
			t.Error(err)
		}
	}
	if _, err := f.w.execute(t.Context(), now, engine.Run{Agent: agentMecano}, time.Hour); !errors.Is(err, errNotRunning) {
		t.Errorf("taken up again during the send: error %v", err)
	}
	if err := f.c.Get(t.Context(), client.ObjectKeyFromObject(now), &got); err != nil || got.Status.Engine != nil {
		t.Errorf("engine %+v (%v)", got.Status.Engine, err)
	}
}

// The owner is set on the very maintenance that was read, not on another of
// its name made since.
func TestAnOwnerIsOfItsRecord(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	c := fakeAPI(t, unitMecano(v1alpha1.LevelApprentice, nil), mt)
	key := client.ObjectKeyFromObject(mt)
	var read, got v1alpha1.TakeCareMaintenance
	if err := c.Get(t.Context(), key, &read); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), read.DeepCopy()); err != nil {
		t.Fatal(err)
	}
	again := unitMaintenance(mtName, v1alpha1.RunQueued, func(mt *v1alpha1.TakeCareMaintenance) { mt.UID = "uid-again" })
	if err := c.Create(t.Context(), again); err != nil {
		t.Fatal(err)
	}
	// Its version is another one, as every write's on an API server.
	again.Labels = map[string]string{"again": "true"}
	if err := c.Update(t.Context(), again); err != nil {
		t.Fatal(err)
	}
	_, ok, retry := (&Runner{Client: c, Reader: c}).adopt(t.Context(), &read, client.ObjectKey{Namespace: ns, Name: mecanoName})
	if err := c.Get(t.Context(), key, &got); err != nil || ok || !retry || len(got.OwnerReferences) != 0 {
		t.Errorf("adopted %t, tried again %t, owners %+v (%v)", ok, retry, got.OwnerReferences, err)
	}
}

// A maintenance taken up again while its task is followed is the other
// run's to end.
func TestAnEndIsOfItsAttempt(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	f := newRunnerFixture(t, modeWork, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
	f.start(t, mt)
	f.wait(t, mtName, "followed", func(mt *v1alpha1.TakeCareMaintenance) bool { return mt.Status.Engine != nil })
	key := client.ObjectKeyFromObject(mt)
	if _, err := patchStatus(t.Context(), f.c, f.c, key, bumpAttempts); err != nil {
		t.Fatal(err)
	}
	f.runs.set(modeDone)
	eventually(t, "the run's end", func() (bool, string) { return !f.w.Holds(key), "still held" })
	var got v1alpha1.TakeCareMaintenance
	if err := f.c.Get(t.Context(), key, &got); err != nil || got.Status.Phase != v1alpha1.RunRunning || got.Status.Attempts != 2 || got.Status.CompletedAt != nil {
		t.Errorf("status %+v (%v)", got.Status.RunStatus, err)
	}
}

// A maintenance that cannot be put back in the queue holds no other back:
// one deleted meanwhile is skipped, a failed write is logged, and those
// after them resume. They are the API server's, whatever the cache shows.
func TestResumeGoesOnPastAFailedWrite(t *testing.T) {
	left := func(name string) *v1alpha1.TakeCareMaintenance {
		return unitMaintenance(name, v1alpha1.RunRunning, nil)
	}
	gone, refused, last := left("maintenance-1"), left("maintenance-2"), left("maintenance-3")
	api := fakeAPI(t, gone, refused, last)
	failing := interceptor.NewClient(api, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return nil },
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
			switch obj.GetName() {
			case gone.Name:
				return apierrors.NewNotFound(v1alpha1.GroupVersion.WithResource("takecaremaintenances").GroupResource(), gone.Name)
			case refused.Name:
				return errors.New("the API server does not answer")
			}
			return c.SubResource(sub).Patch(ctx, obj, p, opts...)
		},
	})
	var logs []string
	ctx := log.IntoContext(t.Context(), funcr.New(func(prefix, args string) { logs = append(logs, prefix+args) }, funcr.Options{}))
	w := &Runner{Client: failing, Reader: api, Namespace: ns, Queue: runs.NewQueue(8)}
	if _, err := w.resume(ctx); err != nil {
		t.Fatal(err)
	}
	if w.Queue.Len() != 1 || !w.Queue.Contains(client.ObjectKeyFromObject(last)) {
		t.Errorf("%d maintenances queued, want %s alone", w.Queue.Len(), last.Name)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], refused.Name) {
		t.Errorf("logs %q, want %s alone", logs, refused.Name)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := w.resume(stopped); err == nil {
		t.Error("a stopped operator's resume says nothing")
	}
}
