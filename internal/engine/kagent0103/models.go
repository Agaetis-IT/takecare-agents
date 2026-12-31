// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package kagent0103 implements the engine boundary for kagent 0.10.7
// (ADR 0007). It writes kagent objects as unstructured content with the
// field names validated by spike 001, without kagent's Go module (its API
// moves before 1.0 and its dependency tree is heavy), and asks the API
// server to refuse unknown fields: a structural CRD would otherwise drop a
// misspelled field without a word.
package kagent0103

import (
	"context"
	"fmt"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// Kind is the engine's name in the records it runs (EngineRun.Kind).
const Kind = "kagent"

// The kagent API group and version of 0.10.7.
const (
	kagentGroup   = "kagent.dev"
	kagentVersion = "v1alpha2"
	// conditionAccepted is set by kagent once it translated an object.
	conditionAccepted = "Accepted"
)

var modelConfigGVK = schema.GroupVersionKind{Group: kagentGroup, Version: kagentVersion, Kind: "ModelConfig"}

// RBAC the engine's objects need, in the engine namespace only. The kagent
// group is named here and nowhere else outside this package (ADR 0007).
//
// +kubebuilder:rbac:groups=kagent.dev,resources=modelconfigs,verbs=get;list;watch;create;patch;delete,namespace=kagent

// Models provisions kagent ModelConfigs.
type Models struct {
	Client client.Client

	// mu guards refused: the ModelConfigs whose apply the operator's own
	// admission policies refused at the last EnsureModel, by key.
	mu      sync.Mutex
	refused map[client.ObjectKey]bool
}

var _ engine.Models = (*Models)(nil)

// OwnedTypes implements engine.Models.
func (*Models) OwnedTypes() []schema.GroupVersionKind {
	return []schema.GroupVersionKind{modelConfigGVK}
}

// EnsureModel writes one ModelConfig: OpenAI provider, the gateway as base
// URL, the dummy key Secret (ADR 0004: kagent never sees the provider key).
func (m *Models) EnsureModel(ctx context.Context, model engine.Model) error {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(modelConfigGVK)
	obj.SetName(model.Name)
	obj.SetNamespace(model.Namespace)
	obj.SetLabels(model.Labels)
	if model.Owner.UID != "" {
		obj.SetOwnerReferences([]metav1.OwnerReference{model.Owner})
	}
	obj.Object["spec"] = map[string]any{
		"provider":        "OpenAI",
		"model":           model.Model,
		"apiKeySecret":    model.DummyKeySecret,
		"apiKeySecretKey": model.DummyKeyField,
		"openAI": map[string]any{
			"baseUrl":   model.GatewayURL,
			"apiFormat": "chatCompletions",
		},
		// kagent 0.10.7's Python runtime leaves one model connection open
		// per turn and closes it late, a second time: that close can fall
		// on another connection and lose the turn's tools
		// (python/cpython#130141). Closed after each answer, none is left.
		// Remove it, here and in the operator's admission policy, once
		// kagent's runtime closes its model client or runs a fixed Python.
		"defaultHeaders": map[string]any{"Connection": "close"},
	}
	// A refusal by the operator's own admission policies is no error: the
	// ModelConfig holds what the operator does not render, which the
	// role reports (ModelReadiness) rather than failing at every
	// reconcile; the next call tries again.
	err := apply.Strict(ctx, m.Client, obj)
	key := client.ObjectKeyFromObject(obj)
	m.mu.Lock()
	defer m.mu.Unlock()
	if ownRefusal(err) {
		if m.refused == nil {
			m.refused = map[client.ObjectKey]bool{}
		}
		m.refused[key] = true
		return nil
	}
	delete(m.refused, key)
	return err
}

// DeleteModel deletes a ModelConfig; one already gone is no error.
func (m *Models) DeleteModel(ctx context.Context, namespace, name string) error {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(modelConfigGVK)
	obj.SetName(name)
	obj.SetNamespace(namespace)
	if err := m.Client.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete ModelConfig %s/%s: %w", namespace, name, err)
	}
	m.mu.Lock()
	delete(m.refused, client.ObjectKey{Namespace: namespace, Name: name})
	m.mu.Unlock()
	return nil
}

// ModelRefused says whether the operator's own admission policies refused
// the last apply of the ModelConfig (EnsureModel): a new agent is not
// written on a ModelConfig the operator did not render
// (roleagent.Apply).
func (m *Models) ModelRefused(namespace, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refused[client.ObjectKey{Namespace: namespace, Name: name}]
}

// ModelReadiness reads the ModelConfig's Accepted condition.
func (m *Models) ModelReadiness(ctx context.Context, namespace, name string) (engine.Readiness, error) {
	if m.ModelRefused(namespace, name) {
		return engine.Readiness{Reason: engine.ReasonObjectDrifted, Message: fmt.Sprintf(
			"ModelConfig %s/%s holds what the operator does not render, and the operator's admission policies refused its apply; deleting it lets the operator write it again",
			namespace, name)}, nil
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(modelConfigGVK)
	if err := m.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return engine.Readiness{Reason: "ModelConfigMissing", Message: fmt.Sprintf("ModelConfig %s/%s does not exist", namespace, name)}, nil
		}
		return engine.Readiness{}, fmt.Errorf("get ModelConfig %s/%s: %w", namespace, name, err)
	}
	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, c := range conditions {
		cond, ok := c.(map[string]any)
		if !ok || cond["type"] != conditionAccepted {
			continue
		}
		reason, _ := cond["reason"].(string)
		message, _ := cond["message"].(string)
		return engine.Readiness{Ready: cond["status"] == "True", Reason: reason, Message: message}, nil
	}
	return engine.Readiness{Reason: "ModelConfigPending", Message: fmt.Sprintf("ModelConfig %s/%s has no Accepted condition yet", namespace, name)}, nil
}
