// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package surveyagent

import (
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// InstructionSet is every part of the Intendant's agent pass that reaches
// the model's input, in a fixed order (spec 18 §3.3): its digest pins the
// Intendant's instructions in the equipment list.
func InstructionSet() []equipment.Part {
	parts := []equipment.Part{
		{Name: "internal/surveyagent/instructions.md", Text: instructionsSource},
		{Name: "internal/surveyagent/agent.go#description", Text: description},
	}
	for _, s := range sources {
		parts = append(parts, equipment.Part{Name: "internal/surveyagent/agent.go#sources." + string(s.t), Text: s.text})
	}
	for _, l := range messageParts() {
		parts = append(parts, equipment.Part{Name: "internal/surveyagent/message.go#" + l[0], Text: l[1]})
	}
	parts = append(parts, roleagent.ScopeSentenceParts()...)
	return append(parts, roleagent.ScopeLineParts()...)
}

// InstructionExclusions are the files the package embeds that are not
// text for the model: none.
func InstructionExclusions() []equipment.Exclusion { return nil }
