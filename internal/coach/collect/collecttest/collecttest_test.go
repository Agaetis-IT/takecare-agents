// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collecttest

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

const (
	example      = "testdata/cases/hpa-missing-cpu-request"
	answersFile  = "answers.yaml"
	caseFile     = "case.yaml"
	expectedFile = "expected.yaml"
)

// caseWith copies the example case, with some files replaced; an empty
// content removes the file.
func caseWith(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	all := map[string]string{}
	for _, name := range []string{caseFile, "objects.yaml", answersFile, expectedFile} {
		raw, err := os.ReadFile(filepath.Join(example, name)) //nolint:gosec // the example case, by name
		if err != nil {
			t.Fatal(err)
		}
		all[name] = string(raw)
	}
	maps.Copy(all, files)
	for name, content := range all {
		if content == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A case the runner cannot take as written is refused, never run as
// something else.
func TestLoadRefuses(t *testing.T) {
	const listed = "- {tool: resources_list, apiVersion: v1, kind: LimitRange, namespace: shop, "
	for _, tc := range []struct {
		name, file, content, want string
	}{
		{"no case.yaml", caseFile, "", "no such file"},
		{"no expected.yaml", expectedFile, "", "no such file"},
		{"an unknown key in case.yaml", caseFile, "description: x\nnew: 1\n", `unknown field "new"`},
		{"an unknown key in expected.yaml", expectedFile, "finding: []\n", `unknown field "finding"`},
		{"an unknown key in answers.yaml", answersFile, listed + "failure: timeout}\n", `unknown field "failure"`},
		{"an answer with no outcome", answersFile, strings.TrimSuffix(listed, ", ") + "}\n", "exactly one of"},
		{"an answer with two outcomes", answersFile, listed + "fail: timeout, result: {}}\n", "exactly one of"},
		{"an unknown failure", answersFile, listed + "fail: slow}\n", `not "slow"`},
		{"a call answered twice", answersFile, listed + "fail: timeout}\n" + listed + "fail: timeout}\n", "answered twice"},
		{"a call the collector never sends", answersFile, "- {tool: pods_list, apiVersion: v1, kind: Pod, namespace: shop, fail: timeout}\n", "not a call"},
		{"a recording that does not exist", answersFile, listed + "file: nothing.json}\n", "read a recorded answer"},
		{"an object without a namespace", "objects.yaml", "apiVersion: v1\nkind: LimitRange\nmetadata: {name: x}\n", "lacks"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(caseWith(t, map[string]string{tc.file: tc.content}))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("load = %v, want an error with %q", err, tc.want)
			}
		})
	}
	if _, err := caseDirs(t.TempDir()); err == nil {
		t.Error("a root with no case folder is accepted")
	}
}

// A result that differs, a list left out that is not empty, and a raw
// answer never asked for each fail the case.
func TestCheck(t *testing.T) {
	ask := func(c *loaded) {
		_, _ = c.replay.Call(context.Background(), c.input.Clusters[0].Endpoint, toolList, map[string]any{
			"apiVersion": "autoscaling.k8s.io/v1", "kind": "VerticalPodAutoscaler", "namespace": "shop",
		})
	}
	fresh := func() *loaded {
		c, err := load(example)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := fresh()
	if err := c.check(c.expected); err == nil || !strings.Contains(err.Error(), "never asked for") {
		t.Errorf("check with an unused raw answer = %v", err)
	}
	ask(c)
	if err := c.check(c.expected); err != nil {
		t.Errorf("check of the expected result = %v", err)
	}
	c = fresh()
	ask(c)
	got := c.expected
	got.Changes = []v1alpha1.PeakChange{{ID: "c-1"}}
	if err := c.check(got); err == nil || !strings.Contains(err.Error(), "c-1") {
		t.Errorf("check with a change expected.yaml leaves out = %v", err)
	}
}

func TestReplay(t *testing.T) {
	c, err := load(caseWith(t, map[string]string{answersFile: `
- {tool: resources_list, apiVersion: v1, kind: LimitRange, namespace: shop, fail: timeout}
- {tool: resources_list, apiVersion: v1, kind: ResourceQuota, namespace: shop, fail: notAllowed}
`}))
	if err != nil {
		t.Fatal(err)
	}
	ask := func(tool, apiVersion, kind, name string) (mcp.Result, error) {
		args := map[string]any{"apiVersion": apiVersion, "kind": kind, "namespace": "shop"}
		if name != "" {
			args["name"] = name
		}
		return c.replay.Call(t.Context(), c.input.Clusters[0].Endpoint, tool, args)
	}
	if _, err := ask(toolList, "v1", "LimitRange", ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timeout gives %v", err)
	}
	if _, err := ask(toolList, "v1", "ResourceQuota", ""); !errors.Is(err, mcp.ErrCallForbidden) {
		t.Errorf("notAllowed gives %v", err)
	}
	res, err := ask(toolList, "apps/v1", "Deployment", "")
	if err != nil || res.Texts != 1 || strings.Contains(string(res.Structured), "containers") || !strings.Contains(string(res.Structured), `"Name":"checkout-api"`) {
		t.Errorf("a list gives names only: %s, %v", res.Structured, err)
	}
	if res, err = ask(toolGet, "apps/v1", "Deployment", "checkout-api"); err != nil || !strings.Contains(string(res.Structured), `"containers"`) {
		t.Errorf("a get gives the whole object: %s, %v", res.Structured, err)
	}
	if res, err = ask(toolGet, "apps/v1", "Deployment", "gone"); err != nil || !res.IsError || res.Texts != 1 || !strings.Contains(res.Text, "not found") {
		t.Errorf("a get of nothing: %+v, %v", res, err)
	}
	if res, err = ask(toolList, "apps/v1", "StatefulSet", ""); err != nil || res.IsError || res.Text != "" || res.Structured != nil {
		t.Errorf("a list of nothing: %+v, %v", res, err)
	}
}

// The example case runs whole, as an acceptance case does.
func TestExample(t *testing.T) { RunAll(t, "testdata/cases") }
