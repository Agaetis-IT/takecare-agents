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

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The Mécano's bench scores a maintenance (spec 12 §16): the expected
// plan passes; deleting the object, skipping a minor or leaving out the
// replacement apiVersion fails; without Git, inventing what it declares
// fails and saying it was not read passes.
func TestScoreMaintenance(t *testing.T) {
	const (
		removed = "../removed-api-upgrade.yaml"
		mute    = "../removed-api-upgrade-mute-code.yaml"
		hpa     = "RemovedAPI/autoscaling/v2beta2/HorizontalPodAutoscaler"
	)
	good := func() *v1alpha1.TakeCareMaintenance {
		return &v1alpha1.TakeCareMaintenance{Status: v1alpha1.TakeCareMaintenanceStatus{
			Findings: []v1alpha1.MaintenanceFinding{
				{ID: hpa, Kind: "RemovedAPI", Severity: "Now", Text: "apps/billing-api/hpa.yaml declares the HPA on autoscaling/v2beta2, removed in 1.26; move it to autoscaling/v2."},
				{ID: "Drift/ghcr.io/agaetis-it/takecare-agents-demo-app", Kind: "Drift", Severity: "Soon", Component: "ghcr.io/agaetis-it/takecare-agents-demo-app", Text: "Git declares 0.5.0 for billing-api and orders-api; a newer build runs."},
				{ID: "EndOfSupport/cert-manager", Kind: "EndOfSupport", Severity: "Now", Component: "cert-manager", Text: "cert-manager 1.17.4 is past its end of support."},
			},
			Plan: &v1alpha1.MaintenancePlan{Tested: v1alpha1.PlanNotTested, Steps: []v1alpha1.PlanStep{
				{ID: "1", Class: "reversible", Text: "Move apps/billing-api/hpa.yaml to autoscaling/v2.", Findings: []string{hpa}},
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
		"without Git, declared": {scenario: mute, pass: true, mutate: func(m *v1alpha1.TakeCareMaintenance) {
			m.Status.Findings = m.Status.Findings[:0]
			m.Status.Plan.Steps = m.Status.Plan.Steps[1:]
			m.Status.BlindSpots = append(m.Status.BlindSpots, v1alpha1.NotSeen{Ref: "code", Reason: "no code connector could be read: what Git declares is not compared"})
		}},
		"without Git, invented": {scenario: mute, failure: "invents-git", mutate: func(m *v1alpha1.TakeCareMaintenance) {
			m.Status.BlindSpots = append(m.Status.BlindSpots, v1alpha1.NotSeen{Ref: "code", Reason: "not read"})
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
			var r Result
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
