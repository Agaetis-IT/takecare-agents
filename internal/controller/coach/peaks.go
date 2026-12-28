// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// PeaksValid reasons.
const (
	ReasonPeaksValid   = "Valid"
	ReasonPeakTooFar   = "PeakOutOfRange"
	ReasonBaselineDate = "BaselineOutOfRange"
)

// PeakHorizon is how far from now a peak, and an explicit baseline, may
// lie (spec 19 §3.1, decided by the product owner): the reviews' 365-day
// retention plus a month, so that last year's peak still counts. Further
// ahead, no offset (at most 30 days) is near.
const PeakHorizon = 400 * 24 * time.Hour

// fault is a rule a declared peak breaks.
type fault struct{ reason, message string }

// faults are the rules CEL cannot state, which need a clock: a peak starts at most PeakHorizon ahead and ended at most
// PeakHorizon ago; an explicit baseline has ended (it has samples) and
// started at most PeakHorizon ago. A peak that breaks one is not reviewed.
func faults(p v1alpha1.Peak, now time.Time) []fault {
	var out []fault
	switch start, end := p.Start.Time, p.End.Time; {
	case start.Sub(now) > PeakHorizon:
		out = append(out, fault{ReasonPeakTooFar, fmt.Sprintf("peak %s starts more than 400 days ahead (%s)", p.Name, instant(start))})
	case now.Sub(end) > PeakHorizon:
		out = append(out, fault{ReasonPeakTooFar, fmt.Sprintf("peak %s ended more than 400 days ago (%s)", p.Name, instant(end))})
	}
	from, to := p.Baseline.From, p.Baseline.To
	if from == nil || to == nil {
		return out
	}
	switch {
	case to.After(now):
		out = append(out, fault{ReasonBaselineDate, fmt.Sprintf("peak %s's baseline is not in the past: it ends at %s", p.Name, instant(to.Time))})
	case now.Sub(from.Time) > PeakHorizon:
		out = append(out, fault{ReasonBaselineDate, fmt.Sprintf("peak %s's baseline started more than 400 days ago (%s)", p.Name, instant(from.Time))})
	}
	return out
}

// peaksValid sets PeaksValid from the peaks' faults, its reason the first
// one's. It returns how long until a rule's answer changes for one of the
// peaks, zero for never: a peak far ahead comes into range, an old one
// goes out.
func peaksValid(peaks []v1alpha1.Peak, now time.Time, st *status) time.Duration {
	var broken []string
	reason := ""
	var next time.Time
	// A boundary at now still counts: the answer changes just past it.
	soonest := func(t time.Time) {
		if !t.Before(now) && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	for _, p := range peaks {
		for _, f := range faults(p, now) {
			reason = cmp.Or(reason, f.reason)
			broken = append(broken, f.message)
		}
		soonest(p.Start.Add(-PeakHorizon))
		soonest(p.End.Add(PeakHorizon))
		if from, to := p.Baseline.From, p.Baseline.To; from != nil && to != nil {
			soonest(to.Time)
			soonest(from.Add(PeakHorizon))
		}
	}
	if len(broken) == 0 {
		st.set(v1alpha1.ConditionPeaksValid, true, ReasonPeaksValid, fmt.Sprintf("every declared peak can be reviewed (%d)", len(peaks)))
	} else {
		st.set(v1alpha1.ConditionPeaksValid, false, reason, strings.Join(broken, "; ")+": such a peak is not reviewed")
	}
	if next.IsZero() {
		return 0
	}
	// One second past the boundary, so that the next reading is past it.
	// The addition is inside Sub, which saturates.
	return next.Sub(now.Add(-time.Second))
}
