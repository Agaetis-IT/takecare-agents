// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// rounds bounds the reconciles a test runs after a refusal's cause is
// gone: the render must land within them.
const rounds = 8

// keyObserved is the status field of the generation kagent reconciled.
const keyObserved = "observedGeneration"

// ownForbidden is a refusal by one of the operator's own admission
// policies, as the API server words it.
func ownForbidden(resource, name, policy string) error {
	return apierrors.NewForbidden(schema.GroupResource{Group: kagentGroup, Resource: resource}, name,
		errors.New("ValidatingAdmissionPolicy '"+policy+"' with binding '"+policy+"' denied request"))
}

// refusing wraps base: refuse says whether the operator's apply of obj is
// refused by its own policies. Every apply is recorded in rec.
func refusing(base client.WithWatch, rec *recorder, refuse func(ctx context.Context, obj client.Object) error) client.WithWatch {
	return interceptor.NewClient(rec.client(base), interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if err := refuse(ctx, obj); err != nil {
				_ = rec.record(verbApply, obj) // the refused try is a write too
				return err
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})
}

// kagentSettles plays kagent: the Agent, if any, is accepted and Ready at
// its current generation.
func kagentSettles(ctx context.Context, t *testing.T, c client.Client, name string) {
	t.Helper()
	agent := &unstructured.Unstructured{}
	agent.SetGroupVersionKind(agentGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: engineNS, Name: name}, agent); err != nil {
		if apierrors.IsNotFound(err) {
			return
		}
		t.Fatal(err)
	}
	agent.Object["status"] = map[string]any{
		keyObserved: agent.GetGeneration(),
		statusConditions: []any{
			kagentCondition(conditionAccepted, "True", "Accepted", ""),
			kagentCondition("Ready", "True", "Ready", ""),
		},
	}
	if err := c.Status().Update(ctx, agent); err != nil {
		t.Fatal(err)
	}
}

// storedHash is the render-hash the stored Agent carries, "" without one.
func storedHash(ctx context.Context, t *testing.T, c client.Client, name string) string {
	t.Helper()
	agent := &unstructured.Unstructured{}
	agent.SetGroupVersionKind(agentGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: engineNS, Name: name}, agent); err != nil {
		if apierrors.IsNotFound(err) {
			return ""
		}
		t.Fatal(err)
	}
	return agent.GetAnnotations()[hashAnnotation]
}

// round is one reconcile of a role: its render applied, kagent settling,
// the role's readiness read. Ready is never reported on a render the
// stored Agent does not carry.
func round(ctx context.Context, t *testing.T, base client.Client, g *Agents, desired engine.Agent) engine.Readiness {
	t.Helper()
	if err := roleagent.Apply(ctx, g, noModels{}, desired, engine.Model{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	kagentSettles(ctx, t, base, desired.Name)
	r, err := g.AgentReadiness(ctx, engineNS, desired.Name)
	if err != nil {
		t.Fatal(err)
	}
	if held := storedHash(ctx, t, base, desired.Name); r.Ready && held != g.Hash(desired) {
		t.Errorf("Ready reported on the render %q, the desired one is %q", held, g.Hash(desired))
	}
	return r
}

// A write the operator's own policies refused is tried again once its
// cause is gone, whatever the object and whether the render is new or
// held: the role lands on it within a bounded number of reconciles.
// Before, a refused RemoteMCPServer
// or Agent was never written again: the render was taken as held, the
// role stayed EngineObjectDrifted until a restart.
func TestRefusalLiftedSelfHeals(t *testing.T) {
	base := watchClient(t)
	ctx := context.Background()
	const squat = "example.invalid/hold"
	// The first tool server of the render, replaced by another writer's.
	serverOccupy := func(t *testing.T, b engine.Agent) {
		s := remoteMCPServer(b, b.Tools[0], map[string]string{agentLabel: b.Name, squat: "x"})
		if err := base.Delete(ctx, s.DeepCopy()); client.IgnoreNotFound(err) != nil {
			t.Fatal(err)
		}
		s.Object["spec"].(map[string]any)["url"] = "http://elsewhere.invalid/mcp"
		if err := base.Patch(ctx, s, client.Apply, client.FieldOwner("someone-else")); err != nil { //nolint:staticcheck // another writer's apply
			t.Fatal(err)
		}
	}
	serverLift := func(t *testing.T, b engine.Agent) {
		if err := base.Delete(ctx, remoteMCPServer(b, b.Tools[0], agentLabels(b))); err != nil {
			t.Fatal(err)
		}
	}
	serverRefused := func(ctx context.Context, b engine.Agent, obj client.Object) bool {
		if obj.GetName() != serverOf(t, b, 0) {
			return false
		}
		live := &unstructured.Unstructured{}
		live.SetGroupVersionKind(remoteMCPServerGVK)
		return base.Get(ctx, client.ObjectKeyFromObject(obj), live) == nil && live.GetLabels()[squat] != ""
	}
	serverObject := func(t *testing.T, b engine.Agent) string {
		return "RemoteMCPServer " + engineNS + "/" + serverOf(t, b, 0)
	}
	cases := []struct {
		name string
		// held: the render the engine already holds, not a new one.
		held bool
		// occupy puts the cause of the refusal in place, lift removes it;
		// refused says whether the operator's apply of obj meets it.
		occupy, lift func(t *testing.T, b engine.Agent)
		refused      func(ctx context.Context, b engine.Agent, obj client.Object) bool
		object       func(t *testing.T, b engine.Agent) string
	}{
		{
			name:   "a RemoteMCPServer refused, then removed",
			occupy: serverOccupy, lift: serverLift, refused: serverRefused, object: serverObject,
		},
		{
			name: "a RemoteMCPServer of the held render refused, then removed", held: true,
			occupy: serverOccupy, lift: serverLift, refused: serverRefused, object: serverObject,
		},
		{
			name: "an Agent refused, then its cause removed",
			occupy: func(t *testing.T, b engine.Agent) {
				someone(ctx, t, base, agentGVK, b.Name, `{"metadata":{"finalizers":["`+squat+`"]}}`)
			},
			lift: func(t *testing.T, b engine.Agent) {
				someone(ctx, t, base, agentGVK, b.Name, `{"metadata":{"finalizers":null}}`)
			},
			refused: func(ctx context.Context, b engine.Agent, obj client.Object) bool {
				if obj.GetObjectKind().GroupVersionKind().Kind != agentGVK.Kind {
					return false
				}
				live := &unstructured.Unstructured{}
				live.SetGroupVersionKind(agentGVK)
				return base.Get(ctx, client.ObjectKeyFromObject(obj), live) == nil && slices.Contains(live.GetFinalizers(), squat)
			},
			object: func(*testing.T, engine.Agent) string { return "Agent " + engineNS + "/" },
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := sampleAgent()
			a.Name = fmt.Sprintf("takecare-doc-lift%d", i)
			if err := (&Agents{Client: base}).EnsureAgent(ctx, a); err != nil {
				t.Fatal(err)
			}
			kagentSettles(ctx, t, base, a.Name)
			b := changed()
			if tc.held {
				b = sampleAgent()
			}
			b.Name = a.Name
			rec := &recorder{failAt: -1}
			g := &Agents{Client: refusing(base, rec, func(ctx context.Context, obj client.Object) error {
				if tc.refused(ctx, b, obj) {
					return ownForbidden("objects", obj.GetName(), "takecare-operator-mcp-servers")
				}
				return nil
			})}
			tc.occupy(t, b)
			for range 3 {
				if r := round(ctx, t, base, g, b); r.Reason != engine.ReasonObjectDrifted || !strings.Contains(r.Message, tc.object(t, b)) {
					t.Fatalf("while refused: readiness %+v; want %s naming %s", r, engine.ReasonObjectDrifted, tc.object(t, b))
				}
			}
			tc.lift(t, b)
			healed := 0
			for n := 1; n <= rounds && healed == 0; n++ {
				if r := round(ctx, t, base, g, b); r.Ready {
					healed = n
				}
			}
			if healed == 0 {
				r, _ := g.AgentReadiness(ctx, engineNS, b.Name)
				t.Fatalf("after %d reconciles the cause gone: readiness %+v, stored render %q, want Ready on %q",
					rounds, r, storedHash(ctx, t, base, b.Name), g.Hash(b))
			}
			if h, err := g.RenderedHash(ctx, b); err != nil || h != g.Hash(b) {
				t.Errorf("healed: render %q, %v; want %q", h, err, g.Hash(b))
			}
			assertNamedExist(ctx, t, base, b.Name, "healed")
		})
	}
}

// A refusal that stays is tried again once per reconcile, never more: the
// refused object's applies are at most one per reconcile, the objects
// before it are applied as often (each one unchanged), the Agent is never
// written over it, and the role stays EngineObjectDrifted naming it. The
// engine records no event: a role's controller says only a change of its
// EngineReady, and the reason stays the same.
func TestRefusalThatStaysIsBounded(t *testing.T) {
	base := watchClient(t)
	ctx := context.Background()
	a := sampleAgent()
	if err := (&Agents{Client: base}).EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	b := changed()
	rec := &recorder{failAt: -1}
	g := &Agents{Client: refusing(base, rec, func(_ context.Context, obj client.Object) error {
		if obj.GetName() == serverOf(t, b, 0) {
			return ownForbidden("remotemcpservers", obj.GetName(), "takecare-operator-mcp-servers")
		}
		return nil
	})}
	for range rounds {
		r := round(ctx, t, base, g, b)
		if r.Reason != engine.ReasonObjectDrifted || !strings.Contains(r.Message, serverOf(t, b, 0)) {
			t.Fatalf("readiness %+v; want %s naming the refused server", r, engine.ReasonObjectDrifted)
		}
	}
	refused, agents := 0, agentWrites(rec.writes)
	for _, w := range rec.writes {
		if w.name == serverOf(t, b, 0) {
			refused++
		}
	}
	if refused == 0 || refused > rounds {
		t.Errorf("the refused server applied %d times over %d reconciles, want 1 to %d", refused, rounds, rounds)
	}
	if agents != 0 {
		t.Errorf("the Agent written %d times over a refused server: %v", agents, rec.writes)
	}
	if len(rec.writes) > rounds*(len(b.Tools)+2) {
		t.Errorf("%d writes over %d reconciles: %v", len(rec.writes), rounds, rec.writes)
	}
	if h := storedHash(ctx, t, base, a.Name); h != g.Hash(a) {
		t.Errorf("the stored render moved to %q while refused", h)
	}
}

// A refused ConfigMap at a render change: while refused, the role is
// EngineObjectDrifted; once lifted, the render lands, and at no reconcile
// is Ready reported on the old render. Before, the lifted refusal was
// cleared on the held path (EnsureInstructions) and the old Agent, Ready,
// was reported Ready for one reconcile.
func TestConfigMapRefusalLiftedNeverReadyOnTheOldRender(t *testing.T) {
	base := watchClient(t)
	ctx := context.Background()
	a := sampleAgent()
	if err := (&Agents{Client: base}).EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	kagentSettles(ctx, t, base, a.Name)
	b := changed()
	refuse := true
	g := &Agents{Client: refusing(base, &recorder{failAt: -1}, func(_ context.Context, obj client.Object) error {
		if refuse && obj.GetName() == instructionsName(b.Name) {
			return ownForbidden("configmaps", obj.GetName(), "takecare-operator-configmaps")
		}
		return nil
	})}
	for range 2 {
		if r := round(ctx, t, base, g, b); r.Reason != engine.ReasonObjectDrifted || !strings.Contains(r.Message, "ConfigMap "+engineNS+"/"+instructionsName(b.Name)) {
			t.Fatalf("while refused: readiness %+v", r)
		}
	}
	refuse = false
	healed := false
	for range rounds { // round fails a Ready on the old render
		healed = round(ctx, t, base, g, b).Ready
	}
	if !healed || storedHash(ctx, t, base, b.Name) != g.Hash(b) {
		t.Errorf("lifted: ready %t, stored render %q; want Ready on %q", healed, storedHash(ctx, t, base, b.Name), g.Hash(b))
	}
}

// A new agent (no Agent yet) whose ConfigMap is refused is
// EngineObjectDrifted naming the ConfigMap, also through the Bib's own
// reading of the render (roleagent.CurrentReady), never AgentMissing; its
// writes stay bounded, one try per reconcile. Before, that reading found
// no Agent and forgot the refusal.
func TestRefusedNewAgentIsDrifted(t *testing.T) {
	base := watchClient(t)
	ctx := context.Background()
	a := sampleAgent()
	a.Name = "takecare-doc-new"
	rec := &recorder{failAt: -1}
	g := &Agents{Client: refusing(base, rec, func(_ context.Context, obj client.Object) error {
		if obj.GetName() == instructionsName(a.Name) {
			return ownForbidden("configmaps", obj.GetName(), "takecare-operator-configmaps")
		}
		return nil
	})}
	want := "ConfigMap " + engineNS + "/" + instructionsName(a.Name)
	for range rounds {
		if err := roleagent.Apply(ctx, g, noModels{}, a, engine.Model{}); err != nil {
			t.Fatal(err)
		}
		if ready, err := roleagent.CurrentReady(ctx, g, a); err != nil || ready {
			t.Fatalf("the Bib's reading: %t, %v", ready, err)
		}
		r, err := g.AgentReadiness(ctx, engineNS, a.Name)
		if err != nil || r.Reason != engine.ReasonObjectDrifted || !strings.Contains(r.Message, want) {
			t.Fatalf("readiness %+v, %v; want %s naming %s", r, err, engine.ReasonObjectDrifted, want)
		}
	}
	if n := len(rec.writes); n > rounds*(len(a.Tools)+1) {
		t.Errorf("%d writes over %d reconciles, want at most %d: %v", n, rounds, rounds*(len(a.Tools)+1), rec.writes)
	}
	if agentWrites(rec.writes) != 0 {
		t.Errorf("the Agent written over a refused ConfigMap: %v", rec.writes)
	}
}

// A ModelConfig refused by the operator's own policies is no error: the
// model's readiness is EngineObjectDrifted naming it, the next apply tries
// again, and the refusal lifted, the readiness goes back to kagent's. An
// RBAC refusal stays an error.
func TestModelRefusalIsDrift(t *testing.T) {
	base := watchClient(t)
	ctx := context.Background()
	var refuse error
	m := &Models{Client: interceptor.NewClient(base, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if refuse != nil {
				return refuse
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})}
	model := engine.Model{
		Name: testModel, Namespace: engineNS, Model: "example/model", GatewayURL: "http://gw.invalid/v1",
		DummyKeySecret: "example-dummy", DummyKeyField: "field",
	}
	refuse = ownForbidden("modelconfigs", testModel, "takecare-operator-model-configs")
	for range 2 {
		if err := m.EnsureModel(ctx, model); err != nil {
			t.Fatalf("a refused ModelConfig: %v, want no error", err)
		}
	}
	r, err := m.ModelReadiness(ctx, engineNS, testModel)
	if err != nil || r.Reason != engine.ReasonObjectDrifted || !strings.Contains(r.Message, "ModelConfig "+engineNS+"/"+testModel+" ") {
		t.Errorf("readiness %+v, %v; want %s naming the ModelConfig", r, err, engine.ReasonObjectDrifted)
	}
	refuse = nil
	if err := m.EnsureModel(ctx, model); err != nil {
		t.Fatal(err)
	}
	if r, err := m.ModelReadiness(ctx, engineNS, testModel); err != nil || r.Reason == engine.ReasonObjectDrifted {
		t.Errorf("lifted: readiness %+v, %v", r, err)
	}
	refuse = apierrors.NewForbidden(schema.GroupResource{Group: kagentGroup, Resource: "modelconfigs"}, testModel,
		errors.New(`User "system:serviceaccount:takecare-system:takecare-operator" cannot patch resource "modelconfigs"`))
	if err := m.EnsureModel(ctx, model); !apierrors.IsForbidden(err) {
		t.Errorf("an RBAC refusal: %v, want it returned", err)
	}
}
