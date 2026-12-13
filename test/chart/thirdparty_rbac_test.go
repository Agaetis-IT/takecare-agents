// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/google/go-cmp/cmp"
)

var update = flag.Bool("update", false, "rewrite the golden files under testdata/")

// subchartSource is the prefix of the `# Source:` comment of what the
// pinned third-party charts render (agentgateway, kagent, and in the demo
// Prometheus, Grafana and the collector).
const subchartSource = releaseName + "/charts/"

// thirdPartyRBAC is one Role, ClusterRole or binding a pinned third-party
// chart renders, reduced to what grants rights: labels and annotations,
// which carry chart versions, are left out.
type thirdPartyRBAC struct {
	Source    string              `json:"source"`
	Kind      string              `json:"kind"`
	Name      string              `json:"name"`
	Namespace string              `json:"namespace,omitempty"`
	Rules     []rbacv1.PolicyRule `json:"rules,omitempty"`
	RoleRef   *rbacv1.RoleRef     `json:"roleRef,omitempty"`
	Subjects  []rbacv1.Subject    `json:"subjects,omitempty"`
}

// renderThirdPartyRBAC renders the takecare chart and keeps the RBAC of
// its subcharts, normalised (rules, their lists and subjects sorted) so
// that the golden file changes only when a right does.
func renderThirdPartyRBAC(t *testing.T, args ...string) []thirdPartyRBAC {
	t.Helper()
	cmd := helmTemplate(t, releaseName, releaseNamespace, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm template %v: %v\n%s", args, err, stderr.String())
	}
	var got []thirdPartyRBAC
	for doc := range strings.SplitSeq(string(out), "\n---\n") {
		source := ""
		for line := range strings.SplitSeq(doc, "\n") {
			if s, ok := strings.CutPrefix(line, "# Source: "); ok {
				source = s
				break
			}
		}
		if !strings.HasPrefix(source, subchartSource) {
			continue
		}
		var u unstructured.Unstructured
		if err := yaml.NewYAMLOrJSONDecoder(strings.NewReader(doc), 4096).Decode(&u.Object); err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("decode %s: %v", source, err)
		}
		kind := u.GetKind()
		if kind != kindRole && kind != kindClusterRole && kind != kindRoleBinding && kind != kindClusterBinding {
			continue
		}
		var typed struct {
			Rules    []rbacv1.PolicyRule `json:"rules"`
			RoleRef  *rbacv1.RoleRef     `json:"roleRef"`
			Subjects []rbacv1.Subject    `json:"subjects"`
		}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &typed); err != nil {
			t.Fatalf("convert %s %s: %v", kind, u.GetName(), err)
		}
		for i := range typed.Rules {
			r := &typed.Rules[i]
			for _, l := range [][]string{r.APIGroups, r.Resources, r.Verbs, r.ResourceNames, r.NonResourceURLs} {
				slices.Sort(l)
			}
		}
		slices.SortFunc(typed.Rules, func(a, b rbacv1.PolicyRule) int { return strings.Compare(jsonOf(a), jsonOf(b)) })
		slices.SortFunc(typed.Subjects, func(a, b rbacv1.Subject) int { return strings.Compare(jsonOf(a), jsonOf(b)) })
		got = append(got, thirdPartyRBAC{
			Source: source, Kind: kind, Name: u.GetName(), Namespace: u.GetNamespace(),
			Rules: typed.Rules, RoleRef: typed.RoleRef, Subjects: typed.Subjects,
		})
	}
	slices.SortFunc(got, func(a, b thirdPartyRBAC) int {
		return strings.Compare(a.Kind+"/"+a.Namespace+"/"+a.Name, b.Kind+"/"+b.Namespace+"/"+b.Name)
	})
	return got
}

// thirdPartyProfiles are the renders the third-party RBAC is checked in.
func thirdPartyProfiles() map[string][]string {
	return map[string][]string{profileProd: prodArgs(), profileDemo: profileArgs(profileDemo)}
}

// The rights the pinned third-party charts render are frozen, in both
// profiles (spec 04, invariant 1; ADR 0038): a pin bump or a values change
// that widens one fails here until the golden file is regenerated with
// -update and reviewed like code.
func TestThirdPartyRBACGolden(t *testing.T) {
	for profile, args := range thirdPartyProfiles() {
		t.Run(profile, func(t *testing.T) {
			got := renderThirdPartyRBAC(t, args...)
			if len(got) == 0 {
				t.Fatal("no third-party RBAC rendered: the golden comparison would pass on nothing")
			}
			raw, err := sigsyaml.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", "third-party-rbac-"+profile+".golden.yaml")
			if *update {
				if err := os.WriteFile(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path) //nolint:gosec // a golden file of this package
			if err != nil {
				t.Fatalf("%v (run go test ./test/chart -run TestThirdPartyRBACGolden -update)", err)
			}
			if diff := cmp.Diff(string(want), string(raw)); diff != "" {
				t.Errorf("third-party RBAC changed (-golden +rendered); review it, then regenerate with -update:\n%s", diff)
			}
		})
	}
}

// writeVerbs are the verbs that change an object.
var writeVerbs = strings.Fields("create update patch delete deletecollection " + rbacv1.VerbAll)

// What the golden file freezes, said as rules (ADR 0038): agentgateway's
// controller writes what it deploys for a Gateway in the release namespace
// only (no ClusterRoleBinding to its -deployer ClusterRole), and no
// third-party subject writes Secrets cluster-wide; the namespaced writes
// stay in the release namespace and kagent's (ADR 0007).
func TestThirdPartyRBACBounds(t *testing.T) {
	for profile, args := range thirdPartyProfiles() {
		t.Run(profile, func(t *testing.T) {
			objs := renderThirdPartyRBAC(t, args...)
			roles := map[string][]rbacv1.PolicyRule{}
			deployerBound := false
			for _, o := range objs {
				if o.Kind == kindRole || o.Kind == kindClusterRole {
					roles[o.Kind+"/"+o.Namespace+"/"+o.Name] = o.Rules
				}
			}
			writesSecrets := func(rules []rbacv1.PolicyRule) bool {
				return slices.ContainsFunc(rules, func(r rbacv1.PolicyRule) bool {
					return (slices.Contains(r.APIGroups, "") || slices.Contains(r.APIGroups, "*")) &&
						(slices.Contains(r.Resources, "secrets") || slices.Contains(r.Resources, "*")) &&
						slices.ContainsFunc(r.Verbs, func(v string) bool { return slices.Contains(writeVerbs, v) })
				})
			}
			for _, o := range objs {
				if o.Kind != kindRoleBinding && o.Kind != kindClusterBinding {
					continue
				}
				refKey := o.RoleRef.Kind + "/" + o.Namespace + "/" + o.RoleRef.Name
				if o.RoleRef.Kind == kindClusterRole {
					refKey = kindClusterRole + "//" + o.RoleRef.Name
				}
				rules, ok := roles[refKey]
				if !ok {
					t.Errorf("%s %s binds %s, which no third-party chart renders", o.Kind, o.Name, refKey)
					continue
				}
				if strings.HasSuffix(o.RoleRef.Name, "-deployer") {
					deployerBound = true
					if o.Kind == kindClusterBinding || o.Namespace != releaseNamespace {
						t.Errorf("%s %s/%s binds %s: the gateway controller writes in %s only (rbac.gatewayNamespaces)", o.Kind, o.Namespace, o.Name, o.RoleRef.Name, releaseNamespace)
					}
				}
				if !writesSecrets(rules) {
					continue
				}
				switch {
				case o.Kind == kindClusterBinding:
					t.Errorf("ClusterRoleBinding %s lets a third-party subject write Secrets cluster-wide", o.Name)
				case o.Namespace != releaseNamespace && o.Namespace != engineNamespace:
					t.Errorf("RoleBinding %s/%s lets a third-party subject write Secrets outside %s and %s", o.Namespace, o.Name, releaseNamespace, engineNamespace)
				}
			}
			if !deployerBound {
				t.Error("no binding of agentgateway's -deployer ClusterRole: the gateway could not provision its proxy, or the check reads nothing")
			}
		})
	}
}
