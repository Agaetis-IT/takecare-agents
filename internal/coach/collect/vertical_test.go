// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
)

const (
	vpaAPI  = "autoscaling.k8s.io/v1"
	vpaKind = "VerticalPodAutoscaler"
	onePDB  = "maxUnavailable: 1"
	maxCPU  = "spec.limits[Container].max.cpu"
	// recommended is a recommendation for the container app.
	recommended = "{containerRecommendations: [{containerName: app, target: {cpu: 300m, memory: 200Mi}}]}"
	ceiling     = `---
apiVersion: v1
kind: LimitRange
metadata: {name: bounds, namespace: shop}
spec: {limits: [{type: Container, max: {cpu: 500m, memory: 1Gi}}, {type: Pod, max: {cpu: 1500m}}, {type: PersistentVolumeClaim, max: {storage: 1Gi}}]}
`
)

// vpa acts on the Deployment api, in an update mode ("" for the default),
// with container policies and a recommendation.
func vpa(name, mode, policies, recommendation string) string {
	if mode != "" {
		mode = "updatePolicy: {updateMode: '" + mode + "'}, "
	}
	return fmt.Sprintf(`---
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata: {name: %s, namespace: shop}
spec: {targetRef: {apiVersion: apps/v1, kind: Deployment, name: api}, %sresourcePolicy: {containerPolicies: [%s]}}
status: {recommendation: %s}
`, name, mode, policies, recommendation)
}

// notes lists the reasons of a result's notes.
func notes(res collect.Result) []string {
	out := make([]string, 0, len(res.Notes))
	for _, n := range res.Notes {
		out = append(out, string(n.Reason))
	}
	return out
}

// Each update mode: whether the VPA shares the autoscaler's CPU, evicts,
// sets a missing request, and what is noted.
func TestUpdateModes(t *testing.T) {
	const (
		vhpa    = "V-HPA/winter-sales/shop/Deployment/api Tight VerticalPodAutoscaler/v: sharedCpuMetrics=1"
		zero    = "D-ZERO/winter-sales/shop/Deployment/api Tight PodDisruptionBudget/api: pods=2 maxUnavailable=0"
		missing = "H-REQ/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/api: missingRequests=1 missingCpuRequest=1"
		evicts  = zero + " verticalPodAutoscaler=v"
	)
	replicas, auto := string(v1alpha1.NoteProjectionByReplicas), string(v1alpha1.NoteVPAAutoDeprecated)
	for _, tc := range []struct {
		mode            string
		findings, notes []string
	}{
		{"", []string{evicts, vhpa}, []string{replicas}},
		{"Recreate", []string{evicts, vhpa}, []string{replicas}},
		{"Auto", []string{evicts, vhpa}, []string{replicas, auto}},
		{"InPlaceOrRecreate", []string{evicts, vhpa}, []string{replicas}},
		{"InPlace", []string{zero, vhpa}, []string{replicas}},
		{"Initial", []string{zero, vhpa}, []string{replicas}},
		{"Off", []string{missing, zero}, []string{replicas}},
	} {
		t.Run("mode "+tc.mode, func(t *testing.T) {
			res := review(t, input(shop), workload("api", bare)+hpa("api", "api", cpuTarget, healthy)+
				pdb("api", "api", "maxUnavailable: 0")+vpa("v", tc.mode, "", recommended))
			expect(t, "findings", findings(res), tc.findings)
			expect(t, "notes", notes(res), tc.notes)
		})
	}
}

func TestVertical(t *testing.T) {
	const (
		vhpa  = "V-HPA/winter-sales/shop/Deployment/api Tight VerticalPodAutoscaler/v: "
		rlim  = "R-LIM/winter-sales/shop/Deployment/api Gives LimitRange/bounds: verticalPodAutoscaler=v "
		multi = "V-MULTI/winter-sales/shop/Deployment/api Tight VerticalPodAutoscaler/a: verticalPodAutoscalers=2"
	)
	app := workload("api", requested) + pdb("api", "api", onePDB)
	scaled := app + hpa("api", "api", cpuTarget, healthy)
	least := func(name, rest string) string {
		return "{containerName: '" + name + "', minAllowed: {cpu: 600m, memory: 512Mi}" + rest + "}"
	}
	for _, tc := range []struct {
		name, objects string
		findings      []string
		byReplicas    bool
	}{
		{"alone on a fixed workload", app + vpa("v", "", "", recommended), nil, false},
		{"both metrics shared", app + hpa("api", "api", cpuTarget+","+memTarget, healthy) + vpa("v", "", "", recommended),
			[]string{vhpa + "sharedCpuMetrics=1 sharedMemoryMetrics=1"}, true},
		{"memory only keeps the CPU projection", app + hpa("api", "api", cpuTarget+","+memTarget, healthy) +
			vpa("v", "", "{containerName: app, controlledResources: [memory]}", recommended), []string{vhpa + "sharedMemoryMetrics=1"}, false},
		{"on another resource than the autoscaler", scaled + vpa("v", "", "{containerName: '*', controlledResources: [memory]}", recommended), nil, false},
		{"no resource controlled", scaled + vpa("v", "", "{containerName: '*', controlledResources: []}", recommended), nil, false},
		{"no recommendation: shared, but moves nothing yet", scaled + vpa("v", "", "", "{}"), []string{vhpa + "sharedCpuMetrics=1"}, false},
		{"a recommendation for another container", scaled + vpa("v", "", "", "{containerRecommendations: [{containerName: old, target: {cpu: 1}}]}"),
			[]string{vhpa + "sharedCpuMetrics=1"}, false},
		{"a policy Off", scaled + vpa("v", "", "{containerName: '*', mode: 'Off'}", recommended), nil, false},
		{"the container's own policy wins", scaled + vpa("v", "", "{containerName: '*', mode: 'Off'}, {containerName: app, mode: Auto, controlledValues: RequestsOnly}", recommended),
			[]string{vhpa + "sharedCpuMetrics=1"}, true},
		{"shared whatever the target type", app + hpa("api", "api", "{type: Resource, resource: {name: cpu, target: {type: AverageValue}}}", healthy) + vpa("v", "", "", recommended),
			[]string{vhpa + "sharedCpuMetrics=1"}, true},
		{"an external metric is not shared", app + hpa("api", "api", "{type: External, external: {target: {type: Value}}}", healthy) + vpa("v", "", "", recommended), nil, true},
		{"a metric on a container it leaves alone", app +
			hpa("api", "api", "{type: ContainerResource, containerResource: {name: cpu, container: app, target: {type: Utilization, averageUtilization: 70}}}", healthy) +
			vpa("v", "", "{containerName: app, mode: 'Off'}", recommended), nil, true},
		{"a sidecar is never moved", workload("api", "initContainers: [{name: mesh, restartPolicy: Always, resources: {requests: {cpu: 1}}}], "+requested) +
			pdb("api", "api", onePDB) + ceiling + vpa("v", "", least("mesh", ""), recommended), nil, false},

		{"two", scaled + vpa("b", "", "", recommended) + vpa("a", "Auto", least("*", ""), recommended) + ceiling, []string{multi}, false},
		{"two, one Off", scaled + vpa("a", "Off", "", recommended) + vpa("v", "", "", "{}"), []string{vhpa + "sharedCpuMetrics=1"}, false},
		{"both Off", scaled + vpa("a", "Off", "", recommended) + vpa("b", "Off", "", recommended), nil, false},

		{"a least above the range", app + ceiling + vpa("v", "", least("*", ""), "{}"), []string{rlim + "minAllowed=0.6 limitRangeMax=0.5"}, false},
		{"a least at the range", app + ceiling + vpa("v", "", "{containerName: app, minAllowed: {cpu: 500m, memory: 1Gi}}", "{}"), nil, false},
		{"above the container's and the pod's", app + ceiling + vpa("v", "", "{containerName: app, minAllowed: {cpu: 2, memory: 2Gi}}", "{}"),
			[]string{rlim + "minAllowed=2 limitRangeMax=0.5 limitRangeMax=1.5 minAllowed=2147483648 limitRangeMax=1073741824"}, false},
		{"the last policy for every container wins", app + ceiling + vpa("v", "", "{containerName: '*', mode: 'Off'}, "+least("*", ""), "{}"), []string{rlim + "minAllowed=0.6 limitRangeMax=0.5"}, false},
		{"the last one is Off", app + ceiling + vpa("v", "", least("*", "")+", {containerName: '*', mode: 'Off'}", "{}"), nil, false},
		{"the container's first policy wins", app + ceiling + vpa("v", "", least("app", "")+", {containerName: app, mode: 'Off'}, {containerName: '*', mode: 'Off'}", "{}"),
			[]string{rlim + "minAllowed=0.6 limitRangeMax=0.5"}, false},
		{"a least on a resource it leaves alone", app + ceiling + vpa("v", "", least("app", ", controlledResources: [memory]"), "{}"), nil, false},
		{"the container's own least wins", app + ceiling + vpa("v", "", least("*", "")+", {containerName: app}", "{}"), nil, false},
		{"a least in Off", app + ceiling + vpa("v", "Off", least("*", ""), "{}"), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := review(t, input(shop), tc.objects)
			expect(t, "findings", findings(res), tc.findings)
			var unseen []string
			if tc.name == "two" {
				unseen = []string{"AnswerUnknown kubernetes:shop/Deployment/api: [H-MAX H-HEAD H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE U-REQ U-LIM V-MAX V-HPA]"}
			}
			expect(t, "blind spots", blind(res), unseen)
			if got := slices.Contains(notes(res), string(v1alpha1.NoteProjectionByReplicas)); got != tc.byReplicas {
				t.Errorf("projected by replicas = %t, want %t", got, tc.byReplicas)
			}
		})
	}
}

// The facts of R-LIM say which policy and which range they were read from.
func TestLimitRangeFacts(t *testing.T) {
	res := review(t, input(shop), workload("api", requested)+pdb("api", "api", onePDB)+ceiling+
		vpa("v", "", "{containerName: '*', minAllowed: {cpu: 600m}}", "{}"))
	if len(res.Findings) != 1 {
		t.Fatalf("findings = %v", findings(res))
	}
	f := res.Findings[0]
	expect(t, "sources", append([]string{string(f.Layer)}, sources(f)...),
		[]string{"quota", "spec.targetRef", "spec.resourcePolicy.containerPolicies[*].minAllowed.cpu", maxCPU})
	if res.Verdicts[0].Verdict != v1alpha1.PeakNotReady {
		t.Errorf("verdict = %v", res.Verdicts)
	}
}

func sources(f v1alpha1.PeakFinding) []string {
	out := make([]string, 0, len(f.Facts))
	for _, x := range f.Facts {
		out = append(out, x.From)
	}
	return out
}

// ranged is a LimitRange with a CPU maximum for a container.
func ranged(name, most string) string {
	return fmt.Sprintf(`---
apiVersion: v1
kind: LimitRange
metadata: {name: %s, namespace: shop}
spec: {limits: [{type: Container, max: {cpu: %s}}]}
`, name, most)
}

// Of several ranges the lowest maximum is the one that binds: a container's
// and a pod's are told apart, the finding names the first range, and a
// maximum read from the other says so.
func TestTwoLimitRanges(t *testing.T) {
	const own, every = "spec.resourcePolicy.containerPolicies[app].minAllowed.cpu", "spec.resourcePolicy.containerPolicies[*].minAllowed.cpu"
	app := workload("api", "containers: [{name: app}, {name: proxy}, {name: other}]") + pdb("api", "api", onePDB)
	pod := func(name, most string) string {
		return strings.Replace(ranged(name, most), "type: Container", "type: Pod", 1)
	}
	res := review(t, input(shop), app+ranged("a", "8")+ranged("d", "500m")+ranged("b", "250m")+pod("a2", "9")+pod("c", "400m")+
		vpa("v", "", "{containerName: '*', minAllowed: {cpu: 300m}}, {containerName: app, minAllowed: {cpu: 1}}", "{}"))
	expect(t, "findings", findings(res), []string{"R-LIM/winter-sales/shop/Deployment/api Gives LimitRange/b: verticalPodAutoscaler=v " +
		"minAllowed=1 limitRangeMax=0.25 limitRangeMax=0.4 minAllowed=0.3 limitRangeMax=0.25"})
	expect(t, "sources", sources(res.Findings[0]), []string{"spec.targetRef", own, maxCPU, "LimitRange/c: spec.limits[Pod].max.cpu", every, maxCPU})
}

// Past twenty facts the first one counts every bound passed, the ones passed
// the most come first, and each one kept is whole. An amount no counter
// holds is written as Kubernetes does.
func TestManyLimitRanges(t *testing.T) {
	var names, policies, ranges strings.Builder
	for i := range 12 {
		fmt.Fprintf(&names, "{name: c%d}, ", i)
		least := fmt.Sprint(3 + i)
		if i == 11 {
			least = "'1e30'"
		}
		fmt.Fprintf(&policies, "{containerName: c%d, minAllowed: {cpu: %s}}, ", i, least)
	}
	ranges.WriteString(ranged("a", "1") + strings.Replace(ranged("b", "2"), "type: Container", "type: Pod", 1))
	res := review(t, input(shop), workload("api", "containers: ["+names.String()+"]")+pdb("api", "api", onePDB)+ranges.String()+
		vpa("v", "", strings.TrimSuffix(policies.String(), ", "), "{}"))
	if len(res.Findings) != 1 {
		t.Fatalf("findings = %v", findings(res))
	}
	facts := res.Findings[0].Facts
	if len(facts) > 20 || facts[0].Name != "limitRangeConflicts" || facts[0].Value != "12" || facts[1].Value != "v" || facts[2].Value != "1e30" || facts[4].Value != "2" || facts[5].Value != "13" {
		t.Errorf("facts = %+v", facts)
	}
	if last := facts[len(facts)-1]; last.Name != "limitRangeMax" {
		t.Errorf("the last fact is %+v, a pair cut in two", last)
	}
}

// What a VPA targets is found by its kind alone, as the VPA does; one on
// another kind is a blind spot of the vertical checks.
func TestVPATarget(t *testing.T) {
	const multi = "V-HPA/winter-sales/shop/Deployment/api Tight VerticalPodAutoscaler/v: sharedCpuMetrics=1"
	app := workload("api", requested) + pdb("api", "api", onePDB) + hpa("api", "api", cpuTarget, healthy)
	acting := vpa("v", "", "", recommended)
	const ref = "apiVersion: apps/v1, kind: Deployment, name: api}, "
	for _, tc := range []struct {
		name, ref       string
		findings, blind []string
	}{
		{"no apiVersion", "kind: Deployment, name: api}, ", []string{multi}, nil},
		{"an old one", "apiVersion: extensions/v1beta1, kind: Deployment, name: api}, ", []string{multi}, nil},
		{"another kind", "apiVersion: apps/v1, kind: DaemonSet, name: api}, ", nil,
			[]string{"AnswerUnknown kubernetes:shop/VerticalPodAutoscaler/v: [V-MAX V-HPA V-MULTI]"}},
		{"a kind of another group", "apiVersion: argoproj.io/v1alpha1, kind: Rollout, name: api}, ", nil,
			[]string{"AnswerUnknown kubernetes:shop/VerticalPodAutoscaler/v: [V-MAX V-HPA V-MULTI]"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := review(t, input(shop), app+strings.Replace(acting, ref, tc.ref, 1))
			expect(t, "findings", findings(res), tc.findings)
			expect(t, "blind spots", blind(res), tc.blind)
		})
	}
}

func TestVPAUnread(t *testing.T) {
	const listed = "VPANotListed kubernetes: [R-LIM V-MAX V-HPA V-MULTI]"
	app := workload("api", requested) + pdb("api", "api", onePDB)
	odd := vpa("v", "Sometimes", "", "{}")
	for _, tc := range []struct {
		name, objects string
		answers       []collecttest.Answer
		blind         string
	}{
		{"forbidden", app, []collecttest.Answer{says(list, vpaAPI, vpaKind, "", failed(`failed to list resources: x is forbidden: User "u"`))}, listed},
		{"not served", app, []collecttest.Answer{says(list, vpaAPI, vpaKind, "", failed(`failed to list resources: no matches for kind "X"`))}, listed},
		{"cut", app, []collecttest.Answer{fail(list, vpaAPI, vpaKind, "", timeout)}, "AnswerCut kubernetes:shop/VerticalPodAutoscaler" + vpaBlinds},
		{"an unknown mode", app + odd, nil, "AnswerUnknown kubernetes:shop/VerticalPodAutoscaler/v" + vpaBlinds},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := review(t, input(shop), tc.objects, tc.answers...)
			expect(t, "blind spots", blind(res), []string{tc.blind})
			expect(t, "findings", findings(res), nil)
		})
	}
}
