// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

const (
	// oneNode has 10 cores, 64 GiB and 110 pods, of which 8 GiB and 22 pods
	// are taken, two of them on its own network.
	oneNode  = "node-a/cpu 10, node-a/memory 6.8719476736e+10, node-a/pods 110"
	taken    = "node-a/false 20, node-a/true 2"
	oneRange = "node-a/10.42.0.0/24 1"
	// lacksHalf is the finding of a peak that lacks half a core.
	lacksHalf = "N-CAP Gives: cpuShortfall=0.5 cpuAdded=2 cpuPlaced=8.5 cpuCapacity=10"
	// openNodes are two that take any pod.
	openNodes = "node-a 0, node-b 0"
	// unknownRoom and uncounted are what a peak says of a room or a need it
	// does not know.
	unknownRoom = "NodeAutoscalingUnknown nodes: [N-CAP N-HEAD N-AUTO]"
	uncounted   = "AnswerUnknown nodes: workloads not counted: " + nodeLayer
	// The cluster autoscaler at its defaults, with three nodes of five.
	fiveNodes = "max_nodes_count 5, nodes_count/ready 3"
	noLimits  = ", cpu_limits_cores/maximum 320000, cluster_cpu_current_cores 10, memory_limits_bytes/maximum 6.4e+15, cluster_memory_current_bytes 6.8719476736e+10"
	// noMemoryLimit is the same for memory alone.
	noMemoryLimit = ", memory_limits_bytes/maximum 6.4e+15, cluster_memory_current_bytes 6.8719476736e+10"
	tenPods       = "status: {replicas: 2, readyReplicas: 2}"

	// The cores placed that leave too few for the peak, and too few for its
	// margin alone; and the change that gives the first ones room.
	lacking  = "8.5"
	tightly  = "7.5"
	addCores = "change - : 1.5 cores, closes N-CAP"

	isReady    = string(v1alpha1.PeakReady)
	isAtRisk   = string(v1alpha1.PeakAtRisk)
	isUnknown  = string(v1alpha1.PeakUnknown)
	isNotReady = string(v1alpha1.PeakNotReady)
)

// placed is a node with the default figures and so many cores requested on
// it. Each of api's pods asks for half a core and 256 MiB; three times the
// load needs six, and eight with the margin, where two run: two cores more,
// and three with the margin.
func placed(cores string, others ...collecttest.Series) []collecttest.Series {
	out := slices.Clone(others)
	for _, s := range []struct {
		id   collect.QueryID
		rows string
	}{
		{collect.QueryNodeAllocatable, oneNode}, {collect.QueryNodePods, taken}, {collect.QueryNodeRanges, oneRange}, {collect.QueryNodeTaints, "node-a 0"},
		{collect.QueryNodeRequested, "node-a/cpu " + cores + ", node-a/memory 8.589934592e+09"},
	} {
		if !slices.ContainsFunc(others, func(o collecttest.Series) bool { return o.Query == s.id }) {
			out = append(out, across(s.id, s.rows))
		}
	}
	return answers(out...)
}

// across is the answer to a query on the cluster.
func across(id collect.QueryID, rows string) collecttest.Series {
	s := is(id, rows)
	s.Namespace = ""
	return s
}

func pool(name, spec, status, ready string) string {
	return fmt.Sprintf(`---
apiVersion: karpenter.sh/v1
kind: NodePool
metadata: {name: %s}
spec: {%s}
status: {%s, conditions: [{type: Initialized, status: 'True'}, {type: Ready, status: '%s'}]}
`, name, spec, status, ready)
}

const used = "resources: {cpu: '8', memory: 32Gi}, nodes: 2"

// ofNodes writes what a result says of the nodes: the findings, the changes,
// the blind spots, and the peak's verdict.
func ofNodes(t *testing.T, res collect.Result) []string {
	t.Helper()
	admitted(t, res)
	var out []string
	for _, f := range findings(res) {
		if strings.HasPrefix(f, "N-") {
			out = append(out, strings.ReplaceAll(f, "/winter-sales", ""))
		}
	}
	for _, c := range res.Changes {
		if c.Kind != v1alpha1.ChangeAddNodeCapacity {
			continue
		}
		on := "-"
		if c.Target != nil {
			on = c.Target.Group + "/" + c.Target.Kind + "/" + c.Target.Name
		}
		out = append(out, fmt.Sprintf("change %s %s: %s, closes %s", on, c.Field, c.To, strings.ReplaceAll(strings.Join(c.Closes, " "), "/winter-sales", "")))
	}
	out = append(out, unmeasured(t, res)...)
	return append(out, string(res.Verdicts[0].Verdict))
}

// aside is placed, with one of the ten cores on a second node, which is full:
// a new node may be as small as that one, and holds two of api's pods.
func aside(t *testing.T, cores string, scaler collecttest.Series) []collecttest.Series {
	t.Helper()
	n, err := strconv.ParseFloat(cores, 64)
	if err != nil {
		t.Fatal(err)
	}
	return placed("", scaler, across(collect.QueryNodeTaints, openNodes), across(collect.QueryNodeRanges, oneRange+", node-b/10.42.1.0/24 1"),
		across(collect.QueryNodeAllocatable, "node-a/cpu 9, node-a/memory 6.442450944e+10, node-a/pods 100, node-b/cpu 1, node-b/memory 4.294967296e+09, node-b/pods 10"),
		across(collect.QueryNodeRequested, fmt.Sprintf("node-a/cpu %g, node-a/memory 7.589934592e+09, node-b/cpu 1, node-b/memory 1e+09", n-1)))
}

// The five rules of spec 19 §5.5, on a cluster of two nodes whose free cores
// are the difference, with each kind of autoscaler. Every number is worked
// out by hand.
func TestNodeAutoscaling(t *testing.T) {
	const (
		short     = "cpuShortfall=0.5 cpuAdded=2 cpuPlaced=8.5 cpuCapacity=10"
		tight     = "cpuShortfall=0.5 cpuAddedWithMargin=3 cpuPlaced=7.5 cpuCapacity=10"
		spare     = "cpuShortfall=1.5 cpuAddedWithMargin=3 cpuPlaced=8.5 cpuCapacity=10"
		casNodes  = "cluster_autoscaler_max_nodes_count"
		casCores  = "cluster_autoscaler_cpu_limits_cores"
		onPool    = "karpenter.sh/NodePool/general spec.limits"
		tenCores  = "limits: {cpu: '10', memory: 100Gi}"
		allGroups = "max_nodes_count 20, nodes_count/ready 9, node_group_max_count/pool-1 10, node_group_target_count/pool-1 8, node_group_max_count/pool-2 10, node_group_target_count/pool-2 10"
	)
	object := pool("general", tenCores, used, "True")
	for _, tc := range []struct {
		name, cores, scaler, pools string
		want                       []string
	}{
		{"it fits, with the margin", "7", "", "", []string{isReady}},
		{"rule 1: no autoscaler, the margin alone", tightly, "", "", []string{"N-HEAD Tight: " + tight, "change - : 0.5 cores, closes N-HEAD", unknownRoom, isUnknown}},
		{"rule 1: no autoscaler", lacking, "", "", []string{"N-CAP Gives: " + short, addCores, unknownRoom, isNotReady}},

		{"rule 2: a static pool", lacking, "", pool("general", "replicas: 3", used, "True"),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0", addCores, isNotReady}},
		{"rule 2: a pool at its nodes", lacking, "", pool("general", "limits: {nodes: '2'}", used, "True"),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0 nodeRoom=0", "change " + onPool + ": 1.5 cores, closes N-CAP", isNotReady}},
		{"rule 2: a pool without memory left", lacking, "", pool("general", "limits: {cpu: '100', memory: 32Gi}", used, "True"),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0", "change " + onPool + ": 1.5 cores, closes N-CAP", isNotReady}},
		{"rule 2: a pool that is not ready", lacking, "", pool("general", tenCores, used, "False"),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0", addCores, isNotReady}},
		{"rule 2: a pool that goes away", lacking, "", strings.Replace(object, "{name: general}", "{name: general, deletionTimestamp: '2026-12-26T08:00:00Z'}", 1),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0", addCores, isNotReady}},
		{"rule 2, unsure: a pool whose readiness is unknown", lacking, "", pool("general", tenCores, used, isUnknown),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0", addCores, unknownRoom, isNotReady}},
		{"rule 2, unsure: a pool that does not say its readiness", lacking, "", strings.Replace(object, "{type: Ready, status: 'True'}", "{type: Drifted, status: 'True'}", 1),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0", addCores, unknownRoom, isNotReady}},
		{"rule 2, unsure: a pool that does not say its use", lacking, "", pool("general", tenCores, "nodes: 2", "True"),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0", "change " + onPool + ": 1.5 cores, closes N-CAP", unknownRoom, isNotReady}},
		{"rule 2, unsure: a pool that does not say its nodes", lacking, "", pool("general", "limits: {nodes: '5'}", "resources: {cpu: '8', memory: 32Gi}", "True"),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0 nodeRoom=0", "change " + onPool + ": 1.5 cores, closes N-CAP", unknownRoom, isNotReady}},
		{"rule 2: every node group is full", lacking, "max_nodes_count 10, nodes_count/ready 9, node_group_max_count/pool-1 10, node_group_target_count/pool-1 10" + noLimits, "",
			[]string{"N-CAP Gives: " + short + " cpuRoom=0 nodeRoom=0 nodeGroupRoom=0", "change - " + casNodes + ": 1.5 cores, closes N-CAP", isNotReady}},
		{"rule 2: the total of nodes is reached", lacking, "max_nodes_count 9, nodes_count/ready 9, node_group_max_count/pool-1 10, node_group_target_count/pool-1 8" + noLimits, "",
			[]string{"N-CAP Gives: " + short + " cpuRoom=0 nodeRoom=0 nodeGroupRoom=2", "change - " + casNodes + ": 1.5 cores, closes N-CAP", isNotReady}},
		{"rule 2, unsure: as many nodes in all as the groups may have", lacking, "max_nodes_count 5, nodes_count/ready 3, nodes_count/unready 1, nodes_count/notStarted 1" + noLimits, "",
			[]string{"N-CAP Gives: " + short + " cpuRoom=0 nodeRoom=0", "change - " + casNodes + ": 1.5 cores, closes N-CAP", unknownRoom, isNotReady}},
		{"rule 2: the autoscaler's cores are reached", lacking, fiveNodes + strings.Replace(noLimits, "320000", "10", 1), "",
			[]string{"N-CAP Gives: " + short + " cpuRoom=0 nodeRoom=2", "change - " + casCores + ": 1.5 cores, closes N-CAP", isNotReady}},

		{"rule 2: the autoscaler's memory is reached", lacking, fiveNodes + strings.Replace(noLimits, "6.4e+15", "6.8719476736e+10", 1), "",
			[]string{"N-CAP Gives: " + short + " cpuRoom=0 nodeRoom=2", "change - cluster_autoscaler_memory_limits_bytes: 1.5 cores, closes N-CAP", isNotReady}},

		{"rule 3: within a pool's room", lacking, "", object, []string{"N-AUTO Watch: " + short + " cpuRoom=2", isReady}},
		{"rule 3: the margin past a pool's room", "9", "", pool("general", "limits: {cpu: '9500m'}", used, "True"),
			[]string{"N-HEAD Tight: cpuShortfall=2 cpuAddedWithMargin=3 cpuPlaced=9 cpuCapacity=10 cpuRoom=1.5",
				"N-AUTO Watch: cpuShortfall=1 cpuAdded=2 cpuPlaced=9 cpuCapacity=10 cpuRoom=1.5", "change " + onPool + ": 0.5 cores, closes N-HEAD", isAtRisk}},
		{"rule 3: past a pool's room", lacking, "", pool("general", "limits: {cpu: '8250m'}", used, "True"),
			[]string{"N-CAP Gives: " + short + " cpuRoom=0.25", "change " + onPool + ": 1.25 cores, closes N-CAP", isNotReady}},
		// One pod has no place, and asks for half a core.
		{"rule 3: the rooms of two pools add up, and neither has a pod's", lacking, "", pool("general", "limits: {cpu: '8300m'}", used, "True") + pool("spot", "limits: {cpu: '8250m'}", used, "True"),
			[]string{"N-HEAD Tight: " + spare + " cpuRoom=0.55", "N-AUTO Watch: " + short + " cpuRoom=0.55", "change - : 0.95 cores, closes N-HEAD", unknownRoom, isUnknown}},
		{"rule 3: the rooms of two pools add up, and one has a node's", lacking, "", pool("general", "limits: {cpu: '9'}", used, "True") + pool("spot", "limits: {cpu: '8250m'}", used, "True"),
			[]string{"N-HEAD Tight: " + spare + " cpuRoom=1.25", "N-AUTO Watch: " + short + " cpuRoom=1.25", "change - : 0.25 cores, closes N-HEAD", isAtRisk}},
		{"rule 3: within the autoscaler's room", lacking, fiveNodes + strings.Replace(noLimits, "320000", "12", 1), "",
			[]string{"N-AUTO Watch: " + short + " cpuRoom=2 nodeRoom=2", isReady}},
		{"rule 3: past the autoscaler's room", lacking, fiveNodes + strings.Replace(noLimits, "320000", "10.25", 1), "",
			[]string{"N-CAP Gives: " + short + " cpuRoom=0.25 nodeRoom=2", "change - " + casCores + ": 1.25 cores, closes N-CAP", isNotReady}},
		{"rule 3: a pool and the autoscaler", lacking, fiveNodes + strings.Replace(noLimits, "320000", "11", 1), pool("general", "limits: {cpu: '9'}", used, "True"),
			[]string{"N-AUTO Watch: " + short + " cpuRoom=2 nodeRoom=2", isReady}},
		{"rule 3, unsure: the autoscaler does not say its cores", lacking, fiveNodes + ", memory_limits_bytes/maximum 6.4e+15", "",
			[]string{"N-CAP Gives: " + short + " cpuRoom=0 nodeRoom=2", "change - " + casCores + ": 1.5 cores, closes N-CAP", unknownRoom, isNotReady}},

		{"rule 4: a pool without a limit", lacking, "", pool("general", "limits: {memory: 100Gi}", used, "True"),
			[]string{"N-AUTO Watch: " + short + " cpuRoom=unbounded", unknownRoom, isUnknown}},
		{"rule 4: the margin alone", tightly, "", pool("general", "weight: 10", used, "True"),
			[]string{"N-AUTO Watch: " + tight + " cpuRoom=unbounded", unknownRoom, isUnknown}},
		{"rule 4: an autoscaler at its defaults", lacking, fiveNodes + noLimits, "",
			[]string{"N-AUTO Watch: " + short + " cpuRoom=unbounded nodeRoom=2", unknownRoom, isUnknown}},
		{"rule 4: node groups that say their own", lacking, allGroups + noLimits, "",
			[]string{"N-AUTO Watch: " + short + " cpuRoom=unbounded nodeRoom=2 nodeGroupRoom=2 nodeGroupRoom=0", unknownRoom, isUnknown}},

		{"a pool of a cluster that has none", lacking, "", "---\n", []string{"N-CAP Gives: " + short, addCores, unknownRoom, isNotReady}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, 300)
			in.Clusters[0].Endpoint.CoachNodePools = tc.pools != ""
			res := reviewed(t, in, ready+strings.TrimPrefix(tc.pools, "---\n---\n"), aside(t, tc.cores, across(collect.QueryNodeAutoscaler, tc.scaler)))
			expect(t, "the nodes", ofNodes(t, res), tc.want)
		})
	}
}

// ready is api, scaled up to eight pods, its two pods ready.
var ready = strings.Replace(workload("api", requested), "status: {replicas: 2}", tenPods, 1) + hpa("api", "api", cpuTarget, healthy) + pdb("api", "api", fine)

// The pods a node holds, by its own maximum and by the addresses of its
// range. Four pods are added, six with the margin.
func TestPodsPerNode(t *testing.T) {
	const byRange = " podAddresses=assumes pod addresses from each node's pod range (host-local allocation)"
	pods := func(n string) collecttest.Series {
		return across(collect.QueryNodeAllocatable, strings.Replace(oneNode, "pods 110", "pods "+n, 1))
	}
	cidr := func(rows string) collecttest.Series { return across(collect.QueryNodeRanges, rows) }
	for _, tc := range []struct {
		name    string
		objects string
		series  []collecttest.Series
		pools   string
		want    []string
	}{
		{"exactly enough", ready, []collecttest.Series{pods("28")}, "", []string{isReady}},
		{"rule 1: one too few", ready, []collecttest.Series{pods("25")}, "",
			[]string{"N-CAP Gives: podsShortfall=1 podsAdded=4 podsPlaced=22 podsCapacity=25", "change - : 3 pods, closes N-CAP", unknownRoom, isNotReady}},
		{"rule 2: no node can come", ready, []collecttest.Series{pods("25")}, pool("general", "replicas: 3", used, "True"),
			[]string{"N-CAP Gives: podsShortfall=1 podsAdded=4 podsPlaced=22 podsCapacity=25", "change - : 3 pods, closes N-CAP", isNotReady}},
		{"rule 5: a node can come", ready, []collecttest.Series{pods("25")}, pool("general", "limits: {cpu: '100'}", used, "True"),
			[]string{"N-AUTO Watch: podsShortfall=1 podsAdded=4 podsPlaced=22 podsCapacity=25", unknownRoom, isUnknown}},
		// A /27 has 32 addresses, 29 for pods: 20 are taken and six come.
		{"a range large enough", ready, []collecttest.Series{cidr("node-a/10.42.0.0/27 1")}, "", []string{isReady}},
		// A /28 has 13, which the 20 placed fill: the four that come lack four.
		// One of 30 or more leaves none.
		{"a range too small", ready, []collecttest.Series{cidr("node-a/10.42.0.0/28 1")}, "",
			[]string{"N-ADDR Tight: podsShortfall=4 podsAdded=4 podsPlaced=13 podsCapacity=13" + byRange, isAtRisk}},
		{"a range of one address", ready, []collecttest.Series{cidr("node-a/10.42.0.0/32 1")}, "",
			[]string{"N-ADDR Tight: podsShortfall=4 podsAdded=4 podsPlaced=0 podsCapacity=0" + byRange, isAtRisk}},
		{"a range too small for the margin", ready, []collecttest.Series{cidr("node-a/10.42.0.0/27 1"), across(collect.QueryNodePods, "node-a/false 24")}, "",
			[]string{"N-ADDR Tight: podsShortfall=1 podsAddedWithMargin=6 podsPlaced=24 podsCapacity=29" + byRange, isAtRisk}},
		{"pods on the host's network take no address", strings.Replace(ready, "spec: {containers", "spec: {hostNetwork: true, containers", 1),
			[]collecttest.Series{cidr("node-a/10.42.0.0/27 1"), across(collect.QueryNodePods, "node-a/false 29, node-a/true 2")}, "", []string{isReady}},
		{"both the range and the pods", ready, []collecttest.Series{pods("25"), cidr("node-a/10.42.0.0/28 1")}, "",
			[]string{"N-CAP Gives: podsShortfall=4 podsAdded=4 podsPlaced=13 podsCapacity=13" + byRange, "change - : 6 pods, closes N-CAP", unknownRoom, isNotReady}},
		{"a range in IPv6", ready, []collecttest.Series{cidr("node-a/fd00:10:42::/126 1")}, "", []string{isReady}},
		{"no range", ready, []collecttest.Series{cidr("node-a 1")}, "", []string{"PodIPsNotRead prometheus:nodes/node-a: [N-ADDR]", isReady}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, 300)
			in.Clusters[0].Endpoint.CoachNodePools = tc.pools != ""
			expect(t, "the nodes", ofNodes(t, reviewed(t, in, tc.objects+tc.pools, placed("5", tc.series...))), tc.want)
		})
	}
}

// Memory counts as CPU does, the nodes add up, and one finding holds what
// every resource lacks.
func TestNodesTogether(t *testing.T) {
	const two = "node-a/cpu 5.5, node-b/cpu 4.5, node-a/memory 5e+09, node-b/memory 5e+09, node-a/pods 12, node-b/pods 13"
	res := reviewed(t, loaded(t, 300), ready, placed("", across(collect.QueryNodeAllocatable, two), across(collect.QueryNodeRanges, "node-a/10.42.0.0/24 1, node-b/10.42.1.0/24 1"), across(collect.QueryNodeTaints, openNodes),
		across(collect.QueryNodeRequested, "node-a/cpu 4.1, node-b/cpu 4.4, node-a/memory 5e+09, node-b/memory 4.5e+09"), across(collect.QueryNodePods, "node-a/false 10, node-a/true 2, node-b/false 10")))
	expect(t, "the nodes", ofNodes(t, res), []string{
		"N-CAP Gives: cpuShortfall=0.5 cpuAdded=2 cpuPlaced=8.5 cpuCapacity=10 " +
			"memoryShortfall=573741824 memoryAdded=1073741824 memoryPlaced=9500000000 memoryCapacity=10000000000 " +
			"podsShortfall=1 podsAdded=4 podsPlaced=22 podsCapacity=25",
		// 1,110,612,736 bytes, rounded up to a mebibyte.
		"change - : 1.5 cores, 1111490560 bytes, 3 pods, closes N-CAP", unknownRoom, isNotReady})
}

// N-FIT compares a pod's peak request with the largest node, whatever the
// nodes have together: a vertical autoscaler may raise it past them all.
func TestPodFits(t *testing.T) {
	const nodes = "node-a/cpu 3, node-b/cpu 4, node-a/memory 6.8719476736e+10, node-b/memory 6.8719476736e+10, node-a/pods 110, node-b/pods 110"
	fixed := strings.Replace(workload("api", requested), "status: {replicas: 2}", tenPods, 1) + pdb("api", "api", fine)
	at := func(cores string) string {
		return fixed + vpa("api", "Recreate", "", "{containerRecommendations: [{containerName: app, target: {cpu: "+cores+"}}]}")
	}
	ranges := across(collect.QueryNodeRanges, "node-a/10.42.0.0/24 1, node-b/10.42.1.0/24 1")
	for _, tc := range []struct {
		name, objects string
		fits          bool
	}{{"no more than the largest", at("'4'"), true}, {"a thousandth more", at("4001m"), false}, {"today's request", fixed, true}} {
		t.Run(tc.name, func(t *testing.T) {
			res := reviewed(t, loaded(t, 100), tc.objects, placed("0.1", across(collect.QueryNodeAllocatable, nodes), ranges, across(collect.QueryNodeTaints, openNodes)))
			var fit []string
			for _, f := range ofNodes(t, res) {
				if strings.HasPrefix(f, "N-FIT") {
					fit = append(fit, f)
				}
			}
			var want []string
			if !tc.fits {
				want = []string{"N-FIT/shop/Deployment/api Gives Deployment/api: cpuPeakRequest=4.001 cpuLargestNode=4"}
			}
			expect(t, "N-FIT", fit, want)
		})
	}
}

// What the review could not read of the nodes is said, and never taken for
// enough: no verdict is Ready then.
func TestNodesUnread(t *testing.T) {
	fails := func(id collect.QueryID) collecttest.Series {
		return collecttest.Series{Query: id, Fail: timeout}
	}
	const (
		layer  = nodeLayer
		tight  = "N-HEAD Tight: cpuShortfall=0.5 cpuAddedWithMargin=3 cpuPlaced=7.5 cpuCapacity=10"
		raise  = "change - : 0.5 cores, closes N-HEAD"
		scaler = "[N-CAP N-HEAD N-AUTO]"
	)
	starting := strings.Replace(ready, tenPods, "status: {replicas: 2, readyReplicas: 1}", 1)
	for _, tc := range []struct {
		name, objects string
		cores         string
		series        collecttest.Series
		want          []string
	}{
		{"no series", ready, "7", across(collect.QueryNodeAllocatable, ""), []string{isUnknown}},
		{"no allocatable", ready, "7", fails(collect.QueryNodeAllocatable), []string{"AnswerCut prometheus:Q-NALLOC: " + layer, isUnknown}},
		{"no requests", ready, lacking, fails(collect.QueryNodeRequested), []string{"AnswerCut prometheus:Q-NREQ: " + scaler, isUnknown}},
		{"no request at all", ready, lacking, across(collect.QueryNodeRequested, ""), []string{"NoSeries prometheus:Q-NREQ: " + scaler, isUnknown}},
		{"no pods, and too few cores", ready, tightly, fails(collect.QueryNodePods),
			[]string{tight, raise, "AnswerCut prometheus:Q-NPODS: [N-CAP N-HEAD N-AUTO N-ADDR]", unknownRoom, isUnknown}},
		{"no ranges", ready, "7", fails(collect.QueryNodeRanges), []string{"AnswerCut prometheus:Q-NCIDR: [N-CAP N-ADDR]", isUnknown}},
		{"no autoscaler, and enough", ready, "7", fails(collect.QueryNodeAutoscaler), []string{isReady}},
		{"no autoscaler, and too few cores", ready, tightly, fails(collect.QueryNodeAutoscaler),
			[]string{tight, raise, "AnswerCut prometheus:Q-CAS: " + scaler, unknownRoom, isUnknown}},
		{"a node without its memory", ready, "7", across(collect.QueryNodeAllocatable, "node-a/cpu 10, node-a/pods 110"), []string{"NoSeries prometheus:Q-NALLOC: " + layer, isUnknown}},
		{"pods on a node that is not listed, and enough", ready, "7", across(collect.QueryNodePods, "node-a/false 20, node-b/false 1"), []string{isReady}},
		// Its request may not be on a node yet.
		{"a pod that is not ready, with room for it", starting, "6.5", across(collect.QueryNodeAutoscaler, ""), []string{isReady}},
		{"a pod that is not ready, without", starting, "7", across(collect.QueryNodeAutoscaler, ""), []string{"AnswerUnknown nodes: pods not ready yet: " + layer, isUnknown}},
		{"a workload without a baseline", ready + strings.Replace(workload("web", requested), "status: {replicas: 2}", tenPods, 1) + pdb("web", "web", fine), "7",
			across(collect.QueryNodeAutoscaler, ""), []string{uncounted, "NoBaselineData Deployment/web: " + projected, isUnknown}},
		{"a namespace without samples", ready, "7", is(collect.QuerySamples, ""),
			[]string{uncounted, "NoBaselineData prometheus:shop/2026-12-24T07:00:00Z/2026-12-24T22:00:00Z: " + projected, isUnknown}},
		// What lacks is the least: no value would close the finding.
		{"too few cores, and a workload without a baseline", ready + strings.Replace(workload("web", requested), "status: {replicas: 2}", tenPods, 1) + pdb("web", "web", fine), lacking,
			across(collect.QueryNodeAutoscaler, ""), []string{lacksHalf, uncounted, unknownRoom, "NoBaselineData Deployment/web: " + projected, isNotReady}},
		{"too few cores, and a pod that is not ready", starting, lacking, across(collect.QueryNodeAutoscaler, ""),
			[]string{lacksHalf, "AnswerUnknown nodes: pods not ready yet: " + layer, unknownRoom, isNotReady}},
		{"a pod whose overhead is not known", strings.Replace(ready, "spec: {containers", "spec: {runtimeClassName: gvisor, containers", 1), "7",
			across(collect.QueryNodeAutoscaler, ""), []string{uncounted, isUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ofNodes(t, reviewed(t, loaded(t, 300), tc.objects, placed(tc.cores, tc.series)))
			slices.Sort(got)
			slices.Sort(tc.want)
			expect(t, "the nodes", got, tc.want)
		})
	}
}

// NodePools are asked for only on the opt-in, by a peak that lacks
// something, and one that is not read leaves its room unknown.
func TestNodePoolsRead(t *testing.T) {
	kind := mcp.CoachNodePool
	object := pool("general", "limits: {cpu: '100', memory: 100Gi}", used, "True")
	listed := func(fail string) collecttest.Answer {
		return collecttest.Answer{Tool: list, APIVersion: kind[0], Kind: kind[1], Fail: fail}
	}
	const checks = ": [N-CAP N-HEAD N-AUTO]"
	many := strings.Builder{}
	for i := range 101 {
		many.WriteString(pool(fmt.Sprintf("p%03d", i), "limits: {cpu: '100', memory: 100Gi}", used, "True"))
	}
	for _, tc := range []struct {
		name, cores, objects string
		on                   bool
		answer               []collecttest.Answer
		want                 []string
	}{
		{"off", tightly, object, false, nil, []string{unknownRoom}},
		{"on", tightly, object, true, nil, nil},
		{"nothing lacks", "7", object, true, []collecttest.Answer{listed(timeout)}, nil},
		{"the list fails", tightly, object, true, []collecttest.Answer{listed(timeout)}, []string{"AnswerCut kubernetes:NodePool" + checks, unknownRoom}},
		{"one fails", tightly, object, true, []collecttest.Answer{{Tool: get, APIVersion: kind[0], Kind: kind[1], Name: "general", Fail: timeout}},
			[]string{"AnswerCut kubernetes:NodePool/general" + checks, unknownRoom}},
		{"one of another shape", tightly, strings.Replace(object, "{cpu: '100', memory", "{cpu: plenty, memory", 1), true, nil,
			[]string{"AnswerUnknown kubernetes:NodePool/general" + checks, unknownRoom}},
		{"too many", tightly, many.String(), true, nil, []string{"AnswerCut kubernetes:NodePool" + checks, unknownRoom}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, 300)
			in.Clusters[0].Endpoint.CoachNodePools = tc.on
			expect(t, "blind spots", unmeasured(t, reviewed(t, in, ready+tc.objects, placed(tc.cores), tc.answer...)), tc.want)
		})
	}
}

// With several cluster connectors, no figure of a node is any one cluster's:
// none is asked for, and none is given.
func TestNodesOfSeveralClusters(t *testing.T) {
	in := loaded(t, 300)
	in.Spec.Connectors.Cluster = append(in.Spec.Connectors.Cluster, "other")
	in.Clusters[0].Endpoint.CoachNodePools = true
	parsed, err := collecttest.Objects([]byte(ready + pool("general", "replicas: 1", used, "True")))
	if err != nil {
		t.Fatal(err)
	}
	replay, err := collecttest.NewReplay(parsed, nil)
	if err != nil {
		t.Fatal(err)
	}
	series := placed("9.9", across(collect.QueryNodeAutoscaler, fiveNodes))
	if replay, err = replay.With(series); err != nil {
		t.Fatal(err)
	}
	res, err := collect.Collect(t.Context(), replay, in)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, "the nodes", ofNodes(t, res), []string{"NoSeries prometheus: the nodes of several clusters: " + nodeLayer, isUnknown})
	asked := 0
	for _, s := range series {
		if s.Namespace == "" && !slices.ContainsFunc(replay.Unused(), func(u string) bool { return strings.HasPrefix(u, string(s.Query)+" ") }) {
			asked++
		}
	}
	if asked > 0 {
		t.Errorf("%d queries on the nodes asked", asked)
	}
}

// The four verdicts of spec 19 §6.2 on two peaks, and the review's, the
// worst of them. April's load lacks what winter's does not.
func TestVerdicts(t *testing.T) {
	const kindVPA, vpaAPI = "VerticalPodAutoscaler", "autoscaling.k8s.io/v1"
	unlisted := collecttest.Answer{Tool: list, APIVersion: vpaAPI, Kind: kindVPA, Namespace: shop, File: "not-served-" + kindVPA + ".json"}
	unread := collecttest.Answer{Tool: list, APIVersion: vpaAPI, Kind: kindVPA, Namespace: shop, Fail: timeout}
	for _, tc := range []struct {
		name, objects string
		spring        int32
		series        []collecttest.Series
		answers       []collecttest.Answer
		want          string
	}{
		{"both ready", ready, 100, placed("7"), nil, "Ready Ready: Ready"},
		{"no list of VPAs leaves them so", ready, 100, placed("7"), []collecttest.Answer{unlisted}, "Ready Ready: Ready"},
		{"a list that is not read does not", ready, 100, placed("7"), []collecttest.Answer{unread}, "Unknown Unknown: Unknown"},
		// Seven pods of eight, 8.4 with the margin.
		{"one at risk", ready, 350, placed("5"), nil, "Ready AtRisk: AtRisk"},
		{"one that gives", ready, 450, placed("5"), nil, "Ready NotReady: NotReady"},
		{"one at risk that is not wholly seen", ready, 350, placed("5", across(collect.QueryNodeRequested, "")), nil, "Unknown Unknown: Unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, 300)
			spring := in.Spec.Peaks[0]
			spring.Name, spring.Start, spring.End, spring.LoadPercent = "spring", at("2027-04-01T07:00:00Z"), at("2027-04-01T22:00:00Z"), tc.spring
			in.Spec.Peaks = append(in.Spec.Peaks, spring)
			res := reviewed(t, in, tc.objects, tc.series, tc.answers...)
			if got := fmt.Sprintf("%s %s: %s", res.Verdicts[0].Verdict, res.Verdicts[1].Verdict, res.Counts.Verdict); got != tc.want {
				t.Errorf("verdicts %s, want %s\n%v\n%v", got, tc.want, findings(res), blind(res))
			}
		})
	}
}

// The names the result holds are the nodes' and the pools': no range, and
// no more than ten nodes of those that have none.
func TestNodesNamed(t *testing.T) {
	const nodes = 30
	alloc, ranges, taints := make([]string, 0, 3*nodes), make([]string, 0, nodes), make([]string, 0, nodes)
	for i := range nodes {
		name := fmt.Sprintf("node-%02d", i)
		alloc = append(alloc, name+"/cpu 10", name+"/memory 6.8719476736e+10", name+"/pods 110")
		taints = append(taints, name+" 0")
		if i%2 == 0 {
			ranges = append(ranges, name+" 1")
		} else {
			ranges = append(ranges, name+"/10.42.7.0/29 1")
		}
	}
	res := reviewed(t, loaded(t, 300), ready, placed("", across(collect.QueryNodeAllocatable, strings.Join(alloc, ", ")), across(collect.QueryNodeRanges, strings.Join(ranges, ", ")), across(collect.QueryNodeTaints, strings.Join(taints, ", ")),
		across(collect.QueryNodeRequested, "node-00/cpu 1"), across(collect.QueryNodePods, "node-01/false 5")))
	expect(t, "the nodes", ofNodes(t, res), []string{"PodIPsNotRead prometheus:nodes/node-00, node-02, node-04, node-06, node-08, node-10, node-12, node-14, node-16, node-18 and 5 more: [N-ADDR]", isReady})
	if raw := fmt.Sprintf("%+v", res); strings.Contains(raw, "10.42.") {
		t.Error("a range is in the result")
	}
}

// Numbers as large as an answer may hold neither overflow nor hide a
// shortfall, and a group's name of another shape is no name.
func TestNodesExtreme(t *testing.T) {
	in := loaded(t, 300)
	res := reviewed(t, in, ready, placed("1e15", across(collect.QueryNodeAutoscaler,
		"max_nodes_count 1e300, nodes_count/ready 1e300, cpu_limits_cores/maximum 1e300, cluster_cpu_current_cores 1e300, memory_limits_bytes/maximum 1e300, cluster_memory_current_bytes 1e300")))
	got := ofNodes(t, res)
	if len(got) == 0 || !strings.HasPrefix(got[0], "N-CAP Gives: cpuShortfall=") || got[len(got)-1] != string(v1alpha1.PeakNotReady) {
		t.Errorf("got %v", got)
	}
	groups := make([]string, 0, 240)
	for i := range 120 {
		groups = append(groups, fmt.Sprintf("node_group_max_count/pool-%03d 3", i), fmt.Sprintf("node_group_target_count/pool-%03d 1", i))
	}
	res = reviewed(t, in, ready, placed(lacking, across(collect.QueryNodeAutoscaler, "max_nodes_count 360, nodes_count/ready 120, "+strings.Join(groups, ", ")+noLimits)))
	expect(t, "many groups", ofNodes(t, res), []string{"N-AUTO Watch: cpuShortfall=0.5 cpuAdded=2 cpuPlaced=8.5 cpuCapacity=10 cpuRoom=unbounded nodeRoom=240 nodeGroups=120", unknownRoom, isUnknown})
	for _, hostile := range []string{"max_nodes_count 5, nodes_count/ready 3, node_group_max_count/a\u202eb 5",
		"max_nodes_count 5, nodes_count/ready 3, node_group_max_count/a;b 5", "max_nodes_count 5, nodes_count/ready 3, node_group_max_count/{{a}} 5", "max_nodes_count +Inf, nodes_count/ready 3", "max_nodes_count -1", "max_nodes_count NaN"} {
		res = reviewed(t, in, ready, placed(lacking, across(collect.QueryNodeAutoscaler, hostile)))
		expect(t, hostile, unmeasured(t, res), []string{"AnswerUnknown prometheus:Q-CAS: [N-CAP N-HEAD N-AUTO]", unknownRoom})
	}
}

// machine is a node: its cores and GiB, the cores placed on it, and whether
// it takes no ordinary pod. used are the GiB placed on it, 1e9 bytes at
// least.
type machine struct {
	cores, memory, placed float64
	closed                bool
	used                  float64
}

// onNodes is the answers on so many nodes, named after their place, with a few
// pods on each.
func onNodes(machines []machine, others ...collecttest.Series) []collecttest.Series {
	rows := map[collect.QueryID][]string{}
	add := func(id collect.QueryID, format string, args ...any) {
		rows[id] = append(rows[id], fmt.Sprintf(format, args...))
	}
	for i, m := range machines {
		add(collect.QueryNodeAllocatable, "node-%02d/cpu %g, node-%02d/memory %g, node-%02d/pods 110", i, m.cores, i, m.memory*(1<<30), i)
		add(collect.QueryNodeRequested, "node-%02d/cpu %g, node-%02d/memory %g", i, m.placed, i, max(1e9, m.used*(1<<30)))
		add(collect.QueryNodePods, "node-%02d/false 8, node-%02d/true 2", i, i)
		add(collect.QueryNodeRanges, "node-%02d/10.42.%d.0/24 1", i, i)
		add(collect.QueryNodeTaints, "node-%02d %d", i, map[bool]int{true: 1}[m.closed])
	}
	out := slices.Clone(others)
	for id, r := range rows {
		if !slices.ContainsFunc(others, func(o collecttest.Series) bool { return o.Query == id }) {
			out = append(out, across(id, strings.Join(r, ", ")))
		}
	}
	return placed("", out...)
}

func times(n int, m machine) []machine { return slices.Repeat([]machine{m}, n) }

// What the sums of the nodes hold is not what a pod finds: the room may be
// on nodes that keep it off, or in pieces too small. Four pods of half a core
// are added, six with the margin.
func TestRoomNodeByNode(t *testing.T) {
	const (
		shut     = "AnswerUnknown nodes: room on nodes that take no ordinary pod: " + nodeLayer
		pieces   = ": [N-CAP N-HEAD]"
		unlisted = "NoSeries prometheus:Q-NALLOC/nodes/"
		taints   = "[N-CAP N-HEAD N-AUTO N-FIT]"
	)
	control := machine{cores: 4, memory: 16, placed: 0.9, closed: true}
	fixed := strings.Replace(workload("api", requested), "status: {replicas: 2}", tenPods, 1) + pdb("api", "api", fine)
	podLevel := strings.Replace(ready, "spec: {containers", "spec: {resources: {requests: {cpu: 500m}}, containers", 1)
	for _, tc := range []struct {
		name, objects string
		machines      []machine
		series        []collecttest.Series
		want          []string
	}{
		// An ordinary cluster: three alike, with their DaemonSets' pods, a
		// sidecar's request among what is placed, and room enough.
		{"one pool, and enough", ready, times(3, machine{cores: 8, memory: 32, placed: 3.35}), nil, []string{isReady}},
		{"closed nodes, and enough elsewhere", ready, append(times(3, control), machine{cores: 10, memory: 64, placed: 7}), nil, []string{isReady}},
		// The worker has a tenth of a core left, and the peak needs two.
		{"the room is the control plane's", ready, append(times(3, control), machine{cores: 10, memory: 64, placed: 9.9}), nil, []string{shut, isUnknown}},
		{"only the margin needs it", ready, append(times(3, control), machine{cores: 10, memory: 64, placed: 8}), nil, []string{shut, isUnknown}},
		// Two workers have the sum, and no place for the last pods.
		{"what is left elsewhere is in pieces", ready, append(times(1, control), times(8, machine{cores: 4, memory: 16, placed: 3.6})...), nil, []string{shut, isUnknown}},
		{"without it and with it, too few", ready, []machine{{cores: 4, memory: 16, placed: 3.5, closed: true}, {cores: 4, memory: 16, placed: 3.5}}, nil,
			[]string{"N-CAP Gives: cpuShortfall=1 cpuAdded=2 cpuPlaced=7 cpuCapacity=8", shut, unknownRoom, isNotReady}},
		{"a node without a row may be closed", ready, append(times(1, machine{cores: 10, memory: 64, placed: 5}), machine{cores: 10, memory: 64, placed: 9.9}),
			[]collecttest.Series{across(collect.QueryNodeTaints, "node-01 0")}, []string{shut, isUnknown}},
		{"which are closed is not read", ready, times(3, machine{cores: 8, memory: 32, placed: 3.35}), []collecttest.Series{across(collect.QueryNodeTaints, "")},
			[]string{"NoSeries prometheus:Q-NTAINT: " + taints, isUnknown}},
		{"which are closed fails", ready, times(3, machine{cores: 8, memory: 32, placed: 3.35}), []collecttest.Series{{Query: collect.QueryNodeTaints, Fail: timeout}},
			[]string{"AnswerCut prometheus:Q-NTAINT: " + taints, isUnknown}},

		// Eight cores are free, four tenths on each node.
		{"no piece holds a pod", ready, times(20, machine{cores: 4, memory: 16, placed: 3.6}), nil, []string{"AnswerUnknown nodes: a place for 0 of 4 pods" + pieces, isUnknown}},
		{"the pieces hold those without the margin", ready, append(times(4, machine{cores: 4, memory: 16, placed: 3.5}), times(10, machine{cores: 4, memory: 16, placed: 3.6})...), nil,
			[]string{"AnswerUnknown nodes: a place for 4 of 6 pods" + pieces, isUnknown}},
		{"the pieces hold them all", ready, times(6, machine{cores: 4, memory: 16, placed: 3.5}), nil, []string{isReady}},

		{"no node has both amounts", fixed + vpa("api", "Recreate", "", "{containerRecommendations: [{containerName: app, target: {cpu: '6', memory: 20Gi}}]}"),
			[]machine{{cores: 32, memory: 16, placed: 0.1}, {cores: 4, memory: 64, placed: 0.1}}, nil,
			[]string{"N-FIT/shop/Deployment/api Gives Deployment/api: cpuPeakRequest=6 cpuLargestNodeWithMemory=4 memoryPeakRequest=21474836480 memoryLargestNodeWithCpu=17179869184"}},

		{"a node without its amounts, and too few cores", ready, times(1, machine{cores: 10, memory: 64, placed: 8.5}),
			[]collecttest.Series{across(collect.QueryNodeRanges, "node-00/10.42.0.0/24 1, node-01/10.42.1.0/24 1")},
			[]string{lacksHalf, addCores, unlisted + "node-01: " + nodeLayer, unknownRoom, isNotReady}},
		{"a closed one without its amounts, and enough", ready, times(1, machine{cores: 10, memory: 64, placed: 5}),
			[]collecttest.Series{across(collect.QueryNodeTaints, "node-00 0, node-01 1")}, []string{isReady}},
		{"a pod on a node that is not there", ready, times(1, machine{cores: 10, memory: 64, placed: 8.5}),
			[]collecttest.Series{across(collect.QueryNodePods, "node-00/false 8, ghost/false 1"), across(collect.QueryNodeRequested, "node-00/cpu 8.5, node-00/memory 1e+09, ghost/cpu 0.001")},
			[]string{lacksHalf, addCores, unlisted + "ghost: " + nodeLayer, unknownRoom, isNotReady}},
		{"a node that no range names", ready, times(2, machine{cores: 10, memory: 64, placed: 5}), []collecttest.Series{across(collect.QueryNodeRanges, "node-00/10.42.0.0/24 1")},
			[]string{"PodIPsNotRead prometheus:nodes/node-01: [N-ADDR]", isReady}},

		// Its two pods ask for half a core each, of which their container says
		// a tenth: 0.8 more than the series tell.
		{"pod-level requests, and room for them", strings.Replace(podLevel, "cpu: 500m, memory", "cpu: 100m, memory", 1), times(1, machine{cores: 10, memory: 64, placed: 6}), nil, []string{isReady}},
		{"pod-level requests, without", strings.Replace(podLevel, "cpu: 500m, memory", "cpu: 100m, memory", 1), times(1, machine{cores: 10, memory: 64, placed: 7}), nil,
			[]string{"AnswerUnknown nodes: requests that no series gives: " + nodeLayer, isUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			load := int32(300)
			if tc.objects != ready && strings.Contains(tc.objects, "Recreate") {
				load = 100
			}
			got := ofNodes(t, reviewed(t, loaded(t, load), tc.objects, onNodes(tc.machines, tc.series...)))
			if load == 100 {
				got = got[:1]
			}
			slices.Sort(got)
			slices.Sort(tc.want)
			expect(t, "the nodes", got, tc.want)
		})
	}
}

// What bounds the nodes that may come, where CPU has room: how few they are,
// and a limit the review does not compare.
func TestNodesThatMayCome(t *testing.T) {
	// Nine nodes have a tenth of a core each. The peak adds sixteen pods, and
	// lacks 7.1 cores, or more with the margin: two nodes at least.
	nine := times(9, machine{cores: 4, memory: 16, placed: 3.9})
	const short = "N-AUTO Watch: cpuShortfall=7.1 cpuAdded=8 cpuPlaced=35.1 cpuCapacity=36"
	more := strings.Replace(ready, "maxReplicas: 8", "maxReplicas: 40", 1)
	one := func(limits, status string) string { return pool("general", limits, status, "True") }
	const nineUsed = "resources: {cpu: '36', memory: 144Gi}, nodes: 9"
	for _, tc := range []struct {
		name, scaler, pools string
		want                []string
	}{
		{"one node of the autoscaler's", "max_nodes_count 10, nodes_count/ready 9, cpu_limits_cores/maximum 1000, cluster_cpu_current_cores 36" + noMemoryLimit, "",
			[]string{short + " cpuRoom=964 nodeRoom=1", unknownRoom, isUnknown}},
		{"one too few for the margin", "max_nodes_count 11, nodes_count/ready 9, cpu_limits_cores/maximum 1000, cluster_cpu_current_cores 36" + noMemoryLimit, "",
			[]string{short + " cpuRoom=964 nodeRoom=2", unknownRoom, isUnknown}},
		{"enough of them", "max_nodes_count 12, nodes_count/ready 9, cpu_limits_cores/maximum 1000, cluster_cpu_current_cores 36" + noMemoryLimit, "",
			[]string{short + " cpuRoom=964 nodeRoom=3", isReady}},
		{"one node of a pool's", "", one("limits: {cpu: 1000, nodes: 10}", nineUsed), []string{short + " cpuRoom=964 nodeRoom=1", unknownRoom, isUnknown}},
		{"enough of a pool's", "", one("limits: {cpu: 1000, nodes: 12}", nineUsed), []string{short + " cpuRoom=964 nodeRoom=3", isReady}},
		{"a pool with room for the sums, not for the pods", "", one("limits: {cpu: 45500m}", nineUsed), []string{short + " cpuRoom=9.5", "AnswerUnknown nodes: a place for 0 of 20 pods: [N-CAP N-HEAD]", isUnknown}},
		{"a pool that bounds none", "", one("limits: {cpu: 1000}", nineUsed), []string{short + " cpuRoom=964", isReady}},
		{"a pool with another limit", "", one("limits: {cpu: 1000, ephemeral-storage: 0}", nineUsed), []string{short + " cpuRoom=964", unknownRoom, isUnknown}},
		{"a pool with another limit, beside one that is enough", "", one("limits: {cpu: 1000, nvidia.com/gpu: 4}", nineUsed) + pool("spare", "limits: {cpu: 100}", nineUsed, "True"),
			[]string{short + " cpuRoom=1028", isReady}},
		{"a pool with another limit, beside one that is too small", "", one("limits: {cpu: 1000, nvidia.com/gpu: 4}", nineUsed) + pool("spare", "limits: {cpu: 40}", nineUsed, "True"),
			[]string{short + " cpuRoom=968", unknownRoom, isUnknown}},
		{"a limit past any cluster's", "", one("limits: {cpu: 9e99}", nineUsed), []string{short + " cpuRoom=unbounded", unknownRoom, isUnknown}},
		{"a limit under them", "", one("limits: {cpu: 319999}", nineUsed), []string{short + " cpuRoom=319963", isReady}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, 900)
			in.Clusters[0].Endpoint.CoachNodePools = tc.pools != ""
			expect(t, "the nodes", ofNodes(t, reviewed(t, in, more+tc.pools, onNodes(nine, across(collect.QueryNodeAutoscaler, tc.scaler)))), tc.want)
		})
	}

	t.Run("one node, and the largest today is closed", func(t *testing.T) {
		closed := append(slices.Clone(nine), machine{cores: 64, memory: 256, placed: 64, closed: true})
		scaler := across(collect.QueryNodeAutoscaler, "max_nodes_count 11, nodes_count/ready 10, cpu_limits_cores/maximum 1000, cluster_cpu_current_cores 100"+noMemoryLimit)
		expect(t, "the nodes", ofNodes(t, reviewed(t, loaded(t, 900), more, onNodes(closed, scaler))),
			[]string{"N-AUTO Watch: cpuShortfall=7.1 cpuAdded=8 cpuPlaced=99.1 cpuCapacity=100 cpuRoom=900 nodeRoom=1", unknownRoom, isUnknown})
	})

	t.Run("enough of them without the closed node's room", func(t *testing.T) {
		closed := append(slices.Clone(nine), machine{cores: 4, memory: 16, placed: 3.5, closed: true})
		scaler := across(collect.QueryNodeAutoscaler, "max_nodes_count 14, nodes_count/ready 10, cpu_limits_cores/maximum 1000, cluster_cpu_current_cores 40"+noMemoryLimit)
		expect(t, "the nodes", ofNodes(t, reviewed(t, loaded(t, 900), more, onNodes(closed, scaler))),
			[]string{"N-AUTO Watch: cpuShortfall=6.6 cpuAdded=8 cpuPlaced=38.6 cpuCapacity=40 cpuRoom=960 nodeRoom=4", isReady})
	})
}
