// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	mecanoagent "github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// widestPaths are a repository's paths at the API's bounds (8 globs of 128
// characters) in the characters that grow most in the rule: a `.` is three
// characters there (`\\.` once quoted), a `*` five (`[^/]*`).
func widestPaths() []string {
	out := make([]string, 8)
	for j := range out {
		out[j] = strconv.Itoa(j) + strings.Repeat(".*", 63) + "."
	}
	return out
}

// widestRepos are n repositories with widestPaths and names of 255
// characters, the API's maxima.
func widestRepos(n int) []v1alpha1.ProposeRepository {
	names := make([]string, n)
	for i := range names {
		name := fmt.Sprintf("acme/r%02d", i)
		names[i] = name + strings.Repeat("x", 255-len(name))
	}
	out := proposeRepos(names...)
	for i := range out {
		out[i].Paths = widestPaths()
	}
	return out
}

// ordinaryRepos are n repositories of 8 ordinary globs each.
func ordinaryRepos(n int) []v1alpha1.ProposeRepository {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("acme/deploy-%02d", i)
	}
	paths := make([]string, 0, 8)
	for j := range 8 {
		paths = append(paths, fmt.Sprintf("apps/team-%d/**/*.yaml", j))
	}
	out := proposeRepos(names...)
	for i := range out {
		out[i].Paths = paths
	}
	return out
}

func callsLength(repos []v1alpha1.ProposeRepository) int {
	sorted := slices.Clone(repos)
	slices.SortFunc(sorted, func(a, b v1alpha1.ProposeRepository) int { return strings.Compare(a.Repository, b.Repository) })
	return len(routes.CallsExpression(ProposeCallRule(sorted)))
}

// The propose route's rule is one matchExpressions item, which the gateway's
// CRD caps at 16384 characters. Red before: 16 repositories at the API's
// bounds gave a rule the API server refuses, and the Mécano rendered it,
// failing the write of every later route at each reconcile. Past the cap no
// propose route is rendered, propose_change is not given to the agent, and
// a blind spot names the connector and the rule's length; within it, the
// route is rendered as before.
func TestProposeRuleSize(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		repos []v1alpha1.ProposeRepository
		fits  bool
	}{
		// Three repositories at the API's maxima always fit; four do not.
		{"three widest repositories", widestRepos(3), true},
		{"four widest repositories", widestRepos(4), false},
		{"sixteen widest repositories", widestRepos(16), false},
		{"sixteen ordinary repositories", ordinaryRepos(16), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := callsLength(tc.repos)
			t.Logf("rule of %d characters", n)
			if fits := n <= routes.MaxExpressionLength; fits != tc.fits {
				t.Fatalf("a rule of %d characters fits = %v, the test needs %v", n, fits, tc.fits)
			}
			m := &v1alpha1.TakeCareMecano{Name: mecanoName, Namespace: ns}
			practitioner(m)
			m.Spec.Maintenance.Repositories = nil
			for _, r := range tc.repos {
				m.Spec.Maintenance.Repositories = append(m.Spec.Maintenance.Repositories, v1alpha1.MaintenanceRepository{Connector: connPropose, Repository: r.Repository})
			}
			role := RoleOf(m)
			conn := readyProposeConnector(func(c *v1alpha1.TakeCareConnector) { c.Spec.Propose.Repositories = tc.repos })
			// The gateway enforces the very rule, so only the size can close
			// the route.
			sorted := slices.Clone(tc.repos)
			slices.SortFunc(sorted, func(a, b v1alpha1.ProposeRepository) int { return strings.Compare(a.Repository, b.Repository) })
			policy := enforcedPolicy(role)
			if err := unstructured.SetNestedStringSlice(policy.Object, []string{routes.CallsExpression(ProposeCallRule(sorted))},
				"spec", "traffic", "authorization", "policy", "matchExpressions"); err != nil {
				t.Fatal(err)
			}
			r := &Reconciler{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(conn, policy).Build()}
			b := binding{agent: map[string][]string{}, types: map[v1alpha1.ConnectorType]bool{}, content: map[string]bool{}}
			if err := r.propose(context.Background(), m, v1alpha1.LevelPractitioner, role, equipment.Resolution{}, &b); err != nil {
				t.Fatal(err)
			}
			spots := strings.Join(b.unavailable, " | ")
			tooLarge := fmt.Sprintf("the paths of the propose connector %s give a rule of %d characters, more than the gateway's 16384", connPropose, n)
			given := slices.Contains(b.agent[connPropose], mecanoagent.ProposeTool)
			if tc.fits {
				if len(b.routes) != 1 || !given || spots != "" {
					t.Errorf("within the cap: routes %d, propose_change given %v, blind spots %q", len(b.routes), given, spots)
				}
				return
			}
			if len(b.routes) != 0 || given {
				t.Errorf("past the cap: %d routes, propose_change given %v", len(b.routes), given)
			}
			if !strings.Contains(spots, tooLarge) {
				t.Errorf("blind spots %q, want %q", spots, tooLarge)
			}
		})
	}
}
