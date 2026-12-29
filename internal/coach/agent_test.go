// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/golden"
)

const (
	operatorNS = "takecare-system"
	engineNS   = "kagent"
	gw         = "http://gw/mcp/takecare-system/coach.coach/"
)

var demoScope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"demo-apps"}, Entities: []v1alpha1.EntityKey{"compute/checkout-api"}}

// demoCoach is a Coach with the kubernetes connector, the Map and the
// change log.
func demoCoach(level v1alpha1.Level) Agent {
	c := &v1alpha1.TakeCareCoach{Name: Kind, Namespace: operatorNS}
	c.Spec.Level = level
	c.Spec.Scope = demoScope
	return Agent{
		Coach: c, EngineNamespace: engineNS, Model: "takecare-coach-coach",
		Tools: []engine.ToolServer{
			{Connector: "deployments", URL: gw + "deployments", Tools: []string{"list_deployments"}},
			{Connector: "kubernetes", URL: gw + "kubernetes", Tools: []string{"pods_list", "resources_get", "resources_list"}},
			{Connector: "map", URL: gw + "map", Tools: []string{"entry_get", "entries_list"}},
		},
		Types: map[v1alpha1.ConnectorType]bool{v1alpha1.ConnectorCluster: true, v1alpha1.ConnectorChanges: true, v1alpha1.ConnectorMap: true},
	}
}

// The rendered agent (spec 19 §9, golden): its name, skill, model, tool
// servers, labels and instructions. Every level renders the Apprentice's
// agent in 1.0.
func TestRenderGolden(t *testing.T) {
	var first []byte
	for _, level := range []v1alpha1.Level{v1alpha1.LevelApprentice, v1alpha1.LevelPractitioner, v1alpha1.LevelExpert} {
		a, err := demoCoach(level).Render()
		if err != nil {
			t.Fatal(err)
		}
		out, err := yaml.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = out
			golden.Assert(t, "agent-apprentice.yaml", out)
			continue
		}
		if string(out) != string(first) {
			t.Errorf("a %s Coach renders another agent than an Apprentice's:\n%s", level, out)
		}
	}
}

// The instructions name only the sources the agent is given, never a
// metrics tool, and the scope.
func TestInstructions(t *testing.T) {
	text, err := Instructions(v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"shop"}}, map[v1alpha1.ConnectorType]bool{v1alpha1.ConnectorCluster: true})
	if err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "instructions-cluster-only.md", []byte(text))
	for _, absent := range []string{"Map of the ground", "change log", "history", "runbooks"} {
		if strings.Contains(text, absent) {
			t.Errorf("the instructions name %q, a source the agent is not given", absent)
		}
	}
	if !strings.Contains(text, "You are given no metrics tool") {
		t.Error("the instructions do not say the agent has no metrics tool")
	}
}

// The labels name the Coach, so that its controller finds its objects in
// the engine namespace.
func TestOwnerLabels(t *testing.T) {
	a, err := demoCoach(v1alpha1.LevelApprentice).Render()
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "takecare-coach-coach" || a.Labels[v1alpha1.LabelRole] != Kind || a.Labels["takecare.agaetis.fr/owner"] != Kind || a.Labels["takecare.agaetis.fr/owner-ns"] != operatorNS {
		t.Errorf("name %s, labels %v", a.Name, a.Labels)
	}
}

// Every source and the instructions are parts of the instruction set.
func TestInstructionSet(t *testing.T) {
	parts := InstructionSet()
	names := map[string]bool{}
	for _, p := range parts {
		if names[p.Name] {
			t.Errorf("part %s twice", p.Name)
		}
		names[p.Name] = true
	}
	for _, s := range sources {
		if !names["internal/coach/agent.go#sources."+string(s.t)] {
			t.Errorf("the source %s is not a part", s.t)
		}
	}
	for _, want := range []string{"internal/coach/instructions.md", "internal/coach/agent.go#description", "internal/coach/message.tmpl",
		"internal/coach/message.go#statement", "internal/coach/message.go#titles", "internal/coach/answer.schema.json"} {
		if !names[want] {
			t.Errorf("%s is not a part", want)
		}
	}
}
