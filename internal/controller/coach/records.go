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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// records are a Coach's own reviews, newest first.
type records []*v1alpha1.TakeCarePeakReview

// reviewsOf reads the Coach's reviews.
func reviewsOf(ctx context.Context, r client.Reader, c *v1alpha1.TakeCareCoach) (records, error) {
	var list v1alpha1.TakeCarePeakReviewList
	if err := r.List(ctx, &list, client.InNamespace(c.Namespace)); err != nil {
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

// ofCoach says whether a review names the Coach and is not another
// object's: a review made by hand has no controller until it is adopted.
func ofCoach(rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) bool {
	if rv.Spec.CoachRef.Kind != v1alpha1.KindTakeCareCoach || rv.Spec.CoachRef.Name != c.Name {
		return false
	}
	owner := metav1.GetControllerOf(rv)
	return owner == nil || owner.UID == c.UID
}

// has says whether the review of this UID is among the records.
func (h records) has(uid types.UID) bool {
	return slices.ContainsFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool { return rv.UID == uid })
}

// inFlight says whether a review, one made by hand included, has not
// ended.
func (h records) inFlight() bool {
	return slices.ContainsFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool { return !ended(rv.Status.Phase) })
}

// covering is the review the peak's floor comes from: the newest
// completed, non-silent one that covers the peak as it is declared now.
// changed says that none does, and that one covered the peak before its
// window, load or baseline changed.
func (h records) covering(p v1alpha1.Peak) (rv *v1alpha1.TakeCarePeakReview, changed bool) {
	for _, x := range h {
		if x.Status.Phase != v1alpha1.RunCompleted || x.Spec.Silent || x.Status.Plan == nil || !covers(x, p.Name) {
			continue
		}
		if !slices.ContainsFunc(x.Status.Peaks, func(read v1alpha1.ReviewedPeak) bool { return sameAsRead(p, read) }) {
			changed = true
			continue
		}
		if rv == nil || endedAt(x).After(endedAt(rv)) {
			rv = x
		}
	}
	return rv, changed && rv == nil
}

// coveredSince says whether a non-silent review covering the peak, one
// that did not fail, was created at t or after: the peak's reviews due
// before it are given by it (spec 19 §7).
func (h records) coveredSince(p v1alpha1.PeakName, t time.Time) bool {
	return slices.ContainsFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool {
		return !rv.Spec.Silent && covers(rv, p) && !rv.CreationTimestamp.Time.Before(t) &&
			rv.Status.Phase != v1alpha1.RunFailed && rv.Status.Phase != v1alpha1.RunDropped
	})
}

// tried says whether the peak's newest immediate review was made for the
// peaks as they are declared now. One that failed is not made again until
// one of its peaks changes (spec 19 §7).
func (h records) tried(c *v1alpha1.TakeCareCoach, p v1alpha1.PeakName) bool {
	for _, rv := range h {
		if rv.Spec.Trigger != v1alpha1.PeakReviewTriggerDeclared || rv.Spec.Silent || !slices.Contains(rv.Spec.Peaks, p) {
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

// done says whether the records hold the due review.
func (h records) done(c *v1alpha1.TakeCareCoach, d due) bool {
	return slices.ContainsFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool {
		return rv.Spec.Trigger == d.trigger && d.names(c.UID, rv.Name)
	})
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

// baselineOf is the peak's baseline window, resolved as a review records
// it: the explicit one, or the peak's window a week earlier.
func baselineOf(p v1alpha1.Peak) string {
	if p.Baseline.From != nil && p.Baseline.To != nil {
		return instant(p.Baseline.From.Time) + "/" + instant(p.Baseline.To.Time)
	}
	const week = 7 * 24 * time.Hour
	return instant(p.Start.Add(-week)) + "/" + instant(p.End.Add(-week))
}

// sameAsRead says whether a review read the peak as it is declared now.
func sameAsRead(p v1alpha1.Peak, read v1alpha1.ReviewedPeak) bool {
	return read.Name == p.Name && read.Start.Time.Equal(p.Start.Time) && read.End.Time.Equal(p.End.Time) &&
		read.LoadPercent == p.LoadPercent && read.Baseline == baselineOf(p)
}

// definition is what a review of the peak depends on: its name, window,
// load and baseline.
func definition(p v1alpha1.Peak) string {
	return strings.Join([]string{string(p.Name), instant(p.Start.Time), instant(p.End.Time), strconv.Itoa(int(p.LoadPercent)), baselineOf(p)}, "|")
}

// digest is the hash of parts, in hexadecimal.
func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "/")))
	return hex.EncodeToString(sum[:])
}
