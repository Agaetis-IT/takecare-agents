// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collecttest

import (
	"os"
	"slices"
	"strings"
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

// The same for the NodePools, whose list shows no limit: the review counts
// the room of the one that can add a node, 2 cores and 68 GiB, and none of a
// static one's or of one that is not ready.
func TestRecordedNodePools(t *testing.T) {
	const (
		app = "Deployment/checkout-api"
		box = app + "/app"
	)
	read := func(raw []byte, err error) []*unstructured.Unstructured {
		if err != nil {
			t.Fatal(err)
		}
		objects, err := Objects([]byte(strings.ReplaceAll(string(raw), "namespace: shop", "namespace: "+recordedNS)))
		if err != nil {
			t.Fatal(err)
		}
		return objects
	}
	objects := read(os.ReadFile("../testdata/kms-v0.0.67/nodepools.yaml"))
	workload := read(os.ReadFile("../acceptance/testdata/cases/nodes-ready/objects.yaml"))
	const kind = "NodePool"
	answers := make([]Answer, 0, 1+len(objects))
	answers = append(answers, Answer{Connector: recordedConn, Tool: toolList, APIVersion: objects[0].GetAPIVersion(), Kind: kind, File: "list-NodePool.json"})
	for _, o := range objects {
		answers = append(answers, Answer{Connector: recordedConn, Tool: toolGet, APIVersion: o.GetAPIVersion(), Kind: kind, Name: o.GetName(), File: "get-NodePool-" + o.GetName() + ".json"})
	}
	reviewed := func(objects []*unstructured.Unstructured, answers []Answer) collect.Result {
		replay, err := NewReplay(objects, answers)
		if err != nil {
			t.Fatal(err)
		}
		// One pod of half a core more, two with the margin, and a quarter of a
		// core is free. The pool's 2 cores pay for one more node as node-b.
		if replay, err = replay.With([]Series{
			{Query: collect.QuerySamples, Namespace: recordedNS, Rows: []string{"900"}}, {Query: collect.QueryCPU, Namespace: recordedNS, Rows: []string{app + " 0.7"}},
			{Query: collect.QueryReplicas, Namespace: recordedNS, Rows: []string{app + " 3"}}, {Query: collect.QueryThrottled, Namespace: recordedNS, Rows: []string{box + " 0"}},
			{Query: collect.QueryAtMaximum, Namespace: recordedNS, Rows: []string{"checkout-api 0"}}, {Query: collect.QueryPending, Namespace: recordedNS},
			{Query: collect.QueryCPUByContainer, Namespace: recordedNS, Rows: []string{box + " 0.01"}}, {Query: collect.QueryMemory, Namespace: recordedNS, Rows: []string{box + " 104857600"}},
			{Query: collect.QueryNodeAllocatable, Rows: []string{"node-a/cpu 4", "node-a/memory 5e+09", "node-a/pods 110", "node-b/cpu 2", "node-b/memory 5e+09", "node-b/pods 110"}},
			{Query: collect.QueryNodeRequested, Rows: []string{"node-a/cpu 3.75", "node-a/memory 5e+08", "node-b/cpu 2", "node-b/memory 5e+08"}},
			{Query: collect.QueryNodePods, Rows: []string{"node-a/false 9"}}, {Query: collect.QueryNodeRanges, Rows: []string{"node-a/10.42.0.0/24 1", "node-b/10.42.1.0/24 1"}},
			{Query: collect.QueryNodeTaints, Rows: []string{"node-a 0", "node-b 0"}},
		}); err != nil {
			t.Fatal(err)
		}
		ep, err := MetricsEndpoint([]string{recordedNS})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
		in := collect.Input{Now: now, Metrics: &collect.Metrics{Endpoint: ep}, Clusters: []collect.Cluster{{Connector: recordedConn, Namespaces: []string{recordedNS}, Endpoint: Endpoint(recordedConn, []string{recordedNS})}}}
		in.Clusters[0].Endpoint.CoachNodePools = true
		in.Spec.Scope.Namespaces = []v1alpha1.Namespace{recordedNS}
		in.Spec.Connectors = v1alpha1.CoachConnectors{Cluster: []string{recordedConn}, Metrics: "prometheus"}
		in.Spec.Peaks = []v1alpha1.Peak{{Name: "sales", Start: metav1.NewTime(now.Add(24 * time.Hour)), End: metav1.NewTime(now.Add(36 * time.Hour)), LoadPercent: 200}}
		got, err := collect.Collect(t.Context(), replay, in)
		if err != nil {
			t.Fatal(err)
		}
		if left := replay.Unused(); len(left) > 0 {
			t.Errorf("never asked for: %v", left)
		}
		return got
	}
	got := reviewed(workload, answers)
	if diff := cmp.Diff(reviewed(append(objects, workload...), nil), got); diff != "" {
		t.Errorf("review (-derived +recorded):\n%s", diff)
	}
	if len(got.Findings) != 1 || got.Findings[0].Check != v1alpha1.CheckNodeAutoscaling || got.Verdicts[0].Verdict != v1alpha1.PeakReady {
		t.Fatalf("findings %+v, verdict %s, want N-AUTO and Ready", got.Findings, got.Verdicts[0].Verdict)
	}
	want := v1alpha1.PeakFact{Name: "cpuRoom", Value: "2", From: "NodePool/broken: spec.limits, NodePool/general: spec.limits, NodePool/reserved: spec.limits"}
	if !slices.Contains(got.Findings[0].Facts, want) {
		t.Errorf("facts %v, want %v", got.Findings[0].Facts, want)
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
