// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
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

// peaksValid sets PeaksValid from the rules CEL cannot state, which need a
// clock: a peak starts at most PeakHorizon ahead and ended at most
// PeakHorizon ago; an explicit baseline has ended (it has samples) and
// started at most PeakHorizon ago. It returns how long until a rule's
// answer changes for one of the peaks, zero for never: a peak far ahead
// comes into range, an old one goes out.
func peaksValid(peaks []v1alpha1.Peak, now time.Time, st *status) time.Duration {
	var broken []string
	reason := ReasonPeakTooFar
	var next time.Time
	// A boundary at now still counts: the answer changes just past it.
	soonest := func(t time.Time) {
		if !t.Before(now) && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	for _, p := range peaks {
		start, end := p.Start.Time, p.End.Time
		switch {
		case start.Sub(now) > PeakHorizon:
			broken = append(broken, fmt.Sprintf("peak %s starts more than 400 days ahead (%s)", p.Name, start.UTC().Format(time.RFC3339)))
		case now.Sub(end) > PeakHorizon:
			broken = append(broken, fmt.Sprintf("peak %s ended more than 400 days ago (%s)", p.Name, end.UTC().Format(time.RFC3339)))
		}
		soonest(start.Add(-PeakHorizon))
		soonest(end.Add(PeakHorizon))
		from, to := p.Baseline.From, p.Baseline.To
		if from == nil || to == nil {
			continue
		}
		switch {
		case to.After(now):
			broken = append(broken, fmt.Sprintf("peak %s's baseline is not in the past: it ends at %s", p.Name, to.UTC().Format(time.RFC3339)))
			if len(broken) == 1 {
				reason = ReasonBaselineDate
			}
		case now.Sub(from.Time) > PeakHorizon:
			broken = append(broken, fmt.Sprintf("peak %s's baseline started more than 400 days ago (%s)", p.Name, from.UTC().Format(time.RFC3339)))
			if len(broken) == 1 {
				reason = ReasonBaselineDate
			}
		}
		soonest(to.Time)
		soonest(from.Add(PeakHorizon))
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
	return next.Sub(now) + time.Second
}
