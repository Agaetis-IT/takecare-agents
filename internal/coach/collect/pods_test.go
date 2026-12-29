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
	appQuota      = "ResourceQuota/team: "
	unknownQuotas = "AnswerUnknown Deployment/api: [R-QUO R-HEAD]"
	unknownBoxes  = "AnswerUnknown Deployment/api: [R-QUO R-HEAD R-LIM U-REQ U-LIM V-MAX]"
)

// beside is a Deployment of the containers app and proxy, with their
// resources.
func beside(app, proxy string) string {
	return "containers: [{name: app, resources: {" + app + "}}, {name: proxy, resources: {" + proxy + "}}]"
}

// both are the answers for app and proxy, each with half of a use of CPU.
func both(cpu string) []collecttest.Series {
	return answers(is(collect.QueryCPU, apiRow+" "+cpu), is(collect.QueryCPUByContainer, appRow+" 0.01, "+apiRow+"/proxy 0.01"),
		is(collect.QueryMemory, appRow+" 1, "+apiRow+"/proxy 1"), is(collect.QueryThrottled, appRow+" 0, "+apiRow+"/proxy 0"))
}

// scale is an autoscaler of api with this maximum.
func scale(most int) string {
	return strings.Replace(hpa("api", "api", cpuTarget, healthy), "maxReplicas: 8", fmt.Sprintf("maxReplicas: %d", most), 1)
}

// sized is api with this many replicas in its spec and in its status.
func sized(spec, status int, pod string) string {
	return strings.NewReplacer("  replicas: 2", fmt.Sprintf("  replicas: %d", spec), "{replicas: 2}", fmt.Sprintf("{replicas: %d}", status)).Replace(workload("api", pod)) + pdb("api", "api", fine)
}

// The total of the workload's CPU sums its containers' series: one missing
// is missing from it too. proxy's core is not in the answers, and a
// projection without it, 3 cores instead of 6, is no value to protect or
// to propose.
func TestContainerWithoutCPU(t *testing.T) {
	const half = "requests: {cpu: 500m}"
	fixed := workload("api", beside(half, half)) + pdb("api", "api", fine)
	series := answers(is(collect.QueryCPU, apiRow+" 1"), is(collect.QueryCPUByContainer, appRow+" 0.5"), is(collect.QueryMemory, appRow+" 1, "+apiRow+"/proxy 1"))
	for name, objects := range map[string]string{"fixed": fixed, "autoscaled": fixed + scale(8)} {
		t.Run(name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 300), objects, series)
			expect(t, "floor", floor(res), []string{noLine})
			expect(t, "blind spots", unmeasured(t, res), []string{"NoBaselineData Deployment/api: " + projected})
			if len(res.Changes) > 0 {
				t.Errorf("a value from a part of the use: %+v", res.Changes)
			}
		})
	}

	// Without the query, nothing says whether the total lacks one: proxy's
	// core is not in it here either.
	unread := collecttest.Series{Query: collect.QueryCPUByContainer, Namespace: shop, Fail: timeout}
	res := reviewed(t, loaded(t, 300), fixed, answers(is(collect.QueryCPU, apiRow+" 1"), unread, is(collect.QueryMemory, appRow+" 1, "+apiRow+"/proxy 1")))
	expect(t, "floor without the query", floor(res), []string{noLine})
	expect(t, "blind spots without the query", unmeasured(t, res), []string{"AnswerCut prometheus:shop/Q-CPUC: " + projected})
	if len(res.Changes) > 0 {
		t.Errorf("a value without the query: %+v", res.Changes)
	}
}

// Without the LimitRanges, a container that says no limit may have a
// default one, which its request must not pass: no value is proposed.
func TestRequestUnderAnUnreadLimitRange(t *testing.T) {
	const raise = ownRequest + "100m -> 840m"
	unread := fail(list, "v1", rangeK, "", timeout)
	for _, tc := range []struct {
		name, resources string
		others          []collecttest.Answer
		want            []string
	}{
		{"read, and none", "requests: {cpu: 100m}", nil, []string{raise}},
		{"not read", "requests: {cpu: 100m}", []collecttest.Answer{unread}, nil},
		{"not read, a limit of its own", "requests: {cpu: 100m}, limits: {cpu: 2}", []collecttest.Answer{unread}, []string{raise}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 200), workload("api", appWith(tc.resources))+pdb("api", "api", fine), answers(), tc.others...)
			expect(t, "U-REQ", only(res, v1alpha1.CheckRequestUse), append([]string{"Deployment/api: projectedCpu=0.7 cpuRequest=0.1"}, tc.want...))
		})
	}
}

// The request and the limit of a finding are said to come from the field
// that has them.
func TestWhereARequestIsWritten(t *testing.T) {
	const (
		app = "spec.template.spec.containers[app].resources."
		pod = "spec.template.spec.resources."
		// Of a core.
		tenth, fifth = "0.1", "0.2"
	)
	other := strings.Replace(limits("{type: Container, defaultRequest: {cpu: 200m}, default: {cpu: 600m}}"), "name: bounds", "name: wide", 1)
	for _, tc := range []struct {
		name, objects string
		check         v1alpha1.PeakCheck
		value, want   string
	}{
		{"its request", appWith("requests: {cpu: 100m}"), v1alpha1.CheckRequestUse, tenth, app + "requests.cpu"},
		{"none", appWith(""), v1alpha1.CheckRequestUse, "0", app + "requests.cpu"},
		{"its limit", appWith("limits: {cpu: 200m}"), v1alpha1.CheckRequestUse, fifth, app + "limits.cpu"},
		{"the pod's own", "resources: {requests: {cpu: 300m}}, " + appWith("requests: {cpu: 100m}"), v1alpha1.CheckRequestUse, "0.3", pod + "requests.cpu"},
		{"the pod's limit", "resources: {limits: {cpu: 400m}}, " + appWith(""), v1alpha1.CheckRequestUse, "0.4", pod + "limits.cpu"},
		{"its containers', in a pod with a limit alone", "resources: {limits: {cpu: 2}}, " + appWith("requests: {cpu: 100m}"), v1alpha1.CheckRequestUse, tenth,
			"spec.template.spec.containers[*].resources.requests.cpu"},
		{"a LimitRange's request", limits("{type: Container, defaultRequest: {cpu: 100m}}"), v1alpha1.CheckRequestUse, tenth, "LimitRange/bounds: spec.limits[Container].defaultRequest.cpu"},
		{"the smallest of several", limits("{type: Container, defaultRequest: {cpu: 300m}, default: {cpu: 900m}}") + other, v1alpha1.CheckRequestUse, fifth,
			"LimitRange/wide: spec.limits[Container].defaultRequest.cpu"},
		{"its limit for a request", limits("{type: Container, default: {cpu: 200m}}"), v1alpha1.CheckRequestUse, fifth, "LimitRange/bounds: spec.limits[Container].default.cpu"},
		{"its maximum", limits("{type: Container, max: {cpu: 200m}}"), v1alpha1.CheckRequestUse, fifth, "LimitRange/bounds: spec.limits[Container].max.cpu"},
		{"its minimum", limits("{type: Container, min: {cpu: 100m}}"), v1alpha1.CheckRequestUse, tenth, "LimitRange/bounds: spec.limits[Container].min.cpu"},
		{"a limit", appWith("limits: {cpu: 200m}"), v1alpha1.CheckLimitUse, fifth, app + "limits.cpu"},
		{"a LimitRange's limit", limits("{type: Container, defaultRequest: {cpu: 100m}, default: {cpu: 300m}}"), v1alpha1.CheckLimitUse, "0.3", "LimitRange/bounds: spec.limits[Container].default.cpu"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, more := tc.objects, ""
			if strings.HasPrefix(spec, "---") {
				spec, more = appWith(""), spec
			}
			res := reviewed(t, loaded(t, 200), workload("api", spec)+pdb("api", "api", fine)+more, answers())
			i := slices.IndexFunc(res.Findings, func(f v1alpha1.PeakFinding) bool { return f.Check == tc.check })
			if i < 0 {
				t.Fatalf("no %s in %v", tc.check, findings(res))
			}
			if got := res.Findings[i].Facts[1]; got.Value != tc.value || got.From != tc.want {
				t.Errorf("%s = %s from %s, want %s from %s", got.Name, got.Value, got.From, tc.value, tc.want)
			}
		})
	}
}

// A request is raised past a limit only with the change that raises that
// one: a request over its limit is one the API server refuses.
func TestRequestWithinLimit(t *testing.T) {
	const (
		ureq  = v1alpha1.CheckRequestUse
		app   = "RaiseRequest Deployment/api spec.template.spec.containers[app].resources.requests.cpu: "
		proxy = "RaiseRequest Deployment/api spec.template.spec.containers[proxy].resources.requests.cpu: "
	)
	for _, tc := range []struct {
		name, objects string
		series        []collecttest.Series
		want          []string
	}{
		// 0.6 cores each. U-LIM gives on proxy too, whose limit the VPA sets:
		// it proposes nothing, for app neither.
		{"the other limit has no value", workload("api", beside("requests: {cpu: 100m}, limits: {cpu: 500m}", "requests: {cpu: 500m}, limits: {cpu: 500m}")) +
			vpa("v", "Initial", "{containerName: app, mode: 'Off'}", "{containerRecommendations: [{containerName: proxy, target: {cpu: 500m}}]}"), both("1.2"),
			[]string{"Deployment/api: projectedCpu=0.6 cpuRequest=0.1", app + "100m -> 500m"}},
		// 0.9 cores each: 500m is too far under them to close the finding.
		{"nor a request that closes nothing", workload("api", beside("requests: {cpu: 100m}, limits: {cpu: 500m}", "requests: {cpu: 700m}, limits: {cpu: 700m}")) +
			vpa("v", "Initial", "{containerName: app, mode: 'Off'}", "{containerRecommendations: [{containerName: proxy, target: {cpu: 700m}}]}"), both("1.8"),
			[]string{"Deployment/api: projectedCpu=0.9 cpuRequest=0.1"}},
		// 1.2 cores. The container's limit has no value, in a pod that has
		// resources of its own; nor has the pod's then.
		{"the pod's own", workload("api", "resources: {requests: {cpu: 800m}, limits: {cpu: 1}}, "+appWith("limits: {cpu: 1}")), answers(is(collect.QueryCPU, apiRow+" 1.21")),
			[]string{"Deployment/api: projectedCpu=1.21 cpuRequest=0.8", "RaiseRequest " + podValue + "requests.cpu: 800m -> 1"}},
		// app's limit is raised, with its request; a LimitRange that would
		// refuse the value is R-LIM's.
		{"both raised, together", workload("api", beside("requests: {cpu: 100m}, limits: {cpu: 200m}", "requests: {cpu: 100m}, limits: {cpu: 200m}")), both("0.6"),
			[]string{"Deployment/api: projectedCpu=0.3 cpuRequest=0.1 projectedCpu=0.3 cpuRequest=0.1",
				"RaiseLimit Deployment/api spec.template.spec.containers[app].resources.limits.cpu: 200m -> 360m",
				"RaiseLimit Deployment/api spec.template.spec.containers[proxy].resources.limits.cpu: 200m -> 360m",
				app + "100m -> 360m", proxy + "100m -> 360m"}},
		// proxy's limit, which the VPA sets, stops at the range's 250m under
		// its need: U-LIM has no value, and app's request stays at its limit.
		{"a VPA under a range", workload("api", beside("requests: {cpu: 100m}, limits: {cpu: 200m}", "requests: {cpu: 100m}, limits: {cpu: 200m}")) + ranged("bounds", "250m") +
			vpa("v", "", "{containerName: app, mode: 'Off'}", "{containerRecommendations: [{containerName: proxy, target: {cpu: 100m}}]}"), both("0.6"),
			[]string{"Deployment/api: projectedCpu=0.3 cpuRequest=0.1", app + "100m -> 200m"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 200), tc.objects+pdb("api", "api", fine), tc.series)
			expect(t, "U-REQ", only(res, ureq), tc.want)
			admitted(t, res)
		})
	}
}

// The changes of a finding are kept or dropped together, at the fiftieth
// change as at the last byte: no request stays without its limit.
func TestChangesTogether(t *testing.T) {
	const boxes = 60
	list, cpus, mems, throttled := make([]string, 0, boxes), make([]string, 0, boxes), make([]string, 0, boxes), make([]string, 0, boxes)
	for i := range boxes {
		list = append(list, fmt.Sprintf("{name: c%02d, resources: {requests: {cpu: 10m}, limits: {cpu: 20m}}}", i))
		cpus, mems, throttled = append(cpus, fmt.Sprintf("%s/c%02d 0.01", apiRow, i)), append(mems, fmt.Sprintf("%s/c%02d 1", apiRow, i)), append(throttled, fmt.Sprintf("%s/c%02d 0", apiRow, i))
	}
	// 30m each: past the request and past the limit.
	res := reviewed(t, loaded(t, 200), workload("api", "containers: ["+strings.Join(list, ", ")+"]")+pdb("api", "api", fine),
		answers(is(collect.QueryCPU, apiRow+" 1.8"), is(collect.QueryCPUByContainer, strings.Join(cpus, ", ")),
			is(collect.QueryMemory, strings.Join(mems, ", ")), is(collect.QueryThrottled, strings.Join(throttled, ", "))))
	raised := map[v1alpha1.PeakChangeKind]int{}
	for _, c := range res.Changes {
		raised[c.Kind]++
	}
	if raised[v1alpha1.ChangeRaiseLimit] != 0 || raised[v1alpha1.ChangeRaiseRequest] != 0 || res.Counts.ChangesOmitted < 2*boxes {
		t.Errorf("a part of a finding's changes is kept: %v, %d omitted", raised, res.Counts.ChangesOmitted)
	}
	admitted(t, res)
}

// A LimitRange's minimum raises the request a VPA sets, and the limit with
// it, before its maximum lowers it.
func TestRangeMinimum(t *testing.T) {
	const memory = "{containerName: app, controlledResources: [memory]}"
	least := func(typ, q string) string { return limits("{type: " + typ + ", min: {" + q + "}}") }
	objects := func(resources string) string {
		return workload("api", appWith(resources)) + pdb("api", "api", fine) + scale(20) + vpa("v", "", memory, recommended)
	}
	const half = "requests: {cpu: 500m, memory: 512Mi}"
	for _, tc := range []struct {
		name, objects string
		gives, blind  []string
	}{
		// Four pods more. Two run, and may have the target's 200Mi yet: each
		// takes 312Mi more. 4 × 512 + 2 × 312 = 2672Mi, and with the margin,
		// six pods more, 3696Mi.
		{"the request", objects(half) + least("Container", "memory: 512Mi") + quota("", "requests.memory: 3Gi", "requests.memory: 1Gi"),
			[]string{appQuota + "quotaHard=3221225472 quotaUsed=1073741824 projectedAdded=2801795072", quotaValue + "[requests.memory]: 3Gi -> 4720Mi"}, nil},
		{"and the limit in proportion", objects(half+", limits: {memory: 1Gi}") + least("Container", "memory: 512Mi") + quota("", "limits.memory: 6Gi", "limits.memory: 2Gi"),
			[]string{appQuota + "quotaHard=6442450944 quotaUsed=2147483648 projectedAdded=5603590144", quotaValue + "[limits.memory]: 6Gi -> 9440Mi"}, nil},
		{"its maximum wins", objects(half+", limits: {memory: 512Mi}") + limits("{type: Container, min: {memory: 512Mi}, max: {memory: 256Mi}}") + quota("", "requests.memory: 2100Mi", "requests.memory: 1Gi"),
			[]string{appQuota + "quotaHard=2202009600 quotaUsed=1073741824 projectedAdded=1191182336", quotaValue + "[requests.memory]: 2100Mi -> 2672Mi"}, nil},
		// A pod's minimum raises its containers together, by how much is not
		// modeled: the quota gives at the least, and has no value.
		{"a pod's, which bites", objects(half+", limits: {memory: 1Gi}") + least("Pod", "memory: 512Mi") + quota("", "requests.memory: 1200Mi", "requests.memory: 1Gi"),
			[]string{appQuota + "quotaHard=1258291200 quotaUsed=1073741824 projectedAdded=838860800"}, []string{unknownBoxes}},
		{"one that does not", objects(half+", limits: {memory: 1Gi}") + least("Pod", "memory: 200Mi") + quota("", "requests.memory: 8Gi", "requests.memory: 1Gi"), nil, nil},
		// The VPA raises nothing for a pod without limits.
		{"nor one with no limit", objects(half) + least("Pod", "memory: 512Mi") + quota("", "requests.memory: 8Gi", "requests.memory: 1Gi"), nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 300), tc.objects, answers())
			expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), tc.gives)
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
			admitted(t, res)
		})
	}
}

// A pod's own limit is its request only where no container has one: a pod of
// 500m under a limit of 4 cores asks for 500m, not 4.
func TestPodLimitIsNoRequest(t *testing.T) {
	const pod = "resources: {limits: {cpu: 4}}, "
	half := workload("api", pod+appWith("requests: {cpu: 500m}")) + pdb("api", "api", fine)
	// 2.1 cores over 500m.
	res := reviewed(t, loaded(t, 300), half, answers())
	expect(t, "floor", floor(res), []string{fixedLine})
	expect(t, "H-FIX", only(res, v1alpha1.CheckFixedReplicas), []string{"Deployment/api: projectedPods=5 replicas=2", "RaiseReplicas Deployment/api spec.replicas: 2 -> 6"})

	// 3.5 cores at 70 % of 500m.
	res = reviewed(t, loaded(t, 500), half+scale(8), answers())
	expect(t, "H-MAX", only(res, v1alpha1.CheckHPAMax), []string{"HorizontalPodAutoscaler/api: projectedPods=10 maxReplicas=8", "RaiseHPAMax HorizontalPodAutoscaler/api spec.maxReplicas: 8 -> 12"})
	// Eight more, of 500m, under a quota that holds them only.
	res = reviewed(t, loaded(t, 500), half+scale(20)+quota("", "requests.cpu: 6", "requests.cpu: 1"), answers())
	expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), nil)
	expect(t, "R-HEAD", only(res, v1alpha1.CheckQuotaHeadroom), nil)

	// Without a request, the limit is: one pod of 4 cores carries 2.1.
	res = reviewed(t, loaded(t, 300), workload("api", pod+appWith("requests: {memory: 1Mi}"))+pdb("api", "api", fine), answers())
	expect(t, "floor of the limit", floor(res), []string{"winter-sales Deployment/api 1 2100m 2100m app=300Mi"})

	// A LimitRange's default is one, and so is an init container's.
	ranged := workload("api", pod+appWith("requests: {memory: 1Mi}")) + pdb("api", "api", fine) + limits("{type: Container, defaultRequest: {cpu: 500m}}")
	res = reviewed(t, loaded(t, 300), ranged, answers())
	expect(t, "floor of a default", floor(res), []string{fixedLine})
	setup := workload("api", pod+"initContainers: [{name: setup, resources: {requests: {cpu: 100m}}}], "+appWith("requests: {memory: 1Mi}")) + pdb("api", "api", fine)
	res = reviewed(t, loaded(t, 300), setup, answers())
	expect(t, "floor beside an init container's", floor(res), []string{"winter-sales Deployment/api ProjectionByReplicas"})

	// Which of the two a new pod asks for, the limit or the default, depends
	// on the version of Kubernetes: its quota has no value.
	res = reviewed(t, loaded(t, 300), ranged+scale(20)+quota("", "requests.cpu: 90", "requests.cpu: 1"), answers())
	expect(t, "blind spots", unmeasured(t, res), []string{unknownQuotas})
}

// The pods added are those beyond the pods there are: the quota's use does
// not count the ones it refused already.
func TestAddedToExisting(t *testing.T) {
	// Of ten asked for, five are there: the quota refused the others.
	objects := sized(10, 5, limitless) + scale(20) + quota("", "pods: 5", "pods: 5")
	res := reviewed(t, loaded(t, 500), objects, answers())
	expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), []string{appQuota + "quotaHard=5 quotaUsed=5 projectedAdded=5", quotaValue + "[pods]: 5 -> 12"})
	// 3.85 cores at 350m are eleven pods, fourteen with the margin.
	res = reviewed(t, loaded(t, 550), objects, answers())
	expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), []string{appQuota + "quotaHard=5 quotaUsed=5 projectedAdded=6", quotaValue + "[pods]: 5 -> 14"})

	// Those that run already are counted once: of two asked for, ten are
	// there still.
	res = reviewed(t, loaded(t, 500), sized(2, 10, limitless)+scale(20)+quota("", "pods: 12", "pods: 10"), answers())
	expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), nil)
	expect(t, "R-HEAD", only(res, v1alpha1.CheckQuotaHeadroom), nil)

	// A VPA grows the four that run, of the two asked for: each from 300m to
	// 805m, and to 966m with the margin.
	res = reviewed(t, loaded(t, 200), sized(2, 4, limitless)+vpa("v", "", "", recommended)+quota("", "requests.cpu: 3", "requests.cpu: 1"), answers())
	expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), []string{appQuota + "quotaHard=3 quotaUsed=1 projectedAdded=2.02", quotaValue + "[requests.cpu]: 3 -> 3664m"})

	// The third pod asked for is still to come: a VPA in Initial makes it at
	// 200m, with a limit of 400m under the 467m each needs.
	res = reviewed(t, loaded(t, 200), sized(3, 2, appWith("requests: {cpu: 500m, memory: 256Mi}, limits: {cpu: 1}"))+
		vpa("v", "Initial", "{containerName: app, maxAllowed: {cpu: 200m}}", recommended), answers())
	expect(t, "U-LIM", only(res, v1alpha1.CheckLimitUse), []string{"Deployment/api: projectedCpu=0.467 cpuLimit=0.4 verticalPodAutoscaler=v", vpaBound + "cpu: 200m -> 561m"})
}

// What a new pod counts for a quota is not always known: it then shows what
// gives at the least, says so, and has no value.
func TestPodCost(t *testing.T) {
	const (
		noMemory = "requests: {cpu: 500m}"
		kata     = "runtimeClassName: kata, "
	)
	filled := func(name, item string) string {
		return strings.Replace(limits("{type: Container, "+item+"}"), "name: bounds", "name: "+name, 1)
	}
	split := func(field string) string {
		return filled("a", field+": {memory: 128Mi}") + filled("b", field+": {memory: 1Gi}")
	}
	scaled := func(pod string) string { return workload("api", pod) + pdb("api", "api", fine) + scale(20) }
	for _, tc := range []struct {
		name, objects       string
		gives, tight, blind []string
	}{
		{"several defaults", scaled(appWith(noMemory)) + split("defaultRequest") + quota("", "requests.memory: 4Gi", "requests.memory: 2Gi"), nil, nil, []string{unknownQuotas}},
		{"of a limit", scaled(appWith(noMemory+", limits: {cpu: 1}")) + split("default") + quota("", "limits.memory: 4Gi", "limits.memory: 2Gi"), nil, nil, []string{unknownQuotas}},
		{"that are the same", scaled(appWith(noMemory)) + filled("a", "defaultRequest: {memory: 512Mi}") + filled("b", "defaultRequest: {memory: 0.5Gi}") + quota("", "requests.memory: 5Gi", "requests.memory: 2Gi"), nil,
			nil, nil},
		{"the container's own", scaled(appWith("requests: {cpu: 500m, memory: 256Mi}")) + split("defaultRequest") + quota("", "requests.memory: 4Gi", "requests.memory: 2Gi"), nil, nil, nil},
		{"no quota on it", scaled(appWith(noMemory)) + split("defaultRequest") + quota("", "requests.cpu: 9", "requests.cpu: 1"), nil, nil, nil},

		// Four pods more, six with the margin, of 750m each: 1.5 + 3 are
		// within 5, 1.5 + 4.5 are not.
		{"an overhead", scaled("runtimeClassName: kata, overhead: {cpu: 250m}, "+limitless) + quota("", "requests.cpu: 5", "requests.cpu: 1500m"), nil,
			[]string{appQuota + "quotaHard=5 quotaUsed=1.5 addedWithMargin=4.5", quotaValue + "[requests.cpu]: 5 -> 6"}, nil},
		{"on a limit too", scaled("runtimeClassName: kata, overhead: {cpu: 250m}, "+appWith("requests: {cpu: 500m}, limits: {cpu: 1}")) + quota("", "limits.cpu: 8", "limits.cpu: 2"), nil,
			[]string{appQuota + "quotaHard=8 quotaUsed=2 addedWithMargin=7.5", quotaValue + "[limits.cpu]: 8 -> 9500m"}, nil},
		// Without a request, two pods become six at three times the load, four
		// more. Kubernetes accepts a limit of zero beside no request only.
		{"but on none of zero", sized(5, 2, "runtimeClassName: kata, overhead: {cpu: 250m}, "+appWith("limits: {cpu: 0}")) + quota("", "limits.cpu: 1", "limits.cpu: 1"), nil, nil, nil},
		{"one that is not known", scaled(kata+limitless) + quota("", "requests.cpu: 9", "requests.cpu: 1"), nil, nil, []string{unknownQuotas}},
		{"which leaves what gives", scaled(kata+limitless) + quota("", "requests.cpu: 2", "requests.cpu: 1"),
			[]string{appQuota + "quotaHard=2 quotaUsed=1 projectedAdded=2"}, nil, []string{unknownQuotas}},
		{"nor counted by any quota", scaled(kata+limitless) + quota("", "pods: 90", "pods: 2"), nil, nil, nil},

		// Kubernetes asks a pod with resources of its own for nothing else.
		{"a pod's own of another resource", scaled("resources: {requests: {cpu: 500m}}, "+appWith("")) + quota("", "requests.memory: 100Gi", "requests.memory: 1Gi"), nil, nil, nil},
		// Zero is an amount: the pod says it.
		{"a limit of zero", sized(5, 2, appWith("requests: {cpu: 0}, limits: {cpu: 0}")) + quota("", "limits.cpu: 100", "limits.cpu: 1"), nil, nil, nil},
		{"and none at all", sized(5, 2, appWith("requests: {cpu: 0}")) + quota("", "limits.cpu: 100", "limits.cpu: 1"),
			[]string{appQuota + "quotaHard=100 quotaUsed=1 refusedPods=4"}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 300), tc.objects, answers())
			expect(t, "R-QUO", only(res, v1alpha1.CheckQuota), tc.gives)
			expect(t, "R-HEAD", only(res, v1alpha1.CheckQuotaHeadroom), tc.tight)
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
			admitted(t, res)
		})
	}
}

// Under a VPA, a limit of zero is a LimitRange's default, which it keeps in
// proportion (VPA 1.8.1, limit_and_request_scaling.go): equal to the
// request, for a container that requests nothing.
func TestZeroLimitUnderVPA(t *testing.T) {
	zero := workload("api", appWith("requests: {memory: 256Mi}, limits: {cpu: 0}")) + pdb("api", "api", fine)
	res := reviewed(t, loaded(t, 200), zero+vpa("v", "Recreate", "", recommended)+limits("{type: Container, default: {cpu: 1}}")+quota("", "limits.cpu: 1", "limits.cpu: 1"), answers())
	if got := only(res, v1alpha1.CheckQuota); len(got) == 0 || !strings.HasPrefix(got[0], appQuota+"quotaHard=1 quotaUsed=1 projectedAdded=") {
		t.Errorf("R-QUO = %v", got)
	}
	// Under a maximum of 800m, the request stops there with its limit.
	res = reviewed(t, loaded(t, 200), zero+vpa("v", "", "", recommended)+limits("{type: Container, default: {cpu: 800m}, max: {cpu: 800m}}"), answers(is(collect.QueryCPU, apiRow+" 0.801")))
	expect(t, "V-MAX", only(res, v1alpha1.CheckVPAMax), []string{"VerticalPodAutoscaler/v: projectedCpu=0.801 limitRangeMax=0.8 requestAtRangeMax=0.8"})
}

// Several defaults of a container a VPA moves leave its proportion unknown.
func TestSplitUnderVPA(t *testing.T) {
	ranges := limits("{type: Container, default: {cpu: 1}}") + strings.Replace(limits("{type: Container, default: {cpu: 2}}"), "name: bounds", "name: other", 1)
	res := reviewed(t, loaded(t, 200), workload("api", limitless)+pdb("api", "api", fine)+vpa("v", "", "", recommended)+ranges+quota("", "limits.cpu: 90", "limits.cpu: 1"), answers())
	if got := unmeasured(t, res); !slices.Contains(got, unknownBoxes) {
		t.Errorf("blind spots = %v", got)
	}
}

// Past twenty facts the bounds passed the most are those shown: c10 needs
// ten times its request, the others twice theirs.
func TestWorstBoundsFirst(t *testing.T) {
	const many = 11
	boxes, cpus, mems := make([]string, 0, many), make([]string, 0, many), make([]string, 0, many)
	for i := range many {
		request := "50m"
		if i == many-1 {
			request = "10m"
		}
		boxes = append(boxes, fmt.Sprintf("{name: c%02d, resources: {requests: {cpu: %s}}}", i, request))
		cpus, mems = append(cpus, fmt.Sprintf("%s/c%02d 0.01", apiRow, i)), append(mems, fmt.Sprintf("%s/c%02d 1", apiRow, i))
	}
	res := reviewed(t, loaded(t, 200), workload("api", "containers: ["+strings.Join(boxes, ", ")+"]")+pdb("api", "api", fine),
		answers(is(collect.QueryCPU, apiRow+" 1.1"), is(collect.QueryCPUByContainer, strings.Join(cpus, ", ")), is(collect.QueryMemory, strings.Join(mems, ", "))))
	if got := only(res, v1alpha1.CheckRequestUse); len(got) == 0 || !strings.HasPrefix(got[0], "Deployment/api: boundsPassed=11 projectedCpu=0.1 cpuRequest=0.01 projectedCpu=0.1 cpuRequest=0.05") {
		t.Errorf("U-REQ = %v", got)
	}
}

// Of bounds passed as much, the first by the container's name stay: the
// order of the template changes nothing.
func TestEqualBoundsByName(t *testing.T) {
	const many = 15
	shown := func(order func([]string)) []string {
		boxes, cpus, mems := make([]string, 0, many), make([]string, 0, many), make([]string, 0, many)
		for i := range many {
			boxes = append(boxes, fmt.Sprintf("{name: c%02d, resources: {requests: {cpu: 50m}}}", i))
			cpus, mems = append(cpus, fmt.Sprintf("%s/c%02d 0.01", apiRow, i)), append(mems, fmt.Sprintf("%s/c%02d 1", apiRow, i))
		}
		order(boxes)
		res := reviewed(t, loaded(t, 200), workload("api", "containers: ["+strings.Join(boxes, ", ")+"]")+pdb("api", "api", fine),
			answers(is(collect.QueryCPU, apiRow+" 1.5"), is(collect.QueryCPUByContainer, strings.Join(cpus, ", ")), is(collect.QueryMemory, strings.Join(mems, ", "))))
		var from []string
		for _, f := range res.Findings {
			if f.Check == v1alpha1.CheckRequestUse {
				for _, x := range f.Facts {
					from = append(from, x.Name+" "+x.From)
				}
			}
		}
		return from
	}
	want := shown(func([]string) {})
	// The count, and nine bounds of two facts.
	if len(want) != 19 || want[1] != "projectedCpu Q-CPUC[c00]" {
		t.Errorf("facts = %v", want)
	}
	expect(t, "facts of the template reversed", shown(slices.Reverse[[]string]), want)
}
