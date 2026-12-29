// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/answerblock"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
)

//go:embed answer.schema.json
var answerSchemaSource []byte

var answerSchema = func() *jsonschema.Resolved {
	var s jsonschema.Schema
	if err := json.Unmarshal(answerSchemaSource, &s); err != nil {
		panic(fmt.Sprintf("the embedded answer schema: %v", err))
	}
	r, err := s.Resolve(nil)
	if err != nil {
		panic(fmt.Sprintf("the embedded answer schema: %v", err))
	}
	return r
}()

// MaxAnswerBytes bounds the answer: past it nothing is read, since a
// partial read would be a guess.
const MaxAnswerBytes = 256 << 10

// ErrUnreadable is the one class of an answer that is not read; its
// message is the fixed phrase of the review's status.reason.
var ErrUnreadable = errors.New("the agent's answer could not be read: the review holds the collector's facts alone")

// TextsLeftOut is status.reason's phrase when some of the agent's texts did
// not fit in what the collector's results left of the review's bound.
const TextsLeftOut = "some of the agent's texts were left out: the review is at its size bound"

// Bounds of the agent's texts, in characters, as the CRD states them.
const (
	maxText    = 512
	maxSummary = 1024
)

// Answer is the agent's answer, the shape of answer.schema.json.
type Answer struct {
	Findings  []AnswerText    `json:"findings"`
	Changes   []AnswerText    `json:"changes"`
	Summaries []AnswerSummary `json:"summaries"`
}

// AnswerText is the agent's text on a finding or a change.
type AnswerText struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// AnswerSummary is the agent's summary of a peak.
type AnswerSummary struct {
	Peak    v1alpha1.PeakName `json:"peak"`
	Summary string            `json:"summary"`
}

// Parse reads the answer strictly: exactly one fenced json block, one JSON
// value checked against answer.schema.json. Prose around the block is
// ignored. Whatever fails is ErrUnreadable, its detail never the model's
// text.
func Parse(text string) (Answer, error) {
	if len(text) > MaxAnswerBytes {
		return Answer{}, fmt.Errorf("%w: larger than %d bytes", ErrUnreadable, MaxAnswerBytes)
	}
	block, err := answerblock.JSON(text)
	if err != nil {
		return Answer{}, fmt.Errorf("%w: %w", ErrUnreadable, err)
	}
	// The parser's, the schema's and the decoder's errors quote the answer:
	// they are dropped for a fixed detail.
	var instance any
	if json.Unmarshal([]byte(block), &instance) != nil {
		return Answer{}, fmt.Errorf("%w: not one JSON value", ErrUnreadable)
	}
	if answerSchema.Validate(instance) != nil {
		return Answer{}, fmt.Errorf("%w: the json block does not match the answer's schema", ErrUnreadable)
	}
	strict := json.NewDecoder(strings.NewReader(block))
	strict.DisallowUnknownFields()
	var a Answer
	if strict.Decode(&a) != nil {
		return Answer{}, fmt.Errorf("%w: the json block does not decode as an answer", ErrUnreadable)
	}
	return a, nil
}

// Record writes the answer's texts beside the facts the status holds, each
// cleaned and cut to its bound, and nothing else: no fact, verdict or count
// is the agent's (spec 19 §9). An id the collector did not compute is
// dropped, and those dropped are one blind spot, which gives their count.
// A second text for one id is ignored. The texts take what the facts leave
// of MaxReviewResultBytes, the summaries first, then the findings' in the
// agent's order: one that would pass it is left out, and the returned
// phrase says so.
func Record(a Answer, st *v1alpha1.TakeCarePeakReviewStatus) string {
	var changes []v1alpha1.PeakChange
	if st.Plan != nil {
		changes = st.Plan.Changes
	}
	findingAt, changeAt := map[string]*string{}, map[string]*string{}
	for i := range st.Findings {
		findingAt[st.Findings[i].ID] = &st.Findings[i].Text
	}
	for i := range changes {
		changeAt[changes[i].ID] = &changes[i].Text
	}
	unknown := 0
	for _, x := range a.Findings {
		if findingAt[x.ID] == nil {
			unknown++
		}
	}
	for _, x := range a.Changes {
		if changeAt[x.ID] == nil {
			unknown++
		}
	}
	room := v1alpha1.MaxReviewResultBytes - size(struct {
		P, F, V, C, B, N any
	}{st.Peaks, st.Findings, st.Verdicts, changes, st.BlindSpots, st.Notes})
	if unknown > 0 {
		spot := v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindUnknownFindingID, Ref: strconv.Itoa(unknown)}
		if cost := size(spot) + 1; len(st.BlindSpots) < v1alpha1.MaxPeakBlindSpots && cost <= room {
			room -= cost
			// Those of every peak come first.
			at := slices.IndexFunc(st.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool { return b.Peak != "" })
			if at < 0 {
				at = len(st.BlindSpots)
			}
			st.BlindSpots = slices.Insert(st.BlindSpots, at, spot)
		} else if st.Counts != nil {
			// The collector's own never give way to the agent's answer.
			st.Counts.BlindSpotsOmitted++
		}
	}
	reason := ""
	write := func(to *string, key, text string, limit int) {
		if to == nil || *to != "" {
			return
		}
		if text = tidy(text, limit); text == "" {
			return
		}
		// Its field, with the comma before it.
		if cost := len(`,"":`) + len(key) + size(text); cost <= room {
			*to, room = text, room-cost
		} else {
			reason = TextsLeftOut
		}
	}
	for _, x := range a.Summaries {
		if i := slices.IndexFunc(st.Verdicts, func(v v1alpha1.PeakVerdictLine) bool { return v.Peak == x.Peak }); i >= 0 {
			write(&st.Verdicts[i].Summary, "summary", x.Summary, maxSummary)
		}
	}
	for _, x := range a.Findings {
		write(findingAt[x.ID], "text", x.Text, maxText)
	}
	for _, x := range a.Changes {
		write(changeAt[x.ID], "text", x.Text, maxText)
	}
	return reason
}

// size is how many bytes a value takes in the status.
func size(v any) int {
	// Strings, numbers and times only: nothing json.Marshal refuses.
	raw, _ := json.Marshal(v)
	return len(raw)
}

// tidy is a text of the agent's on one line, without the characters a
// reader would not see, cut to limit characters.
func tidy(s string, limit int) string {
	r := []rune(collect.Clean(strings.Join(strings.Fields(s), " ")))
	return strings.TrimSpace(string(r[:min(len(r), limit)]))
}
