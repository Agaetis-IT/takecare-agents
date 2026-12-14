// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

// A SandboxAgent of the engine's namespace aimed at a provider: AGT-03 on
// the SandboxAgent, read straight from the API server at the sweep (spec 17
// §5.2, as built).
func TestSandboxAgent(t *testing.T) {
	h := start(t)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		GuardrailCommonSpec: v1alpha1.GuardrailCommonSpec{Level: v1alpha1.LevelPractitioner},
		Masking:             v1alpha1.Masking{Builtins: []v1alpha1.MaskingBuiltin{"CreditCard"}},
		Caps:                v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: new(int32(60))}},
	}}))
	mc := &unstructured.Unstructured{}
	mc.SetGroupVersionKind(modelConfigGVK)
	mc.SetName("direct")
	mc.SetNamespace(engineNS)
	mc.Object["spec"] = map[string]any{"provider": "OpenAI", "model": "m", "apiKeySecret": "real-key", "apiKeySecretKey": "k",
		"openAI": map[string]any{"baseUrl": "https://api.openai.com/v1"}}
	h.must(h.c.Create(h.ctx, mc))
	sa := &unstructured.Unstructured{}
	sa.SetGroupVersionKind(SandboxAgentGVK)
	sa.SetName("sandboxed")
	sa.SetNamespace(engineNS)
	sa.Object["spec"] = map[string]any{"type": "Declarative", "description": "sandboxed",
		"declarative": map[string]any{"modelConfig": "direct", "systemMessage": "s"}}
	h.must(h.c.Create(h.ctx, sa))
	h.pisteur(nil)
	// The harness's platform exports no traces: TRC-01 on every agent; and
	// a customer's agent is AGT-02's.
	p := h.sweptWith("AGT-02 NoIdentityMarker", "AGT-03 NotGateway", "TRC-01 NoTraceExport")
	if o := p.Status.Findings[0].Object; o.Kind != SandboxAgentGVK.Kind || o.Name != "sandboxed" || o.Namespace != engineNS {
		t.Errorf("AGT-03 on %+v, want the SandboxAgent", o)
	}
}

// stubClient lists the agents' pods and Agents from a cache with no
// SandboxAgent; stubReader is the API server.
type stubClient struct {
	client.Client
	agents []unstructured.Unstructured
}

func (s stubClient) List(_ context.Context, list client.ObjectList, _ ...client.ListOption) error {
	switch l := list.(type) {
	case *corev1.PodList:
	case *unstructured.UnstructuredList:
		if l.GetKind() == AgentGVK.Kind+"List" {
			l.Items = append(l.Items, s.agents...)
		}
	}
	return nil
}

type stubReader struct {
	client.Reader
	sandboxAgents []unstructured.Unstructured
	missing       bool
}

func (s stubReader) List(_ context.Context, list client.ObjectList, _ ...client.ListOption) error {
	l, ok := list.(*unstructured.UnstructuredList)
	if !ok || l.GetKind() != SandboxAgentGVK.Kind+"List" {
		return nil
	}
	if s.missing {
		return &meta.NoKindMatchError{GroupKind: SandboxAgentGVK.GroupKind(), SearchedVersions: []string{SandboxAgentGVK.Version}}
	}
	l.Items = append(l.Items, s.sandboxAgents...)
	return nil
}

// SandboxAgents come from the API reader, never the cache, and an engine
// without their CRD still gives its Agents (spec 17 §17).
func TestCollectSandboxAgents(t *testing.T) {
	object := func(gvk schema.GroupVersionKind, name string) unstructured.Unstructured {
		u := unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetName(name)
		u.SetNamespace(engineNS)
		return u
	}
	agents := []unstructured.Unstructured{object(AgentGVK, "a")}
	sandboxes := []unstructured.Unstructured{object(SandboxAgentGVK, "s")}
	for _, tc := range []struct {
		name    string
		missing bool
		want    []string
	}{
		{"with the CRD", false, []string{"Agent/a", "SandboxAgent/s"}},
		{"without the CRD", true, []string{"Agent/a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Reconciler{
				Client:          stubClient{agents: agents},
				Reader:          stubReader{sandboxAgents: sandboxes, missing: tc.missing},
				EngineNamespace: engineNS,
			}
			inv := &pisteur.Inventory{}
			if err := r.collectAgents(t.Context(), inv); err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(inv.Agents))
			for _, a := range inv.Agents {
				got = append(got, a.Ref.Kind+"/"+a.Ref.Name)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("agents %v, want %v", got, tc.want)
			}
		})
	}
}
