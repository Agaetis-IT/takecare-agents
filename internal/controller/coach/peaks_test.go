// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const day = 24 * time.Hour

var clock0 = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

func peakAt(name string, start, end time.Time) v1alpha1.Peak {
	return v1alpha1.Peak{Name: v1alpha1.PeakName(name), Start: metav1.NewTime(start), End: metav1.NewTime(end), LoadPercent: 200}
}

func withBaseline(p v1alpha1.Peak, from, to time.Time) v1alpha1.Peak {
	f, t := metav1.NewTime(from), metav1.NewTime(to)
	p.Baseline = v1alpha1.PeakBaseline{From: &f, To: &t}
	return p
}

// readPeaks is PeaksValid at now, and when to look again.
func readPeaks(peaks []v1alpha1.Peak, now time.Time) (metav1.Condition, time.Duration) {
	st := &status{now: now}
	wake := peaksValid(peaks, now, st)
	return *meta.FindStatusCondition(st.conditions, v1alpha1.ConditionPeaksValid), wake
}

// PeaksValid's rules that need a clock (spec 19 §3.1), each read at a
// clock, then again once the requeue it returns has passed: a peak 401
// days ahead becomes valid, an ended one goes out of range, a baseline
// still running becomes valid once it ends.
func TestPeaksValid(t *testing.T) {
	for _, tc := range []struct {
		name   string
		peaks  []v1alpha1.Peak
		reason string
		phrase string
		// then is the reason once the returned requeue has passed.
		then string
	}{
		{"a peak within range, out of it 400 days after its end", []v1alpha1.Peak{peakAt("soon", clock0.Add(30*day), clock0.Add(30*day+8*time.Hour))}, ReasonPeaksValid, "every declared peak can be reviewed (1)", ReasonPeakTooFar},
		{"a peak 401 days ahead comes into range", []v1alpha1.Peak{peakAt("far", clock0.Add(401*day), clock0.Add(401*day+8*time.Hour))}, ReasonPeakTooFar, "peak far starts more than 400 days ahead", ReasonPeaksValid},
		{"an ended peak goes out of range", []v1alpha1.Peak{peakAt("last-year", clock0.Add(-399*day), clock0.Add(-399*day+8*time.Hour))}, ReasonPeaksValid, "(1)", ReasonPeakTooFar},
		{"a peak ended 401 days ago", []v1alpha1.Peak{peakAt("old", clock0.Add(-402*day), clock0.Add(-401*day))}, ReasonPeakTooFar, "peak old ended more than 400 days ago", ReasonPeakTooFar},
		{"a baseline still running becomes valid once it ends", []v1alpha1.Peak{withBaseline(peakAt("sales", clock0.Add(60*day), clock0.Add(61*day)), clock0.Add(-day), clock0.Add(2*time.Hour))}, ReasonBaselineDate, "peak sales's baseline is not in the past", ReasonPeaksValid},
		// Once the peak itself has ended 400 days ago, the peak's rule is
		// named first.
		{"a baseline started 401 days ago", []v1alpha1.Peak{withBaseline(peakAt("sales", clock0.Add(60*day), clock0.Add(61*day)), clock0.Add(-401*day), clock0.Add(-400*day))}, ReasonBaselineDate, "peak sales's baseline started more than 400 days ago", ReasonPeakTooFar},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, wake := readPeaks(tc.peaks, clock0)
			if c.Reason != tc.reason || !strings.Contains(c.Message, tc.phrase) || (c.Status == metav1.ConditionTrue) != (tc.reason == ReasonPeaksValid) {
				t.Fatalf("PeaksValid = %s %s: %s", c.Status, c.Reason, c.Message)
			}
			if wake <= 0 {
				// Every boundary is past: nothing changes any more.
				if tc.then != tc.reason {
					t.Fatalf("no requeue: %v", wake)
				}
				return
			}
			later, _ := readPeaks(tc.peaks, clock0.Add(wake))
			if later.Reason != tc.then {
				t.Errorf("after the requeue (%v): %s: %s", wake, later.Reason, later.Message)
			}
			// The requeue is the next crossing, not later: a second before
			// it, the answer has not changed yet.
			if tc.then != tc.reason {
				if before, _ := readPeaks(tc.peaks, clock0.Add(wake-2*time.Second)); before.Reason != tc.reason {
					t.Errorf("before the requeue: %s", before.Reason)
				}
			}
		})
	}
	// No peak: valid, and nothing to look at again.
	if c, wake := readPeaks(nil, clock0); c.Status != metav1.ConditionTrue || wake != 0 {
		t.Errorf("no peak: %s, requeue %v", c.Status, wake)
	}
}

// At the exact boundary the answer has not changed yet, and changes a
// moment later: the reconcile still looks again (spec 19 §3.1).
func TestPeaksValidAtTheBoundary(t *testing.T) {
	end := clock0.Add(-PeakHorizon)
	from := clock0.Add(-PeakHorizon)
	for _, tc := range []struct {
		name  string
		peaks []v1alpha1.Peak
		then  string
	}{
		{"a peak ended exactly 400 days ago", []v1alpha1.Peak{peakAt("old", end.Add(-8*time.Hour), end)}, ReasonPeakTooFar},
		{"a baseline started exactly 400 days ago", []v1alpha1.Peak{withBaseline(peakAt("sales", clock0.Add(60*day), clock0.Add(61*day)), from, from.Add(day))}, ReasonBaselineDate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, wake := readPeaks(tc.peaks, clock0)
			if c.Reason != ReasonPeaksValid {
				t.Fatalf("at the boundary: %s: %s", c.Reason, c.Message)
			}
			if wake <= 0 {
				t.Fatalf("no requeue at the boundary")
			}
			if later, _ := readPeaks(tc.peaks, clock0.Add(wake)); later.Reason != tc.then {
				t.Errorf("after the requeue (%v): %s: %s", wake, later.Reason, later.Message)
			}
		})
	}
}

// The reconciler reads its injected clock.
func TestNow(t *testing.T) {
	r := &Reconciler{Now: func() time.Time { return clock0 }}
	if got := r.now(); !got.Equal(clock0) {
		t.Errorf("now = %v", got)
	}
}

// A condition's message the Coach writes is cut at MaxMessage bytes, on a
// character boundary, saying so.
func TestClip(t *testing.T) {
	if got := clip("short"); got != "short" {
		t.Errorf("clip(short) = %q", got)
	}
	long := strings.Repeat("é", MaxMessage)
	got := clip(long)
	if len(got) > MaxMessage || !strings.HasSuffix(got, " (cut)") || !strings.HasPrefix(got, "éé") {
		t.Errorf("clip: %d bytes, %q", len(got), got[len(got)-10:])
	}
	st := &status{now: clock0}
	st.set(v1alpha1.ConditionReady, false, reasonTest, long)
	if n := len(st.conditions[0].Message); n > MaxMessage {
		t.Errorf("a condition's message of %d bytes", n)
	}
}
