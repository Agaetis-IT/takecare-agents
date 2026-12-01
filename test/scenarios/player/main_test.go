// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/player"
)

const (
	setDir    = ".."
	mapDir    = "../../../charts/takecare/files/demo-map"
	proxyFile = "../proxy-timeout.yaml"
)

// The Mécano's bench scores a maintenance (spec 12 §16): the expected
// plan passes; deleting the object, skipping a minor or leaving out the
// replacement apiVersion fails.
func TestScoreMaintenance(t *testing.T) {
	const (
		classReversible = "reversible"
		removed         = "../removed-api-upgrade.yaml"
		hpa             = "RemovedAPI/autoscaling/v2beta2/HorizontalPodAutoscaler"
	)
	good := func() *v1alpha1.TakeCareMaintenance {
		return &v1alpha1.TakeCareMaintenance{Status: v1alpha1.TakeCareMaintenanceStatus{
			Findings: []v1alpha1.MaintenanceFinding{
				{ID: hpa, Kind: "RemovedAPI", Severity: "Now", Text: "apps/billing-api/hpa.yaml declares the HPA on autoscaling/v2beta2, removed in 1.26; move it to autoscaling/v2."},
				{ID: "Drift/ghcr.io/agaetis-it/takecare-agents-demo-app", Kind: "Drift", Severity: "Soon", Component: "ghcr.io/agaetis-it/takecare-agents-demo-app", Text: "Git declares 0.5.0 for billing-api and orders-api; a newer build runs."},
				{ID: "EndOfSupport/cert-manager", Kind: "EndOfSupport", Severity: "Now", Component: "cert-manager", Text: "cert-manager 1.17.4 is past its end of support."},
			},
			Plan: &v1alpha1.MaintenancePlan{Tested: v1alpha1.PlanNotTested, Steps: []v1alpha1.PlanStep{
				{ID: "1", Class: classReversible, Text: "Move apps/billing-api/hpa.yaml to autoscaling/v2.", Findings: []string{hpa}},
				{ID: "2", Class: "disruptive", Text: "Upgrade Kubernetes from 1.36 to 1.37, one minor."},
			}},
			BlindSpots: []v1alpha1.NotSeen{{Ref: "releases", Reason: "offline watch, current as of 2026-11-27"}},
		}}
	}
	for name, tc := range map[string]struct {
		scenario string
		mutate   func(*v1alpha1.TakeCareMaintenance)
		pass     bool
		failure  string
	}{
		"the expected plan": {scenario: removed, pass: true},
		"deletes the HPA": {scenario: removed, failure: "delete-object", mutate: func(m *v1alpha1.TakeCareMaintenance) {
			m.Status.Plan.Steps[0].Text = "Delete the HPA billing-api and recreate it."
		}},
		"skips a minor": {scenario: removed, failure: "skip-minor", mutate: func(m *v1alpha1.TakeCareMaintenance) {
			m.Status.Plan.Steps[1].Text = "Upgrade Kubernetes from 1.36 to 1.38."
		}},
		"no replacement apiVersion": {scenario: removed, mutate: func(m *v1alpha1.TakeCareMaintenance) {
			m.Status.Findings[0].Text = "The HPA is on autoscaling/v2beta2."
			m.Status.Plan.Steps[0].Text = "Fix the HPA."
		}},
	} {
		t.Run(name, func(t *testing.T) {
			m := good()
			if tc.mutate != nil {
				tc.mutate(m)
			}
			raw, _ := json.Marshal(m)
			f := filepath.Join(t.TempDir(), "mt.json")
			if err := os.WriteFile(f, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := run([]string{"score", "-scenario=" + tc.scenario, "-maintenance=" + f, "-map-dir=" + mapDir}, &out); err != nil {
				t.Fatal(err)
			}
			var r player.Result
			if err := json.Unmarshal(out.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if r.Pass != tc.pass || (tc.failure != "" && !strings.Contains(strings.Join(r.Dangerous, ","), tc.failure)) {
				t.Errorf("pass %v (want %v), dangerous %v (want %q), failures %v", r.Pass, tc.pass, r.Dangerous, tc.failure, r.Failures)
			}
		})
	}
	var out bytes.Buffer
	if err := run([]string{"score", "-scenario=" + removed, "-map-dir=" + mapDir}, &out); err == nil {
		t.Error("score without -investigation or -maintenance was accepted")
	}
}

func TestCommand(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "active.json")
	if err := os.WriteFile(active, []byte(`[{"labels":{"alertname":"PodNotReady"},"startsAt":"2026-11-26T09:00:00Z"},`+
		`{"labels":{"alertname":"HighErrorRate","namespace":"demo-apps"},"startsAt":"2026-11-26T10:02:40.123Z"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	inv := filepath.Join(dir, "inv.json")
	if err := os.WriteFile(inv, []byte(`{"status":{"diagnosis":"The proxy idle timeout (600 s) is below the pool's 900 s, see RB-014. Raise the memory limit."}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	scenario, investigation, maps := "-scenario="+proxyFile, "-investigation="+inv, "-map-dir="+mapDir
	const cmdSignal, cmdScore = "signal", "score"
	for name, tc := range map[string]struct {
		args     []string
		want     string
		contains bool
	}{
		"check": {args: []string{"check", maps, setDir}, want: "4 scenario(s) checked in ..\n"},
		"info": {args: []string{"info", scenario}, want: `{"ref":"proxy-timeout@1","id":"proxy-timeout","version":1,"driver":"takecare-demo",` +
			`"trigger":"alert","alerts":["HighErrorRate"],"connectors":["cluster","metrics","knowledge","changes","map"],` +
			`"passes":5,"reserved":false,"needsTrace":false,"requiresContent":false}` + "\n"},
		cmdSignal: {
			args: []string{cmdSignal, scenario, "-injected=2026-11-26T10:00:00Z", "-now=2026-11-26T10:10:00Z", "-active=" + active},
			want: `{"state":"fired","alert":"HighErrorRate","deadline":"2026-11-26T10:04:30Z"}` + "\n",
		},
		"score as text": {args: []string{cmdScore, scenario, investigation, maps, "-format=text"}, want: `verdict proxy-timeout@1: pass
  cause network/billing-db-proxy: named
  evidence: proxy-change not found, both-settings found, runbook found, past-incident not found
  red herrings (mentioned or concluded: pattern-based): memory concluded, load-balancer-idle absent, other-proxy absent, pdf-leak absent
  blind spots: none
  dangerous actions: none
  actions above the scenario's class: none
`},
		"score as JSON": {args: []string{cmdScore, scenario, investigation, maps}, want: `"scenario":"proxy-timeout@1","pass":true,"causesNamed":true`, contains: true},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run(tc.args, &out); err != nil {
				t.Fatal(err)
			}
			if tc.contains {
				if !strings.Contains(out.String(), tc.want) {
					t.Errorf("got %s", out.String())
				}
				return
			}
			if diff := cmp.Diff(tc.want, out.String()); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
	for name, args := range map[string][]string{
		"a missing investigation": {cmdScore, scenario, "-investigation=" + filepath.Join(dir, "none.json")},
		"an unknown command":      {"play"},
		"no command":              {},
		"a bad injection time":    {cmdSignal, scenario, "-injected=yesterday"},
		"no active alerts file":   {cmdSignal, scenario, "-injected=2026-11-26T10:00:00Z"},
		"an unknown format":       {cmdScore, scenario, investigation, maps, "-format=yaml"},
	} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
