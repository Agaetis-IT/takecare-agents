// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/proposeserver"
)

// refusalReasons are the propose server's refusals a maintenance names in
// its blind spots (spec 12 §6.1, §6.3.3), by the fixed code that opens the
// server's error, each with the operator's own phrase: nothing of the
// server's text is copied.
var refusalReasons = map[string]string{
	"DefaultBranchUnprotected": "DefaultBranchUnprotected: the default branch is not protected, so no pull request was opened",
	"ProtectionUnknown":        "ProtectionUnknown: the default branch's protection could not be read, so no pull request was opened",
	"CIConfigUnknown":          "CIConfigUnknown: the project's CI configuration files could not be determined, so no merge request was opened",
	"DraftUnavailable":         "DraftUnavailable: the forge refuses draft pull requests; the branch is left without one, the customer's to delete",
}

// RefusalCode returns the propose server's code of a blind spot Refusals
// made, and false for any other blind spot.
func RefusalCode(s v1alpha1.NotSeen) (string, bool) {
	for code, reason := range refusalReasons {
		if s.Reason == reason {
			return code, true
		}
	}
	return "", false
}

// CallsUnread is the blind spot of a maintenance whose propose_change
// results could not be read.
const CallsUnread = "the propose_change results could not be read: a refusal of the propose server may be missing"

// Refusals are the blind spots of the propose server's refusals among a
// run's calls, one per repository and reason, on the listed repositories
// only (another one is refused before the server). Unread, set when the
// calls could not be read, is a blind spot of its own: never "no refusal".
func Refusals(calls []engine.ToolCall, listed []string, unread string) []v1alpha1.NotSeen {
	var out []v1alpha1.NotSeen
	if unread != "" {
		out = append(out, v1alpha1.NotSeen{Ref: ProposeTool, Reason: CallsUnread})
	}
	for _, c := range calls {
		if c.Name != ProposeTool || !c.IsError {
			continue
		}
		code, _, ok := strings.Cut(c.Text, ":")
		reason, known := refusalReasons[code]
		repo := c.Arguments["repository"]
		if !ok || !known || !slices.Contains(listed, repo) {
			continue
		}
		spot := v1alpha1.NotSeen{Ref: repo, Reason: reason}
		if !slices.Contains(out, spot) {
			out = append(out, spot)
		}
	}
	return out
}

// ProposalCounts are the propose server's outcomes among a run's calls
// (takecare_proposals_total, spec 12 §15).
type ProposalCounts struct {
	Opened, Reused, Refused int
}

// Proposals counts a run's propose_change results: a success is the
// server's JSON result, reused when the pull request was already open,
// opened otherwise; a refusal is an error result, the server's or the
// gateway's. Only what was read counts: nothing when the calls could not
// be read (unread set), nothing for a call without a result or for a
// success that is not the server's JSON. The calls are bounded by the
// reader (engine.MaxCalls, engine.MaxCallBytes) and checked again here.
func Proposals(calls []engine.ToolCall, unread string) ProposalCounts {
	var n ProposalCounts
	if unread != "" {
		return n
	}
	for _, c := range calls[:min(len(calls), engine.MaxCalls)] {
		if c.Name != ProposeTool || len(c.Text) > engine.MaxCallBytes {
			continue
		}
		if c.IsError {
			n.Refused++
			continue
		}
		if r, ok := returned(c); ok {
			if r.Reused {
				n.Reused++
			} else {
				n.Opened++
			}
		}
	}
	return n
}

// ReturnedURLs are the pull requests' URLs the propose server returned
// among a run's calls: each successful propose_change result that is the
// server's JSON with a URL, read within the reader's bounds. Nothing when
// the calls could not be read (unread set): the caller says so, never
// "none returned".
func ReturnedURLs(calls []engine.ToolCall, unread string) []string {
	if unread != "" {
		return nil
	}
	var out []string
	for _, c := range calls[:min(len(calls), engine.MaxCalls)] {
		if r, ok := returned(c); ok && !slices.Contains(out, r.URL) {
			out = append(out, r.URL)
		}
	}
	return out
}

// returned reads one call as the propose server's successful result.
func returned(c engine.ToolCall) (proposeserver.Result, bool) {
	var r proposeserver.Result
	if c.Name != ProposeTool || c.IsError || len(c.Text) > engine.MaxCallBytes {
		return r, false
	}
	if err := json.Unmarshal([]byte(c.Text), &r); err != nil || r.URL == "" {
		return r, false
	}
	return r, true
}
