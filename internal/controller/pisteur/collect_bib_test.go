// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const testBibImage = "agw@sha256:1"

func agentWith(extra ...any) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{tSpec: map[string]any{tDeclarative: map[string]any{}}}}
	if extra != nil {
		_ = unstructured.SetNestedSlice(o.Object, extra, tSpec, tDeclarative, "deployment", "extraContainers")
	}
	return o
}

// extraContainer is an Agent's extra container as kagent holds it.
func extraContainer(name, image string, args ...any) map[string]any {
	c := map[string]any{"name": name, "image": image}
	if args != nil {
		c["args"] = args
	}
	return c
}

// The Pisteur reads the Bib sidecar from the Agent alone (ADR 0030,
// decision 9): its one extra container, by name, with the configuration
// that follows --config.
func TestSidecarOf(t *testing.T) {
	bibC := extraContainer("takecare-bib", testBibImage, "--config", `{"routes":[]}`)
	if s := sidecarOf(agentWith(bibC)); s == nil || s.Image != testBibImage || s.Config != `{"routes":[]}` {
		t.Fatalf("sidecarOf = %+v, want the image and the configuration", s)
	}
	if s := sidecarOf(agentWith(extraContainer("takecare-bib", testBibImage, "-c", "{}"))); s == nil || s.Config != "{}" {
		t.Fatalf("sidecarOf with -c = %+v", s)
	}
	for name, o := range map[string]*unstructured.Unstructured{
		"none":            agentWith(),
		"another name":    agentWith(extraContainer("proxy", testBibImage)),
		"two containers":  agentWith(bibC, extraContainer("proxy", "x")),
		"not a container": agentWith("takecare-bib"),
	} {
		if s := sidecarOf(o); s != nil {
			t.Errorf("%s: sidecarOf = %+v, want nil", name, s)
		}
	}
}
