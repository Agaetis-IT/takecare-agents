// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/answerblock"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// CutNote ends an answer cut at the record's bound (spec 16 §5.5): the
// record and the caller see that it was cut.
const CutNote = "\n\n[the answer was cut at 16 KiB]"

// Message is what the Guide's agent is asked for one lead-climber call:
// the question, said to come from a team's assistant, one call, one
// answer (spec 16 §10). The question is the record's, already masked.
func Message(question string) string {
	return framingCall + questionOpen + question + questionClose
}

// The turn's framing: parts of the Guide's instruction set (spec 18 §3.3).
const (
	framingCall   = "A team's assistant asks the question below. This is one call with one answer: answer it whole, and never ask a question back.\n\n"
	framingPerson = "A person asks the question below, in a conversation with you: what was said before is in this conversation, and the person answers you in the next turn.\n\n"
	questionOpen  = "<question>\n"
	questionClose = "\n</question>"
)

// MessageFull is what the Guide's agent is asked for a turn of a person's
// conversation (spec 16 §6.2, §10): the question, said to come from a
// person who answers in the next turn. What was said before is the
// engine's session. The question is the record's, already masked.
func MessageFull(question string) string {
	return framingPerson + questionOpen + question + questionClose
}

// Answer is what the operator reads of the agent's text.
type Answer struct {
	// Text is the answer without its block.
	Text string
	// Sources the block cites, as written: never trusted until Check.
	Sources []v1alpha1.ConversationSource
	Runbook *v1alpha1.RunbookStep
	// Edge says the answer rests on what the Guide cannot see: the
	// artifact then names the Guide's blind spots.
	Edge bool
	// Refused says the answer is the Guide's refusal: a question outside
	// its ground, or one asking it to act (spec 16 §5.4). The turn's
	// outcome is then Refused, its text kept as the answer.
	Refused bool
}

// block is the answer's json block, as the instructions describe it.
type block struct {
	Sources []struct {
		Kind string `json:"kind"`
		Ref  string `json:"ref"`
	} `json:"sources"`
	Runbook *struct {
		Name string `json:"name"`
		Step int32  `json:"step"`
		Of   int32  `json:"of"`
	} `json:"runbook"`
	Edge    bool `json:"edge"`
	Refused bool `json:"refused"`
}

var kinds = []string{"Runbook", "MapEntity", "KubernetesObject"}

// Parse reads the agent's answer: its text and its block. An answer
// without a readable block is still an answer, with no source: what it
// cites cannot be checked, so nothing is cited.
func Parse(text string) Answer {
	body, err := answerblock.JSON(text)
	if err != nil {
		return Answer{Text: strings.TrimSpace(text)}
	}
	var b block
	if json.Unmarshal([]byte(body), &b) != nil {
		return Answer{Text: strings.TrimSpace(withoutBlock(text))}
	}
	a := Answer{Text: strings.TrimSpace(withoutBlock(text)), Edge: b.Edge, Refused: b.Refused}
	for _, s := range b.Sources {
		if !slices.Contains(kinds, s.Kind) || s.Ref == "" || len(s.Ref) > 512 || !utf8.ValidString(s.Ref) {
			continue
		}
		a.Sources = append(a.Sources, v1alpha1.ConversationSource{Kind: s.Kind, Ref: s.Ref})
	}
	if r := b.Runbook; r != nil && r.Name != "" && len(r.Name) <= 512 && r.Step >= 1 && r.Of >= r.Step {
		a.Runbook = &v1alpha1.RunbookStep{Name: r.Name, Step: r.Step, Of: r.Of}
	}
	return a
}

// withoutBlock is the text before the answer's json block.
func withoutBlock(text string) string {
	for i, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) == "```json" {
			return strings.Join(strings.Split(text, "\n")[:i], "\n")
		}
	}
	return text
}

// Check keeps the sources a tool call of the run read (spec 16 §5.4), at
// most v1alpha1.MaxSources, and returns how many it dropped. A source is
// read when a call that did not fail took it as an argument or returned
// it: a runbook's id or a Map key whole; a Kubernetes object,
// Kind/namespace/name or Kind/name, by its name and its namespace in the
// same call. When the calls could not be read, nothing can be checked and
// every source is dropped.
func Check(sources []v1alpha1.ConversationSource, calls []engine.ToolCall, unread string) ([]v1alpha1.ConversationSource, int) {
	return CheckIn(sources, calls, unread, nil)
}

// CheckIn is Check for a turn of a conversation (spec 16 §6.2): a source
// an earlier turn of it kept was read by a call of that turn's run, in
// this conversation, and is kept again without a call of this one.
func CheckIn(sources []v1alpha1.ConversationSource, calls []engine.ToolCall, unread string, earlier []v1alpha1.ConversationSource) ([]v1alpha1.ConversationSource, int) {
	var kept []v1alpha1.ConversationSource
	dropped := 0
	for _, s := range sources {
		known := slices.Contains(earlier, s)
		if len(kept) >= v1alpha1.MaxSources || slices.Contains(kept, s) || !known && (unread != "" || !read(s, calls)) {
			dropped++
			continue
		}
		kept = append(kept, s)
	}
	return kept, dropped
}

func read(s v1alpha1.ConversationSource, calls []engine.ToolCall) bool {
	parts := []string{s.Ref}
	if s.Kind == "KubernetesObject" {
		f := strings.Split(s.Ref, "/")
		if len(f) < 2 || len(f) > 3 || slices.Contains(f, "") {
			return false
		}
		parts = f[1:] // the namespace and the name, or the name
	}
	for _, c := range calls {
		if c.IsError || c.Unanswered {
			continue
		}
		if !slices.ContainsFunc(parts, func(p string) bool { return !holds(c, p) }) {
			return true
		}
	}
	return false
}

// holds says whether a call took the value as an argument or returned it.
func holds(c engine.ToolCall, v string) bool {
	for _, a := range c.Arguments {
		if a == v {
			return true
		}
	}
	return strings.Contains(c.Text, v)
}

// MaskCited passes what the answer cites through the Ranger's masking
// before it is stored or sent (spec 16 §9): a source is cited only when
// it holds no value the masking hides, so one the masking changes is
// dropped and counted; so is a runbook step whose name it changes. A
// masking error keeps nothing: the turn fails.
func MaskCited(sources []v1alpha1.ConversationSource, runbook *v1alpha1.RunbookStep, mask func(string) (string, error)) ([]v1alpha1.ConversationSource, *v1alpha1.RunbookStep, int, error) {
	var kept []v1alpha1.ConversationSource
	dropped := 0
	for _, s := range sources {
		m, err := mask(s.Ref)
		if err != nil {
			return nil, nil, 0, err
		}
		if m != s.Ref {
			dropped++
			continue
		}
		kept = append(kept, s)
	}
	if runbook != nil {
		m, err := mask(runbook.Name)
		if err != nil {
			return nil, nil, 0, err
		}
		if m != runbook.Name {
			runbook = nil
		}
	}
	return kept, runbook, dropped, nil
}

// Cut bounds an answer at the record's 16 KiB, on a character's boundary,
// with CutNote when it cut.
func Cut(text string) string { return CutWith(text, "") }

// CutWith is Cut for an answer the operator's own line ends (ReadsLine):
// the bound counts the line, which is never cut.
func CutWith(text, line string) string {
	if len(text)+len(line) <= v1alpha1.MaxAnswerBytes {
		return text + line
	}
	n := v1alpha1.MaxAnswerBytes - len(CutNote) - len(line)
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n] + CutNote + line
}

// The operator's own lines under an answer (spec 16 §5.4).
const (
	LineNothingRead    = "\n\nTakeCare: no connector was read for this answer."
	LineReadsUnchecked = "\n\nTakeCare: the reads behind this answer could not be checked."
)

// ReadsLine is the operator's line under a run's answer: none when a call
// of its connectors' tools succeeded, that nothing was read when none did,
// or that it could not be checked when a call may be missing, or was of a
// tool not listed as theirs (their lists can change during the run).
func ReadsLine(res engine.Result) string {
	switch {
	case slices.ContainsFunc(res.Calls, func(c engine.ToolCall) bool { return !c.IsError && !c.Unanswered }):
		return ""
	case res.CallsUnread != "" || res.CallsPartial || res.CallsUnlisted:
		return LineReadsUnchecked
	}
	return LineNothingRead
}
