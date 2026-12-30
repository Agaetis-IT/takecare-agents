// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
)

const (
	conn     = "kubernetes"
	shop     = "shop"
	list     = "resources_list"
	get      = "resources_get"
	timeout  = "timeout"
	scaling  = "autoscaling/v2"
	hpaKind  = "HorizontalPodAutoscaler"
	pdbKind  = "PodDisruptionBudget"
	apps     = "apps/v1"
	deploy   = "Deployment"
	policy   = "policy/v1"
	rangeK   = "LimitRange"
	nextPeak = "winter-sales"
	pastPeak = "autumn-sales"
	// noPDB is D-NONE on the Deployment api.
	noPDB = "D-NONE/winter-sales/shop/Deployment/api Watch Deployment/api: pods=2"
)

var now = time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)

func at(s string) metav1.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return metav1.NewTime(t)
}

// input is a review of every future peak of a Coach with one past and one
// future peak, its one connector reading its namespaces.
func input(namespaces ...string) collect.Input {
	in := collect.Input{Now: now, Clusters: []collect.Cluster{{Connector: conn, Namespaces: namespaces, Endpoint: collecttest.Endpoint(conn, namespaces)}}}
	in.Spec.Connectors = v1alpha1.CoachConnectors{Cluster: []string{conn}, Metrics: "prometheus"}
	for _, ns := range namespaces {
		in.Spec.Scope.Namespaces = append(in.Spec.Scope.Namespaces, v1alpha1.Namespace(ns))
	}
	in.Spec.Peaks = []v1alpha1.Peak{
		{Name: nextPeak, Start: at("2027-01-07T07:00:00Z"), End: at("2027-01-07T22:00:00Z"), LoadPercent: 300},
		{Name: pastPeak, Start: at("2026-11-27T07:00:00Z"), End: at("2026-11-27T23:00:00Z"), LoadPercent: 280},
	}
	return in
}

func review(t *testing.T, in collect.Input, objects string, answers ...collecttest.Answer) collect.Result {
	t.Helper()
	parsed, err := collecttest.Objects([]byte(objects))
	if err != nil {
		t.Fatal(err)
	}
	for i := range answers {
		if answers[i].Connector == "" {
			answers[i].Connector = conn
		}
	}
	replay, err := collecttest.NewReplay(parsed, answers)
	if err != nil {
		t.Fatal(err)
	}
	res, err := collect.Collect(t.Context(), replay, in)
	if err != nil {
		t.Fatal(err)
	}
	if left := replay.Unused(); len(left) > 0 {
		t.Errorf("answers never asked for: %v", left)
	}
	return res
}

// findings writes each finding as "id severity object: name=value…".
func findings(res collect.Result) []string {
	if len(res.Findings) == 0 {
		return nil
	}
	out := make([]string, 0, len(res.Findings))
	for _, f := range res.Findings {
		facts := make([]string, 0, len(f.Facts))
		for _, x := range f.Facts {
			facts = append(facts, x.Name+"="+x.Value)
		}
		on := ""
		if f.Object != nil {
			on = " " + f.Object.Kind + "/" + f.Object.Name
		}
		out = append(out, fmt.Sprintf("%s %s%s: %s", f.ID, f.Severity, on, strings.Join(facts, " ")))
	}
	return out
}

// blind writes each blind spot as "reason ref: checks", without the two
// every review of this version has.
func blind(res collect.Result) []string {
	var out []string
	for _, b := range res.BlindSpots {
		if b.Reason != v1alpha1.PeakBlindNoMap && b.Reason != v1alpha1.PeakBlindMetricsRouteUnproven {
			out = append(out, fmt.Sprintf("%s %s: %v", b.Reason, b.Ref, b.Checks))
		}
	}
	return out
}

func expect(t *testing.T, what string, got, want []string) {
	t.Helper()
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("%s (-want +got):\n%s", what, diff)
	}
}

// workload is a Deployment of two pods that carry the label app: <name>,
// with these containers.
func workload(name, containers string) string {
	return fmt.Sprintf(`---
apiVersion: apps/v1
kind: Deployment
metadata: {name: %[1]s, namespace: shop}
spec:
  replicas: 2
  template:
    metadata: {labels: {app: %[1]s}}
    spec: {%[2]s}
status: {replicas: 2}
`, name, containers)
}

const (
	requested = "containers: [{name: app, resources: {requests: {cpu: 500m, memory: 256Mi}}}]"
	bare      = "containers: [{name: app}]"
	cpuTarget = "{type: Resource, resource: {name: cpu, target: {type: Utilization, averageUtilization: 70}}}"
	memTarget = "{type: Resource, resource: {name: memory, target: {type: Utilization, averageUtilization: 70}}}"
	healthy   = "[{type: AbleToScale, status: 'True'}, {type: ScalingActive, status: 'True'}]"
)

func hpa(name, target, metrics, conditions string) string {
	return fmt.Sprintf(`---
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata: {name: %s, namespace: shop}
spec: {scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: %s}, maxReplicas: 8, metrics: [%s]}
status: {conditions: %s}
`, name, target, metrics, conditions)
}

func pdb(name, app, spec string) string {
	return fmt.Sprintf(`---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: %s, namespace: shop}
spec: {%s, selector: {matchLabels: {app: %s}}}
`, name, spec, app)
}

const defaults = `---
apiVersion: v1
kind: LimitRange
metadata: {name: defaults, namespace: shop}
spec: {limits: [{type: Container, defaultRequest: {cpu: 100m}}]}
`

// A healthy set gives nothing but what every review of this version cannot
// see.
func TestHealthy(t *testing.T) {
	res := review(t, input(shop), workload("api", requested)+hpa("api", "api", cpuTarget, healthy)+pdb("api", "api", "maxUnavailable: 1"))
	expect(t, "findings", findings(res), nil)
	expect(t, "blind spots", blind(res), nil)
	if len(res.Notes) > 0 || len(res.Changes) > 0 || res.Counts != (v1alpha1.PeakReviewCounts{Verdict: v1alpha1.PeakUnknown}) {
		t.Errorf("notes %v, changes %v, counts %+v", res.Notes, res.Changes, res.Counts)
	}
}

func TestAutoscaling(t *testing.T) {
	const (
		hreq = "H-REQ/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/api: "
		hact = "H-ACT/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/api: "
	)
	const vhpa = "V-HPA/winter-sales/shop/Deployment/api Tight VerticalPodAutoscaler/v: sharedCpuMetrics=1"
	container := func(typ string) string {
		return "{type: ContainerResource, containerResource: {name: cpu, container: app, target: {type: " + typ + ", averageUtilization: 70}}}"
	}
	for _, tc := range []struct {
		name, objects string
		findings      []string
		byReplicas    bool
		blind         []string
	}{
		{name: "a CPU target on a container without a request", objects: workload("api", bare) + hpa("api", "api", cpuTarget, healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "both targets, by container then resource",
			objects:  workload("api", "containers: [{name: app}, {name: proxy, resources: {requests: {cpu: 1}}}]") + hpa("api", "api", memTarget+","+cpuTarget, healthy),
			findings: []string{hreq + "missingRequests=3 missingCpuRequest=1 missingMemoryRequest=1 missingMemoryRequest=1"}, byReplicas: true},
		{name: "the API's default metric is CPU", objects: workload("api", bare) + hpa("api", "api", "", healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "a limit stands for the request", objects: workload("api", "containers: [{name: app, resources: {limits: {cpu: 1}}}]") + hpa("api", "api", cpuTarget, healthy)},
		{name: "a LimitRange fills it", objects: workload("api", bare) + defaults + hpa("api", "api", cpuTarget, healthy)},
		{name: "a pod-level request replaces the containers'", objects: workload("api", "resources: {requests: {cpu: 1}}, "+bare) + hpa("api", "api", cpuTarget, healthy)},
		{name: "a sidecar counts", objects: workload("api", "initContainers: [{name: setup}, {name: mesh, restartPolicy: Always}], "+requested) + hpa("api", "api", cpuTarget, healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "a metric on one container reads that one", objects: workload("api", "containers: [{name: app, resources: {requests: {cpu: 1}}}, {name: proxy}]") + hpa("api", "api", container("Utilization"), healthy), byReplicas: true},
		{name: "and not the pod's request", objects: workload("api", "resources: {requests: {cpu: 1}}, "+bare) + hpa("api", "api", container("Utilization"), healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "an average value needs no request", objects: workload("api", requested) +
			hpa("api", "api", "{type: Resource, resource: {name: cpu, target: {type: AverageValue}}}", healthy), byReplicas: true},
		{name: "nor on a container that has none", objects: workload("api", bare) +
			hpa("api", "api", "{type: Resource, resource: {name: cpu, target: {type: AverageValue}}}", healthy), byReplicas: true},
		{name: "nor does a container's value", objects: workload("api", bare) + hpa("api", "api", container("Value"), healthy), byReplicas: true},
		{name: "pod-level memory: CPU is the sum of the containers that ask", objects: workload("api", "resources: {requests: {memory: 1Gi}}, containers: [{name: app, resources: {requests: {cpu: 1}}}, {name: proxy}]") +
			hpa("api", "api", cpuTarget, healthy)},
		{name: "pod-level memory and no CPU anywhere", objects: workload("api", "resources: {limits: {memory: 1Gi}}, "+bare) + hpa("api", "api", cpuTarget, healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "a zero request beside another: the sum is not zero", objects: workload("api", "containers: [{name: app, resources: {requests: {cpu: 1}}}, {name: proxy, resources: {requests: {cpu: 0}}}]") +
			hpa("api", "api", cpuTarget, healthy)},
		{name: "requests that sum to zero", objects: workload("api", "containers: [{name: app, resources: {requests: {cpu: 0}, limits: {cpu: 1}}}, {name: proxy, resources: {limits: {cpu: 0}}}]") +
			hpa("api", "api", cpuTarget, healthy), findings: []string{hreq + "missingRequests=2 missingCpuRequest=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "a zero request no LimitRange fills", objects: workload("api", "containers: [{name: app, resources: {requests: {cpu: 0}}}]") + defaults + hpa("api", "api", cpuTarget, healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "a request that a LimitRange fills with zero", objects: workload("api", bare) + strings.Replace(defaults, "100m", "0m", 1) + hpa("api", "api", cpuTarget, healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "a limit of zero that Kubernetes copies", objects: workload("api", appWith("limits: {cpu: 0m}")) + defaults + hpa("api", "api", cpuTarget, healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "a zero request and a VPA that recommends zero", objects: workload("api", appWith("requests: {cpu: 0}")) + vpa("v", "", "", strings.Replace(recommended, "300m", "0", 1)) + hpa("api", "api", cpuTarget, healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1", vhpa}, byReplicas: true},
		{name: "a zero request a VPA replaces", objects: workload("api", "containers: [{name: app, resources: {requests: {cpu: 0}}}]") + vpa("v", "", "", recommended) + hpa("api", "api", cpuTarget, healthy),
			findings: []string{vhpa}, byReplicas: true},
		{name: "a zero request of the target container", objects: workload("api", "containers: [{name: app, resources: {requests: {cpu: 0}}}, {name: proxy, resources: {requests: {cpu: 1}}}]") +
			hpa("api", "api", container("Utilization"), healthy), findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "a pod-level request of zero", objects: workload("api", "resources: {requests: {cpu: 0}}, "+bare) + hpa("api", "api", cpuTarget, healthy),
			findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "pod-level memory and a CPU sum of zero", objects: workload("api", "resources: {requests: {memory: 1Gi}}, containers: [{name: app, resources: {requests: {cpu: 0}}}]") +
			hpa("api", "api", cpuTarget, healthy), findings: []string{hreq + "missingRequests=1 missingCpuRequest=1"}, byReplicas: true},
		{name: "memory alone", objects: workload("api", requested) + hpa("api", "api", memTarget, healthy), byReplicas: true},
		{name: "an external metric alone", objects: workload("api", requested) + hpa("api", "api", "{type: External, external: {target: {type: Value}}}", healthy), byReplicas: true},
		{name: "a container's target beside the pods'", objects: workload("api", requested) + hpa("api", "api", cpuTarget+","+container("AverageValue"), healthy), byReplicas: true},
		{name: "an external metric beside the pods' CPU", objects: workload("api", requested) + hpa("api", "api", cpuTarget+",{type: External, external: {target: {type: Value}}}", healthy)},
		{name: "a fixed workload without a CPU request", objects: workload("api", bare), byReplicas: true},
		{name: "a condition False", objects: workload("api", requested) + hpa("api", "api", cpuTarget, "[{type: AbleToScale, status: 'True'}, {type: ScalingActive, status: 'False'}]"),
			findings: []string{hact + "scalingActive=0"}},
		{name: "one False decides, the other absent", objects: workload("api", requested) + hpa("api", "api", cpuTarget, "[{type: AbleToScale, status: 'False'}]"),
			findings: []string{hact + "ableToScale=0"}},
		{name: "a condition absent", objects: workload("api", requested) + hpa("api", "api", cpuTarget, "[{type: AbleToScale, status: 'True'}]"),
			blind: []string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/api: [H-ACT]"}},
		{name: "a condition Unknown", objects: workload("api", requested) + hpa("api", "api", cpuTarget, "[{type: AbleToScale, status: Unknown}, {type: ScalingActive, status: 'True'}]"),
			blind: []string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/api: [H-ACT]"}},
		{name: "H-ACT on a workload that is not there", objects: hpa("api", "api", cpuTarget, "[{type: AbleToScale, status: 'False'}]"),
			findings: []string{hact + "ableToScale=0"}},
		{name: "another kind of workload", objects: strings.Replace(hpa("roll", "roll", cpuTarget, "[]"), "apiVersion: apps/v1, kind: Deployment", "apiVersion: argoproj.io/v1alpha1, kind: Rollout", 1),
			blind: []string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/roll: [H-MAX H-HEAD H-REQ H-ACT H-FIX V-HPA]"}},
		{name: "another version of the workload's group", objects: strings.Replace(hpa("old", "api", cpuTarget, "[]"), "apiVersion: apps/v1", "apiVersion: apps/v1beta1", 1),
			blind: []string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/old: [H-MAX H-HEAD H-REQ H-ACT H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE U-REQ U-LIM V-MAX V-HPA]"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := review(t, input(shop), tc.objects+pdb("api", "api", "maxUnavailable: 1"))
			expect(t, "findings", findings(res), tc.findings)
			expect(t, "blind spots", blind(res), tc.blind)
			if noted := len(res.Notes) == 1 && res.Notes[0].Reason == v1alpha1.NoteProjectionByReplicas; noted != tc.byReplicas {
				t.Errorf("notes = %v, want one: %t", res.Notes, tc.byReplicas)
			}
		})
	}
}

// Two autoscalers that give the same finding are one, named after the
// first, with the facts of both.
func TestMerged(t *testing.T) {
	res := review(t, input(shop), workload("api", bare)+pdb("api", "api", "maxUnavailable: 1")+
		hpa("b", "api", memTarget, healthy)+hpa("a", "api", cpuTarget, healthy))
	expect(t, "findings", findings(res), []string{
		"H-REQ/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/a: missingRequests=2 missingCpuRequest=1 missingMemoryRequest=1"})
}

// Past twenty facts, the first one still counts them all.
func TestManyMissing(t *testing.T) {
	names := make([]string, 30)
	for i := range names {
		names[i] = fmt.Sprintf("{name: c%d}", i)
	}
	res := review(t, input(shop), workload("api", "containers: ["+strings.Join(names, ", ")+"]")+hpa("api", "api", cpuTarget, healthy)+pdb("api", "api", onePDB))
	if len(res.Findings) != 1 || len(res.Findings[0].Facts) != 20 || res.Findings[0].Facts[0].Value != "30" {
		t.Errorf("findings = %v", findings(res))
	}
}

func TestDisruption(t *testing.T) {
	const (
		zero  = "D-ZERO/winter-sales/shop/Deployment/api Tight PodDisruptionBudget/api: "
		over  = "D-OVER/winter-sales/shop/Deployment/api Tight PodDisruptionBudget/"
		twice = "podDisruptionBudgets=2"
	)
	api := workload("api", requested)
	scaled := func(n string) string { return strings.Replace(api, "replicas: 2", "replicas: "+n, 1) }
	for _, tc := range []struct {
		name, objects string
		findings      []string
	}{
		{"one pod may go", api + pdb("api", "api", "minAvailable: 1"), nil},
		{"minAvailable at the pods", api + pdb("api", "api", "minAvailable: 2"), []string{zero + "pods=2 minAvailable=2"}},
		{"a percentage rounded up to the pods", api + pdb("api", "api", "minAvailable: 51%"), []string{zero + "pods=2 minAvailable=2"}},
		{"a percentage below them", api + pdb("api", "api", "minAvailable: 50%"), nil},
		{"maxUnavailable 0", api + pdb("api", "api", "maxUnavailable: 0"), []string{zero + "pods=2 maxUnavailable=0"}},
		{"maxUnavailable 0%", api + pdb("api", "api", "maxUnavailable: 0%"), []string{zero + "pods=2 maxUnavailable=0"}},
		{"maxUnavailable 1% rounds up to one", api + pdb("api", "api", "maxUnavailable: 1%"), nil},
		{"no budget", api, []string{noPDB}},
		{"a budget for others", api + pdb("api", "web", "maxUnavailable: 1"), []string{noPDB}},
		{"no selector selects nothing", api + strings.Replace(pdb("api", "x", "maxUnavailable: 1"), ", selector: {matchLabels: {app: x}}", "", 1), []string{noPDB}},
		{"an empty selector selects all", api + strings.Replace(pdb("api", "x", "maxUnavailable: 1"), "{matchLabels: {app: x}}", "{}", 1), nil},
		{"one pod needs no budget", scaled("1"), nil},
		{"no pod, no finding", scaled("0") + pdb("api", "api", "maxUnavailable: 0") + pdb("b", "api", "maxUnavailable: 0"), nil},
		{"replicas left out are one", strings.Replace(api, "  replicas: 2\n", "", 1), nil},
		{"which a budget may hold", strings.Replace(api, "  replicas: 2\n", "", 1) + pdb("api", "api", "minAvailable: 1"), []string{zero + "pods=1 minAvailable=1"}},
		{"two budgets that hold it", api + pdb("api", "api", "minAvailable: 2") + pdb("b", "api", "maxUnavailable: 0"),
			[]string{zero + "pods=2 minAvailable=2 maxUnavailable=0", over + "api: " + twice}},
		{"two budgets", api + pdb("b", "api", "maxUnavailable: 1") + pdb("a", "api", "maxUnavailable: 1"),
			[]string{"D-OVER/winter-sales/shop/Deployment/api Tight PodDisruptionBudget/a: podDisruptionBudgets=2"}},
		{"a budget over two workloads counts both", api + strings.ReplaceAll(api, "{name: api", "{name: web") + pdb("api", "api", "minAvailable: 3"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expect(t, "findings", findings(review(t, input(shop), tc.objects)), tc.findings)
		})
	}
}

// D-NONE's change is one budget per workload, which closes the finding at
// every peak.
func TestAddPDB(t *testing.T) {
	in := input(shop)
	in.Spec.Peaks = append(in.Spec.Peaks, v1alpha1.Peak{Name: "april", Start: at("2027-04-01T00:00:00Z"), End: at("2027-04-02T00:00:00Z"), LoadPercent: 150})
	res := review(t, in, workload("web", requested)+workload("api", requested))
	target := func(name string) *v1alpha1.ObjectReference {
		return &v1alpha1.ObjectReference{Group: "policy", Kind: pdbKind, Namespace: shop, Name: name}
	}
	want := []v1alpha1.PeakChange{
		{ID: "c-1", Kind: v1alpha1.ChangeAddPDB, Target: target("api"), Field: "spec.maxUnavailable", To: "1", Class: v1alpha1.ActionReversible,
			Closes: []string{"D-NONE/april/shop/Deployment/api", "D-NONE/winter-sales/shop/Deployment/api"}},
		{ID: "c-2", Kind: v1alpha1.ChangeAddPDB, Target: target("web"), Field: "spec.maxUnavailable", To: "1", Class: v1alpha1.ActionReversible,
			Closes: []string{"D-NONE/april/shop/Deployment/web", "D-NONE/winter-sales/shop/Deployment/web"}},
	}
	if diff := cmp.Diff(want, res.Changes); diff != "" {
		t.Errorf("changes (-want +got):\n%s", diff)
	}
	expect(t, "the findings' order: peak, then workload", findings(res), []string{
		noPDB, "D-NONE/winter-sales/shop/Deployment/web Watch Deployment/web: pods=2",
		"D-NONE/april/shop/Deployment/api Watch Deployment/api: pods=2", "D-NONE/april/shop/Deployment/web Watch Deployment/web: pods=2"})
}

// A Deployment and a StatefulSet of the same name get one budget each.
func TestAddPDBSameName(t *testing.T) {
	api := workload("api", requested)
	res := review(t, input(shop), api+strings.Replace(api, "kind: Deployment", "kind: StatefulSet", 1))
	got := make([]string, 0, len(res.Changes))
	for _, c := range res.Changes {
		got = append(got, fmt.Sprintf("%s %s %v", c.ID, c.Target.Name, c.Closes))
	}
	expect(t, "changes", got, []string{"c-1 api [D-NONE/winter-sales/shop/Deployment/api]", "c-2 api-statefulset [D-NONE/winter-sales/shop/StatefulSet/api]"})
}

// A namespace a connector lists twice is read once, and is no blind spot.
func TestNamespaceTwice(t *testing.T) {
	in := input(shop)
	in.Clusters[0].Namespaces = []string{shop, shop}
	res := review(t, in, workload("api", requested))
	expect(t, "findings", findings(res), []string{noPDB})
	expect(t, "blind spots", blind(res), nil)
}

func TestPeaks(t *testing.T) {
	in := input(shop)
	in.Spec.Peaks[1].Baseline = v1alpha1.PeakBaseline{From: new(at("2026-10-01T00:00:00Z")), To: new(at("2026-10-01T01:00:00Z"))}
	res := review(t, in, "")
	if len(res.Peaks) != 1 || res.Peaks[0].Name != nextPeak || res.Peaks[0].Baseline != "2026-12-24T07:00:00Z/2026-12-24T22:00:00Z" {
		t.Errorf("with no peak named, peaks = %+v", res.Peaks)
	}
	in.Peaks = []v1alpha1.PeakName{nextPeak, pastPeak}
	res = review(t, in, workload("api", requested))
	if len(res.Peaks) != 2 || res.Peaks[0].Name != pastPeak || res.Peaks[0].Baseline != "2026-10-01T00:00:00Z/2026-10-01T01:00:00Z" {
		t.Errorf("peaks = %+v", res.Peaks)
	}
	// The past peak gets no finding from today's objects and no verdict.
	expect(t, "findings", findings(res), []string{noPDB})
	if diff := cmp.Diff([]v1alpha1.PeakVerdictLine{{Peak: nextPeak, Verdict: v1alpha1.PeakUnknown}}, res.Verdicts); diff != "" {
		t.Errorf("verdicts (-want +got):\n%s", diff)
	}
	usage := make([]string, 0, len(res.BlindSpots))
	for _, b := range res.BlindSpots {
		usage = append(usage, fmt.Sprintf("%s %s %s %d", b.Reason, b.Peak, b.Ref, len(b.Checks)))
	}
	expect(t, "blind spots", usage, []string{"NoMap   0", "MetricsRouteUnproven autumn-sales prometheus 6", "MetricsRouteUnproven winter-sales prometheus 16"})

	// A peak ends at its end; a replay alone reads no object.
	in.Peaks, in.Now = []v1alpha1.PeakName{nextPeak}, in.Spec.Peaks[0].End.Time
	res = review(t, in, workload("api", requested))
	if len(res.Findings) > 0 || len(res.Verdicts) > 0 || res.Counts.Verdict != "" {
		t.Errorf("a past peak alone gives %+v", res)
	}
	in.Peaks = []v1alpha1.PeakName{"summer"}
	if _, err := collect.Collect(t.Context(), nil, in); !errors.Is(err, collect.ErrUnknownPeak) {
		t.Errorf("an unknown peak gives %v", err)
	}
}

func fail(tool, apiVersion, kind, name, how string) collecttest.Answer {
	return collecttest.Answer{Tool: tool, APIVersion: apiVersion, Kind: kind, Namespace: shop, Name: name, Fail: how}
}

func says(tool, apiVersion, kind, name string, result map[string]any) collecttest.Answer {
	return collecttest.Answer{Tool: tool, APIVersion: apiVersion, Kind: kind, Namespace: shop, Name: name, Result: result}
}

// failed is an answer of a tool that ran and reported a failure.
func failed(s string) map[string]any {
	return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": s}}}
}

const (
	hpaBlinds   = ": [H-MAX H-HEAD H-REQ H-ACT H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE N-CAP N-HEAD N-AUTO N-ADDR U-REQ U-LIM V-MAX V-HPA]"
	rangeBlinds = ": [H-REQ R-QUO R-HEAD R-LIM U-REQ U-LIM V-MAX]"
	vpaBlinds   = ": [H-MAX H-HEAD H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE U-REQ U-LIM V-MAX V-HPA V-MULTI]"
	allObject   = "[H-MAX H-HEAD H-REQ H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE D-OVER N-CAP N-HEAD N-AUTO N-ADDR N-FIT U-REQ U-LIM V-MAX V-HPA V-MULTI]"
)

// Every way a read fails is a blind spot naming what it blinds, never a
// finding, and never "there is none".
func TestUnread(t *testing.T) {
	const (
		dBlinds   = ": [D-ZERO D-NONE D-OVER]"
		forbidden = `failed to list resources: x is forbidden: User "u" cannot list resource "x"`
		notServed = `failed to list resources: no matches for kind "X" in version "v1"`
		gone      = `failed to get resource: poddisruptionbudgets.policy "p" not found`
	)
	base := workload("api", requested) + hpa("api", "api", cpuTarget, healthy)
	for _, tc := range []struct {
		name, objects string
		answers       []collecttest.Answer
		blind         []string
		findings      []string
	}{
		{"a list that times out", base, []collecttest.Answer{fail(list, policy, pdbKind, "", timeout)},
			[]string{"AnswerCut kubernetes:shop/PodDisruptionBudget" + dBlinds}, nil},
		{"a get that times out", base + pdb("p", "other", "maxUnavailable: 1"), []collecttest.Answer{fail(get, policy, pdbKind, "p", timeout)},
			[]string{"AnswerCut kubernetes:shop/PodDisruptionBudget/p" + dBlinds}, nil},
		{"a server not reached", base, []collecttest.Answer{fail(list, scaling, hpaKind, "", "unreachable"), fail(list, policy, pdbKind, "", timeout)},
			[]string{"AnswerCut kubernetes:shop/PodDisruptionBudget" + dBlinds, "ConnectorNotReady kubernetes:shop/HorizontalPodAutoscaler" + hpaBlinds}, nil},
		{"a call refused", workload("api", bare) + hpa("api", "api", cpuTarget, healthy) + pdb("p", "api", "maxUnavailable: 1"),
			[]collecttest.Answer{fail(list, "v1", rangeK, "", "notAllowed")}, []string{"ConnectorNotReady kubernetes:shop/LimitRange" + rangeBlinds}, nil},
		{"budgets forbidden", base, []collecttest.Answer{says(list, policy, pdbKind, "", failed(forbidden))}, []string{"PDBNotListed kubernetes" + dBlinds}, nil},
		{"budgets not served", base, []collecttest.Answer{says(list, policy, pdbKind, "", failed(notServed))}, []string{"PDBNotListed kubernetes" + dBlinds}, nil},
		{"another kind forbidden", base + pdb("p", "api", "maxUnavailable: 1"), []collecttest.Answer{says(list, "v1", rangeK, "", failed(forbidden))},
			[]string{"ConnectorNotReady kubernetes:shop/LimitRange" + rangeBlinds}, nil},
		{"another error", base, []collecttest.Answer{says(list, policy, pdbKind, "", failed("etcdserver: request timed out"))},
			[]string{"AnswerUnknown kubernetes:shop/PodDisruptionBudget" + dBlinds}, nil},
		{"an object gone since its list", base + pdb("p", "api", "maxUnavailable: 1") + pdb("web", "web", "maxUnavailable: 1"),
			[]collecttest.Answer{says(get, policy, pdbKind, "p", failed(gone))}, nil, []string{noPDB}},
		{"every object of a list gone", base + pdb("p", "api", "maxUnavailable: 1"), []collecttest.Answer{says(get, policy, pdbKind, "p", failed(gone))},
			[]string{"AnswerUnknown kubernetes:shop/PodDisruptionBudget" + dBlinds}, nil},
		{"a list that is not found", base, []collecttest.Answer{says(list, policy, pdbKind, "", failed(gone))},
			[]string{"AnswerUnknown kubernetes:shop/PodDisruptionBudget" + dBlinds}, nil},
		{"a list that goes on", base + pdb("p", "other", "maxUnavailable: 1"), []collecttest.Answer{says(list, policy, pdbKind, "", map[string]any{"structuredContent": map[string]any{
			"metadata": map[string]any{"continue": "more"}, "items": []any{map[string]any{"apiVersion": policy, "kind": pdbKind, "Namespace": shop, "Name": "p"}}}})},
			[]string{"AnswerCut kubernetes:shop/PodDisruptionBudget" + dBlinds}, nil},
		{"workloads not read: only a sure block is said", workload("api", requested) + pdb("a", "api", "minAvailable: 2") + pdb("b", "api", "maxUnavailable: 0"),
			[]collecttest.Answer{fail(list, apps, "StatefulSet", "", timeout)},
			[]string{"AnswerCut kubernetes:shop/StatefulSet: " + allObject},
			[]string{"D-ZERO/winter-sales/shop/Deployment/api Tight PodDisruptionBudget/b: pods=2 maxUnavailable=0",
				"D-OVER/winter-sales/shop/Deployment/api Tight PodDisruptionBudget/a: podDisruptionBudgets=2"}},
		{"H-ACT needs no workload", hpa("api", "api", cpuTarget, "[{type: AbleToScale, status: 'False'}]"), []collecttest.Answer{fail(list, apps, deploy, "", timeout)},
			[]string{"AnswerCut kubernetes:shop/Deployment: " + allObject},
			[]string{"H-ACT/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/api: ableToScale=0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := review(t, input(shop), tc.objects, tc.answers...)
			expect(t, "blind spots", blind(res), tc.blind)
			expect(t, "findings", findings(res), tc.findings)
		})
	}
}

// A connector not ready is not called; a namespace is read by the first
// connector that has it; one no connector has is a blind spot of its own.
func TestClusters(t *testing.T) {
	in := input(shop, payments, "stock")
	in.Clusters = []collect.Cluster{
		{Connector: "down", Namespaces: []string{payments}, NotReady: true},
		{Connector: conn, Namespaces: []string{shop, "elsewhere"}, Endpoint: collecttest.Endpoint(conn, []string{shop, "elsewhere"})},
		{Connector: "second", Namespaces: []string{shop}, Endpoint: collecttest.Endpoint("second", []string{shop})},
	}
	api := workload("api", requested)
	res := review(t, in, api+strings.Replace(api, "namespace: shop", "namespace: elsewhere", 1))
	expect(t, "findings", findings(res), []string{noPDB})
	every := ": [H-MAX H-HEAD H-REQ H-ACT H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE D-OVER N-CAP N-HEAD N-AUTO N-ADDR N-FIT U-REQ U-LIM V-MAX V-HPA V-MULTI]"
	expect(t, "blind spots", blind(res), []string{"ConnectorNotReady down:payments" + every, "ConnectorNotReady second:shop" + every, "ConnectorNotReady stock" + every})
}

// Collect returns no result once its context ended.
func TestContextEnds(t *testing.T) {
	replay, err := collecttest.NewReplay(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res, err := collect.Collect(ctx, replay, input(shop))
	if !errors.Is(err, context.Canceled) || len(res.Peaks) > 0 {
		t.Errorf("Collect = %+v, %v", res, err)
	}
}
