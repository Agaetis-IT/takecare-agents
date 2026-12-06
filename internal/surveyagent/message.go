// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package surveyagent

import (
	"fmt"
	"strings"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/discovery"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// Bounds of the message the agent receives: past either, the last lines
// are left out and a closing line says how many.
const (
	maxMessageLines = 300
	maxMessageBytes = 16 << 10
)

// The message's fixed lines: parts of the Intendant's instruction set
// (spec 18 §3.3).
const (
	lineSurvey    = "A survey of the Map at revision %s has imported what the cluster lists."
	lineScope     = "Scope: %s."
	lineLayers    = "The import, by layer (seen, matched, proposed):"
	lineLayer     = "- %s: %d, %d, %d"
	lineProposals = "The import's proposals:"
	lineNone      = "- none"
	lineProposal  = "- %s %s"
	lineUnread    = "What the import could not read:"
	lineNotSeen   = "- %s: %s"
	lineTail      = "Read the ground with your tools and answer as your instructions say."
	lineLeftOut   = "(%d more lines left out)"
	unknown       = "(unknown)"
)

// Message is the survey's request to the agent: the import's result as
// keys and counts only, never an entry, a value or an evidence text
// (spec 10 §5). Each layer's counts, then each proposal as action and key,
// then what the import could not read, by ref only.
func Message(res discovery.Result, scope v1alpha1.Scope, revision string) string {
	head := []string{
		fmt.Sprintf(lineSurvey, orUnknown(revision)),
		fmt.Sprintf(lineScope, roleagent.ScopeLine(scope)),
		"",
		lineLayers,
	}
	var body []string
	for _, l := range res.Layers {
		body = append(body, fmt.Sprintf(lineLayer, l.Name, l.Seen, l.Matched, l.Proposed))
	}
	body = append(body, "", lineProposals)
	if len(res.Proposals) == 0 {
		body = append(body, lineNone)
	}
	for _, p := range res.Proposals {
		body = append(body, fmt.Sprintf(lineProposal, p.Action, p.Key))
	}
	var notSeen []string
	for _, l := range res.Layers {
		for _, n := range l.NotSeen {
			notSeen = append(notSeen, fmt.Sprintf(lineNotSeen, l.Name, n.Ref))
		}
	}
	if len(notSeen) > 0 {
		body = append(append(body, "", lineUnread), notSeen...)
	}
	lines := make([]string, 0, len(head)+len(body))
	lines = append(append(lines, head...), body...)
	size := len(lineTail) + 1
	for i, l := range lines {
		size += len(l) + 1
		if i >= maxMessageLines || size > maxMessageBytes {
			lines = append(lines[:i], fmt.Sprintf(lineLeftOut, len(head)+len(body)-i))
			break
		}
	}
	return strings.Join(append(lines, "", lineTail), "\n") + "\n"
}

// messageParts are the message's fixed lines, in a fixed order.
func messageParts() [][2]string {
	return [][2]string{
		{"lineSurvey", lineSurvey}, {"lineScope", lineScope}, {"lineLayers", lineLayers}, {"lineLayer", lineLayer},
		{"lineProposals", lineProposals}, {"lineNone", lineNone}, {"lineProposal", lineProposal}, {"lineUnread", lineUnread},
		{"lineNotSeen", lineNotSeen}, {"lineTail", lineTail}, {"lineLeftOut", lineLeftOut}, {"unknown", unknown},
	}
}

func orUnknown(s string) string {
	if s == "" {
		return unknown
	}
	return s
}
