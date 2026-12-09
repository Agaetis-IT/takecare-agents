// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// InstructionSet is every part of the Guide's rendering that reaches the
// model's input, in a fixed order (spec 18 §3.3), the Rope's turn framing
// included: its digest pins the Guide's instructions in the equipment
// list.
func InstructionSet() []equipment.Part {
	parts := []equipment.Part{
		{Name: "internal/guide/instructions.md", Text: instructionsSource},
		{Name: "internal/guide/agent.go#description", Text: description},
	}
	for _, t := range Types {
		parts = append(parts, equipment.Part{Name: "internal/guide/agent.go#sources." + string(t), Text: sources[t]})
	}
	parts = append(parts,
		equipment.Part{Name: "internal/guide/answer.go#framingCall", Text: framingCall},
		equipment.Part{Name: "internal/guide/answer.go#framingPerson", Text: framingPerson},
		equipment.Part{Name: "internal/guide/answer.go#questionOpen", Text: questionOpen},
		equipment.Part{Name: "internal/guide/answer.go#questionClose", Text: questionClose},
	)
	parts = append(parts, roleagent.ScopeSentenceParts()...)
	return append(parts, coverage.Sentences()...)
}

// InstructionExclusions are the files the package embeds that are not
// text for the model: none.
func InstructionExclusions() []equipment.Exclusion { return nil }
