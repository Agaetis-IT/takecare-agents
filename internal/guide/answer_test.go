// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// The source kinds and a Map key the tests cite.
const (
	kindRunbook    = "Runbook"
	kindObject     = "KubernetesObject"
	mapKey         = "service/billing-api"
	runbookRestart = "rb-restart"
)

func TestParse(t *testing.T) {
	text := "Restart it with the runbook.\n\n```json\n" +
		`{"sources":[{"kind":"Runbook","ref":"rb-restart"},{"kind":"Secret","ref":"x"},{"kind":"MapEntity","ref":""}],"runbook":{"name":"rb-restart","step":1,"of":3},"edge":true}` +
		"\n```\n"
	got := Parse(text)
	want := Answer{
		Text:    "Restart it with the runbook.",
		Sources: []v1alpha1.ConversationSource{{Kind: kindRunbook, Ref: runbookRestart}},
		Runbook: &v1alpha1.RunbookStep{Name: "rb-restart", Step: 1, Of: 3},
		Edge:    true,
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("Parse (-want +got):\n%s", d)
	}
	refusal := Parse("I cannot see that.\n\n```json\n{\"sources\": [], \"refused\": true}\n```")
	if d := cmp.Diff(Answer{Text: "I cannot see that.", Refused: true}, refusal); d != "" {
		t.Errorf("Parse of a refusal (-want +got):\n%s", d)
	}
	for name, in := range map[string]string{
		"no block":        "Just an answer.",
		"two blocks":      "A\n```json\n{}\n```\nB\n```json\n{}\n```",
		"not json":        "A\n```json\nnot json\n```",
		"a step past end": "A\n```json\n{\"runbook\":{\"name\":\"r\",\"step\":4,\"of\":3}}\n```",
	} {
		a := Parse(in)
		if len(a.Sources) != 0 || a.Runbook != nil || a.Edge || strings.Contains(a.Text, "```json") && name != "two blocks" {
			t.Errorf("%s: Parse = %+v, want text only", name, a)
		}
	}
}

func TestCheckKeepsOnlyWhatACallRead(t *testing.T) {
	calls := []engine.ToolCall{
		{Name: "runbooks_get", Arguments: map[string]string{"id": runbookRestart}, Text: "# Restart billing-api"},
		{Name: "entry", Arguments: map[string]string{"key": mapKey}},
		{Name: "resources_get", Arguments: map[string]string{"namespace": "shop", "name": "cart"}, Text: "kind: Deployment"},
		{Name: "runbooks_get", Arguments: map[string]string{"id": "rb-failed"}, IsError: true},
		{Name: runbooksGet, Arguments: map[string]string{"id": "rb-unanswered"}, Unanswered: true},
	}
	src := []v1alpha1.ConversationSource{
		{Kind: kindRunbook, Ref: runbookRestart},
		{Kind: "MapEntity", Ref: mapKey},
		{Kind: kindObject, Ref: "Deployment/shop/cart"},
		{Kind: kindRunbook, Ref: runbookRestart},            // twice: one kept
		{Kind: kindRunbook, Ref: "rb-failed"},               // the call failed
		{Kind: kindRunbook, Ref: "rb-unanswered"},           // the call had no result
		{Kind: kindRunbook, Ref: "rb-made-up"},              // no call read it
		{Kind: kindObject, Ref: "Deployment/payments/cart"}, // the name read, not in that namespace
		{Kind: kindObject, Ref: "cart"},                     // no kind
	}
	kept, dropped := Check(src, calls, "")
	want := src[:3]
	if d := cmp.Diff(want, kept); d != "" || dropped != 6 {
		t.Errorf("Check kept (-want +got):\n%s, dropped %d, want 6", d, dropped)
	}
	if kept, dropped := Check(src[:2], calls, "the calls could not be read"); len(kept) != 0 || dropped != 2 {
		t.Errorf("with the calls unread: kept %v, dropped %d", kept, dropped)
	}
	many := make([]v1alpha1.ConversationSource, 0, 40)
	manyCalls := make([]engine.ToolCall, 0, 40)
	for i := range 40 {
		ref := "rb-" + strings.Repeat("x", i+1)
		many = append(many, v1alpha1.ConversationSource{Kind: kindRunbook, Ref: ref})
		manyCalls = append(manyCalls, engine.ToolCall{Arguments: map[string]string{"id": ref}})
	}
	if kept, dropped := Check(many, manyCalls, ""); len(kept) != v1alpha1.MaxSources || dropped != 8 {
		t.Errorf("40 read sources: kept %d, dropped %d", len(kept), dropped)
	}
}

// MaskCited drops what the masking changes, keeps the rest as written,
// and keeps nothing when the masking fails.
func TestMaskCited(t *testing.T) {
	mask := func(s string) (string, error) { return strings.ReplaceAll(s, "secret", "<masked>"), nil }
	sources := []v1alpha1.ConversationSource{{Kind: kindRunbook, Ref: runbookRestart}, {Kind: "MapEntity", Ref: "secret owner"}}
	kept, rb, dropped, err := MaskCited(sources, &v1alpha1.RunbookStep{Name: runbookRestart, Step: 1, Of: 1}, mask)
	if err != nil || dropped != 1 || len(kept) != 1 || kept[0].Ref != runbookRestart || rb == nil {
		t.Errorf("kept %v, runbook %v, dropped %d, err %v", kept, rb, dropped, err)
	}
	if _, rb, _, _ := MaskCited(nil, &v1alpha1.RunbookStep{Name: "secret runbook", Step: 1, Of: 1}, mask); rb != nil {
		t.Errorf("runbook %v, want dropped", rb)
	}
	broken := func(string) (string, error) { return "", errors.New("unmaskable") }
	if kept, rb, _, err := MaskCited(sources, &v1alpha1.RunbookStep{Name: runbookRestart, Step: 1, Of: 1}, broken); err == nil || kept != nil || rb != nil {
		t.Errorf("a failed masking kept %v, %v", kept, rb)
	}
}

func TestCut(t *testing.T) {
	short := "short"
	if Cut(short) != short {
		t.Error("a short answer was cut")
	}
	long := strings.Repeat("é", v1alpha1.MaxAnswerBytes)
	got := Cut(long)
	if len(got) > v1alpha1.MaxAnswerBytes || !strings.HasSuffix(got, CutNote) || !utf8.ValidString(got) {
		t.Errorf("Cut: %d bytes, valid %v, note %v", len(got), utf8.ValidString(got), strings.HasSuffix(got, CutNote))
	}
}

func TestMessageCarriesTheQuestion(t *testing.T) {
	m := Message("how do I restart cart?")
	if !strings.Contains(m, "how do I restart cart?") || !strings.Contains(m, "never ask a question back") {
		t.Errorf("Message = %q", m)
	}
}

// In a conversation, a source an earlier turn kept is kept again without
// a call of this turn's run; any other still needs one (spec 16 §6.2).
func TestCheckIn(t *testing.T) {
	earlier := []v1alpha1.ConversationSource{{Kind: kindRunbook, Ref: rbEarlier}}
	sources := []v1alpha1.ConversationSource{{Kind: kindRunbook, Ref: rbEarlier}, {Kind: kindRunbook, Ref: "rb-new"}, {Kind: kindRunbook, Ref: rbRead}}
	calls := []engine.ToolCall{{Name: runbooksGet, Arguments: map[string]string{"id": rbRead}}}
	kept, dropped := CheckIn(sources, calls, "", earlier)
	if len(kept) != 2 || kept[0].Ref != rbEarlier || kept[1].Ref != rbRead || dropped != 1 {
		t.Errorf("kept %v, dropped %d; want rb-earlier and rb-read, 1 dropped", kept, dropped)
	}
	if kept, dropped := CheckIn(sources, nil, "the history could not be read", earlier); len(kept) != 1 || kept[0].Ref != rbEarlier || dropped != 2 {
		t.Errorf("unread calls: kept %v, dropped %d; want rb-earlier only", kept, dropped)
	}
	if kept, _ := Check(sources, nil, ""); len(kept) != 0 {
		t.Errorf("Check keeps %v without a call", kept)
	}
}

const (
	rbRead      = "rb-read"
	rbEarlier   = "rb-earlier"
	runbooksGet = "runbooks_get"
)
