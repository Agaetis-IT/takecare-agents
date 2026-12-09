// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/mecano/collect"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// InstructionSet is every part of the Mécano's rendering that reaches the
// model's input, in a fixed order (spec 18 §3.3): its digest pins the
// Mécano's instructions in the equipment list. The collector's blind
// spots' reasons reach the run message; its inventory is data.
func InstructionSet() []equipment.Part {
	parts := []equipment.Part{
		{Name: "internal/mecano/instructions.md", Text: instructionsSource},
		{Name: "internal/mecano/agent.go#description", Text: description},
		{Name: "internal/mecano/message.tmpl", Text: messageSource},
		{Name: "internal/mecano/answer.schema.json", Text: string(answerSchemaSource)},
		{Name: "internal/mecano/message.go#BranchPrefix", Text: BranchPrefix},
	}
	for _, s := range sources {
		parts = append(parts, equipment.Part{Name: "internal/mecano/agent.go#sources." + string(s.t), Text: s.text})
	}
	parts = append(parts, roleagent.ScopeSentenceParts()...)
	parts = append(parts, roleagent.ScopeLineParts()...)
	return append(parts, collect.Reasons()...)
}

// InstructionExclusions are the files the package embeds that are not
// text for the model.
func InstructionExclusions() []equipment.Exclusion {
	return []equipment.Exclusion{{
		Name:   "internal/mecano/eos/dataset.yaml",
		Reason: "the end-of-support dataset: the collector's data, whose facts reach the model as the inventory, never as text of TakeCare's",
	}}
}
