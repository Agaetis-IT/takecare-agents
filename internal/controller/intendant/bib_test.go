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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/surveyagent"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// keyObserved is an engine object's or a condition's observed generation;
// toolGet the cluster connector's read of one object.
const keyObserved, toolGet = "observedGeneration", "resources_get"

var (
	envKeys     = bib.Keys{Issuer: "https://kubernetes.default.svc.cluster.local", JWKS: `{"keys":[{"kty":"RSA","n":"a","e":"AQAB"}]}`}
	envOperator = bib.Subject(ns, "takecare-operator")
)

// withBib renders the Bib with the pinned sidecar image, the one the
// policy on the operator's Agents admits.
func withBib(t *testing.T) func(*fixture) {
	image := testenv.BibImage(t)
	return func(f *fixture) {
		f.bib = &roleagent.Bib{
			Sidecar: bib.Sidecar{Image: image, ReadinessPort: 15021},
			Keys:    func() bib.Keys { return envKeys }, Operator: envOperator,
		}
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
		if !strings.HasPrefix(n, fmt.Sprintf("role-intendant-%d-%s-", len(name), name)) || !strings.HasSuffix(n, bib.PolicySuffix) {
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
	f := startWith(t, false, withBib(t))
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
// alone (ADR 0030, decisions 5 and 8); its A2A route's admits the operator
// alone, applied at once.
func TestBibWithAgent(t *testing.T) {
	t.Parallel()
	f := startWith(t, false, withBib(t))
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool, toolPath})
	f.connector(t, connCluster, v1alpha1.ConnectorCluster, []string{toolNamespaces, toolResources, toolGet})
	f.connector(t, connMetrics, v1alpha1.ConnectorMetrics, []string{mcp.RulesTool})
	const name = "agent"
	f.intendant(t, name, nil)
	agent := surveyagent.AgentName(&v1alpha1.TakeCareIntendant{Name: name})
	operatorRule := bib.AgentExpression(envKeys.Issuer, []string{envOperator})
	a2aBib := routes.A2ARouteName(routes.Role{Kind: Kind, Name: name}) + bib.PolicySuffix
	eventuallyBib(t, "the agent carries the sidecar, and before it is Ready one -bib, its A2A route's, admitting the operator alone", func() (bool, string) {
		a, err := f.engineObject(agentGVK, agent)
		if err != nil {
			return false, err.Error()
		}
		extra, _, _ := unstructured.NestedSlice(a.Object, "spec", "declarative", "deployment", "extraContainers")
		got := f.bibRules(t, "agent")
		return len(extra) == 1 && len(got) == 1 && got[a2aBib] == operatorRule, fmt.Sprintf("%d extra containers, policies %v", len(extra), got)
	})
	obj, err := f.engineObject(agentGVK, agent)
	if err != nil {
		t.Fatal(err)
	}
	// kagent calls the agent Ready while its new pod rolls out: the Bib
	// stays pending. The rollout then ends with nothing on the Agent
	// changing: only the role's own requeue (roleagent.Requeue) applies
	// the policies below.
	testenv.SetRollout(context.Background(), t, f.c, obj, testenv.Rollout{Extra: true})
	ready := func(typ string) map[string]any { return observedAt(condition(typ, condTrue), obj) }
	f.engineStatus(t, agentGVK, agent, map[string]any{
		keyObserved: obj.GetGeneration(), keyConditions: []any{ready("Accepted"), ready(v1alpha1.ConditionReady)},
	})
	f.wait(t, name, func(in *v1alpha1.TakeCareIntendant) bool {
		c := cond(in, v1alpha1.ConditionEngineReady)
		return c != nil && c.Reason == v1alpha1.ReasonBibPending
	})
	if got := f.bibRules(t, name); len(got) != 1 {
		t.Fatalf("mid-rollout: policies %v, want the A2A route's alone", got)
	}
	// While the Bib is pending, a reconcile looks again within
	// roleagent's 10 seconds, sooner than any other wait of the Intendant.
	// No survey exists: the uncached client needs no survey index.
	f.stop()
	direct := &Reconciler{
		Client: staleSurveys{f.op}, Reader: f.op, Recorder: kevents.NewFakeRecorder(10), OperatorNamespace: ns,
		EngineNamespace: engineNS, AgentKinds: (&kagent0103.Agents{}).AgentTypes(), Now: f.clock.reconcilerNow, Metrics: f.metrics, PassTimeout: passTimeout,
		Agents: &kagent0103.Agents{Client: f.op, Live: f.op}, Models: &kagent0103.Models{Client: f.op},
		Quiet: f.quiet, FirstPassWait: f.firstPassWait, Bib: f.bib,
	}
	res, err := direct.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: name})
	if err != nil || res.RequeueAfter <= 0 || res.RequeueAfter > 10*time.Second {
		t.Fatalf("a reconcile while the Bib is pending: %+v, %v; want a requeue within 10s", res, err)
	}
	f.startManager(t)
	testenv.SetRollout(context.Background(), t, f.c, obj, testenv.Rollout{Extra: true, Finished: true})
	subject := bib.Subject(engineNS, agent)
	model := bib.AgentExpression(envKeys.Issuer, []string{subject})
	mcpRule := bib.AgentExpression(envKeys.Issuer, []string{subject, envOperator})
	eventuallyBib(t, "the model route admits the agent, each MCP route the agent and the operator", func() (bool, string) {
		got := f.bibRules(t, "agent")
		models, mcps := 0, 0
		for n, rule := range got {
			switch {
			case n == a2aBib && rule == operatorRule:
			case strings.Contains(n, "-model-") && rule == model:
				models++
			case strings.Contains(n, "-mcp-") && rule == mcpRule:
				mcps++
			default:
				return false, n + ": " + rule
			}
		}
		return got[a2aBib] != "" && models == 1 && mcps == 3, fmt.Sprintf("%d model, %d MCP policies", models, mcps)
	})

	// Its instructions left out of the equipment list: no agent is
	// rendered and the agent last rendered gets no run (spec 18 §5.3), so
	// each MCP route admits the operator alone, at once; the model route
	// is left as it is.
	testenv.Pin(t, f.c, ns, connMap, connCluster, connMetrics)
	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleIntendant, testenv.OtherSet, connMap, connCluster, connMetrics)
	eventuallyBib(t, "instructions left out: each MCP route admits the operator alone, the model route its agent still", func() (bool, string) {
		got := f.bibRules(t, "agent")
		models, mcps := 0, 0
		for n, rule := range got {
			switch {
			case n == a2aBib && rule == operatorRule:
			case strings.Contains(n, "-model-") && rule == model:
				models++
			case strings.Contains(n, "-mcp-") && rule == operatorRule:
				mcps++
			default:
				return false, n + ": " + rule
			}
		}
		return models == 1 && mcps == 3, fmt.Sprintf("%d model, %d MCP policies", models, mcps)
	})
}

// A fresh Intendant whose instructions the equipment list leaves out has
// no agent rendered (spec 18 §5.3): each MCP route's Bib admits the
// operator alone and is applied at once, as with no agent at all (open
// question 1); its model route gets none, no agent calling it.
func TestBibInstructionsLeftOut(t *testing.T) {
	t.Parallel()
	f := startWith(t, false, withBib(t))
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool, toolPath})
	f.connector(t, connCluster, v1alpha1.ConnectorCluster, []string{toolNamespaces, toolResources, toolGet})
	f.connector(t, connMetrics, v1alpha1.ConnectorMetrics, []string{mcp.RulesTool})
	testenv.Pin(t, f.c, ns, connMap, connCluster, connMetrics)
	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleIntendant, testenv.OtherSet, connMap, connCluster, connMetrics)
	f.intendant(t, "unlisted", nil)
	f.wait(t, "unlisted", func(in *v1alpha1.TakeCareIntendant) bool {
		c := cond(in, v1alpha1.ConditionEngineReady)
		return c != nil && c.Reason == v1alpha1.ReasonInstructionsNotListed
	})
	want := bib.AgentExpression(envKeys.Issuer, []string{envOperator})
	eventuallyBib(t, "a -bib policy admitting the operator alone on each MCP route, none on the model route", func() (bool, string) {
		got := f.bibRules(t, "unlisted")
		for n, rule := range got {
			if !strings.Contains(n, "-mcp-") || rule != want {
				return false, fmt.Sprintf("%s: %s", n, rule)
			}
		}
		return len(got) == 3, fmt.Sprintf("policies %v", got)
	})
	if _, err := f.engineObject(agentGVK, surveyagent.AgentName(&v1alpha1.TakeCareIntendant{Name: "unlisted"})); !apierrors.IsNotFound(err) {
		t.Errorf("with the instructions left out, the agent's read gave %v, want not found", err)
	}
}
