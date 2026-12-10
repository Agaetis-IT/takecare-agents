// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package takecaredoc

import (
	"context"
	"slices"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// orderEngine records the order of the applies renderAgent makes; every
// other method of the interfaces is left unimplemented.
type orderEngine struct {
	engine.Agents
	engine.Models
	rendered string
	calls    *[]string
}

func (o orderEngine) RenderedHash(context.Context, string, string) (string, error) {
	return o.rendered, nil
}

func (o orderEngine) Hash(engine.Agent) string { return "new" }

func (o orderEngine) EnsureAgent(context.Context, engine.Agent) error {
	*o.calls = append(*o.calls, agentGVK.Kind)
	return nil
}

func (o orderEngine) EnsureModel(context.Context, engine.Model) error {
	*o.calls = append(*o.calls, modelConfigGVK.Kind)
	return nil
}

// ADR 0030, decision 8, one roll: a new agent needs its model
// configuration first; an existing agent whose render changes gets its new
// template first, then the model configuration naming the sidecar's
// loopback, so that kagent never rolls the old template once more without
// the sidecar.
func TestRenderAgentOrder(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, rendered string
		want           []string
	}{
		{"a new agent", "", []string{modelConfigGVK.Kind, agentGVK.Kind}},
		{"an existing agent's new render", "old", []string{agentGVK.Kind, modelConfigGVK.Kind}},
		{"the render unchanged", "new", []string{modelConfigGVK.Kind}},
	} {
		var calls []string
		e := orderEngine{rendered: tt.rendered, calls: &calls}
		r := &Reconciler{
			Client: fake.NewClientBuilder().WithScheme(scheme).Build(),
			Engine: e, Models: e,
			Now: func() time.Time { return time.Unix(0, 0) },
		}
		d := &v1alpha1.TakeCareDoc{Name: agent, Namespace: ns}
		if _, err := r.renderAgent(context.Background(), d, engine.Agent{Namespace: engineNS, Name: agent}, engine.Model{}, &status{}); err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if !slices.Equal(calls, tt.want) {
			t.Errorf("%s: applies %v, want %v", tt.name, calls, tt.want)
		}
	}
}
