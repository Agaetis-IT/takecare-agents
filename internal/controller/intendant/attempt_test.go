// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/discovery"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// A pass's task and a survey's end are written on that very survey, at the
// attempt that was decided on; the task of a pass that may not record it is
// canceled.
func TestAWriteIsOfItsAttempt(t *testing.T) {
	now := phased("survey-a", "keeper", v1alpha1.RunRunning, testStart)
	now.UID, now.Status.Attempts = "uid-now", 2
	first, before := now.DeepCopy(), now.DeepCopy()
	first.Status.Attempts, before.UID = 1, "uid-before"
	c := fakeClient(t, interceptor.Funcs{}, now)
	was := survey(t, c, client.ObjectKeyFromObject(now))
	er := &fakeRuns{mode: "never"}
	w := &Runner{Client: c, Reader: c, Runs: er, Now: func() time.Time { return testStart }}
	in := &v1alpha1.TakeCareIntendant{Name: "keeper", Namespace: ns}
	for name, s := range map[string]*v1alpha1.TakeCareSurvey{"another attempt": first, "another survey": before} {
		if _, err := w.passRun(t.Context(), s, passRecord{in: in, started: time.Now()}, discovery.Result{}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if ok, _ := w.end(t.Context(), s, v1alpha1.TakeCareSurveyStatus{Phase: v1alpha1.RunCompleted}, metav1.NewTime(testStart), ""); ok {
			t.Errorf("%s: its end was written", name)
		}
		q, rec := backstopQueuer(c, heldSet{}, testStart.Add(24*time.Hour))
		if _, err := q.backstop(t.Context(), s); err != nil || len(rec.Events) != 0 {
			t.Errorf("%s: the backstop: %d events, %v", name, len(rec.Events), err)
		}
	}
	if starts, cancels := er.counts(); starts != 2 || !slices.Equal(slices.Compact(cancels), []string{"t-1", "t-2"}) {
		t.Errorf("%d starts, canceled %v", starts, cancels)
	}
	if _, err := w.patch(t.Context(), before, requeueResumed); !apierrors.IsNotFound(err) {
		t.Errorf("another survey's write: %v", err)
	}
	if got := survey(t, c, client.ObjectKeyFromObject(now)); !equality.Semantic.DeepEqual(got, was) {
		t.Errorf("status %+v", got)
	}
}

// The owner is set on the very survey that was read, not on another of its
// name made since.
func TestAnOwnerIsOfItsRecord(t *testing.T) {
	s := phased("survey-a", "keeper", v1alpha1.RunQueued, testStart)
	in := &v1alpha1.TakeCareIntendant{Name: "keeper", Namespace: ns, UID: "uid-keeper"}
	c := fakeClient(t, interceptor.Funcs{}, in, s)
	key := client.ObjectKeyFromObject(s)
	var read, got v1alpha1.TakeCareSurvey
	if err := c.Get(t.Context(), key, &read); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), read.DeepCopy()); err != nil {
		t.Fatal(err)
	}
	again := phased("survey-a", "keeper", v1alpha1.RunQueued, testStart)
	again.UID = "uid-again"
	if err := c.Create(t.Context(), again); err != nil {
		t.Fatal(err)
	}
	// Its version is another one, as every write's on an API server.
	again.Labels = map[string]string{"again": "true"}
	if err := c.Update(t.Context(), again); err != nil {
		t.Fatal(err)
	}
	how := (&Runner{Client: c, Reader: c}).adopt(t.Context(), &read, client.ObjectKeyFromObject(in))
	if err := c.Get(t.Context(), key, &got); err != nil || how != adoptRetry || len(got.OwnerReferences) != 0 {
		t.Errorf("adoption %v, owners %+v (%v)", how, got.OwnerReferences, err)
	}
}

// A survey that cannot be put back in the queue holds no other back: one
// deleted meanwhile is skipped, a failed write is logged, and those after
// them resume. They are the API server's, whatever the cache shows.
func TestResumeGoesOnPastAFailedWrite(t *testing.T) {
	left := func(name string) *v1alpha1.TakeCareSurvey {
		return phased(name, "keeper", v1alpha1.RunRunning, testStart)
	}
	gone, refused, last := left("survey-1"), left("survey-2"), left("survey-3")
	api := fakeClient(t, interceptor.Funcs{}, gone, refused, last)
	failing := interceptor.NewClient(api, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return nil },
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
			switch obj.GetName() {
			case gone.Name:
				return apierrors.NewNotFound(v1alpha1.GroupVersion.WithResource("takecaresurveys").GroupResource(), gone.Name)
			case refused.Name:
				return errors.New("the API server does not answer")
			}
			return c.SubResource(sub).Patch(ctx, obj, p, opts...)
		},
	})
	var logs []string
	ctx := log.IntoContext(t.Context(), funcr.New(func(prefix, args string) { logs = append(logs, prefix+args) }, funcr.Options{}))
	w := &Runner{Client: failing, Reader: api, OperatorNamespace: ns, Queue: runs.NewQueue(8)}
	if err := w.resume(ctx); err != nil {
		t.Fatal(err)
	}
	if w.Queue.Len() != 1 || !w.Queue.Contains(client.ObjectKeyFromObject(last)) {
		t.Errorf("%d surveys queued, want %s alone", w.Queue.Len(), last.Name)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], refused.Name) {
		t.Errorf("logs %q, want %s alone", logs, refused.Name)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := w.resume(stopped); err == nil {
		t.Error("a stopped operator's resume says nothing")
	}
}

// Only the survey that was read to be published is: not one of its name
// made while its Intendant's digest lock was awaited, nor one that is no
// longer Completed.
func TestADigestIsOfItsSurvey(t *testing.T) {
	for name, change := range map[string]func(*v1alpha1.TakeCareSurvey){
		"another survey": func(s *v1alpha1.TakeCareSurvey) { s.UID = "uid-other" },
		"another phase":  func(s *v1alpha1.TakeCareSurvey) { s.Status.Phase = v1alpha1.RunRunning },
	} {
		t.Run(name, func(t *testing.T) {
			s := phased("survey-a", "keeper", v1alpha1.RunCompleted, testStart)
			s.UID = "uid-now"
			reads, wrote := 0, false
			c := fakeClient(t, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					err := c.Get(ctx, key, obj, opts...)
					if got, ok := obj.(*v1alpha1.TakeCareSurvey); ok {
						if reads++; reads > 1 {
							change(got)
						}
					}
					return err
				},
				SubResourcePatch: func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
					wrote = true
					return nil
				},
			}, s)
			(&Runner{Client: c, Reader: c}).publish(t.Context(), client.ObjectKeyFromObject(s))
			if reads != 2 || wrote {
				t.Errorf("%d reads, a record written: %t", reads, wrote)
			}
		})
	}
}
