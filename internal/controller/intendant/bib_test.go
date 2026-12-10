// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/surveyagent"
)

// keyObserved is an engine object's or a condition's observed generation;
// toolGet the cluster connector's read of one object.
const keyObserved, toolGet = "observedGeneration", "resources_get"

var (
	envKeys     = bib.Keys{Issuer: "https://kubernetes.default.svc.cluster.local", JWKS: `{"keys":[{"kty":"RSA","n":"a","e":"AQAB"}]}`}
	envOperator = bib.Subject(ns, "takecare-operator")
)

func withBib(f *fixture) {
	f.bib = &roleagent.Bib{
		Sidecar: bib.Sidecar{Image: "agentgateway:test@sha256:0", ReadinessPort: 15021},
		Keys:    func() bib.Keys { return envKeys }, Operator: envOperator,
	}
}

// bibRules is each -bib policy of the Intendant's routes and its Require.
func (f *fixture) bibRules(t *testing.T, name string) map[string]string {
	t.Helper()
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(routes.PolicyGVK.GroupVersion().WithKind(routes.PolicyGVK.Kind + "List"))
	if err := f.c.List(context.Background(), list, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, p := range list.Items {
		n := p.GetName()
		if !strings.HasPrefix(n, "role-intendant-"+name+"-") || !strings.HasSuffix(n, bib.PolicySuffix) {
			continue
		}
		expr, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
		out[n] = strings.Join(expr, " ")
	}
	return out
}

func eventuallyBib(t *testing.T, what string, check func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	last := ""
	for time.Now().Before(deadline) {
		ok, msg := check()
		if ok {
			return
		}
		last = msg
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s: %s", what, last)
}

// With no agent (no model: the survey runs its import only), each MCP
// route's Bib admits the operator alone and is applied at once (open
// question 1): there is no roll to wait for.
func TestBibWithoutAgent(t *testing.T) {
	t.Parallel()
	f := startWith(t, false, withBib)
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool})
	f.connector(t, connCluster, v1alpha1.ConnectorCluster, []string{toolNamespaces, toolResources})
	f.connector(t, connMetrics, v1alpha1.ConnectorMetrics, []string{mcp.RulesTool})
	f.intendant(t, "importer", func(in *v1alpha1.TakeCareIntendant) { in.Spec.Model = &v1alpha1.ModelRef{Name: "missing"} })
	want := bib.AgentExpression(envKeys.Issuer, []string{envOperator})
	eventuallyBib(t, "a -bib policy admitting the operator alone on each MCP route", func() (bool, string) {
		got := f.bibRules(t, "importer")
		names := slices.Sorted(func(yield func(string) bool) {
			for k := range got {
				if !yield(k) {
					return
				}
			}
		})
		for _, n := range names {
			if !strings.Contains(n, "-mcp-") || got[n] != want {
				return false, fmt.Sprintf("%s: %s", n, got[n])
			}
		}
		return len(got) == 3, fmt.Sprintf("policies %v", names)
	})
}

// With an agent, its Agent carries the sidecar; its model and MCP routes
// get their -bib once it is Ready at that render, the MCP routes'
// admitting the operator and the agent, the model route's the agent
// alone (ADR 0030, decisions 5 and 8).
func TestBibWithAgent(t *testing.T) {
	t.Parallel()
	f := startWith(t, false, withBib)
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool, toolPath})
	f.connector(t, connCluster, v1alpha1.ConnectorCluster, []string{toolNamespaces, toolResources, toolGet})
	f.connector(t, connMetrics, v1alpha1.ConnectorMetrics, []string{mcp.RulesTool})
	f.intendant(t, "agent", nil)
	agent := surveyagent.AgentName(&v1alpha1.TakeCareIntendant{Name: "agent"})
	eventuallyBib(t, "the agent carries the sidecar, and no -bib before it is Ready", func() (bool, string) {
		a, err := f.engineObject(agentGVK, agent)
		if err != nil {
			return false, err.Error()
		}
		extra, _, _ := unstructured.NestedSlice(a.Object, "spec", "declarative", "deployment", "extraContainers")
		return len(extra) == 1 && len(f.bibRules(t, "agent")) == 0, fmt.Sprintf("%d extra containers, policies %v", len(extra), f.bibRules(t, "agent"))
	})
	obj, err := f.engineObject(agentGVK, agent)
	if err != nil {
		t.Fatal(err)
	}
	ready := func(typ string) map[string]any { return observedAt(condition(typ, condTrue), obj) }
	f.engineStatus(t, agentGVK, agent, map[string]any{
		keyObserved: obj.GetGeneration(), keyConditions: []any{ready("Accepted"), ready(v1alpha1.ConditionReady)},
	})
	subject := bib.Subject(engineNS, agent)
	model := bib.AgentExpression(envKeys.Issuer, []string{subject})
	mcpRule := bib.AgentExpression(envKeys.Issuer, []string{subject, envOperator})
	eventuallyBib(t, "the model route admits the agent, each MCP route the agent and the operator", func() (bool, string) {
		got := f.bibRules(t, "agent")
		models, mcps := 0, 0
		for n, rule := range got {
			switch {
			case strings.Contains(n, "-model-") && rule == model:
				models++
			case strings.Contains(n, "-mcp-") && rule == mcpRule:
				mcps++
			default:
				return false, n + ": " + rule
			}
		}
		return models == 1 && mcps == 3, fmt.Sprintf("%d model, %d MCP policies", models, mcps)
	})
}
