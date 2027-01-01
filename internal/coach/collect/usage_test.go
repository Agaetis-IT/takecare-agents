// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
)

const (
	apiRow = "Deployment/api"
	appRow = "Deployment/api/app"
	// projected are the checks a projection feeds, and nodeLayer the
	// nodes'.
	projected = "[H-MAX H-HEAD H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE U-REQ U-LIM V-MAX]"
	nodeLayer = "[N-CAP N-HEAD N-AUTO N-ADDR N-FIT]"
	// boxed are those that need each container's use, and held those that
	// need its memory.
	boxed = "[R-QUO R-HEAD R-LIM U-REQ U-LIM V-MAX]"
	held  = "[R-QUO R-HEAD R-LIM U-LIM V-MAX]"
	// limitless is a workload no CFS series is expected of.
	limitless = requested
	limited   = "containers: [{name: app, resources: {requests: {cpu: 500m}, limits: {cpu: 1, memory: 512Mi}}}]"
)

// proven is input with its metrics route proven.
func proven(t *testing.T, namespaces ...string) collect.Input {
	t.Helper()
	in := input(namespaces...)
	ep, err := collecttest.MetricsEndpoint(namespaces)
	if err != nil {
		t.Fatal(err)
	}
	in.Metrics = &collect.Metrics{Endpoint: ep}
	return in
}

// answers are the add-on's in shop: those given, then for the queries left
// out the ones of a quiet api: 0.7 cores on two pods, whose containers use
// little of their own, nothing held back.
func answers(given ...collecttest.Series) []collecttest.Series {
	out := slices.Clone(given)
	for _, s := range []struct {
		id   collect.QueryID
		rows string
	}{
		{collect.QuerySamples, "900"}, {collect.QueryCPU, apiRow + " 0.7"}, {collect.QueryReplicas, apiRow + " 2"}, {collect.QueryThrottled, appRow + " 0"},
		{collect.QueryAtMaximum, "api 0"}, {collect.QueryPending, ""}, {collect.QueryQuotas, "team/pods 0.5"}, {collect.QueryOOMKilled, appRow + " 0"},
		{collect.QueryCPUByContainer, appRow + " 0.01"}, {collect.QueryMemory, appRow + " 104857600"}, {collect.QueryRequests, appRow + "/cpu 0.5"}, {collect.QueryLimits, appRow + "/memory 536870912, " + appRow + "/cpu 1"},
	} {
		if !slices.ContainsFunc(given, func(g collecttest.Series) bool { return g.Query == s.id && g.From.IsZero() }) {
			out = append(out, is(s.id, s.rows))
		}
	}
	return out
}

// is the answer to a query in shop: rows, separated by commas.
func is(id collect.QueryID, rows string) collecttest.Series {
	s := collecttest.Series{Query: id, Namespace: shop}
	if rows != "" {
		s.Rows = strings.Split(rows, ", ")
	}
	return s
}

// during narrows an answer to the windows within two instants.
func during(s collecttest.Series, from, to string) collecttest.Series {
	s.From, s.To = at(from).Time, at(to).Time
	return s
}

// reviewed is a review of the objects with what the metrics add-on answers,
// and what the cluster's does otherwise than from the objects.
func reviewed(t *testing.T, in collect.Input, objects string, series []collecttest.Series, others ...collecttest.Answer) collect.Result {
	t.Helper()
	return reviewedIn(t.Context(), t, in, objects, series, others...)
}

// reviewedIn is reviewed in a context of the test's own.
func reviewedIn(ctx context.Context, t *testing.T, in collect.Input, objects string, series []collecttest.Series, others ...collecttest.Answer) collect.Result {
	t.Helper()
	parsed, err := collecttest.Objects([]byte(objects))
	if err != nil {
		t.Fatal(err)
	}
	for i := range others {
		others[i].Connector = conn
	}
	replay, err := collecttest.NewReplay(parsed, others)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err = replay.With(series); err != nil {
		t.Fatal(err)
	}
	res, err := collect.Collect(ctx, replay, in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// unmeasured writes the blind spots of the series, but for the one of a
// review without its node layer: "reason ref-or-workload: checks".
func unmeasured(t *testing.T, res collect.Result) []string {
	t.Helper()
	var out []string
	for _, b := range res.BlindSpots {
		on := b.Ref
		if b.Workload != nil {
			on = fmt.Sprintf("%s/%s", b.Workload.Kind, b.Workload.Name)
		}
		switch line := fmt.Sprintf("%s %s: %v", b.Reason, on, b.Checks); {
		case b.Reason == v1alpha1.PeakBlindNoMap, line == "NoSeries prometheus: "+nodeLayer:
		default:
			out = append(out, line)
		}
	}
	return out
}

// loaded is a review of winter-sales at a load.
func loaded(t *testing.T, load int32) collect.Input {
	t.Helper()
	in := proven(t, shop)
	in.Spec.Peaks[0].LoadPercent = load
	return in
}

const fine = "maxUnavailable: 1"

// The projection of spec 19 §5 and its checks, each at its bound: every
// number is worked out by hand, the case below the bound beside the one
// above it.
func TestProjection(t *testing.T) {
	const (
		hmax  = "H-MAX/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/api: "
		hhead = "H-HEAD/winter-sales/shop/Deployment/api Tight HorizontalPodAutoscaler/api: "
		hfix  = "H-FIX/winter-sales/shop/Deployment/api Tight Deployment/api: "
		dnone = "D-NONE/winter-sales/shop/Deployment/api Watch Deployment/api: "
		dzero = "D-ZERO/winter-sales/shop/Deployment/api Tight PodDisruptionBudget/api: "
		ureq  = "U-REQ/winter-sales/shop/Deployment/api Tight Deployment/api: "
		by    = "ProjectionByReplicas"
	)
	cpu := func(v string) []collecttest.Series { return answers(is(collect.QueryCPU, apiRow+" "+v)) }
	running := func(n string) []collecttest.Series { return answers(is(collect.QueryReplicas, apiRow+" "+n)) }
	target := func(typ string) string {
		return "{type: Resource, resource: {name: cpu, target: {type: " + typ + "}}}"
	}
	fixed := workload("api", limitless) + pdb("api", "api", fine)
	// Each pod at its target takes 0.35 cores: 8 pods are 2.8, that is 1.4
	// at twice the load.
	scaled := fixed + hpa("api", "api", cpuTarget, healthy)
	one := func(objects string) string { return strings.Replace(objects, "replicas: 2", "replicas: 1", 1) }
	for _, tc := range []struct {
		name, objects   string
		load            int32
		headroom        int32
		series          []collecttest.Series
		findings, notes []string
	}{
		{"six pods of eight, with the margin", scaled, 300, 20, cpu("0.7"), nil, nil},
		{"seven: the margin passes the maximum", scaled, 300, 20, cpu("0.700001"), []string{hhead + "projectedPods=7 podsWithMargin=9 maxReplicas=8"}, nil},
		{"eight: at the maximum", scaled, 200, 20, cpu("1.4"), []string{hhead + "projectedPods=8 podsWithMargin=10 maxReplicas=8"}, nil},
		{"a float's own noise is no pod", scaled, 200, 0, cpu("1.4000000000000001"), nil, nil},
		{"a millionth of a core over: nine", scaled, 200, 20, cpu("1.400001"), []string{hmax + "projectedPods=9 maxReplicas=8"}, nil},
		{"less than a millionth over: nine too", scaled, 200, 20, cpu("1.4000001"), []string{hmax + "projectedPods=9 maxReplicas=8"}, nil},
		{"no margin asked", scaled, 200, 0, cpu("1.4"), nil, nil},
		{"the margin just at the maximum", scaled, 200, 60, cpu("0.875"), nil, nil},
		{"and just past it", scaled, 200, 61, cpu("0.875"), []string{hhead + "projectedPods=5 podsWithMargin=9 maxReplicas=8"}, nil},
		{"another metric beside: the CPU's count", fixed + hpa("api", "api", cpuTarget+","+memTarget, healthy), 200, 20, cpu("1.5"), []string{hmax + "projectedPods=9 maxReplicas=8"}, nil},
		{"two CPU targets: the lower one", fixed + hpa("api", "api", cpuTarget+","+strings.Replace(cpuTarget, "70", "35", 1), healthy), 200, 20, cpu("0.71"),
			[]string{hmax + "projectedPods=9 maxReplicas=8"}, nil},
		{"whichever comes first", fixed + hpa("api", "api", strings.Replace(cpuTarget, "70", "35", 1)+","+cpuTarget, healthy), 200, 20, cpu("0.71"),
			[]string{hmax + "projectedPods=9 maxReplicas=8"}, nil},
		{"no metric at all: the API's 80 % of the request", fixed + hpa("api", "api", "", healthy), 200, 0, cpu("1.6"), nil, nil},
		{"and past those 80 %", fixed + hpa("api", "api", "", healthy), 200, 0, cpu("1.600001"), []string{hmax + "projectedPods=9 maxReplicas=8"}, nil},
		{"one by the CPU, one by replicas: each its own way", fixed + hpa("api", "api", cpuTarget, healthy) + hpa("mem", "api", memTarget, healthy), 200, 20,
			answers(is(collect.QueryCPU, apiRow+" 1.5"), is(collect.QueryAtMaximum, "api 0, mem 0")), []string{hmax + "projectedPods=9 maxReplicas=8"}, []string{by}},
		{"two autoscalers: each its own count", fixed + hpa("api", "api", cpuTarget, healthy) + hpa("low", "api", strings.Replace(cpuTarget, "70", "35", 1), healthy), 200, 20,
			answers(is(collect.QueryCPU, apiRow+" 0.71"), is(collect.QueryAtMaximum, "api 0, low 0")),
			[]string{"H-MAX/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/low: projectedPods=9 maxReplicas=8"}, nil},
		{"an average value: by replicas", fixed + hpa("api", "api", target("AverageValue"), healthy), 300, 0, running("3"), []string{hmax + "projectedPods=9 maxReplicas=8"}, []string{by}},
		{"rounded up", fixed + hpa("api", "api", target("AverageValue"), healthy), 267, 0, running("3"), []string{hmax + "projectedPods=9 maxReplicas=8"}, []string{by}},
		{"memory alone: by replicas", fixed + hpa("api", "api", memTarget, healthy), 200, 0, running("4"), nil, []string{by}},

		{"fixed: each pod at its request", fixed, 200, 20, cpu("0.5"), nil, nil},
		{"and past it", fixed, 200, 20, cpu("0.500001"), []string{hfix + "projectedPods=3 replicas=2"}, nil},
		{"a limit stands for the request", strings.Replace(fixed, "requests:", "limits:", 1), 200, 20, cpu("0.6"),
			[]string{"U-LIM/winter-sales/shop/Deployment/api Gives Deployment/api: projectedCpu=0.6 cpuLimit=0.5", hfix + "projectedPods=3 replicas=2"}, nil},
		{"a request in thousandths, rounded up as Kubernetes does", strings.Replace(fixed, "cpu: 500m", "cpu: 499500u", 1), 200, 20, cpu("0.5"), nil, nil},
		{"two containers and a sidecar: their sum", workload("api", "initContainers: [{name: mesh, restartPolicy: Always, resources: {requests: {cpu: 200m}}}], "+
			"containers: [{name: app, resources: {requests: {cpu: 200m}}}, {name: proxy, resources: {requests: {cpu: 100m}}}]") + pdb("api", "api", fine), 200, 20,
			answers(is(collect.QueryCPU, apiRow+" 0.5"), is(collect.QueryCPUByContainer, apiRow+"/app 0.02, "+apiRow+"/proxy 0.01, "+apiRow+"/mesh 0.02"),
				is(collect.QueryMemory, apiRow+"/app 1, "+apiRow+"/proxy 1, "+apiRow+"/mesh 1")), nil, nil},
		{"the pod's own request instead of the sum", workload("api", "resources: {requests: {cpu: 250m}}, "+limitless) + pdb("api", "api", fine), 200, 20, cpu("0.5"),
			[]string{hfix + "projectedPods=4 replicas=2", ureq + "projectedCpu=0.5 cpuRequest=0.25"}, nil},
		{"a LimitRange's default request", workload("api", bare) + defaults + pdb("api", "api", fine), 200, 20, cpu("0.1"), nil, nil},
		{"and past it", workload("api", bare) + defaults + pdb("api", "api", fine), 200, 20, cpu("0.11"), []string{hfix + "projectedPods=3 replicas=2"}, nil},
		{"the smallest of three LimitRanges' maximums", workload("api", bare) + ranged("a", "200m") + ranged("b", "100m") + ranged("c", "300m") + pdb("api", "api", fine), 200, 20, cpu("0.11"),
			// The maximum is the limit of a container without one, too.
			[]string{"R-LIM/winter-sales/shop/Deployment/api Gives LimitRange/b: raisedLimit=0.132 limitRangeMax=0.1",
				"U-LIM/winter-sales/shop/Deployment/api Gives Deployment/api: projectedCpu=0.11 cpuLimit=0.1", hfix + "projectedPods=3 replicas=2"}, nil},
		{"no request at all: by replicas", workload("api", bare) + pdb("api", "api", fine), 200, 20, running("2"), []string{hfix + "projectedPods=4 replicas=2", ureq + "projectedCpu=0.7 cpuRequest=0"}, []string{by}},
		{"a VPA grows the pods, not their count", fixed + vpa("v", "", "", recommended), 2000, 20, cpu("5"), nil, nil},
		{"one container's alone, the other without a request: by replicas", workload("api", "containers: [{name: app, resources: {requests: {cpu: 500m}}}, {name: proxy}]") + pdb("api", "api", fine) + vpa("v", "", "", recommended), 200, 20,
			answers(is(collect.QueryCPUByContainer, appRow+" 0.01, "+apiRow+"/proxy 0"), is(collect.QueryMemory, appRow+" 1, "+apiRow+"/proxy 1")),
			[]string{hfix + "projectedPods=4 replicas=2"}, []string{by}},
		{"one in Initial leaves the running ones", fixed + vpa("v", "Initial", "", recommended), 200, 20, cpu("0.6"), []string{hfix + "projectedPods=3 replicas=2"}, nil},
		{"or gives in the place of a zero", workload("api", appWith("requests: {cpu: 0}")) + vpa("v", "Initial", "", recommended) + pdb("api", "api", fine), 200, 20, cpu("0.31"), []string{hfix + "projectedPods=3 replicas=2"}, nil},
		{"a request only a VPA gives", workload("api", bare) + vpa("v", "Initial", "", recommended) + pdb("api", "api", fine), 200, 20, cpu("0.31"), []string{hfix + "projectedPods=3 replicas=2"}, nil},
		{"an autoscaler's CPU under a VPA: by replicas", scaled + vpa("v", "", "", recommended), 300, 20, running("3"),
			[]string{hmax + "projectedPods=9 maxReplicas=8", "V-HPA/winter-sales/shop/Deployment/api Tight VerticalPodAutoscaler/v: sharedCpuMetrics=1"}, []string{by}},
		{"scaled to zero today, in use then", strings.Replace(fixed, "replicas: 2", "replicas: 0", 1), 100, 20, answers(is(collect.QueryCPU, apiRow+" 0.5"), is(collect.QueryReplicas, apiRow+" 1")), []string{hfix + "projectedPods=1 replicas=0"}, nil},

		{"one pod today, two at the peak, no budget", one(workload("api", limitless) + hpa("api", "api", cpuTarget, healthy)), 200, 20, cpu("0.3"), []string{dnone + "pods=2"}, nil},
		{"needed past the maximum: one pod alone", strings.Replace(one(workload("api", limitless)+hpa("api", "api", cpuTarget, healthy)), "maxReplicas: 8", "maxReplicas: 1", 1), 200, 20, cpu("0.3"),
			[]string{hmax + "projectedPods=2 maxReplicas=1", dnone + "pods=2"}, nil},
		{"one at the peak too", one(workload("api", limitless) + hpa("api", "api", cpuTarget, healthy)), 100, 20, cpu("0.3"), nil, nil},
		{"fewer at the peak than today: today's", workload("api", limitless) + hpa("api", "api", cpuTarget, healthy), 100, 20, cpu("0.1"), []string{dnone + "pods=2"}, nil},
		{"a budget that holds the pods of the peak", workload("api", limitless) + hpa("api", "api", cpuTarget, healthy) + pdb("api", "api", "minAvailable: 4"), 200, 20, cpu("0.7"),
			[]string{dzero + "pods=4 minAvailable=4"}, nil},
		{"one that holds today's only", workload("api", limitless) + hpa("api", "api", cpuTarget, healthy) + pdb("api", "api", "minAvailable: 2"), 200, 20, cpu("0.7"), nil, nil},
		{"a fixed workload runs its replicas, whatever it needs", workload("api", limitless) + pdb("api", "api", "minAvailable: 2"), 200, 20, cpu("1"),
			[]string{hfix + "projectedPods=4 replicas=2", dzero + "pods=2 minAvailable=2", ureq + "projectedCpu=1 cpuRequest=0.5"}, nil},
		{"an autoscaled one its maximum", workload("api", limitless) + hpa("api", "api", cpuTarget, healthy) + pdb("api", "api", "minAvailable: 8"), 200, 20, cpu("1.5"),
			[]string{hmax + "projectedPods=9 maxReplicas=8", dzero + "pods=8 minAvailable=8"}, nil},
		{"one pod of them may go", workload("api", limitless) + hpa("api", "api", cpuTarget, healthy) + pdb("api", "api", "minAvailable: 7"), 200, 20, cpu("1.5"),
			[]string{hmax + "projectedPods=9 maxReplicas=8"}, nil},
		{"of two autoscalers, the one that lets more run", workload("api", limitless) + hpa("api", "api", cpuTarget, healthy) + strings.Replace(hpa("low", "api", cpuTarget, healthy), "maxReplicas: 8", "maxReplicas: 4", 1) +
			pdb("api", "api", "minAvailable: 8"), 200, 20, answers(is(collect.QueryCPU, apiRow+" 1.5"), is(collect.QueryAtMaximum, "api 0, low 0")),
			[]string{hmax + "projectedPods=9 maxReplicas=8 maxReplicas=4", dzero + "pods=8 minAvailable=8"}, nil},
		{"a budget that holds what it needs", workload("api", limitless) + hpa("api", "api", cpuTarget, healthy) + pdb("api", "api", "minAvailable: 9"), 200, 20, cpu("1.5"),
			[]string{hmax + "projectedPods=9 maxReplicas=8", dzero + "pods=9 minAvailable=9"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, tc.load)
			in.Spec.Readiness.HeadroomPercent = &tc.headroom
			res := reviewed(t, in, tc.objects, tc.series)
			expect(t, "findings", findings(res), tc.findings)
			expect(t, "notes", slices.Concat(notes(res)), tc.notes)
			expect(t, "blind spots", unmeasured(t, res), nil)
		})
	}
}

// The margin is 20 % when the Coach names none, and a fact says which query
// it was read from.
func TestDefaultHeadroom(t *testing.T) {
	res := reviewed(t, loaded(t, 200), workload("api", limitless)+pdb("api", "api", fine)+hpa("api", "api", cpuTarget, healthy), answers(is(collect.QueryCPU, apiRow+" 1.2")))
	if len(res.Findings) != 1 || res.Findings[0].Check != v1alpha1.CheckHPAHeadroom {
		t.Fatalf("findings = %v", findings(res))
	}
	expect(t, "sources", sources(res.Findings[0]), []string{"Q-CPU", "Q-CPU", "spec.maxReplicas"})
}

// A budget over two workloads counts what both run at the peak, and each
// peak has its own count.
func TestDisruptionPerPeak(t *testing.T) {
	in := loaded(t, 200)
	april := in.Spec.Peaks[0]
	april.Name, april.Start, april.End, april.LoadPercent = "spring-sales", at("2027-04-01T07:00:00Z"), at("2027-04-01T22:00:00Z"), 400
	in.Spec.Peaks = append(in.Spec.Peaks, april)
	web := strings.ReplaceAll(workload("api", limitless), "{name: api", "{name: web")
	res := reviewed(t, in, workload("api", limitless)+web+hpa("api", "api", cpuTarget, healthy)+pdb("both", "api", "minAvailable: 6"),
		answers(is(collect.QueryCPU, apiRow+" 0.7, Deployment/web 0.1")))
	expect(t, "findings", findings(res), []string{
		"D-ZERO/winter-sales/shop/Deployment/api Tight PodDisruptionBudget/both: pods=6 minAvailable=6",
		"D-ZERO/winter-sales/shop/Deployment/web Tight PodDisruptionBudget/both: pods=6 minAvailable=6",
		"H-HEAD/spring-sales/shop/Deployment/api Tight HorizontalPodAutoscaler/api: projectedPods=8 podsWithMargin=10 maxReplicas=8",
	})
}

// What a baseline does not say of a workload is a blind spot of it, and one
// where it was held back is noted (spec 19 §3.2), never both ready.
func TestBaseline(t *testing.T) {
	const (
		noData   = "NoBaselineData Deployment/api: " + projected
		noSeries = "NoSeries Deployment/api: " + projected
		held     = "BaselineSaturated"
	)
	free, capped := workload("api", limitless)+pdb("api", "api", fine), workload("api", limited)+pdb("api", "api", fine)
	scaled := free + hpa("api", "api", cpuTarget, healthy)
	partOf := func(id collect.QueryID, rows string) collecttest.Series {
		return during(is(id, rows), "2026-12-24T07:00:00Z", "2026-12-24T09:30:00Z")
	}
	for _, tc := range []struct {
		name, objects string
		series        []collecttest.Series
		blind, notes  []string
	}{
		{"at the maximum for 5 minutes", scaled, answers(is(collect.QueryAtMaximum, "api 5")), nil, []string{held}},
		{"at the maximum for 4 minutes", scaled, answers(is(collect.QueryAtMaximum, "api 4")), nil, nil},
		{"Pending for 5 minutes", free, answers(is(collect.QueryPending, apiRow+" 5")), nil, []string{held}},
		{"Pending for 4 minutes", free, answers(is(collect.QueryPending, apiRow+" 4")), nil, nil},
		{"another workload Pending", free, answers(is(collect.QueryPending, "StatefulSet/api 50, Deployment/web 50")), nil, nil},
		{"throttled past a quarter", capped, answers(is(collect.QueryThrottled, appRow+" 0.26")), nil, []string{held}},
		{"at a quarter, which a float may write a little under", capped, answers(is(collect.QueryThrottled, appRow+" 0.24999999999999997")), nil, []string{held}},
		{"under it", capped, answers(is(collect.QueryThrottled, appRow+" 0.2499")), nil, nil},

		{"no series of its autoscaler", scaled, answers(is(collect.QueryAtMaximum, "")), []string{noSeries}, nil},
		{"held back, whatever else is missing", scaled, answers(is(collect.QueryAtMaximum, ""), is(collect.QueryPending, apiRow+" 5")), nil, []string{held}},
		{"a CPU limit and no throttling series", capped, answers(is(collect.QueryThrottled, "")), []string{noSeries}, nil},
		{"one that is not a number", capped, answers(is(collect.QueryThrottled, appRow+" NaN")), []string{noSeries}, nil},
		{"one of another container", capped, answers(is(collect.QueryThrottled, "Deployment/api/proxy 0")), []string{noSeries}, nil},
		{"no CPU limit, no such series", free, answers(is(collect.QueryThrottled, "")), nil, nil},
		{"a LimitRange gives the limit", free + ranged("bounds", "2"), answers(is(collect.QueryThrottled, "")), []string{noSeries}, nil},
		{"no pod phase: Pending is not known", free, answers(is(collect.QueryReplicas, "")), []string{noSeries}, nil},

		{"the pod's own CPU limit", workload("api", "resources: {limits: {cpu: 1}}, "+limitless) + pdb("api", "api", fine), answers(is(collect.QueryThrottled, "")), []string{noSeries}, nil},
		{"never there, and asked for today", free, answers(is(collect.QueryCPU, ""), is(collect.QueryReplicas, "")), []string{noData}, nil},
		{"a count of zero samples", free, []collecttest.Series{is(collect.QuerySamples, "0")},
			[]string{"NoBaselineData prometheus:shop/2026-12-24T07:00:00Z/2026-12-24T22:00:00Z: " + projected}, nil},
		{"no use at all", free, answers(is(collect.QueryCPU, "")), []string{noData}, nil},
		{"by replicas, none seen", workload("api", bare) + pdb("api", "api", fine), answers(is(collect.QueryReplicas, "")), []string{noData}, nil},
		{"by replicas, no use", workload("api", bare) + pdb("api", "api", fine), answers(is(collect.QueryCPU, "")), []string{noData}, []string{"ProjectionByReplicas"}},
		{"no use in one part of six", free, answers(partOf(collect.QueryCPU, "")), []string{noData}, nil},
		{"scaled to zero, then and now", strings.Replace(free, "replicas: 2", "replicas: 0", 1), answers(is(collect.QueryCPU, ""), is(collect.QueryReplicas, ""), is(collect.QueryThrottled, "")), nil, nil},

		{"no sample in one part of six", free, answers(partOf(collect.QuerySamples, ""), partOf(collect.QueryCPU, "")),
			[]string{"NoBaselineData prometheus:shop/2026-12-24T07:00:00Z/2026-12-24T22:00:00Z: " + projected}, nil},
		{"no sample at all", free, []collecttest.Series{is(collect.QuerySamples, "")},
			[]string{"NoBaselineData prometheus:shop/2026-12-24T07:00:00Z/2026-12-24T22:00:00Z: " + projected}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 100), tc.objects, tc.series)
			expect(t, "findings", findings(res), nil)
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
			expect(t, "notes", slices.Concat(notes(res)), tc.notes)
		})
	}
}

// Over more than two days a step is five minutes: one at the maximum is
// long enough.
func TestLongBaseline(t *testing.T) {
	in := loaded(t, 100)
	in.Spec.Peaks[0].Baseline = v1alpha1.PeakBaseline{From: new(at("2026-12-01T00:00:00Z")), To: new(at("2026-12-04T00:00:00Z"))}
	objects := workload("api", limitless) + pdb("api", "api", fine) + hpa("api", "api", cpuTarget, healthy)
	res := reviewed(t, in, objects, answers(is(collect.QueryAtMaximum, "api 1")))
	expect(t, "notes", notes(res), []string{"BaselineSaturated"})
}

// A workload that ran in a part of its baseline is projected from it, and
// the checks stay blind: the finding holds, a silence would not.
func TestPartlyThere(t *testing.T) {
	gone := during(is(collect.QueryCPU, ""), "2026-12-24T19:30:00Z", "2026-12-24T22:00:00Z")
	res := reviewed(t, loaded(t, 300), workload("api", limitless)+pdb("api", "api", fine)+hpa("api", "api", cpuTarget, healthy), answers(gone, is(collect.QueryCPU, apiRow+" 1")))
	expect(t, "findings", findings(res), []string{"H-MAX/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/api: projectedPods=9 maxReplicas=8"})
	expect(t, "blind spots", unmeasured(t, res), []string{"NoBaselineData Deployment/api: " + projected})
	if res.Verdicts[0].Verdict != v1alpha1.PeakNotReady {
		t.Errorf("verdict = %s", res.Verdicts[0].Verdict)
	}
}

// The projection starts from the highest part of the window.
func TestHighestPart(t *testing.T) {
	top := during(is(collect.QueryCPU, apiRow+" 1"), "2026-12-24T12:00:00Z", "2026-12-24T14:30:00Z")
	res := reviewed(t, loaded(t, 300), workload("api", limitless)+pdb("api", "api", fine)+hpa("api", "api", cpuTarget, healthy), answers(top, is(collect.QueryCPU, apiRow+" 0.1")))
	expect(t, "findings", findings(res), []string{"H-MAX/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/api: projectedPods=9 maxReplicas=8"})
	expect(t, "blind spots", unmeasured(t, res), nil)
}

// Without its autoscalers, a LimitRange or a VPA read, no projection is
// taken for one: the objects' own blind spot names its checks.
func TestProjectionUnread(t *testing.T) {
	const (
		half   = "containers: [{name: app, resources: {requests: {cpu: 500m}}}, {name: proxy}]"
		ranges = "AnswerCut kubernetes:shop/LimitRange" + rangeBlinds
	)
	for _, tc := range []struct {
		name, kind, version string
		containers          string
		blind               []string
		asked               bool
	}{
		{"autoscalers", hpaKind, scaling, bare, []string{"AnswerCut kubernetes:shop/HorizontalPodAutoscaler" + hpaBlinds}, false},
		{"limit ranges", rangeK, "v1", bare, []string{ranges, "AnswerUnknown Deployment/api: " + projected}, true},
		{"limit ranges, one container of two with a request", rangeK, "v1", half, []string{ranges, "AnswerUnknown Deployment/api: " + projected}, true},
		// The answers show the throttling of app, not of web.
		{"limit ranges, which may give a CPU limit", rangeK, "v1", strings.Replace(limitless, "name: app", "name: web", 1),
			[]string{ranges, "NoBaselineData Deployment/api: " + projected, "NoSeries Deployment/api: " + projected}, true},
		{"VPAs", vpaKind, vpaAPI, limitless, []string{"AnswerCut kubernetes:shop/VerticalPodAutoscaler" + vpaBlinds}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := collecttest.Objects([]byte(workload("api", tc.containers) + pdb("api", "api", fine)))
			if err != nil {
				t.Fatal(err)
			}
			cut := fail(list, tc.version, tc.kind, "", timeout)
			cut.Connector = conn
			replay, err := collecttest.NewReplay(parsed, []collecttest.Answer{cut})
			if err != nil {
				t.Fatal(err)
			}
			if replay, err = replay.With(answers()); err != nil {
				t.Fatal(err)
			}
			res, err := collect.Collect(t.Context(), replay, loaded(t, 100))
			if err != nil {
				t.Fatal(err)
			}
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
			expect(t, "findings", findings(res), nil)
			if asked := !slices.Contains(replay.Unused(), "Q-DATA shop, series 0"); asked != tc.asked {
				t.Errorf("its series were asked for: %t", asked)
			}
		})
	}
}

// One autoscaler that is not read, or that names something else, says
// nothing against the projection of the workloads whose own one was read;
// the others are projected only when it cannot be theirs.
func TestOneAutoscalerUnread(t *testing.T) {
	const (
		hmax   = "H-MAX/winter-sales/shop/Deployment/api Gives HorizontalPodAutoscaler/api: projectedPods=9 maxReplicas=8"
		hfix   = "H-FIX/winter-sales/shop/Deployment/web Tight Deployment/web: projectedPods=3 replicas=2"
		dnone  = "D-NONE/winter-sales/shop/Deployment/web Watch Deployment/web: pods=3"
		others = "[H-MAX H-HEAD H-REQ H-ACT H-FIX V-HPA]"
	)
	bare := workload("api", limitless) + pdb("api", "api", fine) + hpa("api", "api", cpuTarget, healthy) + workload("web", limitless)
	objects, evil := bare+pdb("web", "web", fine), hpa("evil", "web", cpuTarget, healthy)
	used := func() []collecttest.Series {
		return answers(is(collect.QueryCPU, apiRow+" 1.5, Deployment/web 0.7"), is(collect.QueryReplicas, apiRow+" 2, Deployment/web 2"),
			is(collect.QueryCPUByContainer, appRow+" 0.35, Deployment/web/app 0.35"), is(collect.QueryMemory, appRow+" 104857600, Deployment/web/app 104857600"))
	}
	for _, tc := range []struct {
		name, objects   string
		failing         []collecttest.Answer
		findings, blind []string
	}{
		{"every one read", objects, nil, []string{hmax, hfix}, nil},
		{"one not read", objects + hpa("odd", "web", cpuTarget, healthy), []collecttest.Answer{fail(get, scaling, hpaKind, "odd", timeout)}, []string{hmax},
			[]string{"AnswerCut kubernetes:shop/HorizontalPodAutoscaler/odd" + hpaBlinds, "AnswerUnknown Deployment/web: " + projected}},
		{"one without a target", objects + strings.Replace(hpa("odd", "web", cpuTarget, healthy), "name: web", "nom: web", 1), nil, []string{hmax},
			[]string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/odd" + hpaBlinds, "AnswerUnknown Deployment/web: " + projected}},
		{"one of a name no workload has", objects + hpa("odd", "Not_a_name", cpuTarget, healthy), nil, []string{hmax, hfix},
			[]string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/odd: " + others}},
		{"one that names its workload at another version", objects + strings.Replace(hpa("odd", "web", cpuTarget, healthy), "apps/v1", "apps/v1beta2", 1), nil, []string{hmax},
			[]string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/odd: [H-MAX H-HEAD H-REQ H-ACT H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE U-REQ U-LIM V-MAX V-HPA]", "AnswerUnknown Deployment/web: " + projected}},
		// Kubernetes 1.37 takes an empty version, and scales it by its group.
		{"at an empty version", objects + strings.Replace(hpa("odd", "web", cpuTarget, healthy), "apps/v1", "apps/", 1), nil, []string{hmax},
			[]string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/odd: [H-MAX H-HEAD H-REQ H-ACT H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE U-REQ U-LIM V-MAX V-HPA]", "AnswerUnknown Deployment/web: " + projected}},
		{"at what is no version: it scales nothing", bare + strings.Replace(evil, "apps/v1", "apps/v1/x", 1), nil, []string{hmax, hfix, dnone},
			[]string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/evil: " + others}},
		{"one of another group: it scales nothing here", bare + strings.Replace(evil, "apps/v1", "example.com/v1", 1), nil, []string{hmax, hfix, dnone},
			[]string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/evil: " + others}},
		{"of the core group", bare + strings.Replace(evil, "apps/v1", "v1", 1), nil, []string{hmax, hfix, dnone},
			[]string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/evil: " + others}},
		{"of a group that held Deployments once", bare + strings.Replace(evil, "apps/v1", "extensions/v1beta1", 1), nil, []string{hmax, hfix, dnone},
			[]string{"AnswerUnknown kubernetes:shop/HorizontalPodAutoscaler/evil: " + others}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 200), tc.objects, used(), tc.failing...)
			expect(t, "findings", findings(res), tc.findings)
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
		})
	}
}

// ProjectionByReplicas is of a projection: a workload has the note at the
// peaks it is projected at, and nowhere else.
func TestNotedWhereProjected(t *testing.T) {
	const both, winter = "winter-sales api, spring-sales api", "winter-sales api"
	scaled := workload("api", limitless) + pdb("api", "api", fine) + hpa("api", "api", memTarget, healthy)
	odd := strings.Replace(hpa("odd", "api", memTarget, healthy), "apps/v1", "apps/v1beta2", 1)
	unread := []collecttest.Answer{fail(get, scaling, hpaKind, "odd", timeout)}
	then := during(is(collect.QueryReplicas, apiRow+" 2"), "2026-12-24T00:00:00Z", "2026-12-25T00:00:00Z")
	for _, tc := range []struct {
		name, objects string
		series        []collecttest.Series
		failing       []collecttest.Answer
		want          string
	}{
		{"at both peaks", scaled, answers(), nil, both},
		{"no replicas in the baseline", scaled, answers(is(collect.QueryReplicas, "")), nil, ""},
		{"none in the one of a peak", scaled, answers(then, is(collect.QueryReplicas, "")), nil, winter},
		{"the query fails", scaled, answers(collecttest.Series{Query: collect.QueryReplicas, Namespace: shop, Fail: timeout}), nil, ""},
		{"scaled to zero, then and now", strings.Replace(scaled, "replicas: 2", "replicas: 0", 1),
			answers(is(collect.QueryReplicas, ""), is(collect.QueryCPU, "")), nil, ""},
		{"an autoscaler at another version", scaled + odd, answers(), nil, ""},
		{"no request, an autoscaler not read", workload("api", bare) + hpa("odd", "api", memTarget, healthy), answers(), unread, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, 100)
			spring := in.Spec.Peaks[0]
			spring.Name, spring.Start, spring.End = "spring-sales", at("2027-04-01T07:00:00Z"), at("2027-04-01T22:00:00Z")
			spring.Baseline = v1alpha1.PeakBaseline{From: new(at("2026-12-10T07:00:00Z")), To: new(at("2026-12-10T22:00:00Z"))}
			in.Spec.Peaks = append(in.Spec.Peaks, spring)
			var got []string
			for _, n := range reviewed(t, in, tc.objects, tc.series, tc.failing...).Notes {
				if n.Reason == v1alpha1.NoteProjectionByReplicas {
					got = append(got, string(n.Peak)+" "+n.Workload.Name)
				}
			}
			if s := strings.Join(got, ", "); s != tc.want {
				t.Errorf("noted at %q, want %q", s, tc.want)
			}
		})
	}
	// The objects alone say it too, but not of a workload they do not know.
	for name, tc := range map[string]struct {
		objects string
		failing []collecttest.Answer
		want    int
	}{
		"known":                  {scaled, nil, 1},
		"at another version":     {scaled + odd, nil, 0},
		"an autoscaler not read": {workload("api", bare) + hpa("odd", "api", memTarget, healthy), unread, 0},
	} {
		if got := review(t, input(shop), tc.objects, tc.failing...).Notes; len(got) != tc.want {
			t.Errorf("from the objects, %s: %d notes, want %d", name, len(got), tc.want)
		}
	}
}

// A connector not ready is not asked: every check on usage is blind.
func TestMetricsNotReady(t *testing.T) {
	in := loaded(t, 100)
	in.Metrics.NotReady = true
	in.Peaks = []v1alpha1.PeakName{nextPeak, pastPeak}
	res := reviewed(t, in, workload("api", limitless)+pdb("api", "api", fine), nil)
	expect(t, "blind spots", unmeasured(t, res), []string{
		"ConnectorNotReady prometheus: [P-HPA P-QUO P-PEND P-THR P-OOM P-MEM]",
		"ConnectorNotReady prometheus: [H-MAX H-HEAD H-FIX R-QUO R-HEAD R-LIM D-ZERO D-NONE N-CAP N-HEAD N-AUTO N-ADDR N-FIT U-REQ U-LIM V-MAX]"})
}

// The default baseline is the latest equivalent week already ended, its
// last samples in (spec 19 §3.2); a window that cannot be read is not asked
// for.
func TestDefaultBaseline(t *testing.T) {
	const none = "NoBaselineData prometheus:"
	for _, tc := range []struct {
		name, start, end, baseline string
		blind                      []string
	}{
		{"in three days: a week earlier", "2026-12-29T07:00:00Z", "2026-12-29T22:00:00Z", "2026-12-22T07:00:00Z/2026-12-22T22:00:00Z", nil},
		{"in three weeks: the week before is the last one ended", "2027-01-16T07:00:00Z", "2027-01-16T22:00:00Z", "2026-12-19T07:00:00Z/2026-12-19T22:00:00Z", nil},
		{"in progress", "2026-12-26T07:00:00Z", "2026-12-26T22:00:00Z", "2026-12-19T07:00:00Z/2026-12-19T22:00:00Z", nil},
		{"a week long", "2027-01-02T09:00:00Z", "2027-01-09T09:00:00Z", "2026-12-12T09:00:00Z/2026-12-19T09:00:00Z", nil},
		{"longer than a week", "2027-01-07T07:00:00Z", "2027-01-17T07:00:00Z", "2026-12-10T07:00:00Z/2026-12-20T07:00:00Z",
			[]string{none + "2026-12-13T07:00:00Z/2026-12-20T07:00:00Z: " + projected}},
		{"its window ended 5 minutes ago", "2027-01-02T07:00:00Z", "2027-01-02T08:55:00Z", "2026-12-26T07:00:00Z/2026-12-26T08:55:00Z", nil},
		{"a second less: a week earlier still", "2027-01-02T07:00:00Z", "2027-01-02T08:55:01Z", "2026-12-19T07:00:00Z/2026-12-19T08:55:01Z", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, 100)
			in.Spec.Peaks = []v1alpha1.Peak{{Name: "p", Start: at(tc.start), End: at(tc.end), LoadPercent: 100}}
			res := reviewed(t, in, workload("api", limitless)+pdb("api", "api", fine), answers())
			if len(res.Peaks) != 1 || res.Peaks[0].Baseline != tc.baseline {
				t.Errorf("peaks = %+v, want the baseline %s", res.Peaks, tc.baseline)
			}
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
		})
	}

	// A past peak's own window is what is read; its baseline is only said.
	in := loaded(t, 100)
	in.Peaks = []v1alpha1.PeakName{pastPeak}
	res := reviewed(t, in, "", []collecttest.Series{during(is(collect.QuerySamples, ""), "2026-11-27T07:00:00Z", "2026-11-27T23:00:00Z")})
	if res.Peaks[0].Baseline != "2026-11-20T07:00:00Z/2026-11-20T23:00:00Z" {
		t.Errorf("a past peak's baseline = %s", res.Peaks[0].Baseline)
	}
	expect(t, "a past peak out of the data", unmeasured(t, res), []string{"NoDataInWindow prometheus:shop/2026-11-27T07:00:00Z/2026-11-27T23:00:00Z: " + pastAll})

	// A window named by hand is taken as it is, and not read too early.
	in = loaded(t, 100)
	in.Spec.Peaks[0].Baseline = v1alpha1.PeakBaseline{From: new(at("2026-12-26T07:00:00Z")), To: new(at("2026-12-26T08:56:00Z"))}
	res = reviewed(t, in, workload("api", limitless)+pdb("api", "api", fine), nil)
	expect(t, "a window just ended", unmeasured(t, res), []string{none + "2026-12-26T07:00:00Z/2026-12-26T08:56:00Z: " + projected})
	in.Now = in.Now.Add(time.Minute)
	res = reviewed(t, in, workload("api", limitless)+pdb("api", "api", fine), answers())
	expect(t, "a minute later", unmeasured(t, res), nil)
}

const pastAll = "[P-HPA P-QUO P-PEND P-THR P-OOM P-MEM]"

// The checks on a past peak (spec 19 §5.1), each at its bound.
func TestPastPeaks(t *testing.T) {
	const (
		id  = "/autumn-sales/shop/"
		api = "Deployment/api"
		// scaler is apart from its fact: together they read as a secret.
		scaler = "HorizontalPodAutoscaler/api"
		// 90 % of 512 MiB, and a byte less.
		near, under = "483183821", "483183820"
	)
	for _, tc := range []struct {
		name            string
		series          collecttest.Series
		findings, blind []string
	}{
		{name: "nothing gave", series: is(collect.QueryAtMaximum, "api 0")},
		{name: "at the maximum for 5 minutes", series: is(collect.QueryAtMaximum, "api 5"),
			findings: []string{"P-HPA" + id + scaler + " Gave " + scaler + ": secondsAtMaximum=300"}},
		{name: "at the maximum for 4 minutes", series: is(collect.QueryAtMaximum, "api 4")},
		{name: "a quota reached", series: is(collect.QueryQuotas, "team/pods 1"), findings: []string{"P-QUO" + id + "ResourceQuota/team Gave ResourceQuota/team: usedPercent=100"}},
		{name: "one a float writes a little under", series: is(collect.QueryQuotas, "team/pods 0.9999999999999999"),
			findings: []string{"P-QUO" + id + "ResourceQuota/team Gave ResourceQuota/team: usedPercent=100"}},
		{name: "within 10 % of it", series: is(collect.QueryQuotas, "team/limits.cpu 0.9"),
			findings: []string{"P-QUO" + id + "ResourceQuota/team WouldHaveGiven ResourceQuota/team: usedPercent=90"}},
		{name: "a little under", series: is(collect.QueryQuotas, "team/requests.memory 0.89999999999999991"),
			findings: []string{"P-QUO" + id + "ResourceQuota/team WouldHaveGiven ResourceQuota/team: usedPercent=90"}},
		{name: "past them, rounded up", series: is(collect.QueryQuotas, "team/requests.cpu 0.901"),
			findings: []string{"P-QUO" + id + "ResourceQuota/team WouldHaveGiven ResourceQuota/team: usedPercent=91"}},
		{name: "further than 10 %", series: is(collect.QueryQuotas, "team/pods 0.8999")},
		{name: "the worst of a quota's resources", series: is(collect.QueryQuotas, "team/cpu 0.95, team/memory 0.2, team/pods 1.5"),
			findings: []string{"P-QUO" + id + "ResourceQuota/team Gave ResourceQuota/team: usedPercent=95 usedPercent=150"}},
		{name: "a resource it does not check", series: is(collect.QueryQuotas, "team/count/deployments.apps 1")},
		{name: "a quota of zero in use", series: is(collect.QueryQuotas, "team/pods +Inf"), findings: []string{"P-QUO" + id + "ResourceQuota/team Gave ResourceQuota/team: quotaOfZeroUsed=1"}},
		{name: "a quota of zero, unused", series: is(collect.QueryQuotas, "team/pods NaN"), blind: []string{"NoSeries prometheus:shop/ResourceQuota/team: [P-QUO]"}},
		{name: "Pending for 5 minutes", series: is(collect.QueryPending, api+" 5"), findings: []string{"P-PEND" + id + api + " Gave " + api + ": secondsPending=300"}},
		{name: "Pending for 4 minutes", series: is(collect.QueryPending, api+" 4")},
		{name: "throttled past a quarter", series: is(collect.QueryThrottled, api+"/app 0.251"), findings: []string{"P-THR" + id + api + " Gave " + api + ": throttledPercent=26"}},
		{name: "at a quarter, which a float may write a little under", series: is(collect.QueryThrottled, api+"/app 0.24999999999999997"),
			findings: []string{"P-THR" + id + api + " Gave " + api + ": throttledPercent=25"}},
		{name: "under it", series: is(collect.QueryThrottled, api+"/app 0.2499")},
		{name: "killed for its memory", series: is(collect.QueryOOMKilled, api+"/app 0, StatefulSet/db/db 1"), findings: []string{"P-OOM" + id + "StatefulSet/db Gave StatefulSet/db: oomKilled=1"}},
		{name: "memory within 10 % of the limit", series: is(collect.QueryMemory, api+"/app "+near),
			findings: []string{"P-MEM" + id + api + " WouldHaveGiven " + api + ": workingSet=" + near + " memoryLimit=536870912"}},
		{name: "a byte less", series: is(collect.QueryMemory, api+"/app "+under)},

		{name: "no autoscaler seen", series: is(collect.QueryAtMaximum, ""), blind: []string{"NoSeries prometheus:shop/Q-HPA: [P-HPA]"}},
		{name: "no quota seen", series: is(collect.QueryQuotas, ""), blind: []string{"NoSeries prometheus:shop/Q-QUO: [P-QUO]"}},
		{name: "no pod phase seen", series: is(collect.QueryReplicas, ""), blind: []string{"NoSeries prometheus:shop/Q-REP: [P-PEND]"}},
		{name: "a CPU limit and no throttling series", series: is(collect.QueryThrottled, ""), blind: []string{"NoSeries " + api + ": [P-THR]"}},
		{name: "one that is not a number", series: is(collect.QueryThrottled, api+"/app NaN"), blind: []string{"NoSeries " + api + ": [P-THR]"}},
		{name: "a memory limit and no working set", series: is(collect.QueryMemory, ""), blind: []string{"NoSeries " + api + ": [P-MEM]"}},
		{name: "no limit seen", series: is(collect.QueryLimits, ""), blind: []string{"NoSeries prometheus:shop/Q-LIM: [P-THR P-MEM]"}},
		{name: "a workload seen by its Running pods alone", series: is(collect.QueryReplicas, api+" 2, Deployment/web 1"), blind: []string{"NoDataInWindow Deployment/web: [P-THR P-MEM]", "NoSeries Deployment/web: [P-OOM]"}},
		{name: "one that shows CPU use and no container", series: is(collect.QueryCPU, api+" 0.7, Deployment/web 0.1"), blind: []string{"NoSeries Deployment/web: [P-THR P-OOM P-MEM]"}},
		{name: "one without a Running pod", series: is(collect.QueryReplicas, api+" 2, Deployment/web 0")},
		{name: "none killed", series: is(collect.QueryOOMKilled, api+"/app 0, StatefulSet/db/db 0")},
		{name: "no restart counted", series: is(collect.QueryOOMKilled, ""), blind: []string{"NoSeries prometheus:shop/Q-OOM: [P-OOM]"}},
		{name: "a restart for a reason no series tells", series: is(collect.QueryOOMKilled, api+"/app 0.5"), blind: []string{"NoSeries " + api + ": [P-OOM]"}},
		{name: "beside a container killed for its memory", series: is(collect.QueryOOMKilled, api+"/app 0.5, "+api+"/proxy 1"),
			findings: []string{"P-OOM" + id + api + " Gave " + api + ": oomKilled=1"}, blind: []string{"NoSeries " + api + ": [P-OOM]"}},
		{name: "a workload without a count of its restarts", series: is(collect.QueryOOMKilled, "StatefulSet/db/db 0"), blind: []string{"NoSeries " + api + ": [P-OOM]"}},
		{name: "a value it cannot have", series: is(collect.QueryOOMKilled, api+"/app 2"), blind: []string{"AnswerUnknown prometheus:shop/Q-OOM: [P-OOM]"}},
		{name: "no limit, no series", series: is(collect.QueryLimits, "StatefulSet/db/db/cpu 1"), blind: []string{"NoSeries StatefulSet/db: [P-THR]"}},
		{name: "a container gone before the end: its limit is not known", series: is(collect.QueryMemory, api+"/app 1, "+api+"/old 1"), blind: []string{"NoSeries " + api + ": [P-THR P-OOM P-MEM]"}},
		{name: "seen by its throttling alone", series: is(collect.QueryThrottled, api+"/app 0, "+api+"/old 0"), blind: []string{"NoSeries " + api + ": [P-OOM P-MEM]"}},
		{name: "a container that never ran", series: is(collect.QueryThrottled, api+"/app 0, "+api+"/old NaN"), blind: []string{"NoSeries " + api + ": [P-THR P-MEM]"}},
		{name: "a container seen by its request alone", series: is(collect.QueryRequests, api+"/app/cpu 0.5, "+api+"/proxy/cpu 0.5"), blind: []string{"NoSeries " + api + ": [P-OOM]"}},
		{name: "a workload that stays Pending: a request, and no container that ran", series: is(collect.QueryRequests, api+"/app/cpu 0.5, Deployment/web/app/cpu 0.5")},
		{name: "no use in one part of six", series: during(is(collect.QueryCPU, ""), "2026-11-27T07:00:00Z", "2026-11-27T09:40:00Z"), blind: []string{"NoDataInWindow " + api + ": [P-THR P-MEM]"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, 100)
			in.Peaks = []v1alpha1.PeakName{pastPeak}
			res := reviewed(t, in, "", answers(tc.series))
			expect(t, "findings", findings(res), tc.findings)
			expect(t, "blind spots", unmeasured(t, res), tc.blind)
			if len(res.Verdicts) > 0 || len(res.Changes) > 0 {
				t.Errorf("a past peak has a verdict %v or a change %v", res.Verdicts, res.Changes)
			}
			admitted(t, res)
		})
	}

	// 90 % of 1,000 bytes is 900.
	for used, want := range map[string][]string{"899": nil, "900": {"P-MEM" + id + api + " WouldHaveGiven " + api + ": workingSet=900 memoryLimit=1000"}} {
		t.Run(used+" bytes of 1000", func(t *testing.T) {
			in := loaded(t, 100)
			in.Peaks = []v1alpha1.PeakName{pastPeak}
			res := reviewed(t, in, "", answers(is(collect.QueryMemory, api+"/app "+used), is(collect.QueryLimits, api+"/app/memory 1000, "+api+"/app/cpu 1")))
			expect(t, "findings", findings(res), want)
			expect(t, "blind spots", unmeasured(t, res), nil)
		})
	}
	t.Run("no phase read: a request says enough", func(t *testing.T) {
		in := loaded(t, 100)
		in.Peaks = []v1alpha1.PeakName{pastPeak}
		res := reviewed(t, in, "", answers(collecttest.Series{Query: collect.QueryReplicas, Namespace: shop, Fail: timeout}, is(collect.QueryRequests, api+"/app/cpu 0.5, Deployment/web/app/cpu 0.5")))
		expect(t, "blind spots", unmeasured(t, res), []string{"AnswerCut prometheus:shop/Q-REP: [P-PEND]", "NoSeries Deployment/web: [P-OOM]"})
	})
	// Of proxy nothing says whether it has a limit: what does was not read.
	for _, query := range []collect.QueryID{collect.QueryLimits, collect.QueryRequests} {
		t.Run(string(query)+" not read", func(t *testing.T) {
			in := loaded(t, 100)
			in.Peaks = []v1alpha1.PeakName{pastPeak}
			res := reviewed(t, in, "", answers(collecttest.Series{Query: query, Namespace: shop, Fail: timeout}, is(collect.QueryMemory, api+"/app 1, "+api+"/proxy 1"), is(collect.QueryOOMKilled, api+"/app 0, "+api+"/proxy 0")))
			expect(t, "findings", findings(res), nil)
			expect(t, "blind spots", unmeasured(t, res), []string{"AnswerCut prometheus:shop/" + string(query) + ": [P-THR P-MEM]"})
		})
	}
	t.Run("a part without samples: what the rest shows still gave", func(t *testing.T) {
		in := loaded(t, 100)
		in.Peaks = []v1alpha1.PeakName{pastPeak}
		res := reviewed(t, in, "", answers(during(is(collect.QuerySamples, ""), "2026-11-27T07:00:00Z", "2026-11-27T09:40:00Z"), is(collect.QueryAtMaximum, "api 60")))
		expect(t, "findings", findings(res), []string{"P-HPA" + id + scaler + " Gave " + scaler + ": secondsAtMaximum=3600"})
		expect(t, "blind spots", unmeasured(t, res), []string{"NoDataInWindow prometheus:shop/2026-11-27T07:00:00Z/2026-11-27T23:00:00Z: " + pastAll})
	})
	t.Run("ended less than 5 minutes ago: not read yet", func(t *testing.T) {
		in := loaded(t, 100)
		in.Peaks, in.Now = []v1alpha1.PeakName{pastPeak}, at("2026-11-27T23:04:59Z").Time
		res := reviewed(t, in, "", nil)
		expect(t, "blind spots", unmeasured(t, res), []string{"NoDataInWindow prometheus:2026-11-27T07:00:00Z/2026-11-27T23:00:00Z: " + pastAll})
	})
	t.Run("past 20 facts, the first one counts them all", func(t *testing.T) {
		rows := make([]string, 30)
		for i := range rows {
			rows[i] = fmt.Sprintf("%s/c%02d 0.5", api, i)
		}
		in := loaded(t, 100)
		in.Peaks = []v1alpha1.PeakName{pastPeak}
		res := reviewed(t, in, "", answers(is(collect.QueryThrottled, strings.Join(rows, ", ")), is(collect.QueryMemory, ""), is(collect.QueryRequests, ""), is(collect.QueryLimits, "")))
		// The percentages are one value: what tells them apart is their source.
		if len(res.Findings) != 1 || len(res.Findings[0].Facts) > 20 || res.Findings[0].Facts[0] != (v1alpha1.PeakFact{Name: "factsOmitted", Value: "30", From: "Q-THR[c00]"}) {
			t.Errorf("findings = %v", findings(res))
		}
		admitted(t, res)
	})
}
