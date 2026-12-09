// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"slices"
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
	if s := sidecarOf(agentWith(bibC)); s == nil || s.Image != testBibImage || !slices.Equal(s.Args, []string{"--config", `{"routes":[]}`}) || s.Command != nil {
		t.Fatalf("sidecarOf = %+v, want the image and the arguments", s)
	}
	// The command and every argument are kept for the checks to judge, a
	// configuration file among them (internal/pisteur, Sidecar.Config).
	withCommand := extraContainer("takecare-bib", testBibImage, "-c", "{}", "-f", "/etc/x.yaml")
	withCommand["command"] = []any{"/bin/sh"}
	if s := sidecarOf(agentWith(withCommand)); s == nil || len(s.Args) != 4 || !slices.Equal(s.Command, []string{"/bin/sh"}) {
		t.Fatalf("sidecarOf with a command and a file = %+v", s)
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
