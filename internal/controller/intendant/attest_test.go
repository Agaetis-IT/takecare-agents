// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const (
	attestNS         = "takecare-system"
	attestEngine     = "kagent"
	attestImage      = "cr.agentgateway.dev/agentgateway:v1.7.0@sha256:0000000000000000000000000000000000000000000000000000000000000001"
	attestAgent      = "takecare-mecano-m"
	attestModelRoute = "role-mecano-1-m-model-7-default"
	attestMCPRoute   = "role-mecano-1-m-mcp-7-cluster"
	attestA2ARoute   = "role-mecano-1-m-a2a"
	attestGW         = "agentgateway-proxy"
)

var (
	attestKeys     = bib.Keys{Issuer: "https://kubernetes.default.svc.cluster.local", JWKS: `{"keys":[]}`}
	attestOperator = bib.Subject(attestNS, "takecare-operator")
	attestSubject  = bib.Subject(attestEngine, attestAgent)
)

// The object keys the fixtures below set.
const keySpec, keyName, kindAgent = "spec", "name", "Agent"

func ownAgentObj(sidecar bool) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{keySpec: map[string]any{"declarative": map[string]any{"deployment": map[string]any{}}}}}
	u.SetGroupVersionKind((&kagent0103.Agents{}).AgentTypes()[0])
	u.SetNamespace(attestEngine)
	u.SetName(attestAgent)
	u.SetLabels(map[string]string{v1alpha1.LabelRole: "mecano", ownerLabel: "m", ownerNSLabel: attestNS})
	if sidecar {
		_ = unstructured.SetNestedSlice(u.Object, []any{map[string]any{keyName: bib.SidecarName, "image": attestImage}}, keySpec, "declarative", "deployment", "extraContainers")
	}
	return u
}

func roleRouteObj(name, backend string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{keySpec: map[string]any{"rules": []any{map[string]any{
		"backendRefs": []any{map[string]any{keyName: backend}},
	}}}}}
	u.SetGroupVersionKind(routes.HTTPRouteGVK)
	u.SetNamespace(attestNS)
	u.SetName(name)
	u.SetLabels(map[string]string{routes.RoleLabel: "mecano.m"})
	return u
}

// policyStatus is a policy's status at generation 1: one ancestor whose
// Accepted condition has the status given.
func policyStatus(status string) map[string]any {
	cond := condition("Accepted", status)
	cond[keyObserved] = int64(1)
	return map[string]any{"ancestors": []any{map[string]any{keyConditions: []any{cond}}}}
}

// bibPolicy is a route's Bib policy as the role declares it, accepted.
func bibPolicy(route, issuer string, subjects ...string) *unstructured.Unstructured {
	u := bib.AgentPolicy(attestNS, route, bib.Keys{Issuer: issuer, JWKS: attestKeys.JWKS}, subjects)
	u.SetGeneration(1)
	u.Object[keyStatus] = policyStatus(condTrue)
	return u
}

func otherPolicy(name, kind, target string, traffic map[string]any, override bool) *unstructured.Unstructured {
	spec := map[string]any{
		"targetRefs": []any{map[string]any{"kind": kind, keyName: target}},
		"traffic":    traffic,
	}
	if override {
		spec["strategy"] = map[string]any{"inheritance": "Override"}
	}
	u := &unstructured.Unstructured{Object: map[string]any{keySpec: spec}}
	u.SetGroupVersionKind(bib.PolicyGVK)
	u.SetNamespace(attestNS)
	u.SetName(name)
	return u
}

func mecanoWith(reason string) *v1alpha1.TakeCareMecano {
	m := &v1alpha1.TakeCareMecano{Name: "m", Namespace: attestNS}
	m.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionEngineReady, Status: metav1.ConditionTrue, Reason: reason, LastTransitionTime: metav1.Now()}}
	return m
}

func attestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	for _, gvk := range []schema.GroupVersionKind{(&kagent0103.Agents{}).AgentTypes()[0], routes.HTTPRouteGVK, bib.PolicyGVK} {
		s.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
		s.AddKnownTypeWithName(gvk.GroupVersion().WithKind(gvk.Kind+"List"), &unstructured.UnstructuredList{})
	}
	return s
}

// The attestation (spec 16 §17.1, ADR 0030, decision 6): each state and
// each drift reason, from the cache only.
func TestAttest(t *testing.T) {
	allow := map[string]any{"authorization": map[string]any{"action": "Allow", "policy": map[string]any{"matchExpressions": []any{"true"}}}}
	jwt := map[string]any{"jwtAuthentication": map[string]any{"providers": []any{map[string]any{"issuer": "https://other"}}}}
	inForce := func() []client.Object {
		return []client.Object{
			ownAgentObj(true), roleRouteObj(attestModelRoute, "model-default"), roleRouteObj(attestMCPRoute, "mcp-cluster"), roleRouteObj(attestA2ARoute, "kagent"),
			bibPolicy(attestModelRoute, attestKeys.Issuer, attestSubject),
			bibPolicy(attestMCPRoute, attestKeys.Issuer, attestSubject, attestOperator),
			bibPolicy(attestA2ARoute, attestKeys.Issuer, attestOperator),
			mecanoWith(ReasonReady),
		}
	}
	replace := func(objs []client.Object, name string, with client.Object) []client.Object {
		out := []client.Object{}
		for _, o := range objs {
			if o.GetName() != name || o.GetObjectKind().GroupVersionKind() != with.GetObjectKind().GroupVersionKind() {
				out = append(out, o)
			}
		}
		return append(out, with)
	}
	without := func(objs []client.Object, name string) []client.Object {
		out := []client.Object{}
		for _, o := range objs {
			if o.GetName() != name {
				out = append(out, o)
			}
		}
		return out
	}
	refused := bibPolicy(attestMCPRoute, attestKeys.Issuer, attestSubject, attestOperator)
	refused.Object[keyStatus] = policyStatus(condFalse)
	drift := func(reason v1alpha1.BibDriftReason, agent, ref string) []v1alpha1.BibDrift {
		return []v1alpha1.BibDrift{{Reason: reason, Agent: agent, Ref: ref}}
	}
	for _, tt := range []struct {
		name  string
		objs  []client.Object
		state v1alpha1.BibState
		drift []v1alpha1.BibDrift
	}{
		{"in force", inForce(), v1alpha1.BibInForce, nil},
		{"no sidecar", replace(inForce(), attestAgent, ownAgentObj(false)), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftNoSidecar, attestAgent, "Agent/"+attestAgent)},
		{"a policy not yet applied, the role BibPending", replace(without(inForce(), attestModelRoute+"-bib"), "m", mecanoWith(v1alpha1.ReasonBibPending)), v1alpha1.BibPending, nil},
		{"a policy missing outside BibPending", without(inForce(), attestModelRoute+"-bib"), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftNoPolicy, attestAgent, "HTTPRoute/"+attestModelRoute)},
		{"a policy refused", replace(inForce(), attestMCPRoute+"-bib", refused), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftNotAccepted, attestAgent, "AgentgatewayPolicy/"+attestMCPRoute+"-bib")},
		{"another issuer", replace(inForce(), attestModelRoute+"-bib", bibPolicy(attestModelRoute, "https://other", attestSubject)), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftIssuer, attestAgent, "AgentgatewayPolicy/"+attestModelRoute+"-bib")},
		{"the operator missing on an MCP route", replace(inForce(), attestMCPRoute+"-bib", bibPolicy(attestMCPRoute, attestKeys.Issuer, attestSubject)), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftSubject, attestAgent, "AgentgatewayPolicy/"+attestMCPRoute+"-bib")},
		{"the operator on a model route", replace(inForce(), attestModelRoute+"-bib", bibPolicy(attestModelRoute, attestKeys.Issuer, attestSubject, attestOperator)), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftSubject, attestAgent, "AgentgatewayPolicy/"+attestModelRoute+"-bib")},
		{"the A2A route's policy missing", without(inForce(), attestA2ARoute+"-bib"), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftNoPolicy, attestAgent, "HTTPRoute/"+attestA2ARoute)},
		{"the agent on its A2A route", replace(inForce(), attestA2ARoute+"-bib", bibPolicy(attestA2ARoute, attestKeys.Issuer, attestSubject, attestOperator)), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftSubject, attestAgent, "AgentgatewayPolicy/"+attestA2ARoute+"-bib")},
		{"another policy's JWT block on a role route (AC 8)", append(inForce(), otherPolicy("foreign", "HTTPRoute", attestMCPRoute, jwt, false)), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftForeignJWT, attestAgent, "AgentgatewayPolicy/foreign")},
		{"an Allow on a route's backend", append(inForce(), otherPolicy("open", "AgentgatewayBackend", "mcp-cluster", allow, false)), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftForeignAllow, attestAgent, "AgentgatewayPolicy/open")},
		{"an Override on the Gateway", append(inForce(), otherPolicy("lock", "Gateway", attestGW, map[string]any{"authorization": map[string]any{"action": "Require"}}, true)), v1alpha1.BibMissing,
			drift(v1alpha1.BibDriftOverrideLock, "", "AgentgatewayPolicy/lock")},
		{"a policy on another route or Gateway", append(inForce(),
			otherPolicy("elsewhere", "HTTPRoute", "role-doc-1-d-mcp-1-x", jwt, false), otherPolicy("other-gw", "Gateway", "rope", allow, false)), v1alpha1.BibInForce, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(attestScheme(t)).WithObjects(tt.objs...).Build()
			w := &Runner{
				Client: c, EngineNamespace: attestEngine, AgentKinds: (&kagent0103.Agents{}).AgentTypes(),
				Bib: &roleagent.Bib{Sidecar: bib.Sidecar{Image: attestImage}, Keys: func() bib.Keys { return attestKeys }, Operator: attestOperator},
			}
			got, err := w.attest(t.Context(), &v1alpha1.TakeCareIntendant{Name: "i", Namespace: attestNS}, attestGW)
			if err != nil {
				t.Fatal(err)
			}
			if got.states[attestAgent] != tt.state || got.subjects[attestAgent] != attestSubject {
				t.Errorf("state %q subject %q, want %q %q", got.states[attestAgent], got.subjects[attestAgent], tt.state, attestSubject)
			}
			if diff := cmp.Diff(tt.drift, got.drift); diff != "" {
				t.Errorf("drift (-want +got):\n%s", diff)
			}
		})
	}
}

// The Coach's routes do not all admit the same callers: the operator is
// expected beside the agent on its cluster connectors' routes, alone on
// its metrics route, and nowhere else but on its A2A route.
func TestAttestCoach(t *testing.T) {
	const (
		agentName = "takecare-coach-c"
		prefix    = "role-coach-1-c-"
		model     = prefix + "model-7-default"
		cluster   = prefix + "mcp-10-kubernetes"
		both      = prefix + "mcp-4-both" // bound as cluster and as changes
		theMap    = prefix + "mcp-3-map"
		changes   = prefix + "mcp-11-deployments"
		metrics   = prefix + "mcp-10-prometheus"
		a2a       = prefix + "a2a"
	)
	agent := bib.Subject(attestEngine, agentName)
	inForce := map[string][]string{
		model: {agent}, cluster: {agent, attestOperator}, both: {agent, attestOperator}, theMap: {agent}, changes: {agent},
		metrics: {attestOperator}, a2a: {attestOperator},
	}
	for _, tt := range []struct {
		name, route string // the route whose policy differs, none for ""
		subjects    []string
	}{
		{"in force", "", nil},
		{"the operator missing on a cluster route", cluster, []string{agent}},
		{"the operator missing on a route bound as cluster and changes", both, []string{agent}},
		{"the agent missing on a cluster route", cluster, []string{attestOperator}},
		{"the operator on the map's route", theMap, []string{agent, attestOperator}},
		{"the operator on a changes route", changes, []string{agent, attestOperator}},
		{"the operator on the model's route", model, []string{agent, attestOperator}},
		{"the agent on the metrics route", metrics, []string{agent, attestOperator}},
		{"the agent alone on the metrics route", metrics, []string{agent}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := ownAgentObj(true)
			o.SetName(agentName)
			o.SetLabels(map[string]string{v1alpha1.LabelRole: "coach", ownerLabel: "c", ownerNSLabel: attestNS})
			coach := &v1alpha1.TakeCareCoach{Name: "c", Namespace: attestNS}
			coach.Spec.Connectors = v1alpha1.CoachConnectors{
				Cluster: []string{"kubernetes", connBoth}, Metrics: "prometheus", Map: "map", Changes: []string{"deployments", connBoth},
			}
			objs := make([]client.Object, 0, 2+2*len(inForce))
			objs = append(objs, o, coach)
			for name, subjects := range inForce {
				if name == tt.route {
					subjects = tt.subjects
				}
				r := roleRouteObj(name, "backend")
				r.SetLabels(map[string]string{routes.RoleLabel: "coach.c"})
				objs = append(objs, r, bibPolicy(name, attestKeys.Issuer, subjects...))
			}
			w := &Runner{
				Client:          fake.NewClientBuilder().WithScheme(attestScheme(t)).WithObjects(objs...).Build(),
				EngineNamespace: attestEngine, AgentKinds: (&kagent0103.Agents{}).AgentTypes(),
				Bib: &roleagent.Bib{Sidecar: bib.Sidecar{Image: attestImage}, Keys: func() bib.Keys { return attestKeys }, Operator: attestOperator},
			}
			got, err := w.attest(t.Context(), &v1alpha1.TakeCareIntendant{Name: "i", Namespace: attestNS}, attestGW)
			if err != nil {
				t.Fatal(err)
			}
			state, drift := v1alpha1.BibInForce, []v1alpha1.BibDrift(nil)
			if tt.route != "" {
				state = v1alpha1.BibMissing
				drift = []v1alpha1.BibDrift{{Reason: v1alpha1.BibDriftSubject, Agent: agentName, Ref: "AgentgatewayPolicy/" + tt.route + "-bib"}}
			}
			if got.states[agentName] != state {
				t.Errorf("state %q, want %q", got.states[agentName], state)
			}
			if diff := cmp.Diff(drift, got.drift); diff != "" {
				t.Errorf("drift (-want +got):\n%s", diff)
			}
		})
	}
}

// The attestation joins the inventory's items of TakeCare's agents, and
// its drift lines are counted whole and listed up to 50.
func TestAttestationApply(t *testing.T) {
	a := attestation{subjects: map[string]string{attestAgent: attestSubject}, states: map[string]v1alpha1.BibState{attestAgent: v1alpha1.BibInForce}}
	for i := range 60 {
		a.drift = append(a.drift, v1alpha1.BibDrift{Reason: v1alpha1.BibDriftForeignAllow, Ref: fmt.Sprintf("AgentgatewayPolicy/p%02d", i)})
	}
	inv := &v1alpha1.Inventory{Items: []v1alpha1.InventoryItem{
		{Kind: kindAgent, Namespace: attestEngine, Name: attestAgent},
		{Kind: kindAgent, Namespace: "customer", Name: attestAgent},
		{Kind: "Connector", Namespace: attestNS, Name: "cluster"},
	}}
	a.apply(inv, attestEngine)
	if inv.Items[0].Subject != attestSubject || inv.Items[0].Bib != v1alpha1.BibInForce {
		t.Errorf("TakeCare's agent: %+v", inv.Items[0])
	}
	if inv.Items[1].Subject != "" || inv.Items[2].Bib != "" {
		t.Errorf("a customer's agent or a connector was attested: %+v", inv.Items[1:])
	}
	if inv.BibDrifts != 60 || len(inv.BibDrift) != maxBibDrift {
		t.Errorf("bibDrifts %d, %d listed; want 60 and %d", inv.BibDrifts, len(inv.BibDrift), maxBibDrift)
	}
}
