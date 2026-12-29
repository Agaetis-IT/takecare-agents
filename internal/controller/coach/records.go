// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/pause"
)

// records are a Coach's own reviews, newest first.
type records []*v1alpha1.TakeCarePeakReview

// reviewsOf reads the Coach's reviews, to be read only: from the cache they
// are its own objects, not copies, since the ended ones alone may take a
// hundred MiB. What is kept of one, or written from it, is copied first
// (ofPeak, planned.write).
func reviewsOf(ctx context.Context, r client.Reader, c *v1alpha1.TakeCareCoach) (records, error) {
	var list v1alpha1.TakeCarePeakReviewList
	if err := r.List(ctx, &list, client.InNamespace(c.Namespace), client.UnsafeDisableDeepCopy); err != nil {
		return nil, fmt.Errorf("list peak reviews: %w", err)
	}
	return recordsOf(list.Items, c), nil
}

// recordsOf keeps, newest first, the reviews that are the Coach's.
func recordsOf(items []v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) records {
	var out records
	for i := range items {
		if ofCoach(&items[i], c) {
			out = append(out, &items[i])
		}
	}
	slices.SortFunc(out, func(a, b *v1alpha1.TakeCarePeakReview) int {
		return cmp.Or(b.CreationTimestamp.Compare(a.CreationTimestamp.Time), strings.Compare(a.Name, b.Name))
	})
	return out
}

// ofCoach says whether a review names the Coach and is controlled by it.
// One with no controller counts only while it is fresh, as a review in
// flight: it gives nothing until the Coach controls it.
func ofCoach(rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) bool {
	if rv.Spec.CoachRef.Kind != v1alpha1.KindTakeCareCoach || rv.Spec.CoachRef.Name != c.Name {
		return false
	}
	return controls(c, rv) || metav1.GetControllerOf(rv) == nil && fresh(rv)
}

// ownerRef is the controller reference the operator writes for the Coach.
func ownerRef(c *v1alpha1.TakeCareCoach) *metav1.OwnerReference {
	return metav1.NewControllerRef(c, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareCoach))
}

// controls says whether the review has the controller reference the
// operator writes for the Coach, every field of it.
func controls(c *v1alpha1.TakeCareCoach, rv *v1alpha1.TakeCarePeakReview) bool {
	return equality.Semantic.DeepEqual(metav1.GetControllerOf(rv), ownerRef(c))
}

// createdSince says whether a review was created at t or after, both to
// the second as the API server writes it.
func createdSince(rv *v1alpha1.TakeCarePeakReview, t time.Time) bool {
	return !rv.CreationTimestamp.Time.Before(t.Truncate(time.Second))
}

// madeSince says whether a review can be the one made since t: created
// since, and not refused before it started.
func madeSince(rv *v1alpha1.TakeCarePeakReview, t time.Time) bool {
	return createdSince(rv, t) && (rv.Status.Phase != v1alpha1.RunFailed || rv.Status.StartedAt != nil)
}

// fresh says whether a review is one a person asks for that the queuer has
// not taken yet, the only kind a Coach adopts: on demand, with no phase.
func fresh(rv *v1alpha1.TakeCarePeakReview) bool {
	return rv.Status.Phase == "" && onDemand(rv)
}

// has says whether the review of this UID is among the records.
func (h records) has(uid types.UID) bool {
	return slices.ContainsFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool { return rv.UID == uid })
}

// underway says whether a review started and has not ended: it runs, or an
// operator that stopped left it and it waits, Queued again, to go on.
func underway(rv *v1alpha1.TakeCarePeakReview) bool {
	return rv.Status.Phase == v1alpha1.RunRunning || rv.Status.Phase == v1alpha1.RunQueued && rv.Status.StartedAt != nil
}

// busy says that another review than rv is underway, as status.reason does;
// empty when none is.
func (h records) busy(rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) string {
	for _, x := range h {
		if x.UID != rv.UID && underway(x) {
			return fmt.Sprintf("%s: the Coach %s runs review %s", ReasonCoachBusy, c.Name, x.Name)
		}
	}
	return ""
}

// inFlight says whether a review holds the triggers back: one of theirs
// that has not ended, or any that is underway. One on demand that never
// started does not: the automatic reviews go before it.
func (h records) inFlight() bool {
	return slices.ContainsFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool {
		return underway(rv) || !onDemand(rv) && !ended(rv.Status.Phase)
	})
}

// onDemand says whether a person asked for the review.
func onDemand(rv *v1alpha1.TakeCarePeakReview) bool {
	return rv.Spec.Trigger == "" || rv.Spec.Trigger == v1alpha1.PeakReviewTriggerOnDemand
}

// demandedBefore counts the Coach's on-demand reviews that wait, never
// started, and were created before rv.
func (h records) demandedBefore(rv *v1alpha1.TakeCarePeakReview) int {
	n := 0
	for _, x := range slices.Backward(h) {
		if x.UID == rv.UID {
			break
		}
		if onDemand(x) && !ended(x.Status.Phase) && !underway(x) {
			n++
		}
	}
	return n
}

// runningUntil is the review underway that ends last and its deadline, its
// start plus the timeout; no name when there is none.
func (h records) runningUntil(timeout time.Duration) (name string, until time.Time) {
	for _, rv := range h {
		if end := startedAt(rv).Add(timeout); underway(rv) && end.After(until) {
			name, until = rv.Name, end
		}
	}
	return name, until
}

// covering is the review the peak's floor comes from: the newest
// completed, non-silent one with a Plan that read the peak as it is
// declared now. changed says that none did, and that one read the peak
// before its window, load or baseline changed.
func (h records) covering(p v1alpha1.Peak) (rv *v1alpha1.TakeCarePeakReview, changed bool) {
	for _, x := range h {
		if x.Status.Phase != v1alpha1.RunCompleted || x.Spec.Silent || x.Status.Plan == nil || !covers(x, p.Name) {
			continue
		}
		i := slices.IndexFunc(x.Status.Peaks, func(read v1alpha1.ReviewedPeak) bool { return read.Name == p.Name })
		switch {
		case i < 0:
			// It never read the peak, declared since for instance.
		case sameAsRead(p, x.Status.Peaks[i], startedAt(x)):
			return x, false
		default:
			changed = true
		}
	}
	return nil, changed
}

// coveredSince says whether the peak's floor comes from a review created
// at t or after: the peak's reviews due before it are given by it (spec 19
// §7). One that has not ended gives nothing yet; it holds the triggers
// back while it runs. The API server's clock may be behind by the
// tolerance, but not for another offset's review: two offsets closer than
// that have a review each.
func (h records) coveredSince(p v1alpha1.Peak, t time.Time) bool {
	rv, _ := h.covering(p)
	if rv == nil {
		return false
	}
	if rv.Spec.Trigger != v1alpha1.PeakReviewTriggerBefore {
		t = t.Add(-pause.Tolerance)
	}
	return createdSince(rv, t)
}

// tried says whether the peak's newest immediate review was made for the
// peaks as they are declared now. One that failed is not made again until
// one of its peaks changes (spec 19 §7). since is when the peak was
// declared so: a review made before it, or at another level than lvl, is
// not that one.
func (h records) tried(c *v1alpha1.TakeCareCoach, lvl v1alpha1.Level, p v1alpha1.PeakName, since time.Time) bool {
	for _, rv := range h {
		if rv.Spec.Trigger != v1alpha1.PeakReviewTriggerDeclared || rv.Spec.Silent || rv.Spec.Level != lvl ||
			!slices.Contains(rv.Spec.Peaks, p) || !(due{at: since}).madeBy(rv) {
			continue
		}
		var peaks []v1alpha1.Peak
		for _, name := range rv.Spec.Peaks {
			i := slices.IndexFunc(c.Spec.Peaks, func(x v1alpha1.Peak) bool { return x.Name == name })
			if i < 0 {
				return false
			}
			peaks = append(peaks, c.Spec.Peaks[i])
		}
		return declared(peaks, time.Time{}).names(c.UID, rv.Name)
	}
	return false
}

// done says whether the records hold the due review: one of its names, the
// whole of what it is, made once it was due.
func (h records) done(c *v1alpha1.TakeCareCoach, lvl v1alpha1.Level, d due) bool {
	want := newReview(c, lvl, "", d)
	return slices.ContainsFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool {
		return sameReview(rv, want) && d.names(c.UID, rv.Name) && d.madeBy(rv)
	})
}

// madeBy says whether a review of the due one's name was made once it was
// due, the API server's clock behind the operator's by the tolerance at
// most.
func (d due) madeBy(rv *v1alpha1.TakeCarePeakReview) bool {
	return madeSince(rv, d.at.Add(-pause.Tolerance))
}

// covers says whether a review gives a floor for a coming peak: an
// immediate review or one before a peak that names it, or one on demand
// that names it or every future peak. A replay never does (spec 19 §8).
func covers(rv *v1alpha1.TakeCarePeakReview, p v1alpha1.PeakName) bool {
	switch rv.Spec.Trigger {
	case v1alpha1.PeakReviewTriggerAfter:
		return false
	case v1alpha1.PeakReviewTriggerOnDemand, "":
		return len(rv.Spec.Peaks) == 0 || slices.Contains(rv.Spec.Peaks, p)
	}
	return slices.Contains(rv.Spec.Peaks, p)
}

// about says whether a review is about the peak, whatever its trigger.
func about(rv *v1alpha1.TakeCarePeakReview, p v1alpha1.PeakName) bool {
	return slices.Contains(rv.Spec.Peaks, p) ||
		slices.ContainsFunc(rv.Status.Peaks, func(x v1alpha1.ReviewedPeak) bool { return x.Name == p })
}

// ended says whether a phase is an end.
func ended(p v1alpha1.RunPhase) bool {
	return p == v1alpha1.RunCompleted || p == v1alpha1.RunFailed || p == v1alpha1.RunDropped
}

// endedAt is when a review ended; one that never started may have no
// completion time, its creation stands for it.
func endedAt(rv *v1alpha1.TakeCarePeakReview) time.Time {
	if rv.Status.CompletedAt != nil {
		return rv.Status.CompletedAt.Time
	}
	return rv.CreationTimestamp.Time
}

func instant(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// sameAsRead says whether a review that started at start read the peak as
// it is declared now. A default baseline is the one the collector resolved
// then: the latest equivalent week already ended, which moves on as the
// peak nears.
func sameAsRead(p v1alpha1.Peak, read v1alpha1.ReviewedPeak, start time.Time) bool {
	return read.Name == p.Name && read.Start.Time.Equal(p.Start.Time) && read.End.Time.Equal(p.End.Time) &&
		read.LoadPercent == p.LoadPercent && read.Baseline == collect.Window(collect.Baseline(p, start))
}

// startedAt is when a review started, its creation when that is not known.
func startedAt(rv *v1alpha1.TakeCarePeakReview) time.Time {
	if rv.Status.StartedAt != nil {
		return rv.Status.StartedAt.Time
	}
	return rv.CreationTimestamp.Time
}

// definition is what a review of the peak depends on: its name, window,
// load and baseline, as they are declared. It names the reviews, so it
// never moves with the clock: no baseline is the window a week earlier,
// whichever week a review then reads.
func definition(p v1alpha1.Peak) string {
	const week = 7 * 24 * time.Hour
	from, to := p.Start.Add(-week), p.End.Add(-week)
	if p.Baseline.From != nil && p.Baseline.To != nil {
		from, to = p.Baseline.From.Time, p.Baseline.To.Time
	}
	return strings.Join([]string{string(p.Name), instant(p.Start.Time), instant(p.End.Time), strconv.Itoa(int(p.LoadPercent)), collect.Window(from, to)}, "|")
}

// digest is the hash of parts, in hexadecimal.
func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "/")))
	return hex.EncodeToString(sum[:])
}
