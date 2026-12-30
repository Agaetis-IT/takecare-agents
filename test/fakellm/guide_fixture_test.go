// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakellm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/guide"
)

// guideTools are the tools the e2e Guide's agent is offered
// (test/e2e/guide.yaml): the corpus's runbooks tools and ask_user, which
// kagent gives every agent.
var guideTools = []string{"runbooks_search", toolRunbooksGet, "runbooks_recent", toolAskUser}

// Shared by the fixture tests of the package.
const (
	toolAskUser     = "ask_user"
	toolRunbooksGet = "runbooks_get"
	sourceHand      = "hand-written"
	modelE2E        = "e2e-doc"
	runbookRead     = "RB-014"
	roleSystem      = "system"
	roleUser        = "user"
	roleAssistant   = "assistant"
)

// The hand-written e2e fixture of the Guide's lead-climber call (spec 16
// §17 G3b): its fingerprints are the Guide's two calls, the first reads
// RB-014 and the second answers with the block the Guide's own parser
// reads, citing RB-014, which the first call read, and RB-099, which no
// call read: the source check keeps one and drops one.
func TestGuideAnswerFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "e2e", "guide-answer.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f Fixtures
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Source != sourceHand || len(f.Exchanges) != 2 {
		t.Fatalf("source %q, %d exchanges: want hand-written, 2", f.Source, len(f.Exchanges))
	}
	req := func(roles ...string) Fingerprint {
		r := Request{Model: modelE2E}
		for _, role := range roles {
			m := Message{Role: role}
			if role == "assistant" {
				var c ToolCall
				c.Function.Name = toolRunbooksGet
				m.ToolCalls = append(m.ToolCalls, c)
			}
			r.Messages = append(r.Messages, m)
		}
		for _, n := range guideTools {
			var tool Tool
			tool.Function.Name = n
			r.Tools = append(r.Tools, tool)
		}
		return Of(&r)
	}
	for i, want := range []Fingerprint{req("system", "user"), req("system", "user", "assistant", "tool")} {
		if got := f.Exchanges[i].Fingerprint.Key(); got != want.Key() {
			t.Errorf("exchange %d: fingerprint %s, want %s", i+1, got, want.Key())
		}
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(f.Exchanges[1].Response, &resp); err != nil || len(resp.Choices) != 1 {
		t.Fatalf("the answer: %v, %d choices", err, len(resp.Choices))
	}
	a := guide.Parse(resp.Choices[0].Message.Content)
	if len(a.Sources) != 2 || a.Runbook == nil || a.Runbook.Name != runbookRead || a.Edge {
		t.Fatalf("parsed: %+v", a)
	}
	read := []engine.ToolCall{{Name: toolRunbooksGet, Arguments: map[string]string{"id": runbookRead}}}
	kept, dropped := guide.Check(a.Sources, read, "")
	if want := []v1alpha1.ConversationSource{{Kind: "Runbook", Ref: runbookRead}}; len(kept) != 1 || kept[0] != want[0] || dropped != 1 {
		t.Errorf("checked: %+v, %d dropped; want %+v, 1 dropped", kept, dropped, want)
	}
}

// The hand-written e2e fixture of the second turn of a person's
// conversation (spec 16 §17 G5b): the engine's session gives the call the
// first turn whole (its question, its read of RB-014 and its answer),
// then the next question; the answer cites RB-014, which the first turn
// kept, and walks the next step, with no call of its own.
func TestGuideConversationFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "e2e", "guide-conversation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f Fixtures
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Source != sourceHand || len(f.Exchanges) != 1 {
		t.Fatalf("source %q, %d exchanges: want hand-written, 1", f.Source, len(f.Exchanges))
	}
	r := Request{Model: modelE2E}
	for _, role := range []string{roleSystem, roleUser, roleAssistant, "tool", roleAssistant, roleUser} {
		m := Message{Role: role}
		if role == roleAssistant && len(r.Messages) == 2 {
			var c ToolCall
			c.Function.Name = toolRunbooksGet
			m.ToolCalls = append(m.ToolCalls, c)
		}
		r.Messages = append(r.Messages, m)
	}
	for _, n := range guideTools {
		var tool Tool
		tool.Function.Name = n
		r.Tools = append(r.Tools, tool)
	}
	if got, want := f.Exchanges[0].Fingerprint.Key(), Of(&r).Key(); got != want {
		t.Errorf("fingerprint %s, want %s", got, want)
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(f.Exchanges[0].Response, &resp); err != nil || len(resp.Choices) != 1 {
		t.Fatalf("the answer: %v, %d choices", err, len(resp.Choices))
	}
	a := guide.Parse(resp.Choices[0].Message.Content)
	if a.Runbook == nil || a.Runbook.Step != 5 || a.Edge || a.Refused {
		t.Fatalf("parsed: %+v", a)
	}
	earlier := []v1alpha1.ConversationSource{{Kind: "Runbook", Ref: runbookRead}}
	if kept, dropped := guide.CheckIn(a.Sources, nil, "", earlier); len(kept) != 1 || kept[0] != earlier[0] || dropped != 0 {
		t.Errorf("checked: %+v, %d dropped; want RB-014 kept from turn 1", kept, dropped)
	}
}
