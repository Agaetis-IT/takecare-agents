// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// secondAttempt is a Running review at its second attempt, on an API that
// holds it, and what a run of its first attempt and a run of an earlier
// review of its name still hold.
func secondAttempt(t *testing.T) (c client.Client, now, first, before *v1alpha1.TakeCareReview) {
	t.Helper()
	now = unitReview("review-a", v1alpha1.RunRunning)
	start := metav1.NewTime(unitStart)
	now.UID, now.Status.Attempts, now.Status.StartedAt = "uid-now", 2, &start
	first, before = now.DeepCopy(), now.DeepCopy()
	first.Status.Attempts, before.UID = 1, "uid-before"
	return fakeAPI(t, readyUnitKine(kineName), now), now, first, before
}

// A run's task and a review's end are written on that very review, at the
// attempt that was decided on; the task of a run that may not record it is
// canceled.
func TestAWriteIsOfItsAttempt(t *testing.T) {
	c, now, first, before := secondAttempt(t)
	er := newRuns(modeHold, "")
	w := newRunner(c, c, er)
	for name, rv := range map[string]*v1alpha1.TakeCareReview{"another attempt": first, "another review": before} {
		_, err := w.execute(t.Context(), rv, engine.Run{Agent: agentKine}, time.Minute)
		if !errors.Is(err, errNotRunning) && !apierrors.IsNotFound(err) {
			t.Errorf("%s: error %v", name, err)
		}
		q := &ReviewQueuer{Client: c, Queue: runs.NewQueue(4), Runs: heldSet{}, Now: func() time.Time { return unitStart.Add(24 * time.Hour) }}
		if _, err := q.backstop(t.Context(), rv); err != nil {
			t.Errorf("%s: the backstop: %v", name, err)
		}
	}
	if starts, _, cancels, _ := er.seen(); starts != 2 || strings.Join(slices.Compact(cancels), " ") != "t-1 t-2" {
		t.Errorf("%d starts, canceled %v", starts, cancels)
	}
	if _, err := w.patch(t.Context(), before, requeueResumed); !apierrors.IsNotFound(err) {
		t.Errorf("another review's write: %v", err)
	}
	if got := getReview(t, c, now.Name).Status; !equalStatus(got, now.Status) {
		t.Errorf("status %+v", got)
	}
}

// The owner is set on the very review that was read, not on another of its
// name made since.
func TestAnOwnerIsOfItsRecord(t *testing.T) {
	rv := unitReview("review-a", v1alpha1.RunQueued)
	c := fakeAPI(t, readyUnitKine(kineName), rv)
	read := getReview(t, c, rv.Name)
	if err := c.Delete(t.Context(), read.DeepCopy()); err != nil {
		t.Fatal(err)
	}
	again := unitReview(rv.Name, v1alpha1.RunQueued)
	again.UID = "uid-again"
	if err := c.Create(t.Context(), again); err != nil {
		t.Fatal(err)
	}
	// Its version is another one, as every write's on an API server.
	again.Labels = map[string]string{"again": "true"}
	if err := c.Update(t.Context(), again); err != nil {
		t.Fatal(err)
	}
	_, ok, retry := newRunner(c, c, newRuns(modeHold, "")).adopt(t.Context(), read, client.ObjectKey{Namespace: ns, Name: kineName})
	if owners := getReview(t, c, rv.Name).OwnerReferences; ok || !retry || len(owners) != 0 {
		t.Errorf("adopted %t, tried again %t, owners %+v", ok, retry, owners)
	}
}

// A review taken up again while its task is followed is the other run's to
// end.
func TestAnEndIsOfItsAttempt(t *testing.T) {
	rv := unitReview("review-a", v1alpha1.RunQueued)
	c := fakeAPI(t, readyUnitKine(kineName), gatewayPlatform(), rv)
	er := newRuns(modeHold, answerJSON)
	w := newRunner(c, c, er)
	queue(w, rv)
	startRunner(t, w)
	waitReview(t, c, rv.Name, "followed", func(rv *v1alpha1.TakeCareReview) bool { return rv.Status.Engine != nil })
	key := client.ObjectKeyFromObject(rv)
	if _, err := patchStatus(t.Context(), c, c, key, func(st *v1alpha1.TakeCareReviewStatus) bool { st.Attempts++; return true }); err != nil {
		t.Fatal(err)
	}
	er.set(modeComplete)
	for deadline := time.Now().Add(20 * time.Second); w.Holds(key); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the run did not end")
		}
	}
	if st := getReview(t, c, rv.Name).Status; st.Phase != v1alpha1.RunRunning || st.Attempts != 2 || st.CompletedAt != nil {
		t.Errorf("status %+v", st)
	}
}

// staleList is a client whose cache holds no record yet.
type staleList struct{ client.Client }

func (staleList) List(context.Context, client.ObjectList, ...client.ListOption) error { return nil }

// The reviews to resume are the API server's: what the cache does not show
// yet resumes too.
func TestResumeReadsTheAPI(t *testing.T) {
	rv := unitReview("review-a", v1alpha1.RunRunning)
	api := fakeAPI(t, rv)
	w := newRunner(staleList{api}, api, newRuns(modeHold, ""))
	w.Namespace = ns
	if _, err := w.resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !w.Queue.Contains(client.ObjectKeyFromObject(rv)) {
		t.Error("the review does not resume")
	}
}
