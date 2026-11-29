// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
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
