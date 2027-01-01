// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kine

import (
	"context"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// refusedModel is an engine whose agent is Ready and whose model
// configuration's write the operator's own admission policies refuse.
type refusedModel struct {
	engine.Agents
	engine.Models
}

func (refusedModel) RenderedHash(context.Context, engine.Agent) (string, error) { return "held", nil }
func (refusedModel) Hash(engine.Agent) string                                   { return "held" }
func (refusedModel) EnsureModel(context.Context, engine.Model) error            { return nil }
func (refusedModel) AgentReadiness(context.Context, string, string) (engine.Readiness, error) {
	return engine.Readiness{Ready: true}, nil
}
func (refusedModel) ModelReadiness(context.Context, string, string) (engine.Readiness, error) {
	return engine.Readiness{Reason: engine.ReasonObjectDrifted}, nil
}

// A Kiné whose agent is Ready looks again when its model configuration's
// write was refused: nothing wakes it soon once the policy admits it.
func TestModelRefusedLooksAgain(t *testing.T) {
	o := readyUnitKine(kineName)
	r := &Reconciler{Client: fakeAPI(t, o), OperatorNamespace: ns, EngineNamespace: engineNS, Engine: refusedModel{}, Models: refusedModel{}}
	st := &status{level: v1alpha1.LevelApprentice}
	p := gatewayPlatform()
	p.Spec.Models = []v1alpha1.ModelSpec{{Name: modelName, Model: "gpt-test"}}
	b := binding{routes: []routes.MCP{{Connector: connHist, Tools: []string{invList}}}}
	wait, err := r.renderAgent(context.Background(), o, p, routes.Role{Namespace: ns, Kind: Kind, Name: o.Name}, b, modelName, st)
	if err != nil {
		t.Fatal(err)
	}
	if !st.isTrue(v1alpha1.ConditionEngineReady) || wait <= 0 || wait > requeueNotReady {
		t.Errorf("EngineReady %t, looks again after %s; want the agent Ready and a wait of at most %s", st.isTrue(v1alpha1.ConditionEngineReady), wait, requeueNotReady)
	}
}
