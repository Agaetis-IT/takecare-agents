// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	opencostConnector = "opencost"
	opencostURL       = "http://opencost.opencost.svc:8081"
)

// opencostValues writes an addons.opencost block, on, with its URL.
func opencostValues(t *testing.T, url string) []string {
	t.Helper()
	quoted, err := json.Marshal(url)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "opencost.yaml")
	if err := os.WriteFile(p, []byte("addons:\n  opencost:\n    enabled: true\n    url: "+string(quoted)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"-f", p}
}

// The opencost preset (spec 20 §6.1) deploys nothing: turned on, it adds
// one connector of type cost to the release and changes nothing else, and
// it is off in both profiles.
func TestOpencostAddon(t *testing.T) {
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			args := append(profileArgs(profile), prodSets...)
			key := func(o *unstructured.Unstructured) string {
				return o.GetAPIVersion() + "/" + o.GetKind() + "/" + o.GetNamespace() + "/" + o.GetName()
			}
			before := map[string]string{}
			for _, o := range render(t, releaseName, args...) {
				raw, _ := json.Marshal(o.Object)
				before[key(o)] = string(raw)
				if o.GetKind() == kindConnector && o.GetName() == opencostConnector {
					t.Error("addons.opencost is off by default, yet its connector renders")
				}
			}
			// What two identical renders write differently: generated passwords.
			random := map[string]bool{}
			for _, o := range render(t, releaseName, args...) {
				raw, _ := json.Marshal(o.Object)
				random[key(o)] = before[key(o)] != string(raw)
			}
			var added []*unstructured.Unstructured
			on := render(t, releaseName, append(args, opencostValues(t, opencostURL)...)...)
			for _, o := range on {
				raw, _ := json.Marshal(o.Object)
				old, was := before[key(o)]
				if !was {
					added = append(added, o)
				} else if old != string(raw) && !random[key(o)] {
					t.Errorf("the preset changes %s", key(o))
				}
			}
			if len(added) != 1 || len(on) != len(before)+1 {
				t.Fatalf("the preset adds %d objects (%d rendered, %d without it), want its connector alone", len(added), len(on), len(before))
			}
			c := added[0]
			if c.GetKind() != kindConnector || c.GetName() != opencostConnector || c.GetNamespace() != releaseNamespace {
				t.Fatalf("the preset renders %s, want the connector opencost", key(c))
			}
			spec, _ := json.Marshal(c.Object["spec"])
			if want := `{"description":"What namespaces and workloads cost, from OpenCost, read by the Nutri's collector (read-only)","mcp":{"url":"` + opencostURL +
				`"},"tools":[{"class":"read","name":"get_allocation_costs"},{"class":"read","name":"get_asset_costs"}],"types":["cost"]}`; string(spec) != want {
				t.Errorf("the connector = %s\nwant %s", spec, want)
			}
		})
	}
}

func TestOpencostAddonURL(t *testing.T) {
	const wantShape = "addons.opencost.url (not shown here) must be http:// or https://"
	for name, tc := range map[string]struct{ url, want string }{
		"without a URL":         {"", "addons.opencost.url is REQUIRED"},
		"https without a port":  {"https://opencost.example.com/mcp", ""},
		"an IPv6 address":       {"http://[fd00::12]:8081", ""},
		"no scheme":             {"opencost.opencost.svc:8081", wantShape},
		"another scheme":        {"grpc://opencost:8081", wantShape},
		"a user and a password": {"http://reader:s3same@opencost:8081", wantShape},
		"a query":               {"http://opencost:8081/?key=s3same", wantShape},
		"a fragment":            {"http://opencost:8081/#s3same", wantShape},
		"a space":               {"http://opencost:8081/a b", wantShape},
		"a second line":         {"http://opencost:8081\nx: s3same", wantShape},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := helmTemplate(t, releaseName, releaseNamespace, append(prodArgs(), opencostValues(t, tc.url)...)...).CombinedOutput()
			if tc.want == "" {
				if err != nil {
					t.Errorf("refused: %v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Errorf("err %v, output does not say %q:\n%s", err, tc.want, out)
			}
			if strings.Contains(string(out), "s3same") {
				t.Errorf("the refusal prints the URL:\n%s", out)
			}
		})
	}
}
