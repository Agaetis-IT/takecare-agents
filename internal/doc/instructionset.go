// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package doc

import (
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
)

// InstructionSet is every part of the Doc's rendering that reaches the
// model's input, in a fixed order (spec 18 §3.3), the blind spots'
// sentences included: its digest pins the Doc's instructions in the
// equipment list.
func InstructionSet() []equipment.Part {
	parts := []equipment.Part{
		{Name: "internal/doc/instructions.md", Text: instructionsSource},
		{Name: "internal/doc/agent.go#description", Text: description},
		{Name: "internal/doc/message.tmpl", Text: messageSource},
		{Name: "internal/doc/run.go#unnamedService", Text: unnamedService},
		{Name: "internal/doc/run.go#otherAlert", Text: otherAlert},
	}
	for _, s := range sources {
		parts = append(parts, equipment.Part{Name: "internal/doc/agent.go#sources." + string(s.t), Text: s.text})
	}
	return append(parts, coverage.Sentences()...)
}

// InstructionExclusions are the files the package embeds that are not
// text for the model: none.
func InstructionExclusions() []equipment.Exclusion { return nil }
