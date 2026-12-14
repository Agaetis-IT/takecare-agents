// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package admission

import (
	"context"
	"fmt"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	engineNS      = testenv.EngineNamespace
	policyCMs     = "takecare-operator-configmaps"
	policyRestart = "takecare-operator-restart-only"
	policyAgents  = "takecare-operator-declarative-agents"
	addon         = "takecare-addon-kubernetes"
	keyRestart    = "takecare.agaetis.fr/restarted-at"
	managedBy     = "app.kubernetes.io/managed-by"
	labelSurvey   = "takecare.agaetis.fr/survey"
)

type operatorFixture struct {
	admin, operator client.Client
}

// setupOperator starts the API server with the operator's Roles and the
// policies on its own writes, and waits until each policy refuses what it
// is for.
func setupOperator(t *testing.T) *operatorFixture {
	t.Helper()
	env := testenv.StartOperatorAdmission(t)
	f := &operatorFixture{admin: newClient(t, env.Admin), operator: newClient(t, env.Operator)}
	ctx := context.Background()
	dep := &appsv1.Deployment{
		Name: addon, Namespace: ns,
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": addon}},
			Template: corev1.PodTemplateSpec{
				Labels: map[string]string{"app": addon},
				Spec:   corev1.PodSpec{Containers: []corev1.Container{{Name: "server", Image: "example.invalid/server:1"}}},
			},
		},
	}
	if err := f.admin.Create(ctx, dep); err != nil {
		t.Fatal(err)
	}
	dry := client.DryRunAll
	eventually(t, "the ConfigMap policy applies", func() error {
		return refusedBy(f.operator.Create(ctx, configMap(ns, "probe", nil), dry), policyCMs)
	})
	eventually(t, "the restart policy applies", func() error {
		return refusedBy(f.operator.Patch(ctx, deployment(), mergePatch(`{"spec":{"replicas":3}}`), dry), policyRestart)
	})
	eventually(t, "the agent policy applies", func() error {
		return refusedBy(f.operator.Create(ctx, agent("probe", "BYO"), dry), policyAgents)
	})
	return f
}

func configMap(namespace, name string, labels map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{Name: name, Namespace: namespace, Labels: labels, Data: map[string]string{"k": "v"}}
}

func applied(namespace, name string, labels map[string]string) *corev1.ConfigMap {
	cm := configMap(namespace, name, labels)
	cm.APIVersion, cm.Kind = "v1", "ConfigMap"
	return cm
}

func deployment() *appsv1.Deployment { return &appsv1.Deployment{Name: addon, Namespace: ns} }

var agentGVK = schema.GroupVersionKind{Group: "kagent.dev", Version: "v1alpha2", Kind: "Agent"}

func agent(name, kind string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(agentGVK)
	u.SetName(name)
	u.SetNamespace(engineNS)
	spec := map[string]any{"type": kind}
	switch kind {
	case "Declarative":
		spec["declarative"] = map[string]any{"modelConfig": "takecare", "systemMessage": "x"}
	case "BYO":
		spec["byo"] = map[string]any{"deployment": map[string]any{"image": "example.invalid/agent:1"}}
	}
	u.Object["spec"] = spec
	return u
}

// TestOperatorConfigMaps: the operator creates, rewrites and deletes its
// own ConfigMaps, and no other; a person's writes are not matched.
func TestOperatorConfigMaps(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	survey := map[string]string{managedBy: apply.FieldOwner, labelSurvey: "s1"}
	findings := map[string]string{managedBy: apply.FieldOwner, "app.kubernetes.io/part-of": "takecare"}
	agentLabels := map[string]string{"takecare.agaetis.fr/agent": "doc"}

	allowed := map[string]func() error{
		"a survey's proposals created": func() error { return f.operator.Create(ctx, configMap(ns, "proposals", survey)) },
		"a survey's proposals deleted": func() error { return f.operator.Delete(ctx, configMap(ns, "proposals", nil)) },
		"the Pisteur's findings applied": func() error {
			return apply.Strict(ctx, f.operator, applied(ns, "takecare-pisteur-findings", findings))
		},
		"the Pisteur's findings applied again": func() error {
			cm := applied(ns, "takecare-pisteur-findings", findings)
			cm.Data = map[string]string{"k": "w"}
			return apply.Strict(ctx, f.operator, cm)
		},
		"a demo corpus created": func() error {
			return f.operator.Create(ctx, configMap(ns, "takecare-demo-corpus-incidents", map[string]string{"takecare.agaetis.fr/demo": "demo"}))
		},
		"an agent's instructions applied": func() error {
			return apply.Strict(ctx, f.operator, applied(engineNS, "doc-instructions", agentLabels))
		},
		"an agent's instructions applied again": func() error {
			cm := applied(engineNS, "doc-instructions", agentLabels)
			cm.Data = map[string]string{"k": "w"}
			return apply.Strict(ctx, f.operator, cm)
		},
		"an agent's instructions deleted":               func() error { return f.operator.Delete(ctx, configMap(engineNS, "doc-instructions", nil)) },
		"a person's ConfigMap in the release namespace": func() error { return f.admin.Create(ctx, configMap(ns, "foreign", nil)) },
		"a person's ConfigMap in the engine namespace":  func() error { return f.admin.Create(ctx, configMap(engineNS, "foreign", nil)) },
		"a person's own findings-named ConfigMap":       func() error { return f.admin.Create(ctx, configMap(ns, "takecare-pisteur-findings-x", nil)) },
	}
	for _, name := range []string{
		"a survey's proposals created", "a survey's proposals deleted", "the Pisteur's findings applied", "the Pisteur's findings applied again",
		"a demo corpus created", "an agent's instructions applied", "an agent's instructions applied again", "an agent's instructions deleted",
		"a person's ConfigMap in the release namespace", "a person's ConfigMap in the engine namespace", "a person's own findings-named ConfigMap",
	} {
		if err := allowed[name](); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	refused := []struct {
		name string
		try  func() error
	}{
		{"an unlabelled ConfigMap in the release namespace", func() error { return f.operator.Create(ctx, configMap(ns, "x", nil)) }},
		{"managed-by without a survey", func() error {
			return f.operator.Create(ctx, configMap(ns, "x", map[string]string{managedBy: apply.FieldOwner}))
		}},
		{"a survey label without managed-by", func() error {
			return f.operator.Create(ctx, configMap(ns, "x", map[string]string{labelSurvey: "s1"}))
		}},
		{"another managed-by value", func() error {
			return f.operator.Create(ctx, configMap(ns, "x", map[string]string{managedBy: "Helm", labelSurvey: "s1"}))
		}},
		{"an agent label in the release namespace", func() error { return f.operator.Create(ctx, configMap(ns, "x", agentLabels)) }},
		{"a survey's labels in the engine namespace", func() error { return f.operator.Create(ctx, configMap(engineNS, "x", survey)) }},
		{"a demo corpus name without its label", func() error {
			return f.operator.Create(ctx, configMap(ns, "takecare-demo-corpus-runbooks", nil))
		}},
		{"an unlabelled ConfigMap in the engine namespace", func() error { return f.operator.Create(ctx, configMap(engineNS, "x", nil)) }},
		{"a person's ConfigMap deleted in the release namespace", func() error { return f.operator.Delete(ctx, configMap(ns, "foreign", nil)) }},
		{"a person's ConfigMap deleted in the engine namespace", func() error {
			return f.operator.Delete(ctx, configMap(engineNS, "foreign", nil))
		}},
		{"a person's ConfigMap taken over by a label", func() error {
			return f.operator.Patch(ctx, configMap(engineNS, "foreign", nil), mergePatch(`{"metadata":{"labels":{"takecare.agaetis.fr/agent":"doc"}}}`))
		}},
		{"the agent label taken off an agent's instructions", func() error {
			if err := apply.Strict(ctx, f.operator, applied(engineNS, "kine-instructions", agentLabels)); err != nil {
				return fmt.Errorf("setup: %w", err)
			}
			return f.operator.Patch(ctx, configMap(engineNS, "kine-instructions", nil), mergePatch(`{"metadata":{"labels":{"takecare.agaetis.fr/agent":null}}}`))
		}},
	}
	for _, r := range refused {
		if err := refusedBy(r.try(), policyCMs); err != nil {
			t.Errorf("%s: %v", r.name, err)
		}
	}
	// The person's ConfigMaps are all still there.
	for _, key := range []client.ObjectKey{{Namespace: ns, Name: "foreign"}, {Namespace: engineNS, Name: "foreign"}} {
		if err := f.admin.Get(ctx, key, &corev1.ConfigMap{}); err != nil {
			t.Errorf("%s: %v", key, err)
		}
	}
}

// TestOperatorLeavesForeignInstructions: deleting an agent whose
// instructions' name is taken by someone else's ConfigMap leaves that
// ConfigMap alone and succeeds, so that the role's finalizer is not stuck;
// the agent's own instructions are deleted.
func TestOperatorLeavesForeignInstructions(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	agents := &kagent0103.Agents{Client: f.operator}
	if err := f.admin.Create(ctx, configMap(engineNS, "persons-instructions", nil)); err != nil {
		t.Fatal(err)
	}
	if err := agents.DeleteAgent(ctx, engineNS, "persons"); err != nil {
		t.Errorf("delete the agent beside a person's ConfigMap: %v", err)
	}
	if err := f.admin.Get(ctx, client.ObjectKey{Namespace: engineNS, Name: "persons-instructions"}, &corev1.ConfigMap{}); err != nil {
		t.Errorf("the person's ConfigMap: %v", err)
	}
	labels := map[string]string{"takecare.agaetis.fr/agent": "own"}
	if err := apply.Strict(ctx, f.operator, applied(engineNS, "own-instructions", labels)); err != nil {
		t.Fatal(err)
	}
	if err := agents.DeleteAgent(ctx, engineNS, "own"); err != nil {
		t.Errorf("delete an agent: %v", err)
	}
	err := f.admin.Get(ctx, client.ObjectKey{Namespace: engineNS, Name: "own-instructions"}, &corev1.ConfigMap{})
	if !apierrors.IsNotFound(err) {
		t.Errorf("the agent's own instructions: want NotFound, got %v", err)
	}
}

// TestOperatorRestartOnly: the operator's one Deployment write is a new
// restarted-at in the pod template; a person's change is not matched.
func TestOperatorRestartOnly(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	restart := func(v string) client.Patch {
		return mergePatch(fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{%q:%q}}}}}`, keyRestart, v))
	}
	for _, v := range []string{"2026-12-13T10:00:00Z", "2026-12-13T10:20:00Z"} {
		if err := f.operator.Patch(ctx, deployment(), restart(v)); err != nil {
			t.Errorf("restart at %s: %v", v, err)
		}
	}
	refused := map[string]client.Patch{
		"the image":                        mergePatch(`{"spec":{"template":{"spec":{"containers":[{"name":"server","image":"example.invalid/other:1"}]}}}}`),
		"the replicas":                     mergePatch(`{"spec":{"replicas":3}}`),
		"the ServiceAccount":               mergePatch(`{"spec":{"template":{"spec":{"serviceAccountName":"other"}}}}`),
		"the strategy":                     mergePatch(`{"spec":{"strategy":{"rollingUpdate":{"maxSurge":2}}}}`),
		"paused":                           mergePatch(`{"spec":{"paused":true}}`),
		"a pod template label":             mergePatch(`{"spec":{"template":{"metadata":{"labels":{"extra":"x"}}}}}`),
		"another pod template annotation":  mergePatch(`{"spec":{"template":{"metadata":{"annotations":{"other":"x"}}}}}`),
		"a Deployment label":               mergePatch(`{"metadata":{"labels":{"extra":"x"}}}`),
		"a Deployment annotation":          mergePatch(`{"metadata":{"annotations":{"extra":"x"}}}`),
		"restarted-at in another form":     restart("2026-12-13T11:00:00+01:00"),
		"restarted-at removed":             mergePatch(fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{%q:null}}}}}`, keyRestart)),
		"restart and image in one request": mergePatch(`{"spec":{"template":{"metadata":{"annotations":{"takecare.agaetis.fr/restarted-at":"2026-12-13T12:00:00Z"}},"spec":{"containers":[{"name":"server","image":"example.invalid/other:1"}]}}}}`),
	}
	for name, p := range refused {
		if err := refusedBy(f.operator.Patch(ctx, deployment(), p), policyRestart); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := f.admin.Patch(ctx, deployment(), refused["the image"]); err != nil {
		t.Errorf("a person's change of the image: %v", err)
	}
}

// TestOperatorDeclarativeAgents: the operator writes declarative Agents
// only; a person's BYO Agent is not matched.
func TestOperatorDeclarativeAgents(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	if err := apply.Strict(ctx, f.operator, agent("doc", "Declarative")); err != nil {
		t.Errorf("a declarative Agent: %v", err)
	}
	if err := f.operator.Patch(ctx, agent("doc", "Declarative"), mergePatch(`{"spec":{"description":"d"}}`)); err != nil {
		t.Errorf("a declarative Agent updated: %v", err)
	}
	both := agent("both", "Declarative")
	both.Object["spec"].(map[string]any)["byo"] = map[string]any{"deployment": map[string]any{"image": "example.invalid/agent:1"}}
	refused := map[string]func() error{
		"a BYO Agent created":                 func() error { return f.operator.Create(ctx, agent("byo", "BYO")) },
		"a declarative Agent with a byo part": func() error { return f.operator.Create(ctx, both) },
		"a declarative Agent turned BYO": func() error {
			return f.operator.Patch(ctx, agent("doc", "Declarative"), mergePatch(`{"spec":{"type":"BYO","byo":{"deployment":{"image":"example.invalid/agent:1"}}}}`))
		},
	}
	for name, try := range refused {
		if err := refusedBy(try(), policyAgents); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := f.admin.Create(ctx, agent("persons-byo", "BYO")); err != nil {
		t.Errorf("a person's BYO Agent: %v", err)
	}
	if err := f.operator.Delete(ctx, agent("doc", "Declarative")); err != nil {
		t.Errorf("a declarative Agent deleted: %v", err)
	}
}
