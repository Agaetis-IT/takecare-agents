// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// The Bib sidecar's image is the gateway's own data-plane image (ADR 0030,
// decision 2): the pinned tag is AGENTGATEWAY_VERSION's, held by digest.
// The chart smoke holds the digest at the running proxy's imageID.
func TestBibSidecarPin(t *testing.T) {
	env := versionsEnv(t)
	want := regexp.MustCompile(`^cr\.agentgateway\.dev/agentgateway:` + regexp.QuoteMeta(env["AGENTGATEWAY_VERSION"]) + `@sha256:[0-9a-f]{64}$`)
	if img := env["AGENTGATEWAY_IMAGE"]; !want.MatchString(img) {
		t.Errorf("AGENTGATEWAY_IMAGE = %q, want the agentgateway image at AGENTGATEWAY_VERSION %s by digest", img, env["AGENTGATEWAY_VERSION"])
	}
}

// bibArgs are the operator's --bib-sidecar-* arguments in a render.
func bibArgs(t *testing.T, args ...string) []string {
	t.Helper()
	for _, d := range ofKind(render(t, releaseName, args...), "Deployment") {
		if d.GetName() != operatorName {
			continue
		}
		var c []string
		for _, a := range containerArgs(t, d.Object) {
			if strings.HasPrefix(a, "--bib-sidecar-") {
				c = append(c, a)
			}
		}
		slices.Sort(c)
		return c
	}
	t.Fatal("no operator Deployment rendered")
	return nil
}

func containerArgs(t *testing.T, obj map[string]any) []string {
	t.Helper()
	spec, _ := obj["spec"].(map[string]any)
	tmpl, _ := spec["template"].(map[string]any)
	pod, _ := tmpl["spec"].(map[string]any)
	cs, _ := pod["containers"].([]any)
	var out []string
	for _, c := range cs {
		for _, a := range c.(map[string]any)["args"].([]any) {
			out = append(out, a.(string))
		}
	}
	return out
}

// Both profiles pass the pinned image and the agreed resources and port to
// the operator; a mirror (global.imageRegistry) rewrites the registry like
// the other pinned images.
func TestBibSidecarOperatorArgs(t *testing.T) {
	img := versionsEnv(t)["AGENTGATEWAY_IMAGE"]
	want := func(image string) []string {
		return []string{
			"--bib-sidecar-cpu-request=10m",
			"--bib-sidecar-image=" + image,
			"--bib-sidecar-memory-limit=128Mi",
			"--bib-sidecar-memory-request=32Mi",
			"--bib-sidecar-readiness-port=15021",
		}
	}
	for _, p := range profiles {
		args := profileArgs(p)
		if p == profileProd {
			args = append(args, prodSets...)
		}
		if diff := cmp.Diff(want(img), bibArgs(t, args...)); diff != "" {
			t.Errorf("%s: operator's Bib arguments (-want +got):\n%s", p, diff)
		}
	}
	mirrored := "mirror.example.com/" + strings.TrimPrefix(img, "cr.agentgateway.dev/")
	if diff := cmp.Diff(want(mirrored), bibArgs(t, append(profileArgs("demo"), flagSet, "global.imageRegistry=mirror.example.com")...)); diff != "" {
		t.Errorf("with a mirror (-want +got):\n%s", diff)
	}
}
