// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package pisteurbench is the Pisteur's bench (spec 17 §13): one
// deliberately vulnerable fixture per check of the catalog, each applied
// alone on a healthy platform, where the Pisteur must report exactly its
// finding, and the healthy profiles themselves, where it must report
// nothing. No model: the Pisteur calls none.
//
// This file reads the fixtures and compares a sweep's result with what
// they expect; it runs without a cluster, and `make test` checks the
// fixtures against the catalog with it. The run on a cluster
// (cluster_test.go, hack/pisteur-bench.sh) is built with the pisteurbench
// tag only.
package pisteurbench

import (
	"bytes"
	"cmp"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	gocmp "github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Files of a case's directory.
const (
	fileObjects  = "objects.yaml"
	fileExpected = "expected.yaml"
	filePatch    = "ranger-patch.json"
)

// The settings of addons.kubernetes.readRBAC, as healthy.yaml names them.
const (
	readRBACOff = "off"
	readRBACOn  = "on"
)

// fakeImagePlaceholder stands, in a fixture, for the bench's own server
// image (test/fakeslack, Addon), which the run builds and names by its tag.
const fakeImagePlaceholder = "PISTEUR_BENCH_FAKE_IMAGE"

// Finding is what a fixture expects of a finding: everything the Pisteur
// reports but its id, its dates and its Map entry (the bench binds no Map).
type Finding struct {
	Check    v1alpha1.PisteurCheck      `json:"check"`
	Family   v1alpha1.PisteurFamily     `json:"family"`
	Severity v1alpha1.PisteurSeverity   `json:"severity"`
	Object   v1alpha1.ObjectReference   `json:"object"`
	Evidence []v1alpha1.FindingEvidence `json:"evidence"`
	Marker   string                     `json:"marker,omitempty"`
	Remedy   string                     `json:"remedy"`
}

// BlindSpot is a check a fixture expects blind, with its exact reasons.
type BlindSpot struct {
	Check   v1alpha1.PisteurCheck           `json:"check"`
	Reasons []v1alpha1.CheckBlindSpotReason `json:"reasons"`
}

// Expected is a case's expected.yaml: its findings, or the blind spot that
// stands for the check until it can be a finding.
type Expected struct {
	Findings  []Finding  `json:"findings,omitempty"`
	BlindSpot *BlindSpot `json:"blindSpot,omitempty"`
}

// Case is one fixture: a directory under fixtures/.
type Case struct {
	// Name is the directory, from fixtures/: "MCP-01", "K8S-03/rolebinding".
	Name string
	// Objects is objects.yaml, empty when the case applies none.
	Objects []byte
	// RangerPatch is ranger-patch.json, a merge patch of TakeCareRanger
	// main for the case's time; empty when the case has none.
	RangerPatch []byte
	Expected    Expected
}

// Check is the check the case is filed under: its first path segment.
func (c Case) Check() v1alpha1.PisteurCheck {
	name, _, _ := strings.Cut(c.Name, "/")
	return v1alpha1.PisteurCheck(name)
}

// LoadCases reads every case under dir of fsys, sorted by name. A
// directory holding files is a case, and must hold its expected.yaml. A
// file it does not know fails the load, wherever it sits (in a case,
// beside the cases, under another spelling of a known name), so that
// nothing lies among the fixtures unread: an objects.yml the bench never
// applied would leave its case passing for another reason.
func LoadCases(fsys fs.FS, dir string) ([]Case, error) {
	var cases []Case
	expected := map[string]bool{}
	err := fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if path.Dir(p) == dir {
			return fmt.Errorf("%s: a file beside the cases, not in one", p)
		}
		name := strings.TrimPrefix(path.Dir(p), dir+"/")
		i := slices.IndexFunc(cases, func(c Case) bool { return c.Name == name })
		if i < 0 {
			cases = append(cases, Case{Name: name})
			i = len(cases) - 1
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		switch path.Base(p) {
		case fileObjects:
			cases[i].Objects = raw
		case filePatch:
			cases[i].RangerPatch = bytes.TrimSpace(raw)
		case fileExpected:
			if err := sigsyaml.UnmarshalStrict(raw, &cases[i].Expected); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			expected[name] = true
		default:
			return fmt.Errorf("%s: not a file of a case (%s, %s, %s)", p, fileObjects, fileExpected, filePatch)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, c := range cases {
		if !expected[c.Name] {
			return nil, fmt.Errorf("%s/%s: a case without its %s", dir, c.Name, fileExpected)
		}
	}
	slices.SortFunc(cases, func(a, b Case) int { return cmp.Compare(a.Name, b.Name) })
	return cases, nil
}

// Profile is what a healthy profile shows that a released chart does not.
type Profile struct {
	// TreeInstall names the Services, in the operator's namespace, whose
	// pods run TakeCare's own images. The repository's chart names them by
	// tag, their digests existing only once a release has pushed them: on
	// an install from the tree, SUP-01 reports each, and nothing else.
	TreeInstall []string `json:"treeInstall"`
}

// Healthy is healthy.yaml: what the Pisteur reports on a healthy platform.
type Healthy struct {
	// BlindSpots are the checks' blind spots and their reasons, in the
	// order the Pisteur lists them, by readRBAC setting ("off", "on"). A
	// check not named has none: it must pass.
	BlindSpots map[string]map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason `json:"blindSpots"`
	Profiles   map[string]Profile                                                   `json:"profiles"`
}

// LoadHealthy reads healthy.yaml.
func LoadHealthy(raw []byte) (Healthy, error) {
	var h Healthy
	if err := sigsyaml.UnmarshalStrict(raw, &h); err != nil {
		return h, err
	}
	return h, nil
}

// Strip keeps of a reported finding what a fixture names. The Map entry is
// kept out because the bench binds no Map: a finding with one would differ
// by nothing a fixture can say.
func Strip(f v1alpha1.PisteurFinding) Finding {
	return Finding{Check: f.Check, Family: f.Family, Severity: f.Severity, Object: f.Object, Evidence: f.Evidence, Marker: f.Marker, Remedy: f.Remedy}
}

// WantChecks is the checks' table of a platform with these blind spots
// and these findings: Failed with its count where a finding is open,
// BlindSpot where a reason stands, Passed otherwise.
func WantChecks(blind map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason, findings []Finding) []v1alpha1.PisteurCheckStatus {
	out := make([]v1alpha1.PisteurCheckStatus, 0, len(v1alpha1.PisteurChecks))
	for _, id := range v1alpha1.PisteurChecks {
		st := v1alpha1.PisteurCheckStatus{Check: id, State: v1alpha1.CheckPassed, Reasons: blind[id]}
		for _, f := range findings {
			if f.Check == id {
				st.Count++
			}
		}
		switch {
		case st.Count > 0:
			st.State = v1alpha1.CheckFailed
		case len(st.Reasons) > 0:
			st.State = v1alpha1.CheckBlindSpot
		}
		out = append(out, st)
	}
	return out
}

// sortFindings orders findings by check and object, then by everything
// else they hold, for a diff that does not depend on the order they were
// written in. The order is total: two findings that compare equal are the
// same finding, so two lists of the same findings always sort alike,
// whatever the order each came in.
func sortFindings(findings []Finding) []Finding {
	out := slices.Clone(findings)
	// Everything a finding holds, strings and lists of strings, written as
	// one: the last tie-break.
	whole := func(f Finding) string { return fmt.Sprintf("%+v", f) }
	slices.SortFunc(out, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Check, b.Check), cmp.Compare(a.Object.Group, b.Object.Group), cmp.Compare(a.Object.Kind, b.Object.Kind),
			cmp.Compare(a.Object.Namespace, b.Object.Namespace), cmp.Compare(a.Object.Name, b.Object.Name),
			cmp.Compare(whole(a), whole(b)))
	})
	return out
}

// SameSweep says whether two sweeps report the same thing: the same
// findings, in the same order, with the same ids and first-seen dates, and
// the same checks' table. What a sweep says of itself (when it ran, its
// generation) is left out.
func SameSweep(a, b *v1alpha1.TakeCarePisteurStatus) bool {
	type seen struct {
		ID    string
		First string
		Finding
	}
	list := func(st *v1alpha1.TakeCarePisteurStatus) []seen {
		out := make([]seen, 0, len(st.Findings))
		for _, f := range st.Findings {
			out = append(out, seen{ID: f.ID, First: f.FirstSeen.UTC().Format(time.RFC3339), Finding: Strip(f)})
		}
		return out
	}
	empty := cmpopts.EquateEmpty()
	return gocmp.Equal(list(a), list(b), empty) && gocmp.Equal(a.Checks, b.Checks, empty)
}

// Settle sweeps until the platform shows what is expected and holds it:
// two consecutive sweeps for which diff finds nothing to say and that
// report the same thing (SameSweep). It returns the second of them. One
// sweep that matches is not enough: a platform still moving can match
// once in passing, and a fixture's finding seen once could be gone at the
// next sweep. When expired says the time is up, it returns the last sweep
// and why it does not stand; pause waits between two sweeps.
func Settle(sweep func() *v1alpha1.TakeCarePisteurStatus, diff func(*v1alpha1.TakeCarePisteurStatus) string, expired func() bool, pause func()) (*v1alpha1.TakeCarePisteurStatus, string) {
	var held *v1alpha1.TakeCarePisteurStatus
	for {
		st := sweep()
		d := diff(st)
		switch {
		case d != "":
			held = nil
		case held != nil && SameSweep(held, st):
			return st, ""
		case held != nil:
			d = "two sweeps in a row match what is expected, and differ from each other in ids, dates or order"
			held = st
		default:
			d = "one sweep matches what is expected, and no second one came to confirm it"
			held = st
		}
		if expired() {
			return st, d
		}
		if held == nil {
			pause()
		}
	}
}

// Diff compares a sweep's result with what is expected of it: the
// findings, whatever their order, and the whole checks' table, each
// check's blind-spot reasons in the order given. The Pisteur lists a
// check's reasons in a fixed order, the one healthy.yaml and the fixtures
// write: neither side is sorted, and another order is a difference, as it
// would be between two sweeps of the same platform. Empty when they are
// the same; anything else, a finding more or less, another severity,
// another evidence key, another blind spot, is a difference.
func Diff(want []Finding, blind map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason, got *v1alpha1.TakeCarePisteurStatus) string {
	have := make([]Finding, 0, len(got.Findings))
	for _, f := range got.Findings {
		have = append(have, Strip(f))
	}
	// No finding is no finding, whether the list is nil or empty.
	empty := cmpopts.EquateEmpty()
	var out strings.Builder
	if d := gocmp.Diff(sortFindings(want), sortFindings(have), empty); d != "" {
		out.WriteString("findings (-want +got):\n" + d)
	}
	if d := gocmp.Diff(WantChecks(blind, want), got.Checks, empty); d != "" {
		out.WriteString("checks (-want +got):\n" + d)
	}
	return out.String()
}
