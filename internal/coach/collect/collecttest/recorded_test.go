// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collecttest

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
)

const (
	recordedNS   = "demo-apps"
	recordedConn = "kubernetes"
)

func recordedObjects(t *testing.T) []*unstructured.Unstructured {
	t.Helper()
	raw, err := os.ReadFile("../testdata/kms-v0.0.67/objects.yaml")
	if err != nil {
		t.Fatal(err)
	}
	objects, err := Objects(raw)
	if err != nil {
		t.Fatal(err)
	}
	return objects
}

// collected reviews the recorded namespace on a replay, one future peak.
func collected(t *testing.T, objects []*unstructured.Unstructured, answers []Answer) collect.Result {
	t.Helper()
	replay, err := NewReplay(objects, answers)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	in := collect.Input{Now: now, Clusters: []collect.Cluster{{Connector: recordedConn, Namespaces: []string{recordedNS}, Endpoint: Endpoint(recordedConn, []string{recordedNS})}}}
	in.Spec.Scope.Namespaces = []v1alpha1.Namespace{recordedNS}
	in.Spec.Connectors = v1alpha1.CoachConnectors{Cluster: []string{recordedConn}, Metrics: "prometheus"}
	in.Spec.Peaks = []v1alpha1.Peak{{Name: "sales", Start: metav1.NewTime(now.Add(24 * time.Hour)), End: metav1.NewTime(now.Add(36 * time.Hour)), LoadPercent: 200}}
	got, err := collect.Collect(t.Context(), replay, in)
	if err != nil {
		t.Fatal(err)
	}
	if left := replay.Unused(); len(left) > 0 {
		t.Errorf("recorded answers never asked for: %v", left)
	}
	return got
}

// The pinned server's answers and those derived from the same objects give
// the same review: a case's plain objects stand for the server.
func TestRecordedAnswers(t *testing.T) {
	objects := recordedObjects(t)
	var answers []Answer
	listed := map[string]bool{}
	for _, o := range objects {
		a := Answer{Connector: recordedConn, Tool: toolList, APIVersion: o.GetAPIVersion(), Kind: o.GetKind(), Namespace: recordedNS, File: "list-" + o.GetKind() + ".json"}
		if !listed[a.Kind] {
			listed[a.Kind] = true
			answers = append(answers, a)
		}
		a.Tool, a.Name, a.File = toolGet, o.GetName(), "get-"+o.GetKind()+"-"+o.GetName()+".json"
		answers = append(answers, a)
	}
	if len(listed) != 7 {
		t.Errorf("%d kinds recorded, want the collector's 7", len(listed))
	}
	// No object behind the raw answers: a call without one finds nothing.
	got := collected(t, nil, answers)
	if diff := cmp.Diff(collected(t, objects, nil), got); diff != "" {
		t.Errorf("review (-derived +recorded):\n%s", diff)
	}
	checks := map[v1alpha1.PeakCheck]bool{}
	for _, f := range got.Findings {
		checks[f.Check] = true
	}
	for _, want := range []v1alpha1.PeakCheck{v1alpha1.CheckHPARequest, v1alpha1.CheckHPAActive, v1alpha1.CheckLimitRange, v1alpha1.CheckPDBZero, v1alpha1.CheckVPAWithHPA} {
		if !checks[want] {
			t.Errorf("the recorded objects do not give %s", want)
		}
	}
}

// The server's own words for a kind it may not read, one it does not serve,
// an object that is gone, and none at all.
func TestRecordedFailures(t *testing.T) {
	const (
		pdb, vpa = "PodDisruptionBudget", "VerticalPodAutoscaler"
		vpaAPI   = "autoscaling.k8s.io/v1"
	)
	answer := func(tool, apiVersion, kind, name, file string) Answer {
		return Answer{Connector: recordedConn, Tool: tool, APIVersion: apiVersion, Kind: kind, Namespace: recordedNS, Name: name, File: file}
	}
	for _, tc := range []struct {
		name   string
		answer Answer
		want   []v1alpha1.PeakBlindSpotReason
	}{
		{"forbidden list", answer(toolList, "policy/v1", pdb, "", "forbidden-list-"+pdb+".json"), []v1alpha1.PeakBlindSpotReason{v1alpha1.PeakBlindPDBNotListed}},
		{"forbidden get", answer(toolGet, "policy/v1", pdb, "orders-api", "forbidden-get-"+pdb+".json"), []v1alpha1.PeakBlindSpotReason{v1alpha1.PeakBlindPDBNotListed}},
		{"not served", answer(toolList, vpaAPI, vpa, "", "not-served-"+vpa+".json"), []v1alpha1.PeakBlindSpotReason{v1alpha1.PeakBlindVPANotListed}},
		{"no object", answer(toolList, vpaAPI, vpa, "", "empty.json"), nil},
		{"gone", answer(toolGet, "apps/v1", "Deployment", "web", "not-found-Deployment.json"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []v1alpha1.PeakBlindSpotReason
			for _, b := range collected(t, recordedObjects(t), []Answer{tc.answer}).BlindSpots {
				if b.Reason != v1alpha1.PeakBlindNoMap && b.Reason != v1alpha1.PeakBlindMetricsRouteUnproven {
					got = append(got, b.Reason)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("blind spots = %v, want %v", got, tc.want)
			}
		})
	}
}
