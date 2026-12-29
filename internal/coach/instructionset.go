// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// InstructionSet is every part of the Coach's rendering that reaches the
// model's input, in a fixed order (spec 18 §3.3): its digest pins the
// Coach's instructions in the equipment list.
func InstructionSet() []equipment.Part {
	parts := []equipment.Part{
		{Name: "internal/coach/instructions.md", Text: instructionsSource},
		{Name: "internal/coach/agent.go#description", Text: description},
		{Name: "internal/coach/message.tmpl", Text: messageSource},
		{Name: "internal/coach/message.go#statement", Text: Statement},
		{Name: "internal/coach/message.go#titles", Text: strings.Join(titles[:], "\n")},
		{Name: "internal/coach/answer.schema.json", Text: string(answerSchemaSource)},
	}
	for _, s := range sources {
		parts = append(parts, equipment.Part{Name: "internal/coach/agent.go#sources." + string(s.t), Text: s.text})
	}
	return append(parts, roleagent.ScopeSentenceParts()...)
}

// InstructionExclusions are the files the package embeds that are not
// text for the model.
func InstructionExclusions() []equipment.Exclusion {
	return []equipment.Exclusion{
		{Name: "internal/coach/collect/queries.yaml", Reason: "the queries the operator's collector sends to the metrics connector and the gateway's rule is compiled from (spec 19 §4.2, §11): it never reaches the model"},
	}
}
