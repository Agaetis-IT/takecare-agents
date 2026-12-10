// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/bib"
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

// The operator's own Bib (ADR 0030, decision 5; spec 16 §17.1 lot B2): its
// pod mounts a projected token of the Bib's audience and lifetime where
// the code reads it (bib.TokenPath), read-only, in both profiles and with
// a CA bundle too; its subject comes from the downward API. No value sets
// any of it.
func TestOperatorBibToken(t *testing.T) {
	for _, args := range [][]string{
		profileArgs("demo"),
		append(profileArgs(profileProd), prodSets...),
		append(profileArgs("demo"), flagSet, "global.caBundle.configMapName=ca", flagSet, "global.caBundle.key=ca.crt"),
	} {
		var d map[string]any
		for _, o := range ofKind(render(t, releaseName, args...), "Deployment") {
			if o.GetName() == operatorName {
				d = o.Object
			}
		}
		if d == nil {
			t.Fatal("no operator Deployment rendered")
		}
		pod := d["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
		c := pod["containers"].([]any)[0].(map[string]any)
		var mount map[string]any
		for _, m := range c["volumeMounts"].([]any) {
			if m.(map[string]any)["name"] == bib.TokenVolume {
				mount = m.(map[string]any)
			}
		}
		if mount == nil || mount["mountPath"] != filepath.Dir(bib.TokenPath) || mount["readOnly"] != true {
			t.Errorf("%v: the token's mount = %v, want %s read-only", args, mount, filepath.Dir(bib.TokenPath))
		}
		var source map[string]any
		for _, v := range pod["volumes"].([]any) {
			if v.(map[string]any)["name"] == bib.TokenVolume {
				srcs := v.(map[string]any)["projected"].(map[string]any)["sources"].([]any)
				if len(srcs) == 1 {
					source, _ = srcs[0].(map[string]any)["serviceAccountToken"].(map[string]any)
				}
			}
		}
		want := map[string]any{"audience": bib.Audience, "expirationSeconds": float64(bib.TokenSeconds), keyPath: filepath.Base(bib.TokenPath)}
		if diff := cmp.Diff(want, normalize(source)); diff != "" {
			t.Errorf("%v: the projected token (-want +got):\n%s", args, diff)
		}
		found := false
		for _, e := range c["env"].([]any) {
			env := e.(map[string]any)
			if env["name"] == "OPERATOR_SERVICE_ACCOUNT" {
				found = fmt.Sprint(env["valueFrom"]) == "map[fieldRef:map[fieldPath:spec.serviceAccountName]]"
			}
		}
		if !found {
			t.Errorf("%v: OPERATOR_SERVICE_ACCOUNT is not the pod's serviceAccountName", args)
		}
	}
}

// normalize gives numbers one type, whatever the YAML decoder chose.
// keyPath is a projected source's file name within its volume.
const keyPath = "path"

func normalize(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		switch n := v.(type) {
		case int64:
			out[k] = float64(n)
		case int:
			out[k] = float64(n)
		default:
			out[k] = v
		}
	}
	return out
}
