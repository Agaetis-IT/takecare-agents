// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/golden"
)

const gw = "http://gw/mcp/takecare-system/guide.platform/"

const (
	noQuestionBack = "never ask a question back"
	oneStep        = "Walk a runbook one step at a time"
	stepsInOrder   = "give its steps in their order"
	personSection  = "A person's conversation"
)

// platform is spec 16 §3.1's Guide at a level, both modes.
func platform(level v1alpha1.Level, callers, people []string) Agent {
	g := &v1alpha1.TakeCareGuide{Name: "platform", Namespace: "takecare-system"}
	g.Spec.Level = level
	g.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"shop", "payments"}, Entities: []v1alpha1.EntityKey{"service/billing-api"}}
	g.Spec.Rope.Callers, g.Spec.Rope.People = callers, people
	return Agent{
		Guide: g, Level: level, EngineNamespace: "kagent", Model: "takecare-guide-platform",
		Tools: []engine.ToolServer{
			{Connector: "kubernetes", URL: gw + "kubernetes", Tools: []string{"get_resource", "list_resources"}},
			{Connector: "runbooks", URL: gw + "runbooks", Tools: []string{"search_runbooks"}},
		},
		Types:      map[v1alpha1.ConnectorType]bool{v1alpha1.ConnectorKnowledge: true, v1alpha1.ConnectorCluster: true},
		BlindSpots: []string{"namespace payments: no bound cluster connector declares it"},
	}
}

var (
	assistants = []string{"team-shop-assistant"}
	persons    = []string{"alice"}
)

// The rendered agent per level and mode (spec 16 §14, golden).
func TestRenderGolden(t *testing.T) {
	for _, tc := range []struct {
		golden          string
		level           v1alpha1.Level
		callers, people []string
	}{
		{"agent-apprentice-both.yaml", v1alpha1.LevelApprentice, assistants, persons},
		{"agent-practitioner-lead-climber.yaml", v1alpha1.LevelPractitioner, assistants, nil},
		{"agent-practitioner-full.yaml", v1alpha1.LevelPractitioner, nil, persons},
	} {
		t.Run(tc.golden, func(t *testing.T) {
			a, err := platform(tc.level, tc.callers, tc.people).Render()
			if err != nil {
				t.Fatal(err)
			}
			out, err := yaml.Marshal(a)
			if err != nil {
				t.Fatal(err)
			}
			golden.Assert(t, tc.golden, out)
		})
	}
}

// The levels' and modes' contract (spec 16 §4, §10): every Guide answers
// from its tools, says what it cannot see and refuses to act; a lead
// climber's answer asks nothing back; a Practitioner gives a runbook's
// steps, one at a time in a person's conversation.
func TestInstructionsContract(t *testing.T) {
	common := []string{"you cite what you read", "never claim to have acted", "say who can", "says what you cannot see", "namespace payments: no bound cluster connector declares it"}
	for _, tc := range []struct {
		name            string
		level           v1alpha1.Level
		callers, people []string
		must, mustNot   []string
	}{
		{"apprentice lead climber", v1alpha1.LevelApprentice, assistants, nil, []string{noQuestionBack, "You do not walk runbooks"}, []string{stepsInOrder, oneStep, personSection}},
		{"practitioner lead climber", v1alpha1.LevelPractitioner, assistants, nil, []string{noQuestionBack, stepsInOrder}, []string{oneStep, personSection}},
		{"practitioner full", v1alpha1.LevelPractitioner, nil, persons, []string{oneStep, stepsInOrder}, []string{noQuestionBack}},
		{"apprentice full", v1alpha1.LevelApprentice, nil, persons, []string{personSection}, []string{oneStep, noQuestionBack}},
		// Expert works as Practitioner: the controller passes the
		// effective level, so Expert's text is never asked for.
		{"expert passed as is", v1alpha1.LevelExpert, assistants, persons, []string{stepsInOrder, oneStep, noQuestionBack}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := platform(tc.level, tc.callers, tc.people).Instructions()
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range append(slices.Clone(common), tc.must...) {
				if !strings.Contains(got, s) {
					t.Errorf("the instructions miss %q", s)
				}
			}
			for _, s := range tc.mustNot {
				if strings.Contains(got, s) {
					t.Errorf("the instructions hold %q", s)
				}
			}
			if strings.Contains(got, "{{") || strings.Contains(got, "SPDX") {
				t.Error("the template's syntax or header leaked into the instructions")
			}
		})
	}
}

// Only the types the agent is given are described, in the order of Types.
func TestInstructionsSources(t *testing.T) {
	a := platform(v1alpha1.LevelApprentice, assistants, nil)
	a.Types = map[v1alpha1.ConnectorType]bool{v1alpha1.ConnectorKnowledge: true, v1alpha1.ConnectorHistory: true}
	a.BlindSpots = nil
	got, err := a.Instructions()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, sources[v1alpha1.ConnectorHistory]) || strings.Contains(got, sources[v1alpha1.ConnectorCluster]) {
		t.Errorf("the sources follow the types given: %s", got)
	}
	if strings.Index(got, sources[v1alpha1.ConnectorKnowledge]) > strings.Index(got, sources[v1alpha1.ConnectorHistory]) {
		t.Error("the sources are not in the order of Types")
	}
	if strings.Contains(got, "What you cannot see on it") {
		t.Error("a Guide without blind spots is told it has some")
	}
}

// The engine's view holds the tool servers given and nothing else: no A2A
// tool, no sub-agent (spec 16 §5.5); its labels name the Guide.
func TestRenderDepthOne(t *testing.T) {
	a := platform(v1alpha1.LevelPractitioner, assistants, persons)
	got, err := a.Render()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(got.Tools, a.Tools, func(x, y engine.ToolServer) bool {
		return x.Connector == y.Connector && slices.Equal(x.Tools, y.Tools)
	}) {
		t.Errorf("tools %v, want exactly %v", got.Tools, a.Tools)
	}
	if got.Name != "takecare-guide-platform" || got.Labels["takecare.agaetis.fr/owner"] != "platform" || got.Labels[v1alpha1.LabelRole] != Kind {
		t.Errorf("name %s, labels %v", got.Name, got.Labels)
	}
}
