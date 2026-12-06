// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleset

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/discovery"
	"github.com/agaetis-it/takecare-agents/internal/doc"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/guide"
	"github.com/agaetis-it/takecare-agents/internal/kine"
	"github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/surveyagent"
)

var update = flag.Bool("update", false, "rewrite the golden files under testdata/")

// root is the repository's root, from this package.
const root = "../../.."

// install is one install's values: what the rendering takes from the
// install and the run, never from the instruction set.
type install struct {
	scope      v1alpha1.Scope
	namespaces []string
	connector  string
	question   string
	revision   string
}

var (
	installA = install{
		scope:      v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"shop"}, Entities: []v1alpha1.EntityKey{"service/checkout", "environment/billing"}},
		namespaces: []string{"shop", "payments"}, connector: "kubernetes", question: "Why is checkout slow?", revision: "4f2a1c0",
	}
	installB = install{
		scope:      v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"store"}, Entities: []v1alpha1.EntityKey{"service/cart", "environment/ledger"}},
		namespaces: []string{"store"}, connector: "cluster-eu", question: "What does the cart depend on?", revision: "9b7e3d1",
	}
	// every connector type, so that every source sentence is rendered.
	allTypes = map[v1alpha1.ConnectorType]bool{
		v1alpha1.ConnectorCluster: true, v1alpha1.ConnectorMetrics: true, v1alpha1.ConnectorLogs: true,
		v1alpha1.ConnectorKnowledge: true, v1alpha1.ConnectorChanges: true, v1alpha1.ConnectorTickets: true,
		v1alpha1.ConnectorCloud: true, v1alpha1.ConnectorMap: true, v1alpha1.ConnectorHistory: true, v1alpha1.ConnectorCode: true,
	}
	fired = metav1.NewTime(time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC))
)

// blindSpots are the coverage's sentences for the install: a namespace no
// connector reads, and entities not in the Map, not validated, with no
// source, and read by a connector not given.
func (in install) blindSpots() []string {
	declared := []coverage.Declared{{Connector: in.connector, Namespaces: []v1alpha1.Namespace{"other"}}}
	entries := map[v1alpha1.EntityKey]coverage.Entry{}
	scope := in.scope
	scope.Entities = append(slices.Clone(scope.Entities), "service/gone", "service/draft", "service/nowhere", "service/elsewhere")
	entries["service/gone"] = coverage.Entry{}
	entries["service/draft"] = coverage.Entry{Found: true}
	entries["service/nowhere"] = coverage.Entry{Found: true, Validated: true}
	entries["service/elsewhere"] = coverage.Entry{Found: true, Validated: true, Places: []coverage.Place{{Namespace: "other"}}}
	entries[scope.Entities[0]] = coverage.Entry{Err: "timeout"}
	res := coverage.Cover(scope, declared, nil, map[string]bool{}, entries, coverage.MapProblem{})
	out := make([]string, 0, len(res.BlindSpots))
	for _, s := range res.BlindSpots {
		out = append(out, s.Message)
	}
	return append(out, fmt.Sprintf(coverage.SpotEntity, "service/x", fmt.Sprintf(coverage.WhyMapNotAnswers, in.connector)))
}

// render is a role's instructions and run messages at an install's values.
var render = map[v1alpha1.EquipmentRole]func(t *testing.T, in install) []string{
	v1alpha1.EquipmentRoleDoc: func(t *testing.T, in install) []string {
		sys, err := doc.Instructions(in.namespaces, allTypes, in.blindSpots())
		must(t, err)
		inv := &v1alpha1.TakeCareInvestigation{}
		inv.Name = "inv-1"
		inv.Spec.Alert = v1alpha1.AlertRecord{Name: "HighErrorRate", Namespace: in.namespaces[0], Annotations: map[string]string{"summary": "errors"}}
		inv.Status.Alerts = []v1alpha1.GroupedAlert{{Name: "HighLatency", FiredAt: fired}}
		run, err := doc.Message(inv)
		must(t, err)
		return []string{sys, run}
	},
	v1alpha1.EquipmentRoleKine: func(t *testing.T, in install) []string {
		sys, err := kine.Instructions(in.scope, v1alpha1.LevelPractitioner, allTypes, true)
		must(t, err)
		rv := &v1alpha1.TakeCareReview{}
		rv.Name = "review-1"
		rv.Spec.Trigger, rv.Spec.Incident = v1alpha1.ReviewTriggerInvestigation, "incident-1"
		run, err := kine.Message(kine.Request{Review: rv, Scope: in.scope, Level: v1alpha1.LevelPractitioner, Period: v1alpha1.ReviewPeriod{From: fired, To: fired}})
		must(t, err)
		empty, err := kine.Message(kine.Request{Review: rv, Level: v1alpha1.LevelApprentice})
		must(t, err)
		return []string{sys, run, empty}
	},
	v1alpha1.EquipmentRoleMecano: func(t *testing.T, in install) []string {
		sys, err := mecano.Instructions(in.scope, v1alpha1.LevelPractitioner, allTypes, true, true)
		must(t, err)
		mt := &v1alpha1.TakeCareMaintenance{}
		mt.Name = "maintenance-1"
		mt.Spec.Trigger, mt.Spec.Components = v1alpha1.MaintenanceTriggerOnDemand, []string{"ingress-nginx"}
		run, err := mecano.Message(mecano.Request{
			Maintenance: mt, Scope: in.scope, Level: v1alpha1.LevelPractitioner, ClusterVersion: "1.31.4", DatasetDate: "2026-11-30",
			BlindSpots: []v1alpha1.NotSeen{{Ref: in.connector, Reason: "API not served"}}, Repositories: []string{"shop/deploy"}, Copy: true,
		})
		must(t, err)
		empty, err := mecano.Message(mecano.Request{Maintenance: mt, Level: v1alpha1.LevelApprentice})
		must(t, err)
		return []string{sys, run, empty}
	},
	v1alpha1.EquipmentRoleGuide: func(t *testing.T, in install) []string {
		g := &v1alpha1.TakeCareGuide{}
		g.Name = "guide-1"
		g.Spec.Scope, g.Spec.Rope.Callers, g.Spec.Rope.People = in.scope, []string{"shop-assistant"}, []string{"alice"}
		sys, err := guide.Agent{Guide: g, Level: v1alpha1.LevelPractitioner, Types: allTypes, BlindSpots: in.blindSpots()}.Instructions()
		must(t, err)
		return []string{sys, guide.Message(in.question), guide.MessageFull(in.question)}
	},
	v1alpha1.EquipmentRoleIntendant: func(t *testing.T, in install) []string {
		sys, err := surveyagent.Instructions(in.scope, allTypes)
		must(t, err)
		res := discovery.Result{
			Layers:    []discovery.Layer{{Name: "workloads", Seen: 3, Matched: 2, Proposed: 1, NotSeen: []discovery.NotSeen{{Ref: in.connector}}}},
			Proposals: []discovery.Proposal{{Action: v1alpha1.ProposalAdd, Key: "service/" + in.namespaces[0]}},
		}
		return []string{sys, surveyagent.Message(res, in.scope, in.revision), surveyagent.Message(discovery.Result{}, v1alpha1.Scope{}, "")}
	},
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func renderedDigest(texts []string) string {
	h := sha256.New()
	for _, s := range texts {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return equipment.DigestPrefix + hex.EncodeToString(h.Sum(nil))
}

// Spec 18 §3.3: for each role, the golden holds the rendered value and the
// instruction set's digest together. A rendered value that changed while
// the digest did not is a sentence that reaches the model outside the set:
// the test fails, and -update does not rewrite it.
func TestRenderedGoldenAgainstDigest(t *testing.T) {
	for _, s := range Sets() {
		t.Run(string(s.Role), func(t *testing.T) {
			gotRendered, gotDigest := renderedDigest(render[s.Role](t, installA)), s.Digest()
			path := filepath.Join("testdata", strings.ToLower(string(s.Role))+".golden")
			got := fmt.Sprintf("rendered %s\ninstructions %s\n", gotRendered, gotDigest)
			b, err := os.ReadFile(path) //nolint:gosec // the test's own testdata
			if err != nil && !*update {
				t.Fatalf("read %s (run with -update to create it): %v", path, err)
			}
			var wantRendered, wantDigest string
			if err == nil {
				if _, err := fmt.Sscanf(string(b), "rendered %s\ninstructions %s\n", &wantRendered, &wantDigest); err != nil {
					t.Fatalf("read %s: %v", path, err)
				}
			}
			switch {
			case wantRendered == gotRendered && wantDigest == gotDigest:
			case wantDigest != "" && wantRendered != gotRendered && wantDigest == gotDigest:
				t.Errorf("%s: the rendered instructions changed (%s, was %s) but not the instruction set's digest (%s): "+
					"a sentence reaches the model without being in %s's InstructionSet", path, gotRendered, wantRendered, gotDigest, s.Role)
			case *update:
				must(t, os.MkdirAll("testdata", 0o750))
				must(t, os.WriteFile(path, []byte(got), 0o600))
			default:
				t.Errorf("%s differs, run with -update if intended:\nwant rendered %s instructions %s\ngot  rendered %s instructions %s",
					path, wantRendered, wantDigest, gotRendered, gotDigest)
			}
		})
	}
}

// Spec 18 §3.3: another install renders other instructions under the same
// digest.
func TestAnotherInstallKeepsTheDigest(t *testing.T) {
	for _, s := range Sets() {
		a, b := renderedDigest(render[s.Role](t, installA)), renderedDigest(render[s.Role](t, installB))
		if a == b {
			t.Errorf("%s: two installs render the same instructions: the test's installs do not differ", s.Role)
		}
		if s.Digest() != Digests()[s.Role] {
			t.Errorf("%s: the digest depends on more than the set", s.Role)
		}
	}
}

// Spec 18 §7.1: a role's digest changes when one part of its set changes,
// its name or its text.
func TestDigestCoversEveryPart(t *testing.T) {
	for _, s := range Sets() {
		base := s.Digest()
		if len(s.Parts) == 0 {
			t.Errorf("%s: an empty instruction set", s.Role)
		}
		seen := map[string]bool{}
		for i, p := range s.Parts {
			if seen[p.Name] {
				t.Errorf("%s: part %s twice", s.Role, p.Name)
			}
			seen[p.Name] = true
			for _, mutate := range []func(*equipment.Part){func(p *equipment.Part) { p.Text += "." }, func(p *equipment.Part) { p.Name += "x" }} {
				parts := slices.Clone(s.Parts)
				mutate(&parts[i])
				if equipment.InstructionSetDigest(parts) == base {
					t.Errorf("%s: changing %s leaves the digest", s.Role, p.Name)
				}
			}
		}
	}
}

// Spec 18 §3.3: every file a role package embeds is in its set or in its
// exclusion list, and a part named as a file holds that file.
func TestEveryEmbeddedFileIsAccounted(t *testing.T) {
	for _, s := range Sets() {
		embedded := map[string]bool{}
		for _, dir := range s.Dirs {
			for _, f := range embeds(t, dir) {
				embedded[f] = true
			}
		}
		if len(embedded) == 0 {
			t.Errorf("%s: no embedded file found: the guard does not bite", s.Role)
		}
		accounted := map[string]bool{}
		for _, p := range s.Parts {
			if strings.Contains(p.Name, "#") {
				continue
			}
			accounted[p.Name] = true
			b, err := os.ReadFile(filepath.Join(root, p.Name)) //nolint:gosec // a file of the repository
			if err != nil || string(b) != p.Text {
				t.Errorf("%s: the part %s is not the file's content (%v)", s.Role, p.Name, err)
			}
		}
		for _, e := range s.Exclusions {
			if accounted[e.Name] {
				t.Errorf("%s: %s is both a part and an exclusion", s.Role, e.Name)
			}
			if e.Reason == "" {
				t.Errorf("%s: the exclusion %s gives no reason", s.Role, e.Name)
			}
			if !embedded[e.Name] {
				t.Errorf("%s: the exclusion %s is not embedded", s.Role, e.Name)
			}
			accounted[e.Name] = true
		}
		for f := range embedded {
			if !accounted[f] {
				t.Errorf("%s: %s is embedded but neither in the instruction set nor in its exclusions", s.Role, f)
			}
		}
	}
}

// embeds are the files the Go files under dir embed, from the
// repository's root.
func embeds(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		for _, g := range f.Comments {
			for _, c := range g.List {
				patterns, ok := strings.CutPrefix(c.Text, "//go:embed ")
				if !ok {
					continue
				}
				for p := range strings.FieldsSeq(patterns) {
					matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), p))
					if err != nil || len(matches) == 0 {
						return fmt.Errorf("%s: embed %s matches nothing", path, p)
					}
					for _, m := range matches {
						rel, err := filepath.Rel(root, m)
						if err != nil {
							return err
						}
						out = append(out, filepath.ToSlash(rel))
					}
				}
			}
		}
		return nil
	})
	must(t, err)
	return out
}
