// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package coach holds what is specific to the Coach's agent (spec 19 §9):
// its instructions, and how a TakeCareCoach becomes an agent for the
// engine. The engine never sees this package; this package never sees an
// engine type beyond the boundary's.
package coach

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

// Kind is the Coach's short name in routes and labels.
const Kind = "coach"

// Skill is the Coach's A2A skill (ADR 0009).
var Skill = engine.Skill{
	ID:          "review-peak-readiness",
	Description: "Review what gave at the last peaks of activity and what would give at the next one, workload by workload and layer by layer, from the collector's facts, read-only, with the changes that would close each finding.",
	Tags:        []string{"sre", "capacity", "read-only"},
}

// description is the engine agent's description. kagent 0.10.6's ADK
// runtime writes it into the system instruction, so it reaches the model
// and is a part of the instruction set.
const description = "TakeCare Coach: reviews, read-only, what will hold at the next peak of activity and orders the changes that would close each finding."

// AgentName names the engine's agent of a Coach. The engine namespace is
// shared, the Coach's name is unique in the operator namespace.
func AgentName(c *v1alpha1.TakeCareCoach) string { return v1alpha1.CoachAgentPrefix + c.Name }

// sources describes, per connector type given to the agent, what it can
// read. Order is the order of the instructions. The metrics connector is
// the collector's alone (spec 19 §9).
var sources = []struct {
	t    v1alpha1.ConnectorType
	text string
}{
	{v1alpha1.ConnectorCluster, "The clusters' objects: workloads, autoscalers, quotas, limit ranges, disruption budgets and nodes."},
	{v1alpha1.ConnectorMap, "The Map of the ground: the entries, their relations and what depends on what."},
	{v1alpha1.ConnectorChanges, "The change log: what was deployed or reconfigured since the last peak, and when."},
	{v1alpha1.ConnectorHistory, "TakeCare's history: the incidents and the Kiné's reviews, for context."},
	{v1alpha1.ConnectorKnowledge, "The team's knowledge: its peak runbooks."},
}

// Instructions renders the Coach's system message for its scope and the
// types of the connectors its agent is given.
func Instructions(scope v1alpha1.Scope, types map[v1alpha1.ConnectorType]bool) (string, error) {
	var lines []string
	for _, s := range sources {
		if types[s.t] {
			lines = append(lines, s.text)
		}
	}
	var out bytes.Buffer
	if err := instructions.Execute(&out, map[string]any{"Sources": lines, "Scope": roleagent.ScopeSentences(scope)}); err != nil {
		return "", fmt.Errorf("render the Coach's instructions: %w", err)
	}
	return out.String(), nil
}

// Agent is what the engine runs for a Coach.
type Agent struct {
	Coach *v1alpha1.TakeCareCoach
	// EngineNamespace receives the engine's objects.
	EngineNamespace string
	// Model names the engine's model configuration.
	Model string
	// Tools are the connectors given to the agent, with their allow-lists:
	// never the metrics connector, which the collector reads.
	Tools []engine.ToolServer
	// Types are the types of those connectors, for the instructions.
	Types map[v1alpha1.ConnectorType]bool
	// CaptureContent follows the platform (ADR 0006).
	CaptureContent bool
}

// Render returns the engine's view of the Coach. Every level works as
// Apprentice in 1.0 (spec 19 §2): the rendering takes no level.
func (a Agent) Render() (engine.Agent, error) {
	text, err := Instructions(a.Coach.Spec.Scope, a.Types)
	if err != nil {
		return engine.Agent{}, err
	}
	return engine.Agent{
		Name:           AgentName(a.Coach),
		Namespace:      a.EngineNamespace,
		Description:    description,
		Instructions:   text,
		Model:          a.Model,
		Tools:          a.Tools,
		Skill:          Skill,
		CaptureContent: a.CaptureContent,
		Labels:         OwnerLabels(a.Coach),
	}, nil
}

// OwnerLabels mark the Coach's objects in the engine namespace, which
// cannot carry an owner reference to it: its agent and its model
// configuration.
func OwnerLabels(c *v1alpha1.TakeCareCoach) map[string]string {
	return map[string]string{
		"app.kubernetes.io/part-of":    "takecare",
		v1alpha1.LabelRole:             Kind,
		"takecare.agaetis.fr/owner-ns": c.Namespace,
		"takecare.agaetis.fr/owner":    c.Name,
	}
}
