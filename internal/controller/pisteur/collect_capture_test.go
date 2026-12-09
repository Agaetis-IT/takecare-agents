// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// The lists the collector reads, as kubernetes-mcp-server v0.0.67 really
// answers resources_list: the structured content the Pisteur's bench
// captured on k3d with readRBAC on (test/pisteur, TestCapture), a few items
// of each kept as they came. A table's columns differ by kind; the
// collector reads the name, the namespace of a namespaced kind and the
// labels, and an object without labels says "<none>".
func TestParseListOfTheServersRealAnswers(t *testing.T) {
	// An item's name and how many labels it carries.
	type item struct {
		name   string
		labels int
	}
	const benchAgent, addonRBAC = "bench-admin-everywhere", "takecare-addon-kubernetes-rbac"
	for _, tc := range []struct {
		file      string
		kind      [2]string
		namespace string
		want      []item
	}{
		{"resources_list-pod.json", objPod, "pisteur-bench", []item{{benchAgent + "-0", 2}}},
		{"resources_list-clusterrole.json", objClusterRole, "", []item{{tClusterAdmin, 1}, {addonRBAC, 8}, {"view", 2}}},
		// The second one has no label: "<none>", read as none.
		{"resources_list-clusterrolebinding.json", objClusterRoleBinding, "", []item{{tClusterAdmin, 1}, {"pisteur-" + benchAgent, 0}, {addonRBAC, 8}}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			listed, err := parseList(mcp.Result{Text: "table", Structured: raw}, tc.kind, tc.namespace)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]item, 0, len(listed))
			for _, l := range listed {
				if l.Labels == nil {
					t.Errorf("%s: its labels are not known, where the answer names them", l.Name)
				}
				got = append(got, item{l.Name, len(l.Labels)})
			}
			if d := cmp.Diff(tc.want, got, cmp.AllowUnexported(item{})); d != "" {
				t.Errorf("items (-want +got):\n%s", d)
			}
			// A pod is known as an agent's by the two labels kagent sets.
			if tc.kind == objPod && (listed[0].Labels[labelKagentApp] != kagentAppValue || listed[0].Labels[labelKagentAgent] != benchAgent) {
				t.Errorf("the pod's labels: %v", listed[0].Labels)
			}
			// The same answer for another kind or namespace is refused.
			if _, err := parseList(mcp.Result{Structured: raw}, objRoleBinding, "another"); err == nil {
				t.Error("the answer is taken for a list of another kind")
			}
		})
	}
}
