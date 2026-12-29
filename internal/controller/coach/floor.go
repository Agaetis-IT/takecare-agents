// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// ReasonFloorTooLarge is the event of a scope-wide FloorTooLarge entry: the
// Nutri proposes nothing on the Coach's scope until that peak ends.
const ReasonFloorTooLarge = string(v1alpha1.FloorTooLarge)

// defaultWarmup is readiness.warmup's default.
const defaultWarmup = time.Hour

// floor is what the Coach's status says of its future peaks: their lines,
// what has none, and why (spec 19 §6.3, §8).
type floor struct {
	lines      []v1alpha1.FloorLine
	incomplete []v1alpha1.FloorIncomplete
	// kept are the peaks that have entries of their own workloads.
	kept []peakLines
	// tooLarge says, per peak with a scope-wide FloorTooLarge entry, why.
	tooLarge map[v1alpha1.PeakName]string
}

// peakLines is how many lines a peak has, floor lines and per-workload
// entries alike.
type peakLines struct {
	peak   v1alpha1.PeakName
	window v1alpha1.PeakWindow
	lines  int
}

// scopeWide is an entry on every workload of the scope.
func scopeWide(p v1alpha1.PeakName, w v1alpha1.PeakWindow, reason v1alpha1.FloorIncompleteReason) v1alpha1.FloorIncomplete {
	return v1alpha1.FloorIncomplete{Peak: p, Window: w, Reason: reason}
}

const silences = "; nothing in the Coach's scope may be reduced until the peak ends"

// fill takes each future peak's floor from the review covering it, the
// nearest peak first. A peak no review covers has one scope-wide entry,
// NotReviewed, or PeakChanged when it changed after its review; so does one
// whose review says nothing of it, ProjectionBlind: an empty floor never
// reads as nothing to protect. The windows are the spec's as it is now: a
// warmup changed after the review moves them. A peak that would pass the
// status's lines or bytes has one scope-wide FloorTooLarge entry instead of
// its lines; the bytes of the scope-wide entries the later peaks may need
// are kept for them.
func fill(c *v1alpha1.TakeCareCoach, h records, now time.Time) floor {
	out := floor{tooLarge: map[v1alpha1.PeakName]string{}}
	peaks := futurePeaks(c, now)
	warmup := defaultWarmup
	if w := c.Spec.Readiness.Warmup; w != nil {
		warmup = w.Duration
	}
	window := func(p v1alpha1.Peak) v1alpha1.PeakWindow {
		return v1alpha1.PeakWindow{From: metav1.NewTime(p.Start.Add(-warmup)), To: p.End}
	}
	// Two empty lists, and every peak's scope-wide entry, at the longest
	// reason.
	bytes := 4
	for _, p := range peaks {
		bytes += size(scopeWide(p.Name, window(p), v1alpha1.FloorProjectionByReplicas))
	}
	total := 0
	for _, p := range peaks {
		w := window(p)
		rv, changed := h.covering(p)
		if rv == nil {
			reason := v1alpha1.FloorNotReviewed
			if changed {
				reason = v1alpha1.FloorPeakChanged
			}
			out.incomplete = append(out.incomplete, scopeWide(p.Name, w, reason))
			continue
		}
		lines, incomplete, whole := ofPeak(rv.Status.Plan, p.Name, w)
		if whole != nil {
			out.incomplete = append(out.incomplete, *whole)
			if whole.Reason == v1alpha1.FloorTooLarge {
				out.tooLarge[p.Name] = fmt.Sprintf("the floor of peak %s is not known: its review %s passed a review's bound%s", p.Name, rv.Name, silences)
			}
			continue
		}
		n, b := len(lines)+len(incomplete), 0
		if n == 0 {
			out.incomplete = append(out.incomplete, scopeWide(p.Name, w, v1alpha1.FloorProjectionBlind))
			continue
		}
		for _, l := range lines {
			b += size(l)
		}
		for _, i := range incomplete {
			b += size(i)
		}
		if total+n > v1alpha1.MaxFloorLines || bytes+b > v1alpha1.MaxFloorBytes {
			out.incomplete = append(out.incomplete, scopeWide(p.Name, w, v1alpha1.FloorTooLarge))
			out.tooLarge[p.Name] = fmt.Sprintf("the floor of peak %s needs %d lines, past what the Coach's status holds (%d lines, %d KiB, the nearest peaks first)%s",
				p.Name, n, v1alpha1.MaxFloorLines, v1alpha1.MaxFloorBytes>>10, silences)
			continue
		}
		total, bytes = total+n, bytes+b
		out.lines = append(out.lines, lines...)
		out.incomplete = append(out.incomplete, incomplete...)
		out.kept = append(out.kept, peakLines{peak: p.Name, window: w, lines: n})
	}
	return out
}

// ofPeak is a review's floor for one peak, its windows set to w; whole is
// the peak's scope-wide entry when the review has one, which stands for
// all its lines.
func ofPeak(plan *v1alpha1.PeakPlan, p v1alpha1.PeakName, w v1alpha1.PeakWindow) (lines []v1alpha1.FloorLine, incomplete []v1alpha1.FloorIncomplete, whole *v1alpha1.FloorIncomplete) {
	for _, i := range plan.FloorIncomplete {
		if i.Peak != p {
			continue
		}
		// A copy: the plan may be the cache's.
		i = *i.DeepCopy()
		i.Window = w
		if i.Workload == nil {
			return nil, nil, &i
		}
		incomplete = append(incomplete, i)
	}
	for _, l := range plan.Floor {
		if l.Peak == p {
			l = *l.DeepCopy()
			l.Window = w
			lines = append(lines, l)
		}
	}
	return lines, incomplete, nil
}

// size is an item's serialized size, its comma included.
func size(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		// Never for these types; past every bound, so that it is not kept.
		return v1alpha1.MaxFloorBytes
	}
	return len(b) + 1
}

// refused is the floor once the API server refused it as too large: no
// line is kept, and each peak that had some has its scope-wide
// FloorTooLarge entry. ok is false when there was none to give up.
func (f floor) refused() (out floor, ok bool) {
	out = floor{tooLarge: map[v1alpha1.PeakName]string{}}
	maps.Copy(out.tooLarge, f.tooLarge)
	for _, i := range f.incomplete {
		if i.Workload == nil {
			out.incomplete = append(out.incomplete, i)
		}
	}
	for _, k := range f.kept {
		out.incomplete = append(out.incomplete, scopeWide(k.peak, k.window, v1alpha1.FloorTooLarge))
		out.tooLarge[k.peak] = fmt.Sprintf("the API server refused the Coach's status as too large: the floor of peak %s (%d lines) is not kept%s", k.peak, k.lines, silences)
	}
	return out, len(f.kept) > 0
}

// tooLarge says whether a write was refused for the object's size: by the
// API server's own limit (a 413), or by etcd's or its client's, which the
// API server passes on as a 500 with their message.
func tooLarge(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return apierrors.IsRequestEntityTooLargeError(err) ||
		strings.Contains(msg, "request is too large") || strings.Contains(msg, "trying to send message larger than max")
}

// sayFloor emits the Warning of each scope-wide FloorTooLarge entry the
// status did not hold before, once written. A peak that has none any more,
// or left the spec, is forgotten: its next one is said again.
func (r *Reconciler) sayFloor(c *v1alpha1.TakeCareCoach, before []v1alpha1.FloorIncomplete, f floor) {
	r.mu.Lock()
	maps.DeleteFunc(r.said, func(key, _ string) bool {
		peak, ok := strings.CutPrefix(key, string(c.UID)+"/"+ReasonFloorTooLarge+"/")
		return ok && f.tooLarge[v1alpha1.PeakName(peak)] == ""
	})
	r.mu.Unlock()
	for _, p := range slices.Sorted(maps.Keys(f.tooLarge)) {
		why := f.tooLarge[p]
		had := slices.ContainsFunc(before, func(i v1alpha1.FloorIncomplete) bool {
			return i.Peak == p && i.Workload == nil && i.Reason == v1alpha1.FloorTooLarge
		})
		if r.say(c, ReasonFloorTooLarge+"/"+string(p), why) && !had {
			r.Recorder.Eventf(c, nil, corev1.EventTypeWarning, ReasonFloorTooLarge, "Reconcile", "%s", why)
		}
	}
}
