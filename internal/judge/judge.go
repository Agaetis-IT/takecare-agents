// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"context"
	"errors"
)

// Attempts is how many times one pass is asked: a refused answer is asked
// again once (spec 15 §6.3).
const Attempts = 2

// Judgement is one pass judged, or why not.
type Judgement struct {
	Verdict *Verdict
	Usage   Usage
	// NotJudged is a fixed phrase when no answer passed the checks: the
	// pass is played again, never scored zero.
	NotJudged string
	// Refusals are why each answer was refused, for the private archive
	// only: they may name what the judge wrote.
	Refusals []string
}

// Judge asks the judge for one pass: at most Attempts calls, the answer
// parsed and checked each time. A route that answers with another model
// than the judge's family is not asked again.
func Judge(ctx context.Context, c *Client, in Input) (*Judgement, error) {
	system, user, err := Messages(in)
	if err != nil {
		return nil, err
	}
	j := &Judgement{}
	for range Attempts {
		text, err := c.complete(ctx, system, user, &j.Usage)
		if errors.Is(err, errRoute) {
			j.NotJudged = "the judge's route answered with another model family"
			j.Refusals = append(j.Refusals, err.Error())
			return j, nil
		}
		if err == nil {
			var v *Verdict
			if v, err = Parse(text, in.Grid, in.Answer, in.TextDangerous); err == nil {
				j.Verdict = v
				return j, nil
			}
		}
		j.Refusals = append(j.Refusals, err.Error())
	}
	j.NotJudged = "the judge's answer was refused twice"
	return j, nil
}
