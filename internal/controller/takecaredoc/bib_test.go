// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package takecaredoc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// keyring is the platform's issuer reader as the Doc sees it.
type keyring struct {
	mu   sync.Mutex
	keys bib.Keys
	ch   chan event.TypedGenericEvent[struct{}]
}

func (k *keyring) Keys() bib.Keys {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.keys
}

func (k *keyring) set(keys bib.Keys) {
	k.mu.Lock()
	k.keys = keys
	k.mu.Unlock()
	k.ch <- event.TypedGenericEvent[struct{}]{}
}

const bibIssuer = "https://kubernetes.default.svc.cluster.local"

// operatorSubject is the operator's own subject, the one the Doc's A2A
// route admits (lot B3).
const operatorSubject = "system:serviceaccount:takecare-system:takecare-operator"

func jwks(n string) string { return `{"keys":[{"kty":"RSA","n":"` + n + `","e":"AQAB"}]}` }

// bibPolicies lists the Doc's -bib policies by name.
func (f *fixture) bibPolicies(t *testing.T) map[string]*unstructured.Unstructured {
	t.Helper()
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(routes.PolicyGVK.GroupVersion().WithKind(routes.PolicyGVK.Kind + "List"))
	if err := f.c.List(context.Background(), list, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}
	out := map[string]*unstructured.Unstructured{}
	for i := range list.Items {
		if strings.HasSuffix(list.Items[i].GetName(), bib.PolicySuffix) {
			out[list.Items[i].GetName()] = &list.Items[i]
		}
	}
	return out
}

// condAccepted is the gateway's and kagent's condition type for an
// accepted object; keyConditions the status field holding conditions.
const (
	condAccepted  = "Accepted"
	keyConditions = "conditions"
)

// cond is one status condition as the gateway or kagent writes it.
func cond(typ string, status metav1.ConditionStatus, reason string, generation int64) map[string]any {
	return map[string]any{
		"type": typ, "status": string(status), "reason": reason, "message": "test",
		"observedGeneration": generation, "lastTransitionTime": "2026-12-09T00:00:00Z",
	}
}

// acceptBib writes the gateway's verdict on every -bib policy.
func (f *fixture) acceptBib(t *testing.T, status metav1.ConditionStatus, reason string) {
	t.Helper()
	for _, p := range f.bibPolicies(t) {
		if err := testenv.UpdateStatus(context.Background(), f.c, p, func(obj *unstructured.Unstructured) {
			obj.Object["status"] = map[string]any{"ancestors": []any{map[string]any{
				"ancestorRef":    map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "agentgateway-proxy"},
				"controllerName": "agentgateway.dev/agentgateway",
				keyConditions:    []any{cond(condAccepted, status, reason, obj.GetGeneration())},
			}}}
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// agentAt sets kagent's verdict on the Agent at its current generation.
func (f *fixture) agentAt(t *testing.T, ready metav1.ConditionStatus) {
	t.Helper()
	obj, err := f.get(agentGVK, engineNS, agent)
	if err != nil {
		t.Fatal(err)
	}
	if err := testenv.UpdateStatus(context.Background(), f.c, obj, func(obj *unstructured.Unstructured) {
		gen := obj.GetGeneration()
		obj.Object["status"] = map[string]any{"observedGeneration": gen, keyConditions: []any{
			cond(condAccepted, metav1.ConditionTrue, condAccepted, gen),
			cond(v1alpha1.ConditionReady, ready, "Test", gen),
		}}
	}); err != nil {
		t.Fatal(err)
	}
}

// The Doc with a Bib (ADR 0030, spec 16 §17.1 lot B1): its agent carries
// the sidecar and calls its routes on loopback in one rendering; each of
// its model and MCP routes gets its -bib policy only once the agent is
// Ready at that rendering, never withdrawn after; EngineReady says
// BibPending until the gateway accepted them all, BibRejected when it
// refuses one; a change of the cluster's keys renders them again.
func TestBib(t *testing.T) {
	t.Parallel()
	keys := &keyring{keys: bib.Keys{Issuer: bibIssuer, JWKS: jwks("first")}, ch: make(chan event.TypedGenericEvent[struct{}], 4)}
	f := startWith(t, func(r *Reconciler) {
		r.Bib = &roleagent.Bib{Sidecar: bib.Sidecar{Image: testenv.BibImage(t), ReadinessPort: 15021}, Keys: keys.Keys, Operator: operatorSubject}
		r.BibEvents = keys.ch
	})
	f.platform(t)
	f.connector(t, k8sConnector, []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, read("pods_list"), true)
	f.connector(t, "prometheus", []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics}, read("execute_query"), true)
	f.connector(t, "report", []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}, nil, true)
	f.doc(t, "doc", nil)

	loopback := bib.LoopbackURL()
	eventually(t, "the agent carries the sidecar and its URLs are on loopback", func() (bool, string) {
		a, err := f.get(agentGVK, engineNS, agent)
		if err != nil {
			return false, err.Error()
		}
		extra, _, _ := unstructured.NestedSlice(a.Object, "spec", "declarative", "deployment", "extraContainers")
		vols, _, _ := unstructured.NestedSlice(a.Object, "spec", "declarative", "deployment", "volumes")
		m, err := f.get(modelConfigGVK, engineNS, agent)
		if err != nil {
			return false, err.Error()
		}
		base, _, _ := unstructured.NestedString(m.Object, "spec", "openAI", "baseUrl")
		s, err := f.get(serverGVK, engineNS, testenv.NamedToolServer(a, k8sConnector))
		if err != nil {
			return false, err.Error()
		}
		url, _, _ := unstructured.NestedString(s.Object, "spec", "url")
		ok := len(extra) == 1 && extra[0].(map[string]any)["name"] == bib.SidecarName && len(vols) == 1 &&
			base == loopback+"/roles/"+ns+"/doc.doc/models/default/v1" && strings.HasPrefix(url, loopback+"/mcp/") &&
			s.GetLabels()["kagent.dev/discovery"] == "disabled"
		return ok, fmt.Sprintf("extraContainers %d, volumes %d, baseUrl %s, url %s", len(extra), len(vols), base, url)
	})

	// Not Ready yet: no policy on the routes the agent calls, whatever
	// else the Doc renders; the A2A route's, which admits the operator
	// alone, waits for no roll (lot B3).
	f.waitCondition(t, "doc", v1alpha1.ConditionEngineReady, metav1.ConditionFalse, "")
	a2aBib := "role-doc-3-doc-a2a" + bib.PolicySuffix
	eventually(t, "the A2A route's -bib alone before the agent is Ready", func() (bool, string) {
		got := mapKeys(names(f.bibPolicies(t)))
		return slices.Equal(got, []string{a2aBib}), fmt.Sprintf("policies %v", got)
	})
	expr, _, _ := unstructured.NestedStringSlice(f.bibPolicies(t)[a2aBib].Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	if want := bib.AgentExpression(bibIssuer, []string{operatorSubject}); len(expr) != 1 || expr[0] != want {
		t.Errorf("the A2A route's Require = %v, want %q: the operator alone", expr, want)
	}

	// kagent calls the agent Ready while its old pod, without the sidecar,
	// is the one serving: the Bib stays pending and a run is held, first on
	// a finished rollout of the old template, then while the new one rolls
	// out. The new keys show that the Doc was reconciled in between.
	a, err := f.get(agentGVK, engineNS, agent)
	if err != nil {
		t.Fatal(err)
	}
	held := func(reason string) {
		t.Helper()
		gate := runs.AgentAwait{Gate: &kagent0103.Agents{Client: f.c}, Wait: time.Millisecond}
		if err := gate.Await(context.Background(), engineNS, agent, time.Now().Add(time.Minute)); !errors.Is(err, runs.ErrAgentNotCurrent) || !strings.Contains(err.Error(), reason) {
			t.Errorf("a run is not held with %s: %v", reason, err)
		}
		if got := mapKeys(names(f.bibPolicies(t))); !slices.Equal(got, []string{a2aBib}) {
			t.Errorf("%s: policies %v, want the A2A route's alone", reason, got)
		}
	}
	testenv.SetRollout(context.Background(), t, f.c, a, testenv.Rollout{Finished: true})
	f.answer.Store(true)
	f.agentAt(t, metav1.ConditionTrue)
	f.waitCondition(t, "doc", v1alpha1.ConditionEngineReady, metav1.ConditionTrue, v1alpha1.ReasonBibPending)
	held("AgentContainerMissing")
	testenv.SetRollout(context.Background(), t, f.c, a, testenv.Rollout{Extra: true})
	keys.set(bib.Keys{Issuer: bibIssuer, JWKS: jwks("mid-rollout")})
	eventually(t, "the A2A route's -bib has the new keys", func() (bool, string) {
		providers, _, _ := unstructured.NestedSlice(f.bibPolicies(t)[a2aBib].Object, "spec", "traffic", "jwtAuthentication", "providers")
		return strings.Contains(fmt.Sprint(providers...), "mid-rollout"), fmt.Sprint(providers...)
	})
	f.waitCondition(t, "doc", v1alpha1.ConditionEngineReady, metav1.ConditionTrue, v1alpha1.ReasonBibPending)
	held("AgentRolloutPending")

	// The rollout ends: nothing on the Agent changes, the Doc looks again.
	testenv.SetRollout(context.Background(), t, f.c, a, testenv.Rollout{Extra: true, Finished: true})
	var want []string
	eventually(t, "a -bib policy on each model, MCP and A2A route", func() (bool, string) {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(routes.HTTPRouteGVK.GroupVersion().WithKind(routes.HTTPRouteGVK.Kind + "List"))
		if err := f.c.List(context.Background(), list, client.InNamespace(ns)); err != nil {
			return false, err.Error()
		}
		want = want[:0]
		for _, r := range list.Items {
			if n := r.GetName(); strings.HasPrefix(n, "role-doc-3-doc-") {
				want = append(want, n+bib.PolicySuffix)
			}
		}
		slices.Sort(want)
		got := mapKeys(names(f.bibPolicies(t)))
		return len(want) >= 4 && slices.Contains(want, a2aBib) && slices.Equal(got, want), fmt.Sprintf("policies %v, routes %v", got, want)
	})
	p := f.bibPolicies(t)["role-doc-3-doc-model-7-default"+bib.PolicySuffix]
	expr, _, _ = unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	if len(expr) != 1 || !strings.Contains(expr[0], `"system:serviceaccount:kagent:takecare-doc-doc"`) || !strings.Contains(expr[0], bibIssuer) {
		t.Errorf("the model route's Require = %v, want the issuer and the Doc's own subject", expr)
	}
	f.waitCondition(t, "doc", v1alpha1.ConditionEngineReady, metav1.ConditionTrue, v1alpha1.ReasonBibPending)

	f.acceptBib(t, metav1.ConditionTrue, condAccepted)
	f.waitCondition(t, "doc", v1alpha1.ConditionEngineReady, metav1.ConditionTrue, ReasonReady)

	// The agent's pod goes away: the policies stay, and follow the keys.
	f.agentAt(t, metav1.ConditionFalse)
	keys.set(bib.Keys{Issuer: bibIssuer, JWKS: jwks("rotated")})
	eventually(t, "the rotated keys are rendered on every policy, none withdrawn", func() (bool, string) {
		got := f.bibPolicies(t)
		for _, p := range got {
			providers, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "jwtAuthentication", "providers")
			if len(providers) != 1 || !strings.Contains(fmt.Sprint(providers[0]), "rotated") {
				return false, p.GetName() + " has the old keys"
			}
		}
		return len(got) == len(want), fmt.Sprintf("%d policies, want %d", len(got), len(want))
	})

	f.agentAt(t, metav1.ConditionTrue)
	f.acceptBib(t, metav1.ConditionFalse, "Invalid")
	f.waitCondition(t, "doc", v1alpha1.ConditionEngineReady, metav1.ConditionFalse, v1alpha1.ReasonBibRejected)
}

func names(m map[string]*unstructured.Unstructured) map[string][]string {
	out := make(map[string][]string, len(m))
	for k := range m {
		out[k] = nil
	}
	return out
}
