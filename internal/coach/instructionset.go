// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// InstructionSet is every part of the Coach's rendering that reaches the
// model's input, in a fixed order (spec 18 §3.3): its digest pins the
// Coach's instructions in the equipment list. Lot CO3 adds the review's
// message and its answer's schema.
func InstructionSet() []equipment.Part {
	parts := []equipment.Part{
		{Name: "internal/coach/instructions.md", Text: instructionsSource},
		{Name: "internal/coach/agent.go#description", Text: description},
	}
	for _, s := range sources {
		parts = append(parts, equipment.Part{Name: "internal/coach/agent.go#sources." + string(s.t), Text: s.text})
	}
	return append(parts, roleagent.ScopeSentenceParts()...)
}

// InstructionExclusions are the files the package embeds that are not
// text for the model: none.
func InstructionExclusions() []equipment.Exclusion { return nil }
