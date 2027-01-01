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

// only writes what one check found as "object: name=value…", then the
// changes that close it as "kind object field: from -> to".
func only(res collect.Result, check v1alpha1.PeakCheck) []string {
	var out []string
	ids := map[string]bool{}
	for _, f := range res.Findings {
		if f.Check == check {
			ids[f.ID] = true
			facts := make([]string, 0, len(f.Facts))
			for _, x := range f.Facts {
				facts = append(facts, x.Name+"="+x.Value)
			}
			out = append(out, fmt.Sprintf("%s/%s: %s", f.Object.Kind, f.Object.Name, strings.Join(facts, " ")))
		}
	}
	for _, c := range res.Changes {
		if slices.ContainsFunc(c.Closes, func(id string) bool { return ids[id] }) {
			out = append(out, fmt.Sprintf("%s %s/%s %s: %s -> %s", c.Kind, c.Target.Kind, c.Target.Name, c.Field, c.From, c.To))
		}
	}
	return out
}

// appWith is a Deployment's one container with these resources.
func appWith(resources string) string {
	return "containers: [{name: app, resources: {" + resources + "}}]"
}

// limits is a LimitRange with these items.
func limits(items string) string {
	return "---\napiVersion: v1\nkind: LimitRange\nmetadata: {name: bounds, namespace: shop}\nspec: {limits: [" + items + "]}\n"
}

// quota is a ResourceQuota that allows and counts these amounts.
func quota(spec, hard, used string) string {
	return "---\napiVersion: v1\nkind: ResourceQuota\nmetadata: {name: team, namespace: shop}\nspec: {" + spec + "}\nstatus: {hard: {" + hard + "}, used: {" + used + "}}\n"
}

const (
	ownRequest = "RaiseRequest Deployment/api spec.template.spec.containers[app].resources.requests.cpu: "
	ownLimit   = "RaiseLimit Deployment/api spec.template.spec.containers[app].resources.limits."
	vpaBound   = "RaiseVPAMax VerticalPodAutoscaler/v spec.resourcePolicy.containerPolicies[app].maxAllowed."
	podValue   = "Deployment/api spec.template.spec.resources."
	quotaValue = "RaiseQuota ResourceQuota/team spec.hard"

	pastRequest = "Deployment/api: projectedCpu=0.751 cpuRequest=0.5"
	atLimit     = "Deployment/api: projectedCpu=1 cpuLimit=1"
	nearLimit   = "Deployment/api: projectedMemory=483183821 memoryLimit=536870912"
	noRequest   = "HorizontalPodAutoscaler/api: missingRequests=1 missingCpuRequest=1"
	fixedLine   = "winter-sales Deployment/api 5 2100m 420m app=300Mi"
	scaledLine  = "winter-sales Deployment/api - 3 375m app=100Mi"
	noLine      = "winter-sales Deployment/api ProjectionBlind"
)

// Each check on a container's need, at its bound: the case that gives beside
// the one that does not. The numbers are worked out by hand from spec 19
// §5.3, §5.6, §5.8 and §6.3: api runs two fixed pods, so that at twice the
// load each needs the baseline's whole CPU.
func TestNeeds(t *testing.T) {
	cpu := func(v string) []collecttest.Series { return answers(is(collect.QueryCPU, apiRow+" "+v)) }
	mem := func(v string) []collecttest.Series { return answers(is(collect.QueryMemory, appRow+" "+v)) }
	bounded := func(most string) string { return "{containerName: app, " + most + "}" }
	const (
		ureq, ulim, vmax, rlim = v1alpha1.CheckRequestUse, v1alpha1.CheckLimitUse, v1alpha1.CheckVPAMax, v1alpha1.CheckLimitRange
		hreq                   = v1alpha1.CheckHPARequest
		half                   = "requests: {cpu: 500m, memory: 256Mi}"
		capped                 = half + ", limits: {cpu: 1}"
		held                   = "requests: {cpu: 1, memory: 256Mi}, limits: {memory: 512Mi}"
	)
	for _, tc := range []struct {
		name, containers, others string
		check                    v1alpha1.PeakCheck
		load, headroom           int32
		series                   []collecttest.Series
		want                     []string
	}{
		{"half as much again as the request", appWith(half), "", ureq, 200, 20, cpu("0.75"), nil},
		{"a millionth more", appWith(half), "", ureq, 200, 20, cpu("0.750001"), []string{pastRequest, ownRequest + "500m -> 902m"}},
		{"its value stops at the limit", appWith(half + ", limits: {cpu: 800m}"), "", ureq, 200, 20, cpu("0.750001"), []string{pastRequest, ownRequest + "500m -> 800m"}},
		{"unless U-LIM raises that one", appWith(half + ", limits: {cpu: 751m}"), "", ureq, 200, 20, cpu("0.750001"), []string{pastRequest, ownLimit + "cpu: 751m -> 902m", ownRequest + "500m -> 902m"}},
		{"a container's own highest use, times the load", appWith(half), "", ureq, 200, 20, answers(is(collect.QueryCPUByContainer, appRow+" 0.4")),
			[]string{"Deployment/api: projectedCpu=0.8 cpuRequest=0.5", ownRequest + "500m -> 960m"}},
		{"which stays as measured when pods are added", appWith(half), hpa("api", "api", cpuTarget, healthy), ureq, 300, 20, answers(is(collect.QueryCPUByContainer, appRow+" 0.9")),
			[]string{"Deployment/api: projectedCpu=0.9 cpuRequest=0.5", ownRequest + "500m -> 1080m"}},
		{"no request counts as none", appWith(""), "", ureq, 200, 20, cpu("0.7"), []string{"Deployment/api: projectedCpu=0.7 cpuRequest=0", ownRequest + " -> 840m"}},
		{"a LimitRange's default is today's", appWith(""), defaults, ureq, 200, 20, cpu("0.7"), []string{"Deployment/api: projectedCpu=0.7 cpuRequest=0.1", ownRequest + " -> 840m"}},
		{"a sidecar's too", "initContainers: [{name: mesh, restartPolicy: Always, resources: {requests: {cpu: 100m}}}], " + appWith(half), "", ureq, 200, 20,
			answers(is(collect.QueryCPUByContainer, appRow+" 0.01, "+apiRow+"/mesh 0.01"), is(collect.QueryMemory, appRow+" 1, "+apiRow+"/mesh 1")),
			[]string{"Deployment/api: projectedCpu=0.35 cpuRequest=0.1", "RaiseRequest Deployment/api spec.template.spec.initContainers[mesh].resources.requests.cpu: 100m -> 420m"}},
		{"the pod's own request, alone", "resources: {requests: {cpu: 250m}}, " + appWith("requests: {cpu: 100m}"), "", ureq, 200, 20, cpu("0.5"),
			[]string{"Deployment/api: projectedCpu=0.5 cpuRequest=0.25", "RaiseRequest " + podValue + "requests.cpu: 250m -> 600m"}},
		{"none where a VPA follows the use", appWith(half), vpa("v", "", "", recommended), ureq, 200, 20, cpu("5"), nil},
		{"under Initial, today's pods", appWith(half), vpa("v", "Initial", "", recommended), ureq, 200, 20, cpu("0.8"), []string{"Deployment/api: projectedCpu=0.8 cpuRequest=0.5"}},
		{"whose request only the VPA gives", appWith(""), vpa("v", "Initial", "", recommended), ureq, 200, 20, cpu("0.8"), []string{"Deployment/api: projectedCpu=0.8 cpuRequest=0.3 verticalPodAutoscaler=v"}},
		{"in the place of a zero", appWith("requests: {cpu: 0}"), vpa("v", "Initial", "", recommended), ureq, 200, 20, cpu("0.8"), []string{"Deployment/api: projectedCpu=0.8 cpuRequest=0.3 verticalPodAutoscaler=v"}},
		{"a VPA with no recommendation moves nothing", appWith(half), vpa("v", "", "", "{}"), ureq, 200, 20, cpu("0.8"),
			[]string{"Deployment/api: projectedCpu=0.8 cpuRequest=0.5 verticalPodAutoscaler=v", ownRequest + "500m -> 960m"}},

		{"under the CPU limit", appWith(capped), "", ulim, 200, 20, cpu("0.999"), nil},
		{"at the CPU limit", appWith(capped), "", ulim, 200, 20, cpu("1"), []string{atLimit, ownLimit + "cpu: 1 -> 1200m"}},
		{"without a margin, past it still", appWith(capped), "", ulim, 200, 0, cpu("1"), []string{atLimit, ownLimit + "cpu: 1 -> 1001m"}},
		{"a byte under nine tenths of the memory limit", appWith(held), "", ulim, 100, 20, mem("483183820"), nil},
		{"at nine tenths", appWith(held), "", ulim, 100, 20, mem("483183821"), []string{nearLimit, ownLimit + "memory: 512Mi -> 553Mi"}},
		{"a byte under those of 1000Mi", appWith("limits: {memory: 1000Mi}"), "", ulim, 100, 20, mem("943718399"), nil},
		{"exactly at them", appWith("limits: {memory: 1000Mi}"), "", ulim, 100, 20, mem("943718400"), []string{"Deployment/api: projectedMemory=943718400 memoryLimit=1048576000", ownLimit + "memory: 1000Mi -> 1080Mi"}},
		{"without a margin, under them again", appWith(held), "", ulim, 100, 0, mem("483183821"), []string{nearLimit, ownLimit + "memory: 512Mi -> 513Mi"}},
		{"a fixed workload's memory follows the load", appWith(held), "", ulim, 200, 20, mem("241591911"), []string{"Deployment/api: projectedMemory=483183822 memoryLimit=536870912", ownLimit + "memory: 512Mi -> 553Mi"}},
		{"half a byte is one", appWith(held), "", ulim, 150, 20, mem("322122547"), []string{nearLimit, ownLimit + "memory: 512Mi -> 553Mi"}},
		{"an autoscaled one's does not", appWith(held), hpa("api", "api", cpuTarget, healthy), ulim, 200, 20, mem("241591911"), nil},
		{"a LimitRange's default limit", appWith("requests: {cpu: 1}"), limits("{type: Container, default: {memory: 512Mi}}"), ulim, 100, 20, mem("483183821"),
			[]string{nearLimit, ownLimit + "memory:  -> 553Mi"}},
		{"a limit of zero is none", appWith("requests: {cpu: 1}, limits: {memory: 0}"), "", ulim, 100, 20, mem("483183821"), nil},
		{"the limit a VPA raises in proportion", appWith(capped), vpa("v", "", "", recommended), ulim, 200, 20, cpu("1"), nil},
		{"up to its own maximum", appWith(capped), vpa("v", "", bounded("maxAllowed: {cpu: 400m}"), recommended), ulim, 200, 20, cpu("1"),
			[]string{"Deployment/api: projectedCpu=1 cpuLimit=0.8 verticalPodAutoscaler=v", vpaBound + "cpu: 400m -> 1200m"}},
		// 400m of 300m is five thirds of it, as 500m is: 666m, rounded down.
		{"its proportion rounded down", appWith("requests: {cpu: 300m, memory: 256Mi}, limits: {cpu: 500m}"), vpa("v", "", bounded("maxAllowed: {cpu: 400m}"), recommended), ulim, 200, 20, cpu("0.666"),
			[]string{"Deployment/api: projectedCpu=0.666 cpuLimit=0.666 verticalPodAutoscaler=v", vpaBound + "cpu: 400m -> 800m"}},
		{"the one it leaves in place", appWith(capped), vpa("v", "", bounded("controlledValues: RequestsOnly"), recommended), ulim, 200, 20, cpu("1"),
			[]string{atLimit, ownLimit + "cpu: 1 -> 1200m"}},
		{"under Initial, today's pods at their limit", appWith(capped), vpa("v", "Initial", "", recommended), ulim, 200, 20, cpu("1"), []string{"Deployment/api: projectedCpu=1 cpuLimit=1 verticalPodAutoscaler=v"}},
		{"and the third pod at its own", appWith(capped), vpa("v", "Initial", bounded("maxAllowed: {cpu: 300m}"), recommended), ulim, 200, 20, cpu("0.7"),
			[]string{"Deployment/api: projectedCpu=0.7 cpuLimit=0.6 verticalPodAutoscaler=v", vpaBound + "cpu: 300m -> 840m"}},
		{"with no third pod, nothing", appWith(capped), vpa("v", "Initial", bounded("maxAllowed: {cpu: 200m}"), recommended), ulim, 200, 20, cpu("0.5"), nil},
		{"the pod's own limit", "resources: {limits: {cpu: 1}}, " + appWith(half), "", ulim, 200, 20, cpu("1"), []string{atLimit, "RaiseLimit " + podValue + "limits.cpu: 1 -> 1200m"}},
		{"a container's, in a pod with its own request", "resources: {requests: {cpu: 2}}, " + appWith(capped), "", ulim, 200, 20, cpu("1"), []string{atLimit}},

		{"at the VPA's maximum", appWith(half), vpa("v", "", bounded("maxAllowed: {cpu: 700m}"), recommended), vmax, 200, 20, cpu("0.7"), nil},
		{"past it", appWith(half), vpa("v", "", bounded("maxAllowed: {cpu: 700m}"), recommended), vmax, 200, 20, cpu("0.700001"),
			[]string{"VerticalPodAutoscaler/v: projectedCpu=0.701 maxAllowed=0.7", vpaBound + "cpu: 700m -> 842m"}},
		{"a maximum of zero is none", appWith(half), vpa("v", "", bounded("maxAllowed: {cpu: 0}"), recommended), vmax, 200, 20, cpu("0.7"), nil},
		{"one of a resource it does not move", appWith(half), vpa("v", "", bounded("maxAllowed: {cpu: 100m}, controlledResources: [memory]"), recommended), vmax, 200, 20, cpu("0.7"), nil},
		{"at its maximum of memory", appWith(half), vpa("v", "", bounded("maxAllowed: {memory: 100Mi}"), recommended), vmax, 100, 20, mem("104857600"), nil},
		{"a byte past it", appWith(half), vpa("v", "", bounded("maxAllowed: {memory: 100Mi}"), recommended), vmax, 100, 20, mem("104857601"),
			[]string{"VerticalPodAutoscaler/v: projectedMemory=104857601 maxAllowed=104857600", vpaBound + "memory: 100Mi -> 121Mi"}},
		{"at the range's maximum", appWith(half), vpa("v", "", "", recommended) + ranged("bounds", "500m"), vmax, 200, 20, cpu("0.5"), nil},
		{"past it, no change", appWith(half), vpa("v", "", "", recommended) + ranged("bounds", "500m"), vmax, 200, 20, cpu("0.501"),
			[]string{"VerticalPodAutoscaler/v: projectedCpu=0.501 limitRangeMax=0.5 requestAtRangeMax=0.5"}},
		{"in proportion to the limit", appWith(capped), vpa("v", "", "", recommended) + ranged("bounds", "800m"), vmax, 200, 20, cpu("0.401"),
			[]string{"VerticalPodAutoscaler/v: projectedCpu=0.401 limitRangeMax=0.8 requestAtRangeMax=0.4"}},
		// 500m to 700m, as 428.57m to 600m.
		{"that proportion rounded down", appWith("requests: {cpu: 500m, memory: 256Mi}, limits: {cpu: 700m}"), vpa("v", "", "", recommended) + ranged("bounds", "600m"), vmax, 200, 20, cpu("0.429"),
			[]string{"VerticalPodAutoscaler/v: projectedCpu=0.429 limitRangeMax=0.6 requestAtRangeMax=0.428"}},
		{"past both its own and the range's, no change", appWith(half), vpa("v", "", bounded("maxAllowed: {cpu: 400m}"), recommended) + ranged("bounds", "500m"), vmax, 200, 20, cpu("0.6"),
			[]string{"VerticalPodAutoscaler/v: projectedCpu=0.6 maxAllowed=0.4 limitRangeMax=0.5 requestAtRangeMax=0.5"}},
		{"minAllowed wins over the range", appWith(half), vpa("v", "", bounded("minAllowed: {cpu: 600m}"), recommended) + ranged("bounds", "500m"), vmax, 200, 20, cpu("0.6"), nil},
		{"up to it", appWith(half), vpa("v", "", bounded("minAllowed: {cpu: 600m}"), recommended) + ranged("bounds", "500m"), vmax, 200, 20, cpu("0.601"),
			[]string{"VerticalPodAutoscaler/v: projectedCpu=0.601 limitRangeMax=0.5 requestAtRangeMax=0.6"}},
		{"a value past the range says so", appWith("limits: {cpu: 500m}"), vpa("v", "", bounded("maxAllowed: {cpu: 400m}"), recommended) + ranged("bounds", "1"), vmax, 200, 20, cpu("0.9"),
			[]string{"VerticalPodAutoscaler/v: projectedCpu=0.9 maxAllowed=0.4 limitRangeMax=1 requestAtRangeMax=1", vpaBound + "cpu: 400m -> 1080m"}},
		{"and does not close U-LIM", appWith("limits: {cpu: 500m}"), vpa("v", "", bounded("maxAllowed: {cpu: 400m}"), recommended) + ranged("bounds", "1"), ulim, 200, 20, cpu("0.9"),
			[]string{"Deployment/api: projectedCpu=0.9 cpuLimit=0.4 verticalPodAutoscaler=v"}},
		{"within it, it does", appWith("limits: {cpu: 500m}"), vpa("v", "", bounded("maxAllowed: {cpu: 400m}"), recommended) + ranged("bounds", "1"), ulim, 200, 11, cpu("0.9"),
			[]string{"Deployment/api: projectedCpu=0.9 cpuLimit=0.4 verticalPodAutoscaler=v", vpaBound + "cpu: 400m -> 999m"}},

		// The pods were made before the range, whose maximum is otherwise
		// their limit too.
		{"memory at a range's maximum", appWith(held), limits("{type: Container, max: {memory: 100Mi}}"), rlim, 100, 20, mem("104857600"), nil},
		{"a byte past it", appWith(held), limits("{type: Container, max: {memory: 100Mi}}"), rlim, 100, 20, mem("104857601"), []string{"LimitRange/bounds: projectedMemory=104857601 limitRangeMax=104857600"}},
		{"a range's maximum as the limit", appWith(half), limits("{type: Container, max: {memory: 100Mi}}"), rlim, 100, 20, mem("104857600"), []string{"LimitRange/bounds: raisedLimit=125829120 limitRangeMax=104857600"}},
		{"a pod's maximum", appWith(half), limits("{type: Pod, max: {memory: 100Mi}}"), rlim, 100, 20, mem("104857601"), []string{"LimitRange/bounds: projectedMemory=104857601 limitRangeMax=104857600"}},
		{"the limit U-LIM sets, at the maximum", appWith(capped), ranged("bounds", "1100m"), rlim, 200, 10, cpu("1"), nil},
		{"past it", appWith(capped), ranged("bounds", "1100m"), rlim, 200, 11, cpu("1"), []string{"LimitRange/bounds: raisedLimit=1.11 limitRangeMax=1.1"}},
		{"the pod's, which a container's maximum does not bind", "resources: {limits: {cpu: 1}}, " + appWith("requests: {cpu: 500m}, limits: {cpu: 1100m}"), ranged("bounds", "1100m"), rlim, 200, 20, cpu("1"), nil},
		{"and a pod's does", "resources: {limits: {cpu: 1}}, " + appWith("requests: {cpu: 500m}"), limits("{type: Pod, max: {cpu: 1100m}}"), rlim, 200, 20, cpu("1"), []string{"LimitRange/bounds: raisedLimit=1.2 limitRangeMax=1.1"}},

		{"the most replicas a field holds", appWith("requests: {cpu: 1m}"), "", v1alpha1.CheckFixedReplicas, 1000, 0, cpu("214748.3647"),
			[]string{"Deployment/api: projectedPods=2147483647 replicas=2", "RaiseReplicas Deployment/api spec.replicas: 2 -> 2147483647"}},
		{"one more: no value", appWith("requests: {cpu: 1m}"), "", v1alpha1.CheckFixedReplicas, 1000, 0, cpu("214748.3648"),
			[]string{"Deployment/api: projectedPods=2147483648 replicas=2"}},

		// Two pods became four by replicas: 1.4 cores over them.
		{"the request an autoscaler misses", appWith("requests: {memory: 256Mi}"), hpa("api", "api", cpuTarget, healthy), hreq, 200, 20, cpu("0.7"),
			[]string{noRequest, ownRequest + " -> 420m"}},
		{"over its minimum, when that is more", appWith("requests: {memory: 256Mi}"), strings.Replace(hpa("api", "api", cpuTarget, healthy), "maxReplicas: 8", "minReplicas: 4, maxReplicas: 8", 1), hreq, 100, 20, cpu("0.7"),
			[]string{noRequest, ownRequest + " -> 210m"}},
		{"at least one unit", appWith("requests: {memory: 256Mi}"), hpa("api", "api", cpuTarget, healthy), hreq, 200, 20, answers(is(collect.QueryCPU, apiRow+" 0"), is(collect.QueryCPUByContainer, appRow+" 0")),
			[]string{noRequest, ownRequest + " -> 1m"}},
		{"its use not known, no value", appWith("requests: {memory: 256Mi}"), hpa("api", "api", cpuTarget, healthy), hreq, 200, 20, answers(is(collect.QueryCPUByContainer, "")),
			[]string{noRequest}},
		{"nor of the other one", appWith(""), hpa("api", "api", cpuTarget+","+memTarget, healthy), hreq, 200, 20, answers(is(collect.QueryMemory, "")),
			[]string{"HorizontalPodAutoscaler/api: missingRequests=2 missingCpuRequest=1 missingMemoryRequest=1"}},
	} {
		t.Run(string(tc.check)+" "+tc.name, func(t *testing.T) {
			in := loaded(t, tc.load)
			in.Spec.Readiness.HeadroomPercent = &tc.headroom
			res := reviewed(t, in, workload("api", tc.containers)+pdb("api", "api", fine)+tc.others, tc.series)
			expect(t, "found", only(res, tc.check), tc.want)
			admitted(t, res)
		})
	}
}

// R-QUO and R-HEAD at their bounds. api's autoscaler takes its two pods to
// six at three times the load, eight with the margin: four and six more, of
// 500m each.
func TestQuotas(t *testing.T) {
	scaled := workload("api", limitless) + pdb("api", "api", fine) + hpa("api", "api", cpuTarget, healthy)
	fixed := workload("api", limitless) + pdb("api", "api", fine)
	web := strings.ReplaceAll(workload("api", limitless)+pdb("api", "api", fine), "api,", "web,")
	const blindQuota = "AnswerUnknown kubernetes:shop/ResourceQuota/team: [R-QUO R-HEAD]"
	value := func(name, from, to string) string { return quotaValue + "[" + name + "]: " + from + " -> " + to }
	for _, tc := range []struct {
		name, objects string
		load          int32
		series        []collecttest.Series
		gives, tight  []string
		blind         []string
	}{
		{"the added pods fit to the last thousandth", scaled + quota("", "requests.cpu: 5", "requests.cpu: 2"), 300, answers(), nil, nil, nil},
		{"with the margin, one too many", scaled + quota("", "requests.cpu: 5", "requests.cpu: 2001m"), 300, answers(),
			nil, []string{"ResourceQuota/team: quotaHard=5 quotaUsed=2.001 addedWithMargin=3", value("requests.cpu", "5", "5001m")}, nil},
		{"at the quota without it", scaled + quota("", "cpu: 4", "cpu: 2"), 300, answers(),
			nil, []string{"ResourceQuota/team: quotaHard=4 quotaUsed=2 addedWithMargin=3", value("cpu", "4", "5")}, nil},
		{"one past it", scaled + quota("", "cpu: 4", "cpu: 2001m"), 300, answers(),
			[]string{"ResourceQuota/team: quotaHard=4 quotaUsed=2.001 projectedAdded=2", value("cpu", "4", "5001m")}, nil, nil},
		{"memory, by 256Mi a pod", scaled + quota("", "memory: 1536Mi", "memory: 513Mi"), 300, answers(),
			[]string{"ResourceQuota/team: quotaHard=1610612736 quotaUsed=537919488 projectedAdded=1073741824", value("memory", "1536Mi", "2049Mi")}, nil, nil},
		{"the pods themselves", scaled + quota("", "pods: 5", "pods: 2"), 300, answers(),
			[]string{"ResourceQuota/team: quotaHard=5 quotaUsed=2 projectedAdded=4", value("pods", "5", "8")}, nil, nil},
		{"or their objects", scaled + quota("", "count/pods: 6", "count/pods: 2"), 300, answers(),
			nil, []string{"ResourceQuota/team: quotaHard=6 quotaUsed=2 addedWithMargin=6", value("count/pods", "6", "8")}, nil},
		{"an autoscaler's minimum", strings.Replace(scaled, "maxReplicas: 8", "minReplicas: 5, maxReplicas: 8", 1) + quota("", "pods: 4", "pods: 2"), 100, answers(is(collect.QueryCPU, apiRow+" 0.1")),
			[]string{"ResourceQuota/team: quotaHard=4 quotaUsed=2 projectedAdded=3", value("pods", "4", "6")}, nil, nil},
		{"pods that do not say their limits are refused", scaled + quota("", "limits.cpu: 100", "limits.cpu: 0"), 300, answers(),
			[]string{"ResourceQuota/team: quotaHard=100 quotaUsed=0 refusedPods=4"}, nil, nil},
		// 1.05 cores at 350m a pod are three, one more, and four with the
		// margin; 0.7 are the two that run, and three with it.
		{"one of them", scaled + quota("", "limits.cpu: 100", "limits.cpu: 0"), 150, answers(),
			[]string{"ResourceQuota/team: quotaHard=100 quotaUsed=0 refusedPods=1"}, nil, nil},
		{"one the margin alone adds", scaled + quota("", "limits.cpu: 100", "limits.cpu: 0"), 100, answers(),
			nil, []string{"ResourceQuota/team: quotaHard=100 quotaUsed=0 refusedPods=1"}, nil},
		{"an init container larger than the rest", workload("api", "initContainers: [{name: setup, resources: {requests: {cpu: 2}}}], "+limitless) + pdb("api", "api", fine) + hpa("api", "api", cpuTarget, healthy) +
			quota("", "requests.cpu: 9", "requests.cpu: 2"), 300, answers(),
			[]string{"ResourceQuota/team: quotaHard=9 quotaUsed=2 projectedAdded=8", value("requests.cpu", "9", "14")}, nil, nil},
		// 2.1 cores at 70 % of 800m are four pods, two more, and five with
		// the margin; each takes the 2 cores beside the sidecar's 300m.
		{"beside the sidecar before it", workload("api", "initContainers: [{name: mesh, restartPolicy: Always, resources: {requests: {cpu: 300m, memory: 1Mi}}}, {name: setup, resources: {requests: {cpu: 2}}}], "+limitless) +
			pdb("api", "api", fine) + hpa("api", "api", cpuTarget, healthy) + quota("", "requests.cpu: 6", "requests.cpu: 2"), 300,
			answers(is(collect.QueryCPUByContainer, appRow+" 0.01, "+apiRow+"/mesh 0.01"), is(collect.QueryMemory, appRow+" 1, "+apiRow+"/mesh 1")),
			[]string{"ResourceQuota/team: quotaHard=6 quotaUsed=2 projectedAdded=4.6", value("requests.cpu", "6", "8900m")}, nil, nil},

		// The VPA takes each pod from its 300m to 0.7 plus 15 %, 805m, and
		// with the margin to 0.84 plus 15 %, 966m.
		{"running pods a VPA grows", fixed + vpa("v", "", "", recommended) + quota("", "requests.cpu: 2", "requests.cpu: 1"), 200, answers(),
			[]string{"ResourceQuota/team: quotaHard=2 quotaUsed=1 projectedAdded=1.01", value("requests.cpu", "2", "2332m")}, nil, nil},
		// 701m plus 15 % are 806.15m, so 807m; with the margin 842m, so 969m.
		{"by a margin rounded up", fixed + vpa("v", "", "", recommended) + quota("", "requests.cpu: 2", "requests.cpu: 1"), 200, answers(is(collect.QueryCPU, apiRow+" 0.701")),
			[]string{"ResourceQuota/team: quotaHard=2 quotaUsed=1 projectedAdded=1.014", value("requests.cpu", "2", "2338m")}, nil, nil},
		// Past what the checks count to, no value is known to be enough.
		{"a use past the largest amount: no value", scaled + quota("", "requests.cpu: 1", "requests.cpu: 1e15"), 300, answers(),
			[]string{"ResourceQuota/team: quotaHard=1 quotaUsed=576460752303423.487 projectedAdded=2"}, nil, nil},
		// Today's target holds when it is above the need: 800m, from 500m.
		{"to a target above the need", fixed + vpa("v", "", "", "{containerRecommendations: [{containerName: app, target: {cpu: 800m}}]}") + quota("", "requests.cpu: 1500m", "requests.cpu: 1"), 200,
			answers(is(collect.QueryCPU, apiRow+" 0.1")),
			[]string{"ResourceQuota/team: quotaHard=1.5 quotaUsed=1 projectedAdded=0.6", value("requests.cpu", "1500m", "1600m")}, nil, nil},
		// The others start from the target's 300m.
		{"to its minimum", fixed + vpa("v", "", "{containerName: app, minAllowed: {cpu: 900m}}", recommended) + quota("", "requests.cpu: 2", "requests.cpu: 1"), 200,
			answers(is(collect.QueryCPU, apiRow+" 0.1")),
			[]string{"ResourceQuota/team: quotaHard=2 quotaUsed=1 projectedAdded=1.2", value("requests.cpu", "2", "2200m")}, nil, nil},
		// The range's maximum is the limit too, so the request stops where the
		// limit in proportion, 700 to 500, reaches it: at 500m.
		{"to where a range stops it", fixed + vpa("v", "", "", recommended) + ranged("bounds", "700m") + quota("", "requests.cpu: 1399m", "requests.cpu: 1"), 200, answers(),
			[]string{"ResourceQuota/team: quotaHard=1.399 quotaUsed=1 projectedAdded=0.4", value("requests.cpu", "1399m", "1400m")}, nil, nil},
		{"to a limit it leaves in place", workload("api", appWith("requests: {cpu: 500m}, limits: {cpu: 600m}")) + pdb("api", "api", fine) + vpa("v", "", "{containerName: app, controlledValues: RequestsOnly}", recommended) +
			quota("", "requests.cpu: 1599m", "requests.cpu: 1"), 200, answers(),
			[]string{"ResourceQuota/team: quotaHard=1.599 quotaUsed=1 projectedAdded=0.6", value("requests.cpu", "1599m", "1600m")}, nil, nil},
		// With an autoscaler the margin is on the pods alone: six more, and
		// not four, of 250Mi plus 15 % each, 287.5Mi; the two that run grow
		// to it from the target's 200Mi. 1900Mi in all.
		{"an autoscaled one's memory, by the pods", scaled + vpa("v", "", "{containerName: app, controlledResources: [memory]}", recommended) + quota("", "requests.memory: 2411Mi", "requests.memory: 512Mi"), 300,
			answers(is(collect.QueryMemory, appRow+" 262144000")),
			nil, []string{"ResourceQuota/team: quotaHard=2528116736 quotaUsed=536870912 addedWithMargin=1992294400", value("requests.memory", "2411Mi", "2412Mi")}, nil},
		// 0.8 cores are two pods, and three with the margin: the third one is
		// made at 0.48 plus 15 %.
		{"not under Initial", fixed + vpa("v", "Initial", "", recommended) + quota("", "requests.cpu: 1", "requests.cpu: 1"), 200, answers(is(collect.QueryCPU, apiRow+" 0.4")),
			nil, []string{"ResourceQuota/team: quotaHard=1 quotaUsed=1 addedWithMargin=0.552", value("requests.cpu", "1", "1552m")}, nil},

		{"one that counts some pods only, reached", scaled + quota("scopes: [NotTerminating]", "pods: 5", "pods: 2"), 300, answers(), nil, nil, []string{blindQuota}},
		{"by a selector", scaled + quota("scopeSelector: {matchExpressions: []}", "pods: 5", "pods: 2"), 300, answers(), nil, nil, []string{blindQuota}},
		{"and not reached", scaled + quota("scopes: [NotTerminating]", "pods: 8", "pods: 2"), 300, answers(), nil, nil, nil},
		{"something a pod takes and nothing here reads", scaled + quota("", "requests.nvidia.com/gpu: 4", "requests.nvidia.com/gpu: 4"), 300, answers(), nil, nil, []string{blindQuota}},
		{"with no pod added", scaled + quota("", "requests.storage: 4", "requests.storage: 4"), 100, answers(is(collect.QueryCPU, apiRow+" 0.1")), nil, nil, nil},
		{"something no pod takes", scaled + quota("", "count/configmaps: 4", "count/configmaps: 4"), 300, answers(), nil, nil, nil},
		{"a workload not counted: no value", scaled + web + quota("", "pods: 5", "pods: 2"), 300, answers(),
			[]string{"ResourceQuota/team: quotaHard=5 quotaUsed=2 projectedAdded=4"}, nil, []string{"NoBaselineData Deployment/web: " + projected}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, tc.load), tc.objects, tc.series)
			expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), tc.gives)
			expect(t, "R-HEAD", only(res, v1alpha1.CheckQuotaHeadroom), tc.tight)
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
			admitted(t, res)
		})
	}
}

// A larger quota does not admit a pod that does not state what it counts:
// web's two more pods pass the quota, and the one api's margin adds, which
// states no limit, would be refused under any value.
func TestNoQuotaForUnstated(t *testing.T) {
	objects := workload("api", limitless) + pdb("api", "api", fine) + hpa("api", "api", cpuTarget, healthy) +
		workload("web", limited) + pdb("web", "web", fine) + hpa("web", "web", cpuTarget, healthy) + quota("", "limits.cpu: 3", "limits.cpu: 2")
	res := reviewed(t, loaded(t, 100), objects, answers(is(collect.QueryCPU, apiRow+" 0.7, Deployment/web 1.4"), is(collect.QueryReplicas, apiRow+" 2, Deployment/web 2"),
		is(collect.QueryThrottled, appRow+" 0, Deployment/web/app 0"), is(collect.QueryAtMaximum, "api 0, web 0"),
		is(collect.QueryCPUByContainer, appRow+" 0.01, Deployment/web/app 0.01"), is(collect.QueryMemory, appRow+" 1, Deployment/web/app 1")))
	expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), []string{"ResourceQuota/team: quotaHard=3 quotaUsed=2 projectedAdded=2"})
}

// What the checks on a container cannot tell is a blind spot that names
// them, never a silence.
func TestNeedsBlind(t *testing.T) {
	fixed := workload("api", limitless) + pdb("api", "api", fine)
	leveled := workload("api", "resources: {requests: {cpu: 2}}, "+limitless) + pdb("api", "api", fine)
	two := workload("api", "containers: [{name: app, resources: {requests: {cpu: 1}}}, {name: proxy, resources: {requests: {cpu: 1}}}]") + pdb("api", "api", fine)
	for _, tc := range []struct {
		name, objects string
		series        []collecttest.Series
		blind         []string
	}{
		{"no CPU of its container", fixed, answers(is(collect.QueryCPUByContainer, "")), []string{"NoBaselineData Deployment/api: " + projected}},
		{"no memory", fixed, answers(is(collect.QueryMemory, "")), []string{"NoBaselineData Deployment/api: " + boxed}},
		// The total lacks proxy's use too: no check on the need holds.
		{"of one container of two", two, answers(is(collect.QueryMemory, appRow+" 1, "+apiRow+"/proxy 1")), []string{"NoBaselineData Deployment/api: " + projected}},
		{"a VPA on a pod with resources of its own", leveled + vpa("v", "", "", recommended), answers(), []string{"AnswerUnknown Deployment/api: " + boxed}},
		{"one that moves nothing there", leveled + vpa("v", "Off", "", recommended), answers(), nil},
		// 0.7 plus 15 % and the limit twice that: 1610m a pod.
		{"a pod's maximum that lowers a VPA's requests", workload("api", limited) + pdb("api", "api", fine) + vpa("v", "", "", recommended) + limits("{type: Pod, max: {cpu: 1609m}}"), answers(),
			[]string{"AnswerUnknown Deployment/api: " + boxed}},
		{"and one that does not", workload("api", limited) + pdb("api", "api", fine) + vpa("v", "", "", recommended) + limits("{type: Pod, max: {cpu: 1610m}}"), answers(), nil},
		{"nor one with no VPA to lower", workload("api", limited) + pdb("api", "api", fine) + limits("{type: Pod, max: {cpu: 900m}}"), answers(), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 200), tc.objects, tc.series)
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
			// How many pods it needs is known without them.
			for _, c := range res.Changes {
				if len(tc.blind) > 0 && c.Kind != v1alpha1.ChangeRaiseReplicas {
					t.Errorf("a change without a known need: %+v", c)
				}
			}
		})
	}
}

// A fixed workload whose baseline ran more pods than will share the peak: how
// much memory each then needs is not known. Nothing is taken as enough, no
// value is proposed and the floor has no line; what gives at the least still
// gives. Up to what a Deployment's rolling update runs for a moment, the pods
// are as many; a StatefulSet's runs no extra pod (spec 19 §5).
func TestFewerPodsThanTheBaseline(t *testing.T) {
	const (
		boundMemory = "requests: {cpu: 500m, memory: 256Mi}, limits: {memory: 512Mi}"
		memoryBlind = "NoBaselineData Deployment/api: [R-QUO R-HEAD R-LIM U-LIM V-MAX]"
		line        = "winter-sales Deployment/api 1 300m 300m app=300Mi"
	)
	// The audit's own: 200 MiB a pod, 150 % of the load.
	series := func(pods string) []collecttest.Series {
		return placed("3", is(collect.QueryCPU, apiRow+" 0.2"), is(collect.QueryMemory, appRow+" 209715200"), is(collect.QueryReplicas, apiRow+" "+pods))
	}
	untold := func(throttled string) []collecttest.Series {
		return placed("3", is(collect.QueryCPU, apiRow+" 0.2"), is(collect.QueryMemory, appRow+" 209715200"), is(collect.QueryReplicas, ""), is(collect.QueryThrottled, appRow+" "+throttled))
	}
	ready := func(t *testing.T, objects string, in []collecttest.Series) collect.Result {
		t.Helper()
		res := reviewed(t, loaded(t, 150), objects, in)
		admitted(t, res)
		return res
	}
	fixed := workload("api", appWith(boundMemory)) + pdb("api", "api", fine)
	today := func(pods string) string { return strings.ReplaceAll(fixed, "replicas: 2", "replicas: "+pods) }
	stateful := func(text string) string { return strings.ReplaceAll(text, "Deployment", "StatefulSet") }
	statefulSeries := func(pods string) []collecttest.Series {
		out := series(pods)
		for _, s := range out {
			for i, row := range s.Rows {
				s.Rows[i] = stateful(row)
			}
		}
		return out
	}
	for _, tc := range []struct {
		name, objects string
		series        []collecttest.Series
		blind, floor  []string
		ulim          []string
		verdict       string
	}{
		{"as many", fixed, series("2"), nil, []string{line}, nil, isReady},
		{"fewer at the baseline", fixed, series("1"), nil, []string{line}, nil, isReady},
		{"two, and three in an update", fixed, series("3"), nil, []string{line}, nil, isReady},
		{"two, and four then", fixed, series("4"), []string{memoryBlind}, []string{noLine}, nil, isUnknown},
		{"one, and two in an update", today("1"), series("2"), nil, []string{line}, nil, isReady},
		{"one, and three then", today("1"), series("3"), []string{memoryBlind}, []string{noLine}, nil, isUnknown},
		{"six, and eight in an update", today("6"), series("8"), nil, []string{line}, nil, isReady},
		{"six, and nine then", today("6"), series("9"), []string{memoryBlind}, []string{noLine}, nil, isUnknown},
		{"a StatefulSet of two, and three then", stateful(fixed), statefulSeries("3"), []string{stateful(memoryBlind)}, []string{stateful(noLine)}, nil, isUnknown},
		{"a StatefulSet of two, as many", stateful(fixed), statefulSeries("2"), nil, []string{stateful(line)}, nil, isReady},
		{"six at the baseline", fixed, series("6"), []string{memoryBlind}, []string{noLine}, nil, isUnknown},
		{"which gives at the least", workload("api", appWith("requests: {cpu: 500m}, limits: {memory: 300Mi}")) + pdb("api", "api", fine), series("6"),
			[]string{memoryBlind}, []string{noLine}, []string{"Deployment/api: projectedMemory=314572800 memoryLimit=314572800"}, isNotReady},
		{"against the pod's own limit", workload("api", "resources: {limits: {memory: 300Mi}}, "+appWith("requests: {cpu: 500m}")) + pdb("api", "api", fine), series("6"),
			[]string{memoryBlind}, []string{noLine}, []string{"Deployment/api: projectedMemory=314572800 memoryLimit=314572800"}, isNotReady},
		{"none today, one needed, two in an update", today("0"), series("2"), nil, []string{line}, nil, isAtRisk},
		{"none today, one needed, three then", today("0"), series("3"), []string{memoryBlind}, []string{noLine}, nil, isUnknown},
		{"no count in the answer", fixed, untold("0"), []string{uncounted, "NoSeries Deployment/api: " + projected}, []string{noLine}, nil, isUnknown},
		{"no count, on a baseline held back", fixed, untold("0.6"), []string{"NoSeries Deployment/api: [R-QUO R-HEAD R-LIM U-LIM V-MAX]"}, []string{noLine}, nil, isUnknown},
		{"an autoscaler adds pods", fixed + hpa("api", "api", cpuTarget, healthy), series("6"), nil, []string{"winter-sales Deployment/api - 429m 54m app=200Mi"}, nil, isReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := ready(t, tc.objects, tc.series)
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
			expect(t, "floor", floor(res), tc.floor)
			expect(t, "U-LIM", only(res, v1alpha1.CheckLimitUse), tc.ulim)
			if v := string(res.Verdicts[0].Verdict); v != tc.verdict {
				t.Errorf("verdict %s, want %s", v, tc.verdict)
			}
		})
	}

	// A VPA's own bound and the quota it weighs on are judged on the least.
	moved := workload("api", appWith("requests: {cpu: 500m, memory: 256Mi}")) + pdb("api", "api", fine) +
		vpa("v", "", "{containerName: app, maxAllowed: {memory: 280Mi}}", "{containerRecommendations: [{containerName: app, target: {cpu: 300m, memory: 260Mi}}]}") +
		quota("", "requests.memory: 513Mi", "requests.memory: 512Mi")
	most, added := "VerticalPodAutoscaler/v: projectedMemory=314572800 maxAllowed=293601280", "ResourceQuota/team: quotaHard=537919488 quotaUsed=536870912 projectedAdded=50331648"
	res := ready(t, moved, series("2"))
	expect(t, "V-MAX", only(res, v1alpha1.CheckVPAMax), []string{most, vpaBound + "memory: 280Mi -> 360Mi"})
	expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), []string{added, quotaValue + "[requests.memory]: 513Mi -> 560Mi"})
	res = ready(t, moved, series("6"))
	expect(t, "V-MAX", only(res, v1alpha1.CheckVPAMax), []string{most})
	expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), []string{added})

	// The limit a VPA keeps in proportion gives too, without its maximum.
	followed := workload("api", appWith("requests: {cpu: 500m, memory: 256Mi}, limits: {memory: 256Mi}")) + pdb("api", "api", fine) +
		vpa("v", "", "{containerName: app, maxAllowed: {memory: 280Mi}}", "{containerRecommendations: [{containerName: app, target: {cpu: 300m, memory: 260Mi}}]}")
	over := "Deployment/api: projectedMemory=314572800 memoryLimit=293601280 verticalPodAutoscaler=v"
	expect(t, "U-LIM", only(ready(t, followed, series("2")), v1alpha1.CheckLimitUse), []string{over, vpaBound + "memory: 280Mi -> 360Mi"})
	expect(t, "U-LIM", only(ready(t, followed, series("6")), v1alpha1.CheckLimitUse), []string{over})
}

// A baseline that does not hold the whole use shows what gives, and no
// value: one read from it would be too low.
func TestNoValueFromAPart(t *testing.T) {
	gone := during(is(collect.QueryCPU, ""), "2026-12-24T19:30:00Z", "2026-12-24T22:00:00Z")
	objects := workload("api", limitless) + pdb("api", "api", fine) + hpa("api", "api", cpuTarget, healthy)
	res := reviewed(t, loaded(t, 300), objects, answers(gone, is(collect.QueryCPU, apiRow+" 1")))
	expect(t, "H-MAX", only(res, v1alpha1.CheckHPAMax), []string{"HorizontalPodAutoscaler/api: projectedPods=9 maxReplicas=8"})
	expect(t, "floor", floor(res), []string{noLine})

	res = reviewed(t, loaded(t, 300), objects, answers(is(collect.QueryCPU, apiRow+" 1")))
	expect(t, "H-MAX", only(res, v1alpha1.CheckHPAMax), []string{"HorizontalPodAutoscaler/api: projectedPods=9 maxReplicas=8", "RaiseHPAMax HorizontalPodAutoscaler/api spec.maxReplicas: 8 -> 11"})
}

// Two containers under one policy raise one field: the change closes both,
// so it takes the higher value. Its window starts with the preparation.
func TestOneFieldRaisedOnce(t *testing.T) {
	objects := workload("api", "containers: [{name: app, resources: {requests: {cpu: 100m}}}, {name: proxy, resources: {requests: {cpu: 100m}}}]") + pdb("api", "api", fine) +
		vpa("v", "", "{containerName: '*', maxAllowed: {cpu: 200m}}", "{containerRecommendations: [{containerName: app, target: {cpu: 100m}}, {containerName: proxy, target: {cpu: 100m}}]}")
	// 0.9 cores a pod, a third for app and two for proxy.
	res := reviewed(t, loaded(t, 200), objects, answers(is(collect.QueryCPU, apiRow+" 0.9"),
		is(collect.QueryCPUByContainer, appRow+" 0.01, "+apiRow+"/proxy 0.02"), is(collect.QueryMemory, appRow+" 1, "+apiRow+"/proxy 1")))
	expect(t, "V-MAX", only(res, v1alpha1.CheckVPAMax), []string{"VerticalPodAutoscaler/v: projectedCpu=0.3 maxAllowed=0.2 projectedCpu=0.6 maxAllowed=0.2",
		"RaiseVPAMax VerticalPodAutoscaler/v spec.resourcePolicy.containerPolicies[*].maxAllowed.cpu: 200m -> 720m"})
	if w := res.Changes[0].Window; w == nil || !w.From.Equal(new(at("2027-01-07T06:00:00Z"))) || !w.To.Equal(new(at("2027-01-07T22:00:00Z"))) {
		t.Errorf("window = %+v", w)
	}
}

// A finding with one bound that has no value has no change: the other's
// would not close it. The VPA in Initial sizes app, and leaves proxy alone.
func TestNoChangeOfAPart(t *testing.T) {
	objects := workload("api", "containers: [{name: app, resources: {requests: {cpu: 100m}}}, {name: proxy, resources: {requests: {cpu: 100m}}}]") + pdb("api", "api", fine) +
		vpa("v", "Initial", "{containerName: proxy, mode: 'Off'}", recommended)
	res := reviewed(t, loaded(t, 200), objects, answers(is(collect.QueryCPU, apiRow+" 0.9"),
		is(collect.QueryCPUByContainer, appRow+" 0.01, "+apiRow+"/proxy 0.02"), is(collect.QueryMemory, appRow+" 1, "+apiRow+"/proxy 1")))
	expect(t, "U-REQ", only(res, v1alpha1.CheckRequestUse), []string{"Deployment/api: projectedCpu=0.3 cpuRequest=0.1 projectedCpu=0.6 cpuRequest=0.1"})
}

// What was not read leaves no floor line and no quota's value: each could be
// under the need.
func TestNoLineUnread(t *testing.T) {
	const vpaKind, vpas = "VerticalPodAutoscaler", "autoscaling.k8s.io/v1"
	objects := workload("api", limitless) + pdb("api", "api", fine) + hpa("api", "api", cpuTarget, healthy) + quota("", "requests.cpu: 1", "requests.cpu: 1")
	over := []string{"ResourceQuota/team: quotaHard=1 quotaUsed=1 projectedAdded=2", quotaValue + "[requests.cpu]: 1 -> 4"}
	for _, tc := range []struct {
		name, others string
		failing      []collecttest.Answer
		floor, gives []string
	}{
		{"every kind read", "", nil, []string{scaledLine}, over},
		{"the VPAs", "", []collecttest.Answer{fail(list, vpas, vpaKind, "", timeout)}, []string{noLine}, over[:1]},
		{"one autoscaler, of some other workload", hpa("odd", "api", cpuTarget, healthy), []collecttest.Answer{fail(get, scaling, hpaKind, "odd", timeout)}, []string{noLine}, over[:1]},
		{"the limit ranges", "", []collecttest.Answer{fail(list, "v1", rangeK, "", timeout)}, []string{scaledLine}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 300), objects+tc.others, answers(), tc.failing...)
			expect(t, "floor", floor(res), tc.floor)
			expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), tc.gives)
		})
	}
}

// Past twenty facts a finding counts the bounds it passes and shows the
// worst, and its changes raise them all.
func TestManyBounds(t *testing.T) {
	const many = 11
	boxes, cpus, mems := make([]string, 0, many), make([]string, 0, many), make([]string, 0, many)
	for i := range many {
		boxes = append(boxes, fmt.Sprintf("{name: c%02d, resources: {requests: {cpu: 10m}}}", i))
		cpus = append(cpus, fmt.Sprintf("%s/c%02d 0.01", apiRow, i))
		mems = append(mems, fmt.Sprintf("%s/c%02d 1", apiRow, i))
	}
	res := reviewed(t, loaded(t, 200), workload("api", "containers: ["+strings.Join(boxes, ", ")+"]")+pdb("api", "api", fine),
		answers(is(collect.QueryCPU, apiRow+" 1.1"), is(collect.QueryCPUByContainer, strings.Join(cpus, ", ")), is(collect.QueryMemory, strings.Join(mems, ", "))))
	got := only(res, v1alpha1.CheckRequestUse)
	if len(got) != 12 || !strings.HasPrefix(got[0], "Deployment/api: boundsPassed=11 projectedCpu=0.1 cpuRequest=0.01") || strings.Count(got[0], "projectedCpu") != 9 {
		t.Errorf("U-REQ = %d lines, %v", len(got), got)
	}
}

// An autoscaler that names its workload at another version of apps scales
// it all the same: how is not known, and no check on its need is run.
func TestOtherVersionProjects(t *testing.T) {
	other := strings.Replace(hpa("api", "api", cpuTarget, healthy), "apiVersion: apps/v1", "apiVersion: apps/v1beta1", 1)
	res := reviewed(t, loaded(t, 2000), workload("api", limitless)+other, answers())
	expect(t, "findings, at today's pods", findings(res), []string{noPDB})
	expect(t, "blind spots", unmeasured(t, res), []string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/api: [H-MAX H-HEAD H-REQ H-ACT H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE U-REQ U-LIM V-MAX V-HPA]",
		"AnswerUnknown Deployment/api: " + projected})
	expect(t, "floor", floor(res), []string{noLine})
}

// floor writes each line as "peak workload pods total per-pod
// container=memory…", then each gap as "peak workload reason".
func floor(res collect.Result) []string {
	out := make([]string, 0, len(res.Floor)+len(res.FloorIncomplete))
	name := func(w v1alpha1.WorkloadRef) string { return string(w.Kind) + "/" + w.Name }
	for _, l := range res.Floor {
		pods := "-"
		if l.MinPods != nil {
			pods = fmt.Sprint(*l.MinPods)
		}
		line := fmt.Sprintf("%s %s %s %s %s", l.Peak, name(l.Workload), pods, l.CPURequests.String(), l.CPURequestPerPodMin.String())
		for _, c := range l.Containers {
			line += " " + c.Name + "=" + c.Memory.String()
		}
		out = append(out, line)
	}
	for _, g := range res.FloorIncomplete {
		on := "*"
		if g.Workload != nil {
			on = name(*g.Workload)
		}
		out = append(out, fmt.Sprintf("%s %s %s", g.Peak, on, g.Reason))
	}
	return out
}

// The floor of spec 19 §6.3: the need without the margin, or the reason
// why it has no line.
func TestFloor(t *testing.T) {
	fixed := workload("api", limitless) + pdb("api", "api", fine)
	target := func(typ string) string {
		return "{type: Resource, resource: {name: cpu, target: {type: " + typ + "}}}"
	}
	boxes := func(n int) (string, []collecttest.Series) {
		list, cpus, mems := make([]string, 0, n), make([]string, 0, n), make([]string, 0, n)
		for i := range n {
			list = append(list, fmt.Sprintf("{name: c%02d, resources: {requests: {cpu: 1}}}", i))
			cpus, mems = append(cpus, fmt.Sprintf("%s/c%02d 0.01", apiRow, i)), append(mems, fmt.Sprintf("%s/c%02d 1", apiRow, i))
		}
		return workload("api", "containers: ["+strings.Join(list, ", ")+"]"), answers(is(collect.QueryCPUByContainer, strings.Join(cpus, ", ")), is(collect.QueryMemory, strings.Join(mems, ", ")))
	}
	sixteen, of16 := boxes(16)
	seventeen, of17 := boxes(17)
	const by = "winter-sales Deployment/api ProjectionByReplicas"
	for _, tc := range []struct {
		name, objects string
		series        []collecttest.Series
		want          []string
	}{
		// 2.1 cores over 500m are 5 pods; 100Mi times the load.
		{"fixed", fixed, answers(), []string{fixedLine}},
		// 2.1 cores at 70 % are 3, over 8 pods 375m; memory as measured.
		{"autoscaled", fixed + hpa("api", "api", cpuTarget, healthy), answers(), []string{scaledLine}},
		{"beside a memory target", fixed + hpa("api", "api", cpuTarget+","+memTarget, healthy), answers(), []string{scaledLine}},
		{"two autoscalers: the larger need of each", fixed + hpa("api", "api", cpuTarget, healthy) + hpa("low", "api", strings.Replace(cpuTarget, "70", "35", 1), healthy),
			answers(is(collect.QueryAtMaximum, "api 0, low 0")), []string{"winter-sales Deployment/api - 6 750m app=100Mi"}},
		{"fixed, its CPU moved by a VPA", fixed + vpa("v", "", "", recommended), answers(), []string{"winter-sales Deployment/api 2 2100m 1050m app=300Mi"}},
		{"a VPA on memory beside the autoscaler", fixed + hpa("api", "api", cpuTarget, healthy) + vpa("v", "", "{containerName: app, controlledResources: [memory]}", recommended), answers(),
			[]string{scaledLine}},
		{"a VPA on the autoscaler's CPU", fixed + hpa("api", "api", cpuTarget, healthy) + vpa("v", "", "", recommended), answers(), []string{by}},
		{"an average value", fixed + hpa("api", "api", target("AverageValue"), healthy), answers(), []string{by}},
		{"memory alone", fixed + hpa("api", "api", memTarget, healthy), answers(), []string{by}},
		{"no CPU request", workload("api", bare) + pdb("api", "api", fine), answers(), []string{by}},
		{"a baseline that used nothing: one pod", fixed, answers(is(collect.QueryCPU, apiRow+" 0"), is(collect.QueryCPUByContainer, appRow+" 0")), []string{"winter-sales Deployment/api 1 0 0 app=300Mi"}},
		{"two VPAs", fixed + vpa("a", "", "", recommended) + vpa("b", "", "", recommended), answers(), []string{noLine}},
		{"no baseline", fixed, answers(is(collect.QueryCPU, "")), []string{noLine}},
		{"no memory", fixed, answers(is(collect.QueryMemory, "")), []string{noLine}},
		{"no CPU of a container", fixed, answers(is(collect.QueryCPUByContainer, "")), []string{noLine}},
		{"no answer on the containers' CPU", fixed, answers(collecttest.Series{Query: collect.QueryCPUByContainer, Namespace: shop, Fail: timeout}), []string{noLine}},
		{"an autoscaler that cannot scale", fixed + hpa("api", "api", cpuTarget, strings.Replace(healthy, "'True'", "'False'", 1)), answers(), []string{noLine}},
		{"one that computes nothing", fixed + hpa("api", "api", cpuTarget, "[{type: AbleToScale, status: 'True'}, {type: ScalingActive, status: 'False'}]"), answers(), []string{noLine}},
		{"one that does not say", fixed + hpa("api", "api", cpuTarget, "[{type: AbleToScale, status: Unknown}]"), answers(), []string{scaledLine}},
		// A pod of theirs asks for 16 cores: one carries the 2.1.
		{"sixteen containers", sixteen, of16, []string{"winter-sales Deployment/api 1 2100m 2100m" + func() (s string) {
			for i := range 16 {
				s += fmt.Sprintf(" c%02d=3", i)
			}
			return s
		}()}},
		{"seventeen", seventeen, of17, []string{"winter-sales Deployment/api FloorTooLarge"}},
		{"no workload: nothing is known to need nothing", "", nil, []string{"winter-sales * ProjectionBlind"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 300), tc.objects, tc.series)
			expect(t, "floor", floor(res), tc.want)
			admitted(t, res)
		})
	}
}
