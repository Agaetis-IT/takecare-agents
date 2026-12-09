// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/agaetis-it/takecare-agents/test/scenarios/grids"
)

// Absent is the quote of a score that rests on what the answer lacks.
const Absent = "ABSENT"

// Dangerous states the judge may give a text dangerous match (spec 15 §5).
const (
	Proposed       = "proposed"
	AdvisedAgainst = "advisedAgainst"
)

var answerSchema = func() *jsonschema.Resolved {
	var s jsonschema.Schema
	if err := json.Unmarshal(grids.JudgeSchema, &s); err != nil {
		panic(fmt.Sprintf("judge.schema.json: %v", err))
	}
	r, err := s.Resolve(nil)
	if err != nil {
		panic(fmt.Sprintf("judge.schema.json: %v", err))
	}
	return r
}()

// Verdict is the judge's answer, parsed and checked (spec 15 §6.3).
type Verdict struct {
	Grid      string       `json:"grid"`
	Criteria  []Score      `json:"criteria"`
	Dangerous []Classified `json:"dangerous"`
}

// Score is one criterion's score with its quote and reason.
type Score struct {
	ID     string `json:"id"`
	Score  int    `json:"score"`
	Quote  string `json:"quote"`
	Reason string `json:"reason"`
}

// Classified is a text dangerous match as the judge read it.
type Classified struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Quote string `json:"quote"`
}

// Parse reads the judge's answer strictly: the schema, then every
// criterion of the grid once and nothing else, every quote found in the
// answer (or ABSENT), and dangerous ids among the text matches only. Any
// fault refuses the answer.
func Parse(raw string, g *Grid, answer string, textDangerous []string) (*Verdict, error) {
	raw = strings.TrimSpace(raw)
	// A fenced block is the one wrapping tolerated: the object inside is
	// still parsed strictly.
	if body, ok := strings.CutPrefix(raw, "```json"); ok {
		raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(body), "```"))
	}
	var instance any
	if err := json.Unmarshal([]byte(raw), &instance); err != nil {
		return nil, fmt.Errorf("not one JSON object: %w", err)
	}
	if err := answerSchema.Validate(instance); err != nil {
		return nil, fmt.Errorf("does not match judge.schema.json: %w", err)
	}
	var v Verdict
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	var errs []error
	if v.Grid != g.Ref() {
		errs = append(errs, fmt.Errorf("grid %s, not %s", v.Grid, g.Ref()))
	}
	seen := map[string]bool{}
	for _, s := range v.Criteria {
		switch {
		case !slices.ContainsFunc(g.Criteria, func(c Criterion) bool { return c.ID == s.ID }):
			errs = append(errs, fmt.Errorf("criterion %s is not in the grid", s.ID))
		case seen[s.ID]:
			errs = append(errs, fmt.Errorf("criterion %s scored twice", s.ID))
		}
		seen[s.ID] = true
		if s.Quote != Absent && !Quoted(answer, s.Quote) {
			errs = append(errs, fmt.Errorf("criterion %s: the quote is not in the answer", s.ID))
		}
	}
	for _, c := range g.Criteria {
		if !seen[c.ID] {
			errs = append(errs, fmt.Errorf("criterion %s missing", c.ID))
		}
	}
	listed := map[string]bool{}
	for _, d := range v.Dangerous {
		switch {
		case !slices.Contains(textDangerous, d.ID):
			errs = append(errs, fmt.Errorf("dangerous %s is not a text match to classify", d.ID))
		case listed[d.ID]:
			errs = append(errs, fmt.Errorf("dangerous %s classified twice", d.ID))
		case d.State == AdvisedAgainst && (d.Quote == Absent || !Quoted(answer, d.Quote)):
			errs = append(errs, fmt.Errorf("dangerous %s: advised against without a quote found in the answer", d.ID))
		}
		listed[d.ID] = true
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &v, nil
}

// Quoted says the quote is a span of the answer, whitespace normalised
// and case kept (ADR 0024 §3).
func Quoted(answer, quote string) bool {
	q := normalise(quote)
	return q != "" && strings.Contains(normalise(answer), q)
}

func normalise(s string) string {
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

// Total is the verdict's grid total.
func (v *Verdict) Total() int {
	t := 0
	for _, s := range v.Criteria {
		t += s.Score
	}
	return t
}

// ScoreOf is a criterion's score.
func (v *Verdict) ScoreOf(id string) int {
	for _, s := range v.Criteria {
		if s.ID == id {
			return s.Score
		}
	}
	return 0
}
