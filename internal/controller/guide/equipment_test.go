// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const guideAgent = "takecare-guide-platform"

// pin makes the Guide's two connectors each an add-on of its name with
// a pinned tool set.
func (f *fixture) pin(t *testing.T) {
	t.Helper()
	for _, name := range []string{connRunbook, connKube} {
		var c v1alpha1.TakeCareConnector
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &c); err != nil {
			t.Fatal(err)
		}
		c.Spec.MCP.Addon = c.Name
		c.Status.ToolsDigest = testenv.PinnedTools
		if err := f.c.Update(context.Background(), &c); err != nil {
			t.Fatal(err)
		}
	}
}

// equipmentList is the list for the Guide.
func equipmentList(enforcement v1alpha1.EquipmentEnforcement, instructions string, addons ...string) *v1alpha1.TakeCareEquipmentList {
	l := &v1alpha1.TakeCareEquipmentList{}
	l.Name = equipment.ListName
	l.Spec.Enforcement = enforcement
	for _, a := range addons {
		l.Spec.MCPServers = append(l.Spec.MCPServers, v1alpha1.EquipmentMCPServer{Name: a, Addon: a, ToolsDigests: []v1alpha1.EquipmentDigest{testenv.PinnedTools}})
	}
	l.Spec.Instructions = []v1alpha1.EquipmentInstructions{{Role: v1alpha1.EquipmentRoleGuide, Digests: []v1alpha1.EquipmentDigest{v1alpha1.EquipmentDigest(instructions)}}}
	return l
}

// drain returns the events recorded so far.
func (f *fixture) drain() []string {
	var out []string
	for {
		select {
		case e := <-f.rec.Events:
			out = append(out, e)
		default:
			return out
		}
	}
}

// Spec 18 §5.3, §7.1: under Enforce, the Guide's unlisted knowledge
// connector gives the agent no tool and no route, and Equipped and one
// event say why; the instructions not listed hold the agent as last
// rendered (its turns then fail with the not-ready phrase), and listing
// the digest renders it again.
func TestEquipmentEnforce(t *testing.T) {
	f := start(t, guideFixture())
	f.pin(t)
	g := f.reconcile(t)
	if c := cond(g, v1alpha1.ConditionEquipped); c.Status != metav1.ConditionTrue || c.Message != equipment.MessageNoList {
		t.Errorf("without a list: %+v", c)
	}
	if n := len(f.eng.agents[guideAgent].Tools); n != 2 {
		t.Fatalf("without a list the agent has %d tool servers", n)
	}
	f.drain()

	l := equipmentList(v1alpha1.EnforcementEnforce, instructions(), connKube)
	if err := f.c.Create(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	g = f.reconcile(t)
	a := f.eng.agents[guideAgent]
	if len(a.Tools) != 1 || a.Tools[0].Connector != connKube {
		t.Errorf("the agent's tool servers: %+v", a.Tools)
	}
	policy := &unstructured.Unstructured{}
	policy.SetGroupVersionKind(routes.PolicyGVK)
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: routes.MCPPolicyName(roleOf(g), connRunbook)}, policy); !apierrors.IsNotFound(err) {
		t.Errorf("the route's policy to the unlisted connector: %v", err)
	}
	if c := cond(g, v1alpha1.ConditionEquipped); c.Status != metav1.ConditionFalse || c.Reason != v1alpha1.ReasonEquipmentRefused || c.Message != "mcpServer runbooks: NotListed" {
		t.Errorf("Equipped: %+v", c)
	}
	if c := cond(g, v1alpha1.ConditionConnectorsReady); c.Reason != ReasonKnowledgeMissing {
		t.Errorf("without its knowledge connector, ConnectorsReady: %+v", c)
	}
	if e := f.drain(); len(e) != 1 || !strings.HasPrefix(e[0], "Warning EquipmentRefused ") {
		t.Errorf("events: %v", e)
	}
	f.reconcile(t)
	if e := f.drain(); len(e) != 0 {
		t.Errorf("a second reconcile says it again: %v", e)
	}

	// Instructions not listed: EngineReady False, the agent left as it is.
	l.Spec.MCPServers = equipmentList("", "", connKube, connRunbook).Spec.MCPServers
	l.Spec.Instructions[0].Digests = []v1alpha1.EquipmentDigest{testenv.OtherSet}
	if err := f.c.Update(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	g = f.reconcile(t)
	if c := cond(g, v1alpha1.ConditionEngineReady); c.Status != metav1.ConditionFalse || c.Reason != v1alpha1.ReasonInstructionsNotListed || !strings.Contains(c.Message, "needs "+instructions()) {
		t.Errorf("EngineReady: %+v", c)
	}
	if c := cond(g, v1alpha1.ConditionReady); c.Status != metav1.ConditionFalse {
		t.Errorf("Ready: %+v", c)
	}
	if len(f.eng.agents[guideAgent].Tools) != 1 || len(f.eng.deleted) != 0 {
		t.Errorf("the agent last rendered is not left as it is: %+v, deleted %v", f.eng.agents[guideAgent].Tools, f.eng.deleted)
	}
	if e := f.drain(); len(e) != 1 || !strings.Contains(e[0], "instructions: InstructionsNotListed") {
		t.Errorf("events: %v", e)
	}

	l.Spec.Instructions[0].Digests = []v1alpha1.EquipmentDigest{v1alpha1.EquipmentDigest(instructions())}
	if err := f.c.Update(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	g = f.reconcile(t)
	if c := cond(g, v1alpha1.ConditionEngineReady); c.Status != metav1.ConditionTrue {
		t.Errorf("listed again, EngineReady: %+v", c)
	}
	if n := len(f.eng.agents[guideAgent].Tools); n != 2 {
		t.Errorf("listed again, the agent has %d tool servers", n)
	}
	if e := f.drain(); len(e) != 1 || !strings.HasPrefix(e[0], "Normal EquipmentAccepted ") {
		t.Errorf("events: %v", e)
	}
}
