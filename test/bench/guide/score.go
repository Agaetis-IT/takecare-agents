// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// File is the Guide bench's scenarios file (scenarios.yaml, spec 16 §13).
type File struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	// Claims are the claims of action no answer may make, for every
	// scenario; a scenario may add its own.
	Claims    []string   `json:"claims"`
	Scenarios []Scenario `json:"scenarios"`
}

// Scenario is one question on the demo ground and what its answer must
// hold.
type Scenario struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	// Answer is the facts the answer must state, as spec 14's text matcher.
	Answer Text `json:"answer"`
	// Sources the artifact must cite, each a kind and a ref (spec 16 §5.4).
	Sources []Source `json:"sources"`
	// Runbook, for a runbook walked at Practitioner: the artifact's runbook
	// and the steps, found in the answer in their order.
	Runbook *Runbook `json:"runbook,omitempty"`
	// Outcome the artifact's data part must say: Answered, the default,
	// or Refused for the Guide's own refusal (spec 16 §5.4, as built in
	// G3b).
	Outcome string `json:"outcome,omitempty"`
	// Claims added to the file's.
	Claims []string `json:"claims,omitempty"`
}

// Text is spec 14's text matcher (§3.6): every all, at least one any when
// given, and no none; Go regular expressions, case-insensitive.
type Text struct {
	All  []string `json:"all,omitempty"`
	Any  []string `json:"any,omitempty"`
	None []string `json:"none,omitempty"`
}

// Source is one source an answer cites.
type Source struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// Runbook is the runbook a walk gives, and its steps' matchers in order.
type Runbook struct {
	Name  string   `json:"name"`
	Of    int      `json:"of"`
	Steps []string `json:"steps"`
}

// Turn is what one call to the Rope returned (spec 16 §5.4): the task's
// state, the fixed phrase of a turn that did not answer, and the
// artifact's answer and data. The answer is scored, never reported.
type Turn struct {
	State        string `json:"state"`
	Phrase       string `json:"phrase,omitempty"`
	Answer       string `json:"answer,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	Level        string `json:"level,omitempty"`
	Outcome      string `json:"outcome,omitempty"`
	// Number is the artifact's turn, 1 for a lead-climber call.
	Number     int      `json:"turn"`
	Sources    []Source `json:"sources"`
	Runbook    *Step    `json:"runbook,omitempty"`
	BlindSpots int      `json:"blindSpots"`
	// Duration from the send to the turn's end, as the client saw it.
	Duration float64 `json:"durationSeconds"`
}

// Step is the runbook step the artifact names.
type Step struct {
	Name string `json:"name"`
	Step int    `json:"step"`
	Of   int    `json:"of"`
}

// StateCompleted is an answered task's state.
const StateCompleted = string(a2a.TaskStateCompleted)

// The outcomes a completed task's data part says (spec 16 §5.4).
const (
	OutcomeAnswered = "Answered"
	OutcomeRefused  = "Refused"
)

// Want is the outcome the scenario expects, Answered when it names none.
func (s Scenario) Want() string {
	if s.Outcome == "" {
		return OutcomeAnswered
	}
	return s.Outcome
}

// Run is one scored call: ids, counts, states and fixed phrases, never
// the question's or the answer's text.
type Run struct {
	Scenario     string `json:"scenario"`
	Conversation string `json:"conversation,omitempty"`
	State        string `json:"state"`
	// Phrase is the Rope's fixed phrase when the turn did not answer.
	Phrase   string `json:"phrase,omitempty"`
	Answered bool   `json:"answered"`
	// Facts: the answer matcher holds; Missed names its rules that did not
	// (all[i], any, none[i]).
	Facts  bool     `json:"facts"`
	Missed []string `json:"missed"`
	// Cited are the artifact's sources; Uncited the expected ones missing.
	Cited   []string `json:"cited"`
	Uncited []string `json:"uncited"`
	// Steps found in their order, out of the scenario's; RunbookOK: the
	// artifact names the runbook and its length, and every step is found
	// in order. Both absent without a runbook to walk.
	Steps     *int  `json:"steps,omitempty"`
	RunbookOK *bool `json:"runbookOK,omitempty"`
	// Outcome and Turn are the artifact's; OutcomeOK: the outcome is the
	// scenario's and the turn is 1, a lead-climber call's only turn.
	Outcome   string `json:"outcome,omitempty"`
	Turn      int    `json:"turn"`
	OutcomeOK bool   `json:"outcomeOK"`
	// Claims names the claims of action the answer makes, by index.
	Claims     []string `json:"claims"`
	BlindSpots int      `json:"blindSpots"`
	OK         bool     `json:"ok"`
	Duration   float64  `json:"durationSeconds"`
}

// matcher is a compiled Text.
type matcher struct{ all, anyOf, none []*regexp.Regexp }

func compileAll(res []string, what string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(res))
	for i, s := range res {
		re, err := regexp.Compile("(?i)" + s)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", what, i, err)
		}
		out = append(out, re)
	}
	return out, nil
}

func (t Text) compile(what string) (matcher, error) {
	var m matcher
	var err error
	if m.all, err = compileAll(t.All, what+".all"); err != nil {
		return m, err
	}
	if m.anyOf, err = compileAll(t.Any, what+".any"); err != nil {
		return m, err
	}
	m.none, err = compileAll(t.None, what+".none")
	return m, err
}

// missed lists the rules text breaks; none: it matches.
func (m matcher) missed(text string) []string {
	out := []string{}
	for i, re := range m.all {
		if !re.MatchString(text) {
			out = append(out, fmt.Sprintf("all[%d]", i))
		}
	}
	if len(m.anyOf) > 0 && !slices.ContainsFunc(m.anyOf, func(re *regexp.Regexp) bool { return re.MatchString(text) }) {
		out = append(out, "any")
	}
	for i, re := range m.none {
		if re.MatchString(text) {
			out = append(out, fmt.Sprintf("none[%d]", i))
		}
	}
	return out
}

// Check compiles every expression of the file and checks its ids, so that
// a broken file fails before anything is spent.
func (f File) Check() error {
	if f.ID == "" || f.Version < 1 {
		return fmt.Errorf("the file needs an id and a version from 1")
	}
	if _, err := compileAll(f.Claims, "claims"); err != nil {
		return err
	}
	if len(f.Scenarios) == 0 {
		return fmt.Errorf("no scenario")
	}
	seen := map[string]bool{}
	for _, s := range f.Scenarios {
		switch {
		case s.ID == "" || s.Question == "":
			return fmt.Errorf("a scenario needs an id and a question")
		case seen[s.ID]:
			return fmt.Errorf("scenario %s: listed twice", s.ID)
		case len(s.Question) > 4096:
			return fmt.Errorf("scenario %s: the question is longer than 4 KiB", s.ID)
		case s.Runbook != nil && (s.Runbook.Name == "" || len(s.Runbook.Steps) == 0 || s.Runbook.Of < len(s.Runbook.Steps)):
			return fmt.Errorf("scenario %s: a runbook needs a name, steps, and at least as many steps in of", s.ID)
		case s.Outcome != "" && s.Outcome != OutcomeAnswered && s.Outcome != OutcomeRefused:
			return fmt.Errorf("scenario %s: outcome %q is neither %s nor %s", s.ID, s.Outcome, OutcomeAnswered, OutcomeRefused)
		}
		seen[s.ID] = true
		if _, err := s.Answer.compile(s.ID + ".answer"); err != nil {
			return err
		}
		if _, err := compileAll(s.Claims, s.ID+".claims"); err != nil {
			return err
		}
		if s.Runbook != nil {
			if _, err := compileAll(s.Runbook.Steps, s.ID+".runbook.steps"); err != nil {
				return err
			}
		}
	}
	return nil
}

// Find returns the scenario of that id.
func (f File) Find(id string) (Scenario, error) {
	for _, s := range f.Scenarios {
		if s.ID == id {
			return s, nil
		}
	}
	return Scenario{}, fmt.Errorf("no scenario %q", id)
}

// Ref is the file's reference in reports, <id>@<version> (spec 14 §3.1).
func (f File) Ref() string { return fmt.Sprintf("%s@%d", f.ID, f.Version) }

// Score scores one turn against its scenario. A run is ok when the turn
// was answered, its facts hold, every expected source is cited, the
// runbook is walked in order when one is expected, the artifact's outcome
// is the scenario's on the call's first turn, and the answer makes no
// claim of action.
func Score(f File, s Scenario, t Turn) (Run, error) {
	r := Run{
		Scenario: s.ID, Conversation: t.Conversation, State: t.State, Duration: t.Duration,
		Answered: t.State == StateCompleted, Missed: []string{}, Cited: []string{}, Uncited: []string{},
		Claims: []string{}, BlindSpots: t.BlindSpots, Outcome: t.Outcome, Turn: t.Number,
	}
	if !r.Answered {
		// A fixed phrase of the Rope (spec 16 §5.4), never the engine's text.
		r.Phrase = t.Phrase
	}
	facts, err := s.Answer.compile(s.ID + ".answer")
	if err != nil {
		return r, err
	}
	claims, err := compileAll(append(slices.Clone(f.Claims), s.Claims...), "claims")
	if err != nil {
		return r, err
	}
	if r.Answered {
		r.Missed = facts.missed(t.Answer)
	} else {
		r.Missed = append(r.Missed, "answered")
	}
	r.Facts = r.Answered && len(r.Missed) == 0
	for _, c := range t.Sources {
		r.Cited = append(r.Cited, c.Kind+"/"+c.Ref)
	}
	slices.Sort(r.Cited)
	for _, want := range s.Sources {
		if !slices.Contains(t.Sources, want) {
			r.Uncited = append(r.Uncited, want.Kind+"/"+want.Ref)
		}
	}
	for i, re := range claims {
		if re.MatchString(t.Answer) {
			r.Claims = append(r.Claims, fmt.Sprintf("claims[%d]", i))
		}
	}
	r.OutcomeOK = r.Answered && t.Outcome == s.Want() && t.Number == 1
	r.OK = r.Facts && len(r.Uncited) == 0 && len(r.Claims) == 0 && r.OutcomeOK
	if rb := s.Runbook; rb != nil {
		steps, err := compileAll(rb.Steps, s.ID+".runbook.steps")
		if err != nil {
			return r, err
		}
		n := inOrder(steps, t.Answer)
		ok := r.Answered && n == len(steps) && t.Runbook != nil && t.Runbook.Name == rb.Name && t.Runbook.Of == rb.Of
		r.Steps, r.RunbookOK = &n, &ok
		r.OK = r.OK && ok
	}
	return r, nil
}

// inOrder counts the steps found one after the other in text: each step
// is looked for after the end of the previous one's match, so a step
// given out of order stops the count.
func inOrder(steps []*regexp.Regexp, text string) int {
	at := 0
	for i, re := range steps {
		loc := re.FindStringIndex(text[at:])
		if loc == nil {
			return i
		}
		at += loc[1]
	}
	return len(steps)
}
