// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// week is what the default baseline is earlier by, once or more: the hours
// of the day and the day of the week match, in UTC (spec 19 §3.2).
const week = 7 * 24 * time.Hour

// Baseline is the peak's baseline window for a review that starts at now:
// the explicit one, or the window the fewest whole weeks before the peak's
// that ended by then, its last samples in. The controller compares a
// completed review with it, so both read one rule.
func Baseline(p v1alpha1.Peak, now time.Time) (from, to time.Time) {
	if b := p.Baseline; b.From != nil && b.To != nil {
		return b.From.Time, b.To.Time
	}
	from, to = p.Start.Add(-week), p.End.Add(-week)
	for to.Add(settle).After(now) {
		from, to = from.Add(-week), to.Add(-week)
	}
	return from, to
}

// Window writes a window as a review records it, <from>/<to> in UTC.
func Window(from, to time.Time) string {
	return from.UTC().Format(time.RFC3339) + "/" + to.UTC().Format(time.RFC3339)
}

// readPeaks gives the review its peaks: those it names, or every future
// one, the nearest first, each with its baseline resolved.
func (rv *review) readPeaks(in Input) error {
	for _, name := range in.Peaks {
		if !slices.ContainsFunc(in.Spec.Peaks, func(p v1alpha1.Peak) bool { return p.Name == name }) {
			return fmt.Errorf("%w: %q", ErrUnknownPeak, name)
		}
	}
	rv.windows = map[v1alpha1.PeakName][2]time.Time{}
	for _, p := range in.Spec.Peaks {
		if len(in.Peaks) > 0 && !slices.Contains(in.Peaks, p.Name) || len(in.Peaks) == 0 && !p.End.After(in.Now) {
			continue
		}
		from, to := Baseline(p, in.Now)
		rv.windows[p.Name] = [2]time.Time{from, to}
		if !p.End.After(in.Now) {
			rv.windows[p.Name] = [2]time.Time{p.Start.Time, p.End.Time}
		}
		rv.peaks = append(rv.peaks, v1alpha1.ReviewedPeak{
			Name: p.Name, Start: p.Start, End: p.End, LoadPercent: p.LoadPercent,
			Baseline: Window(from, to),
		})
	}
	slices.SortFunc(rv.peaks, func(a, b v1alpha1.ReviewedPeak) int {
		return cmp.Or(a.Start.Compare(b.Start.Time), cmp.Compare(a.Name, b.Name))
	})
	for _, p := range rv.peaks {
		if p.End.After(in.Now) {
			rv.future = append(rv.future, p.Name)
		}
	}
	return nil
}

// peakRank orders the peaks as read; no peak, every peak, comes first.
func (rv *review) peakRank(name v1alpha1.PeakName) int {
	return slices.IndexFunc(rv.peaks, func(p v1alpha1.ReviewedPeak) bool { return p.Name == name })
}
