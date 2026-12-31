// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// published is api, each write of a publication made by write, which may
// apply it.
func published(t *testing.T, api client.Client, write func(apply func() error) error) client.Client {
	t.Helper()
	watching, ok := api.(client.WithWatch)
	if !ok {
		t.Fatalf("%T has no watch", api)
	}
	return interceptor.NewClient(watching, interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
			apply := func() error { return c.SubResource(sub).Patch(ctx, obj, p, opts...) }
			if inv, ok := obj.(*v1alpha1.TakeCareInvestigation); ok && inv.Status.Published != nil {
				return write(apply)
			}
			return apply()
		},
	})
}

// slowPoster posts once it is let go.
type slowPoster struct {
	fakePoster
	started atomic.Int64
	letGo   chan struct{}
}

func (p *slowPoster) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	p.started.Add(1)
	<-p.letGo
	return p.fakePoster.Call(ctx, ep, tool, args)
}

// left runs a worker over a record left Completed and unpublished, its
// publication written through write, then play.
func left(t *testing.T, poster Poster, write func(func() error) error, play func(w *Worker, api client.Client, r *Reconciler, key types.NamespacedName)) {
	t.Helper()
	runOne(t, &fakeRuns{traces: map[string]string{}}, func(w *Worker) {
		api := w.Client
		reporting(t, api, reportURL)
		rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) { s.Phase = v1alpha1.PhaseDropped }) // nothing to resume
		w.Client, w.Reader, w.Accounting = published(t, api, write), api, Accounting{Poster: poster, Backoff: time.Millisecond}
		stop := started(t, w)
		defer stop()
		inv := rewrite(t, api, completedUnpublished)
		play(w, api, &Reconciler{Client: api, Reader: api, Recorder: kevents.NewFakeRecorder(10), Queue: runs.NewQueue(0), Runs: w}, client.ObjectKeyFromObject(&inv))
	})
}

// A record handed over again while it is being published is not published
// twice.
func TestTwoHandBacksPostOnce(t *testing.T) {
	t.Parallel()
	poster := &slowPoster{letGo: make(chan struct{})}
	left(t, poster, func(apply func() error) error { return apply() }, func(w *Worker, _ client.Client, _ *Reconciler, key types.NamespacedName) {
		w.Finish(key)
		eventually(t, "the post started", func() bool { return poster.started.Load() == 1 })
		w.Finish(key)
		time.Sleep(50 * time.Millisecond) // a second publication would have started
		close(poster.letGo)
		eventually(t, "the record let go", func() bool { return !w.InFlight(key) })
	})
	if n := poster.started.Load(); n != 1 {
		t.Errorf("%d posts", n)
	}
}

// What is kept of a publication whose record was not written goes once the
// record holds it, or is gone.
func TestAPublicationKeptIsForgotten(t *testing.T) {
	t.Parallel()
	for name, gone := range map[string]bool{"written, its answer lost": false, "its record deleted": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lost := func(apply func() error) error {
				if !gone {
					if err := apply(); err != nil {
						return err
					}
				}
				return errors.New("the API server did not answer")
			}
			left(t, &fakePoster{}, lost, func(w *Worker, api client.Client, r *Reconciler, key types.NamespacedName) {
				kept := func() int {
					w.mu.Lock()
					defer w.mu.Unlock()
					return len(w.posted)
				}
				w.Finish(key)
				eventually(t, "the record let go", func() bool { return !w.InFlight(key) })
				if kept() != 1 {
					t.Fatalf("%d publications kept", kept())
				}
				if gone {
					inv := &v1alpha1.TakeCareInvestigation{Name: key.Name, Namespace: key.Namespace}
					if err := api.Delete(t.Context(), inv); err != nil {
						t.Fatal(err)
					}
					defer func() { // runOne reads it at the end
						if err := api.Create(context.WithoutCancel(t.Context()), &v1alpha1.TakeCareInvestigation{Name: key.Name, Namespace: key.Namespace}); err != nil {
							t.Error(err)
						}
					}()
				}
				if res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil || res.RequeueAfter != 0 || kept() != 0 {
					t.Errorf("%d publications kept, %+v, %v", kept(), res, err)
				}
			})
		})
	}
}

// A record still in flight is looked at again before it is forgotten: its
// write may yet fail.
func TestARecordInFlightIsNotForgotten(t *testing.T) {
	t.Parallel()
	inv := freshRecord(v1alpha1.PhaseCompleted)
	inv.Status.Published = &v1alpha1.Publication{OK: true}
	for name, objs := range map[string][]client.Object{"its publication written": {inv}, "gone": nil} {
		h := &handed{holdSet: holdSet{inv.Name: true}}
		r := &Reconciler{Client: fakeAPI(t, objs...), Queue: runs.NewQueue(0), Runs: h}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(inv)}
		if res, err := r.Reconcile(t.Context(), req); err != nil || res.RequeueAfter != queuedResync || h.forgotten != 0 {
			t.Errorf("%s, in flight: %+v, %v, forgotten %d times", name, res, err, h.forgotten)
		}
		h.holdSet[inv.Name] = false
		if res, err := r.Reconcile(t.Context(), req); err != nil || res.RequeueAfter != 0 || h.forgotten != 1 {
			t.Errorf("%s: %+v, %v, forgotten %d times", name, res, err, h.forgotten)
		}
	}
}

// A publication refused for its record's size is written once and posted
// once, however often the record is looked at; another refusal is tried
// again.
func TestAPublicationTooLargeIsNotTriedForEver(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		refusal string
		writes  int64
	}{
		"its size":        {"etcdserver: request is too large", 1},
		"another refusal": {"etcdserver: request timed out", 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var writes atomic.Int64
			poster := &fakePoster{}
			refuse := func(func() error) error {
				writes.Add(1)
				return apierrors.NewInternalError(errors.New(tc.refusal))
			}
			left(t, poster, refuse, func(w *Worker, _ client.Client, r *Reconciler, key types.NamespacedName) {
				rec := kevents.NewFakeRecorder(16)
				w.Recorder = rec
				for range 4 {
					if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
						t.Error(err)
					}
					eventually(t, "the record let go", func() bool { return !w.InFlight(key) })
				}
				said := 0
				for len(rec.Events) > 0 {
					if e := <-rec.Events; strings.HasPrefix(e, "Warning PublicationNotRecorded ") && strings.Contains(e, "posted again after a restart") {
						said++
					}
				}
				if want := map[bool]int{true: 1}[tc.writes == 1]; said != want {
					t.Errorf("said %d times, want %d", said, want)
				}
			})
			if writes.Load() != tc.writes || len(poster.calls) != 1 {
				t.Errorf("%d writes, %d posts; want %d and 1", writes.Load(), len(poster.calls), tc.writes)
			}
		})
	}
}
