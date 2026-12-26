// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
)

const (
	vpaAPI  = "autoscaling.k8s.io/v1"
	vpaKind = "VerticalPodAutoscaler"
	onePDB  = "maxUnavailable: 1"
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
		rlim  = "R-LIM/winter-sales/shop/Deployment/api Gives LimitRange/bounds: "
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
		{"an external metric is not shared", app + hpa("api", "api", "{type: External, external: {target: {type: Value}}}", healthy) + vpa("v", "", "", recommended), nil, true},
		{"a metric on a container it leaves alone", app +
			hpa("api", "api", "{type: ContainerResource, containerResource: {name: cpu, container: app, target: {type: Utilization}}}", healthy) +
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
		{"a least on a resource it leaves alone", app + ceiling + vpa("v", "", least("app", ", controlledResources: [memory]"), "{}"), nil, false},
		{"the container's own least wins", app + ceiling + vpa("v", "", least("*", "")+", {containerName: app}", "{}"), nil, false},
		{"a least in Off", app + ceiling + vpa("v", "Off", least("*", ""), "{}"), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := review(t, input(shop), tc.objects)
			expect(t, "findings", findings(res), tc.findings)
			expect(t, "blind spots", blind(res), nil)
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
	expect(t, "sources", []string{string(f.Layer), f.Facts[0].From, f.Facts[1].From},
		[]string{"quota", "spec.resourcePolicy.containerPolicies[*].minAllowed.cpu", "spec.limits[Container].max.cpu"})
	if res.Verdicts[0].Verdict != v1alpha1.PeakNotReady {
		t.Errorf("verdict = %v", res.Verdicts)
	}
}

func TestVPAUnread(t *testing.T) {
	const (
		listed = "VPANotListed kubernetes: [V-MAX V-HPA V-MULTI]"
		all    = ": [R-LIM V-MAX V-HPA V-MULTI]"
	)
	app := workload("api", requested) + pdb("api", "api", onePDB)
	odd := vpa("v", "Sometimes", "", "{}")
	for _, tc := range []struct {
		name, objects string
		answers       []collecttest.Answer
		blind         string
	}{
		{"forbidden", app, []collecttest.Answer{says(list, vpaAPI, vpaKind, "", failed(`failed to list resources: x is forbidden: User "u"`))}, listed},
		{"not served", app, []collecttest.Answer{says(list, vpaAPI, vpaKind, "", failed(`failed to list resources: no matches for kind "X"`))}, listed},
		{"cut", app, []collecttest.Answer{fail(list, vpaAPI, vpaKind, "", timeout)}, "AnswerCut kubernetes:shop/VerticalPodAutoscaler" + all},
		{"an unknown mode", app + odd, nil, "AnswerUnknown kubernetes:shop/VerticalPodAutoscaler/v" + all},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := review(t, input(shop), tc.objects, tc.answers...)
			expect(t, "blind spots", blind(res), []string{tc.blind})
			expect(t, "findings", findings(res), nil)
		})
	}
}
