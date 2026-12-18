// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

func bibAgent() engine.Agent {
	a := sampleAgent()
	s := bib.Sidecar{
		Image:      "cr.agentgateway.dev/agentgateway:v1.7.0@sha256:60216aafb03d37f94e952ff3d51d2f630a65b10ecaebdc0a864882f92610c45b",
		CPURequest: resource.MustParse("10m"), MemoryRequest: resource.MustParse("32Mi"), MemoryLimit: resource.MustParse("128Mi"),
		ReadinessPort: 15021,
	}
	a.Sidecar = &engine.Sidecar{Container: s.Container("agentgateway-proxy.takecare-system.svc:80"), Volumes: []corev1.Volume{bib.Volume()}}
	for i := range a.Tools {
		a.Tools[i].URL = bib.LoopbackURL() + "/mcp/takecare-system/doc/" + a.Tools[i].Connector
	}
	return a
}

// ADR 0030, decision 2: the Agent carries the sidecar and its token
// volume, its own container mounts nothing of them, its tool servers stop
// kagent's discovery, and the Bib is in the render hash.
func TestRenderBib(t *testing.T) {
	a := bibAgent()
	obj := renderAgent(a, map[string]string{agentLabel: a.Name}, "h", []string{"s1", "s2"})
	dep, _, _ := unstructured.NestedMap(obj.Object, "spec", "declarative", "deployment")
	extra, _ := dep["extraContainers"].([]any)
	volumes, _ := dep["volumes"].([]any)
	if len(extra) != 1 || len(volumes) != 1 {
		t.Fatalf("deployment = %v, want one extra container and one volume", dep)
	}
	if name, _, _ := unstructured.NestedString(extra[0].(map[string]any), "name"); name != bib.SidecarName {
		t.Errorf("extra container %s, want %s", name, bib.SidecarName)
	}
	if sources, _, _ := unstructured.NestedSlice(volumes[0].(map[string]any), "projected", "sources"); len(sources) != 1 {
		t.Errorf("volume = %v, want the projected token", volumes[0])
	}
	if _, mounted := dep["volumeMounts"]; mounted {
		t.Error("the agent's own container mounts the token")
	}
	for _, ts := range a.Tools {
		s := remoteMCPServer(a, ts, map[string]string{agentLabel: a.Name})
		if s.GetLabels()[discoveryLabel] != discoveryDisabled {
			t.Errorf("RemoteMCPServer %s labels %v, want discovery disabled", s.GetName(), s.GetLabels())
		}
	}
	plain := sampleAgent()
	if s := remoteMCPServer(plain, plain.Tools[0], map[string]string{agentLabel: plain.Name}); s.GetLabels()[discoveryLabel] != "" {
		t.Errorf("an agent without the Bib lost kagent's discovery: %v", s.GetLabels())
	}
	if d, _, _ := unstructured.NestedMap(renderAgent(plain, nil, "h", []string{"s1", "s2"}).Object, "spec", "declarative", "deployment"); d["extraContainers"] != nil || d["volumes"] != nil {
		t.Errorf("an agent without the Bib renders a sidecar: %v", d)
	}
	g := &Agents{}
	if g.Hash(a) == g.Hash(plain) {
		t.Error("the Bib is not in the render hash")
	}
	if g.Hash(a) != g.Hash(bibAgent()) {
		t.Error("the render hash is not stable")
	}
}

// kagent's CRD stores the sidecar as rendered, under strict field
// validation: a misspelled field of the container cannot pass (envtest).
func TestEnsureAgentWithBib(t *testing.T) {
	c := agentsClient(t)
	ctx := context.Background()
	g := &Agents{Client: c}
	a := bibAgent()
	for range 2 {
		if err := g.EnsureAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	agent := getAgent(ctx, t, c, a.Name)
	extra, _, _ := unstructured.NestedSlice(agent.Object, "spec", "declarative", "deployment", "extraContainers")
	if len(extra) != 1 {
		t.Fatalf("extraContainers = %v", extra)
	}
	args, _, _ := unstructured.NestedStringSlice(extra[0].(map[string]any), "args")
	if len(args) != 2 || args[0] != "--config" || args[1] != a.Sidecar.Container.Args[1] {
		t.Errorf("args = %v, want the configuration inline", args)
	}
	// The spec the API server stores is the render whole: an Agent with
	// the Bib is not drifted at rest (the same, without it, in
	// TestEnsureAgent).
	if h, err := g.RenderedHash(ctx, a); err != nil || h != g.Hash(a) {
		t.Errorf("rendered hash %q, %v", h, err)
	}
	if obj := getAgent(ctx, t, g.Client, a.Name); !sameJSON(obj.Object["spec"], renderAgent(a, agentLabels(a), g.Hash(a), namedTools(obj)).Object["spec"]) {
		t.Errorf("the stored spec differs from the render:\n%v", obj.Object["spec"])
	}
	server := &unstructured.Unstructured{}
	server.SetGroupVersionKind(remoteMCPServerGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: engineNS, Name: serverOf(t, a, 0)}, server); err != nil {
		t.Fatal(err)
	}
	if server.GetLabels()[discoveryLabel] != discoveryDisabled {
		t.Errorf("labels %v, want kagent's discovery disabled", server.GetLabels())
	}
}
