// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"errors"
	"slices"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/demo/corpus"
)

// up on a ground that exists keeps the scenario the demo is on, during an
// incident or not; a ground without its TakeCareDemo yet gets the
// manifest's, and a read that fails for another reason applies nothing.
func TestUpKeepsTheScenario(t *testing.T) {
	gone := apierrors.NewNotFound(schema.GroupResource{Resource: "takecaredemos"}, demoName)
	for _, tc := range []struct {
		name, scenario string
		phase          v1alpha1.DemoPhase
		err            error
		want           []string
	}{
		{"an incident in progress", corpus.ScenarioBadConfigRollout, v1alpha1.DemoIncidentInProgress, nil, []string{corpus.ScenarioBadConfigRollout, corpus.ScenarioBadConfigRollout}},
		{"no incident", corpus.ScenarioMissingSecretKey, v1alpha1.DemoReady, nil, []string{corpus.ScenarioMissingSecretKey, corpus.ScenarioMissingSecretKey}},
		{"no TakeCareDemo yet", "", "", gone, []string{scenarioProxy, scenarioProxy}},
		{"an unreadable TakeCareDemo", "", "", errors.New("connection refused"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			r.ground.demo.Spec.Scenario, r.ground.demo.Status.Phase, r.ground.demoErr = tc.scenario, tc.phase, tc.err
			if err := r.up(); (err == nil) != (tc.want != nil) {
				t.Errorf("up: %v", err)
			}
			if !slices.Equal(r.ground.scenarios, tc.want) {
				t.Errorf("applied with %q, want %q", r.ground.scenarios, tc.want)
			}
		})
	}
}
