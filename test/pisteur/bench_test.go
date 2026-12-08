// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteurbench

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

const (
	benchNamespace = "pisteur-bench"
	howTo          = "../../docs/how-to/pisteur-findings.md"

	kindPod                = "Pod"
	kindClusterRoleBinding = "ClusterRoleBinding"
)

func loadCases(t *testing.T) []Case {
	t.Helper()
	cases, err := LoadCases(os.DirFS("."), "fixtures")
	if err != nil {
		t.Fatal(err)
	}
	return cases
}

func loadHealthy(t *testing.T) Healthy {
	t.Helper()
	raw, err := os.ReadFile("healthy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	h, err := LoadHealthy(raw)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// Spec 17 §13: one fixture per check of the catalog, and one per reason
// where the bars must tell the reasons apart. A check added to the catalog
// without its fixture fails here, before any cluster.
func TestEveryCheckHasItsFixture(t *testing.T) {
	cases := loadCases(t)
	byCheck := map[v1alpha1.PisteurCheck][]Case{}
	for _, c := range cases {
		byCheck[c.Check()] = append(byCheck[c.Check()], c)
	}
	for _, id := range v1alpha1.PisteurChecks {
		if len(byCheck[id]) == 0 {
			t.Errorf("%s has no fixture under fixtures/%s", id, id)
		}
	}
	if len(byCheck) != len(v1alpha1.PisteurChecks) {
		t.Errorf("fixtures for %d checks, the catalog has %d", len(byCheck), len(v1alpha1.PisteurChecks))
	}
	if len(cases) != 17 {
		t.Errorf("%d cases, want 17: the 15 checks, MCP-04's two severities and K8S-03's two bindings", len(cases))
	}
	// MCP-04 alone fixes its severity per reason: one case each.
	own := func(c Case) v1alpha1.PisteurFinding {
		for _, f := range c.Expected.Findings {
			if f.Check == c.Check() {
				return v1alpha1.PisteurFinding{Severity: f.Severity, Evidence: f.Evidence}
			}
		}
		t.Fatalf("%s expects no finding of its own check", c.Name)
		return v1alpha1.PisteurFinding{}
	}
	mcp04 := make([]string, 0, len(byCheck[v1alpha1.CheckMCP04]))
	for _, c := range byCheck[v1alpha1.CheckMCP04] {
		f := own(c)
		mcp04 = append(mcp04, string(f.Evidence[0].Reason)+"/"+string(f.Severity))
	}
	if want := []string{"OverriddenToRead/High", "WriteVerbName/Medium"}; !slices.Equal(mcp04, want) {
		t.Errorf("MCP-04's cases: %v, want %v", mcp04, want)
	}
	// K8S-03 by each kind of binding to cluster-admin.
	k8s03 := make([]string, 0, len(byCheck[v1alpha1.CheckK8S03]))
	for _, c := range byCheck[v1alpha1.CheckK8S03] {
		k8s03 = append(k8s03, own(c).Evidence[0].Ref.Kind)
	}
	if want := []string{kindClusterRoleBinding, "RoleBinding"}; !slices.Equal(k8s03, want) {
		t.Errorf("K8S-03's cases bind by %v, want %v", k8s03, want)
	}
}

// Each fixture's expectation is one the catalog can produce: the family
// and severity of its check, a reason its check admits, the how-to's
// anchor, which exists. A fixture that expected anything else could only
// pass against a Pisteur that is wrong.
func TestFixturesExpectWhatTheCatalogSays(t *testing.T) {
	doc, err := os.ReadFile(howTo)
	if err != nil {
		t.Fatal(err)
	}
	healthy := loadHealthy(t)
	for _, c := range loadCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			if b := c.Expected.BlindSpot; b != nil {
				// AGT-02 until the Bib: no finding, no object.
				if c.Check() != v1alpha1.CheckAGT02 || b.Check != c.Check() || len(c.Expected.Findings) != 0 || len(c.Objects) != 0 {
					t.Errorf("a blind spot stands for AGT-02 only, with no finding and no object: %+v", c.Expected)
				}
				for setting, blind := range healthy.BlindSpots {
					if !slices.Equal(blind[b.Check], b.Reasons) {
						t.Errorf("healthy.yaml, readRBAC %s: %s is blind by %v, the fixture says %v", setting, b.Check, blind[b.Check], b.Reasons)
					}
				}
				return
			}
			if len(c.Expected.Findings) == 0 {
				t.Fatal("no finding expected: a fixture that expects nothing proves nothing")
			}
			if len(c.Objects) == 0 && len(c.RangerPatch) == 0 {
				t.Error("neither objects.yaml nor ranger-patch.json: nothing makes the platform vulnerable")
			}
			if c.Expected.Findings[0].Check != c.Check() {
				t.Errorf("the first finding is %s's, the case is filed under %s", c.Expected.Findings[0].Check, c.Check())
			}
			for _, f := range c.Expected.Findings {
				entry, ok := pisteur.Lookup(f.Check)
				if !ok {
					t.Fatalf("%s is not a check of the catalog", f.Check)
				}
				if f.Family != entry.Family {
					t.Errorf("%s: family %s, the catalog says %s", f.Check, f.Family, entry.Family)
				}
				if len(f.Evidence) == 0 {
					t.Fatalf("%s: no evidence", f.Check)
				}
				want := entry.Severity
				if f.Check == v1alpha1.CheckMCP04 && f.Evidence[0].Reason == v1alpha1.ReasonOverriddenToRead {
					want = v1alpha1.SeverityHigh
				}
				if f.Severity != want {
					t.Errorf("%s: severity %s, the catalog says %s", f.Check, f.Severity, want)
				}
				for _, e := range f.Evidence {
					if !slices.Contains(entry.Reasons, e.Reason) {
						t.Errorf("%s does not admit the reason %s", f.Check, e.Reason)
					}
					if e.Field == "" || e.Ref.Kind == "" || e.Ref.Name == "" {
						t.Errorf("%s: evidence without its object or its field: %+v", f.Check, e)
					}
				}
				if f.Remedy != pisteur.Remedy(f.Check) {
					t.Errorf("%s: remedy %s, want %s", f.Check, f.Remedy, pisteur.Remedy(f.Check))
				}
				if !bytes.Contains(doc, []byte("\n## "+string(f.Check)+"\n")) {
					t.Errorf("%s has no section in %s", f.Check, howTo)
				}
			}
		})
	}
}

// A fixture's objects stay on the bench's ground: its namespace, or
// TakeCare's two under a name of the bench's, never a Secret, and no image
// that could be pulled or run but the bench's own.
func TestFixturesObjectsStayOnTheBenchGround(t *testing.T) {
	for _, c := range loadCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(c.Objects), 4096)
			for {
				var o unstructured.Unstructured
				if err := dec.Decode(&o.Object); err != nil {
					break
				}
				if o.Object == nil {
					continue
				}
				if o.GetKind() == "Secret" {
					t.Errorf("%s/%s: a fixture holds no Secret", o.GetKind(), o.GetName())
				}
				switch ns := o.GetNamespace(); ns {
				case benchNamespace:
				case "takecare-system", "kagent", "":
					if !strings.Contains(o.GetName(), "bench") {
						t.Errorf("%s %s/%s: outside %s, an object carries the bench's name", o.GetKind(), ns, o.GetName(), benchNamespace)
					}
				default:
					t.Errorf("%s %s/%s: not a namespace of the bench", o.GetKind(), ns, o.GetName())
				}
			}
			for line := range strings.SplitSeq(string(c.Objects), "\n") {
				image, ok := strings.CutPrefix(strings.TrimSpace(line), "image: ")
				if ok && image != fakeImagePlaceholder && !strings.HasPrefix(image, "registry.invalid/") {
					t.Errorf("image %s: neither the bench's own nor under the reserved .invalid domain", image)
				}
			}
		})
	}
}

// The comparison itself: it must fail on each way a result can be wrong,
// or the bench would pass on a Pisteur that is.
func TestDiff(t *testing.T) {
	healthy := loadHealthy(t)
	blind := healthy.BlindSpots[readRBACOn]
	want := []Finding{{
		Check: v1alpha1.CheckGW01, Family: v1alpha1.FamilyGateway, Severity: v1alpha1.SeverityHigh,
		Object:   v1alpha1.ObjectReference{Group: "kagent.dev", Kind: "Agent", Namespace: benchNamespace, Name: "a"},
		Evidence: []v1alpha1.FindingEvidence{{Ref: v1alpha1.ObjectReference{Kind: "NetworkPolicy", Name: "p"}, Field: "spec.egress[0].to[0]", Reason: v1alpha1.ReasonEgressToOther}},
		Remedy:   pisteur.Remedy(v1alpha1.CheckGW01),
	}}
	status := func(mutate func(*v1alpha1.TakeCarePisteurStatus)) *v1alpha1.TakeCarePisteurStatus {
		st := &v1alpha1.TakeCarePisteurStatus{Checks: WantChecks(blind, want)}
		for _, f := range want {
			st.Findings = append(st.Findings, v1alpha1.PisteurFinding{
				ID: "f-1", Check: f.Check, Family: f.Family, Severity: f.Severity, Object: f.Object,
				Evidence: slices.Clone(f.Evidence), Remedy: f.Remedy,
			})
		}
		mutate(st)
		return st
	}
	if d := Diff(want, blind, status(func(*v1alpha1.TakeCarePisteurStatus) {})); d != "" {
		t.Errorf("the expected result differs from itself:\n%s", d)
	}
	wrong := map[string]func(*v1alpha1.TakeCarePisteurStatus){
		"no finding":       func(st *v1alpha1.TakeCarePisteurStatus) { st.Findings = nil },
		"a finding more":   func(st *v1alpha1.TakeCarePisteurStatus) { st.Findings = append(st.Findings, st.Findings[0]) },
		"another severity": func(st *v1alpha1.TakeCarePisteurStatus) { st.Findings[0].Severity = v1alpha1.SeverityMedium },
		"another reason": func(st *v1alpha1.TakeCarePisteurStatus) {
			st.Findings[0].Evidence[0].Reason = v1alpha1.ReasonNoEgressPolicy
		},
		"another field":  func(st *v1alpha1.TakeCarePisteurStatus) { st.Findings[0].Evidence[0].Field = "spec.egress" },
		"another object": func(st *v1alpha1.TakeCarePisteurStatus) { st.Findings[0].Object.Name = "b" },
		"a marker":       func(st *v1alpha1.TakeCarePisteurStatus) { st.Findings[0].Marker = "m-masking" },
		"a blind spot more": func(st *v1alpha1.TakeCarePisteurStatus) {
			st.Checks[14].Reasons = []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotConnectorMissing}
		},
		"a blind spot less": func(st *v1alpha1.TakeCarePisteurStatus) { st.Checks[0].Reasons = nil },
		"another reason why": func(st *v1alpha1.TakeCarePisteurStatus) {
			st.Checks[8].Reasons = healthy.BlindSpots[readRBACOff][v1alpha1.CheckK8S01]
		},
		"a check passed":      func(st *v1alpha1.TakeCarePisteurStatus) { st.Checks[11].State = v1alpha1.CheckPassed },
		"a check not counted": func(st *v1alpha1.TakeCarePisteurStatus) { st.Checks[11].Count = 0 },
	}
	for name, mutate := range wrong {
		if Diff(want, blind, status(mutate)) == "" {
			t.Errorf("%s: no difference seen", name)
		}
	}
}

// healthy.yaml names both settings and both profiles, and with readRBAC on
// the only blind spots left are the two no setting lifts.
func TestHealthyFile(t *testing.T) {
	h := loadHealthy(t)
	for _, setting := range []string{readRBACOff, readRBACOn} {
		blind, ok := h.BlindSpots[setting]
		if !ok {
			t.Fatalf("healthy.yaml has no blind spots for readRBAC %s", setting)
		}
		for _, id := range append([]v1alpha1.PisteurCheck{v1alpha1.CheckMCP01, v1alpha1.CheckMCP03}, pisteur.RightsChecks...) {
			if !slices.Contains(blind[id], v1alpha1.BlindSpotServicesNotListed) {
				t.Errorf("readRBAC %s: %s must be blind by ServicesNotListed with either setting, got %v", setting, id, blind[id])
			}
		}
	}
	for _, id := range pisteur.RightsChecks {
		if !slices.Contains(h.BlindSpots[readRBACOff][id], v1alpha1.BlindSpotRBACOptInMissing) {
			t.Errorf("readRBAC off: %s must be blind by RBACOptInMissing", id)
		}
		if slices.Contains(h.BlindSpots[readRBACOn][id], v1alpha1.BlindSpotRBACOptInMissing) {
			t.Errorf("readRBAC on: %s is still blind by RBACOptInMissing", id)
		}
	}
	for _, p := range []string{"default", "demo"} {
		if _, ok := h.Profiles[p]; !ok {
			t.Errorf("healthy.yaml has no profile %s", p)
		}
	}
}
