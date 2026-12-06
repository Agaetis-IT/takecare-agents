// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kine

import (
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// InstructionSet is every part of the Kiné's rendering that reaches the
// model's input, in a fixed order (spec 18 §3.3): its digest pins the
// Kiné's instructions in the equipment list.
func InstructionSet() []equipment.Part {
	parts := []equipment.Part{
		{Name: "internal/kine/instructions.md", Text: instructionsSource},
		{Name: "internal/kine/agent.go#description", Text: description},
		{Name: "internal/kine/message.tmpl", Text: messageSource},
		{Name: "internal/kine/answer.schema.json", Text: string(answerSchemaSource)},
	}
	for _, s := range sources {
		parts = append(parts, equipment.Part{Name: "internal/kine/agent.go#sources." + string(s.t), Text: s.text})
	}
	parts = append(parts, roleagent.ScopeSentenceParts()...)
	return append(parts, roleagent.ScopeLineParts()...)
}

// InstructionExclusions are the files the package embeds that are not
// text for the model: none.
func InstructionExclusions() []equipment.Exclusion { return nil }
