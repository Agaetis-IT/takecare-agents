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

// baselineShift is how much earlier the default baseline is: a week, so
// that the hours of the day and the day of the week match (spec 19 §3.2).
const baselineShift = -7 * 24 * time.Hour

// readPeaks gives the review its peaks: those it names, or every future
// one, the nearest first, each with its baseline resolved.
func (rv *review) readPeaks(in Input) error {
	for _, name := range in.Peaks {
		if !slices.ContainsFunc(in.Spec.Peaks, func(p v1alpha1.Peak) bool { return p.Name == name }) {
			return fmt.Errorf("%w: %q", ErrUnknownPeak, name)
		}
	}
	for _, p := range in.Spec.Peaks {
		if len(in.Peaks) > 0 && !slices.Contains(in.Peaks, p.Name) || len(in.Peaks) == 0 && !p.End.After(in.Now) {
			continue
		}
		from, to := p.Start.Add(baselineShift), p.End.Add(baselineShift)
		if b := p.Baseline; b.From != nil && b.To != nil {
			from, to = b.From.Time, b.To.Time
		}
		rv.peaks = append(rv.peaks, v1alpha1.ReviewedPeak{
			Name: p.Name, Start: p.Start, End: p.End, LoadPercent: p.LoadPercent,
			Baseline: from.UTC().Format(time.RFC3339) + "/" + to.UTC().Format(time.RFC3339),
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
