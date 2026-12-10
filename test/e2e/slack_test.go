// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package e2e holds the end-to-end test's checks that are easier in Go
// than in shell. hack/e2e.sh runs them with -tags e2e against what the run
// produced; `make test` never builds them.
package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/test/fakeslack"
)

var (
	traceID = regexp.MustCompile(`\b[0-9a-f]{32}\b`)
	digits  = regexp.MustCompile(`[0-9]+(\.[0-9]+)?`)
	// A number as the context line prints it: 4,612 or 0.0047.
	number = regexp.MustCompile(`[0-9][0-9,]*(\.[0-9]+)?`)
)

// The Doc's message as Slack received it (spec 02 §4, AC 9): one message,
// to the on-call channel, its structure against a golden file. Only the
// context line is masked, its times, usage and trace ID; the header and the
// diagnosis come from the fake model's fixtures and are compared as they
// are.
func TestSlackMessage(t *testing.T) {
	raw, err := os.ReadFile(os.Getenv("E2E_SLACK_MESSAGES")) //nolint:gosec // the file hack/e2e.sh wrote for this test
	if err != nil {
		t.Fatalf("E2E_SLACK_MESSAGES: %v (run through hack/e2e.sh)", err)
	}
	var all []fakeslack.Message
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	// The Intendant's digests go to the review channel (spec 10 §6); the
	// Doc's diagnosis is the one message to the on-call channel.
	var msgs []fakeslack.Message
	for _, m := range all {
		switch m.Channel {
		case os.Getenv("E2E_ONCALL_CHANNEL"):
			msgs = append(msgs, m)
		case os.Getenv("E2E_REVIEW_CHANNEL"):
			if !strings.HasPrefix(m.Text, "Intendant ") && !strings.HasPrefix(m.Text, "Intendant:") {
				t.Errorf("a message to the review channel that is not a digest: %.80q", m.Text)
			}
		default:
			t.Errorf("a message to %s, neither on-call nor review", m.Channel)
		}
	}
	if len(msgs) != 1 {
		t.Fatalf("%d messages posted to the on-call channel, want exactly one", len(msgs))
	}
	var blocks []map[string]any
	if err := json.Unmarshal(msgs[0].Blocks, &blocks); err != nil {
		t.Fatal(err)
	}
	for _, b := range blocks {
		if b["type"] != "context" {
			continue
		}
		for _, e := range b["elements"].([]any) {
			el := e.(map[string]any)
			text := traceID.ReplaceAllString(el["text"].(string), "<trace>")
			el["text"] = digits.ReplaceAllString(text, "<n>")
		}
	}
	// The text fallback ends with the same context line.
	text := strings.TrimSuffix(msgs[0].Text, "\n")
	if i := strings.LastIndex(text, "\n"); i >= 0 {
		text = text[:i+1] + digits.ReplaceAllString(traceID.ReplaceAllString(text[i+1:], "<trace>"), "<n>")
	}
	// Unescaped, so that the masks read <n> and <trace> in the golden.
	out := encode(t, text, blocks)
	golden.Assert(t, "slack-message.json", out)
}

// The Intendant's digest of one survey as Slack received it (spec 10 §6):
// exactly one message to the review channel naming the survey, against a
// golden file of keys and counts only.
func TestSlackDigest(t *testing.T) {
	raw, err := os.ReadFile(os.Getenv("E2E_SLACK_MESSAGES")) //nolint:gosec // the file hack/e2e.sh wrote for this test
	if err != nil {
		t.Fatalf("E2E_SLACK_MESSAGES: %v (run through hack/e2e.sh)", err)
	}
	var all []fakeslack.Message
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	survey := " Survey " + os.Getenv("E2E_SURVEY") + " "
	var found []fakeslack.Message
	for _, m := range all {
		if m.Channel == os.Getenv("E2E_REVIEW_CHANNEL") && strings.Contains("\n"+m.Text, "\n"+strings.TrimPrefix(survey, " ")) {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d digests of%sposted to the review channel, want exactly one", len(found), survey)
	}
	var blocks []map[string]any
	if err := json.Unmarshal(found[0].Blocks, &blocks); err != nil {
		t.Fatal(err)
	}
	if all := encode(t, found[0].Text, blocks); bytes.Contains(all, []byte("status: ")) || bytes.Contains(all, []byte("provenance")) {
		t.Errorf("the digest holds an entry's content:\n%s", all)
	}
	// The equipment section (spec 18 §6.1) depends on whether the
	// equipment list was applied before the survey whose digest stands:
	// it is set aside, its lines checked for names only.
	text, blocks := withoutEquipment(t, found[0].Text, blocks)
	out := encode(t, text, blocks)
	// The survey whose digest stands depends on the startup surveys'
	// timing: its name is masked, its keys and counts are not.
	masked := bytes.ReplaceAll(out, []byte(os.Getenv("E2E_SURVEY")), []byte("<survey>"))
	golden.Assert(t, "slack-digest.json", masked)
}

// A digest is posted only when the proposals changed (spec 10 §6): the
// review channel's digests are exactly the surveys E2E_POSTED names (those
// published and not status only), one each, and no two digests in a row
// are alike.
func TestSlackDigestsOnChange(t *testing.T) {
	raw, err := os.ReadFile(os.Getenv("E2E_SLACK_MESSAGES")) //nolint:gosec // the file hack/e2e.sh wrote for this test
	if err != nil {
		t.Fatalf("E2E_SLACK_MESSAGES: %v (run through hack/e2e.sh)", err)
	}
	var all []fakeslack.Message
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	surveyOf := regexp.MustCompile(`(?m)^Survey (\S+) against the Map at `)
	var names []string
	prev := ""
	for _, m := range all {
		if m.Channel != os.Getenv("E2E_REVIEW_CHANNEL") {
			continue
		}
		match := surveyOf.FindStringSubmatch(m.Text)
		if match == nil {
			t.Fatalf("a review message without its survey: %.80q", m.Text)
		}
		names = append(names, match[1])
		// The digest without its survey's name: its counts and keys.
		body := strings.ReplaceAll(m.Text, match[1], "")
		if body == prev {
			t.Errorf("the digest of %s repeats the one before it", match[1])
		}
		prev = body
	}
	want := strings.Fields(os.Getenv("E2E_POSTED"))
	slices.Sort(names)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Errorf("digests posted for %v, want one for each survey published: %v", names, want)
	}
}

// The Kiné's review of the e2e's investigation as Slack received it (spec
// 11 §8, AC 5): at Practitioner, exactly one message to the review
// channel naming the investigation (published once, whatever the
// retries), its structure against a golden file. The review's and the
// investigation's names are masked, and the context line's usage and trace
// ID; the problem and the actions come from the fake model's fixture.
func TestSlackReview(t *testing.T) {
	raw, err := os.ReadFile(os.Getenv("E2E_SLACK_MESSAGES")) //nolint:gosec // the file hack/e2e.sh wrote for this test
	if err != nil {
		t.Fatalf("E2E_SLACK_MESSAGES: %v (run through hack/e2e.sh)", err)
	}
	var all []fakeslack.Message
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	inv, review := os.Getenv("E2E_INVESTIGATION"), os.Getenv("E2E_REVIEW")
	if inv == "" || review == "" {
		t.Fatal("E2E_INVESTIGATION and E2E_REVIEW are required (run through hack/e2e.sh)")
	}
	var found []fakeslack.Message
	for _, m := range all {
		if !strings.HasPrefix(m.Text, "Kiné ") {
			continue
		}
		if m.Channel != os.Getenv("E2E_REVIEW_CHANNEL") {
			t.Errorf("a review posted to %s, not to the review channel", m.Channel)
		}
		if strings.Contains(m.Text, "\ninvestigation "+inv+" ") {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d reviews of %s posted, want exactly one", len(found), inv)
	}
	var blocks []map[string]any
	if err := json.Unmarshal(found[0].Blocks, &blocks); err != nil {
		t.Fatal(err)
	}
	for _, b := range blocks {
		if b["type"] != "context" {
			continue
		}
		for _, e := range b["elements"].([]any) {
			el := e.(map[string]any)
			el["text"] = maskContext(el["text"].(string), inv)
		}
	}
	text := strings.TrimSuffix(found[0].Text, "\n")
	if i := strings.LastIndex(text, "\n"); i >= 0 {
		text = text[:i+1] + maskContext(text[i+1:], inv)
	}
	out := encode(t, text, blocks)
	golden.Assert(t, "slack-review.json", bytes.ReplaceAll(out, []byte(review), []byte("<review>")))
}

// maskContext masks a review's context line: the investigation's name,
// its counts and cost (approximate when the Kiné's other review of the run
// was still measured as it started), and the trace ID.
func maskContext(line, inv string) string {
	line = strings.ReplaceAll(strings.ReplaceAll(line, inv, "<investigation>"), " (approximate)", "")
	return number.ReplaceAllString(traceID.ReplaceAllString(line, "<trace>"), "<n>")
}

// encode is a message as the goldens hold it: its text and its blocks,
// indented, unescaped so that the masks read <n> and <trace>.
// equipmentLine starts a digest's equipment section (intendant.EquipmentLine).
const equipmentLine = "Equipment proposals: "

// equipmentKey is a line of the equipment section: counts, a proposal's
// action, kind and name, or how many more.
var equipmentKey = regexp.MustCompile(`^(Equipment proposals: Add \d+ · Update \d+ · Remove \d+|(Add|Update|Remove) (McpServer|Instructions) [A-Za-z0-9-]+|and \d+ more)$`)

// withoutEquipment returns a digest's text and blocks without its
// equipment section, after checking that each of its lines is a count, a
// name or a remainder: never an entry or a tool's text.
func withoutEquipment(t *testing.T, text string, blocks []map[string]any) (string, []map[string]any) {
	t.Helper()
	var keep []map[string]any
	for _, b := range blocks {
		txt, _ := b["text"].(map[string]any)
		if s, _ := txt["text"].(string); strings.HasPrefix(s, equipmentLine) {
			for line := range strings.SplitSeq(s, "\n") {
				if !equipmentKey.MatchString(line) {
					t.Errorf("an equipment line of the digest is not a count or a name: %q", line)
				}
			}
			continue
		}
		keep = append(keep, b)
	}
	var lines []string
	in := false
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case strings.HasPrefix(line, equipmentLine):
			in = true
			continue
		case in && strings.HasPrefix(line, "Survey "):
			in = false
		case in:
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), keep
}

func encode(t *testing.T, text string, blocks []map[string]any) []byte {
	t.Helper()
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{"text": text, "blocks": blocks}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
