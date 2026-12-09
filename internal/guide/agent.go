// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package guide holds what is specific to the Guide's agent (spec 16 §4,
// §10): its instructions, and how a TakeCareGuide becomes an agent for the
// engine. The engine never sees this package.
package guide

import (
	"bytes"
	_ "embed"
	"fmt"
	"text/template"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

//go:embed instructions.md
var instructionsSource string

var instructions = template.Must(template.New("instructions.md").Parse(instructionsSource))

// Kind is the Guide's short name in routes and labels.
const Kind = "guide"

// Types are the connector types a Guide's agent reads, in the order of the
// instructions; knowledge is required (spec 16 §3.1, §4).
var Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorKnowledge, v1alpha1.ConnectorCluster, v1alpha1.ConnectorMap, v1alpha1.ConnectorHistory}

var sources = map[v1alpha1.ConnectorType]string{
	v1alpha1.ConnectorKnowledge: "The team's knowledge: runbooks and documentation, each record with its id.",
	v1alpha1.ConnectorCluster:   "The clusters' state: the Kubernetes objects of your ground, read-only.",
	v1alpha1.ConnectorMap:       "The Map of the ground: the entries, their relations and what depends on what.",
	v1alpha1.ConnectorHistory:   "TakeCare's history: the investigations and reviews of the ground.",
}

// Skill is the Guide's A2A skill on its engine agent (ADR 0009); the
// Rope's card, with one skill per behavior, is the endpoint's
// (internal/rope).
var Skill = engine.Skill{
	ID:          "answer",
	Description: "Answer a team's question on its infrastructure from what the tools read, with the sources, or guide it through a runbook's steps; read-only, never acts.",
	Tags:        []string{"sre", "upskilling", "read-only"},
}

// description is the engine agent's description. kagent 0.10.6's ADK
// runtime writes it into the system instruction, so it reaches the model
// and is a part of the instruction set.
const description = "TakeCare Guide: answers the teams' questions on their infrastructure and guides them through their runbooks, read-only."

// AgentName names the engine's agent of a Guide.
func AgentName(g *v1alpha1.TakeCareGuide) string { return v1alpha1.GuideAgentPrefix + g.Name }

// Agent is what the engine runs for a Guide.
type Agent struct {
	Guide *v1alpha1.TakeCareGuide
	// Level is the level the Guide works at (Expert works as Practitioner).
	Level           v1alpha1.Level
	EngineNamespace string
	// Model names the engine's model configuration.
	Model string
	// Tools are the connectors given to the agent, with their allow-lists.
	Tools []engine.ToolServer
	// Types are the types of those connectors, for the instructions.
	Types map[v1alpha1.ConnectorType]bool
	// BlindSpots are the coverage's sentences (ADR 0014).
	BlindSpots     []string
	CaptureContent bool
}

// Instructions renders the Guide's system message.
func (a Agent) Instructions() (string, error) {
	var lines []string
	for _, t := range Types {
		if a.Types[t] {
			lines = append(lines, sources[t])
		}
	}
	rope := a.Guide.Spec.Rope
	var out bytes.Buffer
	if err := instructions.Execute(&out, map[string]any{
		"Sources": lines, "Scope": roleagent.ScopeSentences(a.Guide.Spec.Scope), "BlindSpots": a.BlindSpots,
		"Practitioner": a.Level != v1alpha1.LevelApprentice,
		"LeadClimber":  len(rope.Callers) > 0, "Full": len(rope.People) > 0,
	}); err != nil {
		return "", fmt.Errorf("render the Guide's instructions: %w", err)
	}
	return out.String(), nil
}

// Render returns the engine's view of the Guide: its instructions, its
// model, one tool server per connector with its read allow-list, and no
// A2A tool or sub-agent (depth 1, spec 16 §5.5).
func (a Agent) Render() (engine.Agent, error) {
	text, err := a.Instructions()
	if err != nil {
		return engine.Agent{}, err
	}
	return engine.Agent{
		Name:           AgentName(a.Guide),
		Namespace:      a.EngineNamespace,
		Description:    description,
		Instructions:   text,
		Model:          a.Model,
		Tools:          a.Tools,
		Skill:          Skill,
		CaptureContent: a.CaptureContent,
		Labels:         OwnerLabels(a.Guide),
	}, nil
}

// OwnerLabels mark the Guide's objects in the engine namespace, which
// cannot carry an owner reference to it.
func OwnerLabels(g *v1alpha1.TakeCareGuide) map[string]string {
	return map[string]string{
		"app.kubernetes.io/part-of":    "takecare",
		v1alpha1.LabelRole:             Kind,
		"takecare.agaetis.fr/owner-ns": g.Namespace,
		"takecare.agaetis.fr/owner":    g.Name,
	}
}
