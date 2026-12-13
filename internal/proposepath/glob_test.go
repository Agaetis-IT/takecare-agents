// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package proposepath

import (
	"regexp"
	"strings"
	"testing"
)

const appsYAML = "apps/**/*.yaml"

func TestRegexp(t *testing.T) {
	for _, tc := range []struct {
		globs     []string
		match, no []string
	}{
		{
			globs: []string{appsYAML},
			match: []string{"apps/web.yaml", "apps/a/web.yaml", "apps/a/b/c/web.yaml", "apps/a/.yaml"},
			no:    []string{"apps.yaml", "web.yaml", "x/apps/web.yaml", "apps/web.yml", "apps/web.yaml/x", "Apps/web.yaml", "apps/web.yamlx", "apps/webxyaml"},
		},
		{
			globs: []string{"charts/*/values*.yaml"},
			match: []string{"charts/a/values.yaml", "charts/a/values-prod.yaml"},
			no:    []string{"charts/values.yaml", "charts/a/b/values.yaml", "charts/a/Chart.yaml"},
		},
		{
			globs: []string{"**/kustomization.yaml"},
			match: []string{"kustomization.yaml", "a/kustomization.yaml", "a/b/kustomization.yaml"},
			no:    []string{"xkustomization.yaml", "a/kustomization.yml"},
		},
		{
			globs: []string{"deploy/**"},
			match: []string{"deploy/a", "deploy/a/b.yaml"},
			no:    []string{"deploy", "deploy/", "x/deploy/a"},
		},
		{
			globs: []string{"**"},
			match: []string{"a", "a/b/c.yaml"},
		},
		{
			globs: []string{"a/**/b/**/c.json"},
			match: []string{"a/b/c.json", "a/x/b/y/z/c.json"},
			no:    []string{"a/c.json", "a/b/x.json"},
		},
		{
			// Every character outside the glob alphabet is literal.
			globs: []string{"v1.2/x-y_z.yaml"},
			match: []string{"v1.2/x-y_z.yaml"},
			no:    []string{"v1x2/x-y_z.yaml", "v1.2/x-y_zxyaml"},
		},
		{
			globs: []string{"a/*.yaml", "b/*.json"},
			match: []string{"a/x.yaml", "b/x.json"},
			no:    []string{"a/x.json", "b/x.yaml"},
		},
	} {
		t.Run(strings.Join(tc.globs, ","), func(t *testing.T) {
			re := regexp.MustCompile(Regexp(tc.globs))
			for _, p := range tc.match {
				if !re.MatchString(p) {
					t.Errorf("%s does not match %q", re, p)
				}
			}
			for _, p := range tc.no {
				if re.MatchString(p) {
					t.Errorf("%s matches %q", re, p)
				}
			}
		})
	}
}

// The expression is the server's and the route's: its text is fixed.
func TestRegexpText(t *testing.T) {
	got := Regexp([]string{appsYAML, "charts/*/values.yaml"})
	want := `^(?:apps/(?:[^/]+/)*[^/]*\.yaml|charts/[^/]*/values\.yaml)$`
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// globRE is the connector's pattern on each glob (api/v1alpha1).
var globRE = regexp.MustCompile(`^[A-Za-z0-9_.*-]+(/[A-Za-z0-9_.*-]+)*$`)

// Every glob the connector accepts gives an expression that compiles, is
// exact without a wildcard and stays anchored at the start.
func FuzzRegexp(f *testing.F) {
	for _, s := range []string{appsYAML, "**", "a*b*c/d", "x.y", "**/k.yaml"} {
		f.Add(s, "apps/a/b.yaml")
	}
	f.Fuzz(func(t *testing.T, g, p string) {
		if !globRE.MatchString(g) || len(g) > 256 {
			return
		}
		re, err := regexp.Compile(Regexp([]string{g}))
		if err != nil {
			t.Fatalf("glob %q: %v", g, err)
		}
		if !strings.Contains(g, "*") && re.MatchString(p) != (p == g) {
			t.Errorf("glob %q without a wildcard matches %q: %v", g, p, p != g)
		}
		// Anchored: a match starts with the glob's literal head.
		head, _, _ := strings.Cut(g, "*")
		if re.MatchString(p) && !strings.HasPrefix(p, head) {
			t.Errorf("glob %q matches %q, which does not start with %q", g, p, head)
		}
	})
}
