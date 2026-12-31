// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
)

// asking is api with pods that ask for this. Its load is the one that needs
// four pods more, and six with the margin, whatever they ask.
func asking(cpu, memory string) string {
	return strings.Replace(ready, "cpu: 500m, memory: 256Mi", "cpu: "+cpu+", memory: "+memory, 1)
}

// busy is what api uses, so that pods of so many cores are as many more.
func busy(cores float64) collecttest.Series {
	return is(collect.QueryCPU, fmt.Sprintf("%s %g", apiRow, 1.4*cores))
}

// The nodes that may come hold pods as those there are do: one after the
// other, CPU, memory and pods together. Four pods are added, six with the
// margin.
func TestPlacesOnNodesToCome(t *testing.T) {
	const (
		shut   = "AnswerUnknown nodes: room on nodes that take no ordinary pod: " + nodeLayer
		pieces = "AnswerUnknown nodes: a place for 0 of 4 pods: [N-CAP N-HEAD]"
		cas    = "max_nodes_count %d, nodes_count/ready %d, cpu_limits_cores/maximum 1000, cluster_cpu_current_cores 80" + noMemoryLimit
		total  = "max_nodes_count 101, nodes_count/ready 9, cpu_limits_cores/maximum %d, cluster_cpu_current_cores 80" + noMemoryLimit
		// fourBytes is what four pods of 4 GiB lack, where nothing bounds it.
		fourBytes  = " memoryWithoutPlace=17179869184 memoryRoom=unbounded"
		lacksBytes = "N-AUTO Watch: memoryShortfall=38654705664 memoryAdded=38654705664 memoryPlaced=154618822656 memoryCapacity=154618822656"
	)
	one := func(limits string) string {
		return pool("general", "limits: {"+limits+"}", "resources: {cpu: '80', memory: 320Gi}, nodes: 20", "True")
	}
	var (
		// Twenty nodes have a twentieth of a core and 2.5 GiB each.
		thin = times(20, machine{cores: 4, memory: 16, placed: 3.95, used: 13.5})
		// One node of 16 GiB holds four of these pods.
		large     = asking("500m", "4Gi")
		lacksCore = "N-AUTO Watch: cpuShortfall=1 cpuAdded=2 cpuPlaced=79 cpuCapacity=80 cpuRoom=920"
		// One node of 4 cores holds one of these.
		wide     = asking("2500m", "256Mi")
		lacksTen = "N-AUTO Watch: cpuShortfall=10 cpuAdded=10 cpuPlaced=36 cpuCapacity=36 cpuRoom=920"
		full     = times(9, machine{cores: 4, memory: 16, placed: 4})
		lacksAll = strings.TrimSuffix(lacksTen, " cpuRoom=920")
		filled   = times(9, machine{cores: 4, memory: 16, placed: 1, used: 16})
		control  = append(times(3, machine{cores: 4, memory: 16, placed: 0.9, closed: true}), times(5, machine{cores: 4, memory: 16, placed: 3.9})...)
		scraps   = times(20, machine{cores: 4, memory: 16, placed: 3.6})
	)
	placeless := func(room string) string {
		return "N-AUTO Watch: podsWithoutPlace=4 podsToPlace=4 cpuWithoutPlace=2 cpuRoom=" + room + " memoryWithoutPlace=1073741824 memoryRoom=unbounded"
	}
	for _, tc := range []struct {
		name, objects string
		cores         float64
		machines      []machine
		scaler, pools string
		want          []string
	}{
		// The cores are enough: the finding names the memory, which is not.
		{"memory: one node of the autoscaler's", large, 0.5, thin, fmt.Sprintf(cas, 21, 20), "", []string{lacksCore + fourBytes + " nodeRoom=1", unknownRoom, isUnknown}},
		{"memory: one node of a pool's", large, 0.5, thin, "", one("cpu: 1000, nodes: 21"), []string{lacksCore + fourBytes + " nodeRoom=1", unknownRoom, isUnknown}},
		// One node holds the four pods, and not the six of the margin.
		{"memory: one node of a pool's that bounds it", large, 0.5, thin, "", one("cpu: 1000, nodes: 21, memory: 10Ti"),
			[]string{lacksCore + " memoryWithoutPlace=25769803776 memoryRoom=10651518894080 nodeRoom=1", unknownRoom, isUnknown}},
		{"memory: two nodes", large, 0.5, thin, "", one("cpu: 1000, nodes: 22, memory: 10Ti"), []string{lacksCore + " nodeRoom=2", isReady}},
		// No pod finds its memory, and the pool shows no bound on it: rule 4.
		{"memory: a pool that does not bound it", large, 0.5, thin, "", one("cpu: 1000"), []string{lacksCore + fourBytes, unknownRoom, isUnknown}},

		// A limit pays for whole nodes: 15 cores for three of four, which hold
		// three of these pods, and 54 GiB for three of 16.
		{"whole nodes: 15 cores of the autoscaler's", wide, 2.5, full, fmt.Sprintf(total, 95), "", []string{lacksAll + " cpuRoom=15 nodeRoom=92", unknownRoom, isUnknown}},
		{"whole nodes: 23 cores of the autoscaler's", wide, 2.5, full, fmt.Sprintf(total, 103), "", []string{lacksAll + " cpuRoom=23 nodeRoom=92", unknownRoom, isUnknown}},
		{"whole nodes: 24 cores of the autoscaler's", wide, 2.5, full, fmt.Sprintf(total, 104), "", []string{lacksAll + " cpuRoom=24 nodeRoom=92", isReady}},
		{"whole nodes: 15 cores of a pool's", wide, 2.5, full, "", one("cpu: 95"), []string{lacksAll + " cpuRoom=15", unknownRoom, isUnknown}},
		{"whole nodes: 15 cores of a pool's with a limit on nodes", wide, 2.5, full, "", one("cpu: 95, nodes: 26"), []string{lacksAll + " cpuRoom=15 nodeRoom=6", unknownRoom, isUnknown}},
		{"whole nodes: 24 cores of a pool's", wide, 2.5, full, "", one("cpu: 104, memory: 10Ti"), []string{lacksAll + " cpuRoom=24", isReady}},
		{"whole nodes: 54 GiB of a pool's", asking("500m", "9Gi"), 0.5, filled, "", one("cpu: 1000, memory: 374Gi"), []string{lacksBytes + " memoryRoom=57982058496", unknownRoom, isUnknown}},
		{"whole nodes: 96 GiB of a pool's", asking("500m", "9Gi"), 0.5, filled, "", one("cpu: 1000, memory: 416Gi"), []string{lacksBytes + " memoryRoom=103079215104", isReady}},
		// Six cores pay for no node of eight, and for three of two.
		{"whole nodes: the room of a small one's size", ready, 0.5, append(times(3, machine{cores: 8, memory: 32, placed: 8}), machine{cores: 2, memory: 8, placed: 2}), "", one("cpu: 86, memory: 10Ti"),
			[]string{"N-AUTO Watch: cpuShortfall=2 cpuAdded=2 cpuPlaced=26 cpuCapacity=26 cpuRoom=6", isReady}},

		{"whole pods: four nodes for six", wide, 2.5, full, "", one("cpu: 1000, nodes: 24"), []string{lacksTen + " nodeRoom=4", unknownRoom, isUnknown}},
		{"whole pods: six nodes", wide, 2.5, full, "", one("cpu: 1000, nodes: 26"), []string{lacksTen + " nodeRoom=6", isReady}},
		{"whole pods: a pool of many nodes and few cores beside one of few nodes", wide, 2.5, full, "", one("cpu: 1000, nodes: 21") + strings.Replace(one("cpu: 81"), "general", "spot", 1),
			[]string{"N-AUTO Watch: cpuShortfall=10 cpuAdded=10 cpuPlaced=36 cpuCapacity=36 cpuRoom=921 nodeRoom=1", unknownRoom, isUnknown}},

		{"only a closed node is large enough for a pod", asking("6", "256Mi"), 6, append(times(2, machine{cores: 4, memory: 16, placed: 1}), machine{cores: 64, memory: 256, placed: 64, closed: true}), "", one("cpu: 1000"),
			[]string{"N-AUTO Watch: cpuShortfall=18 cpuAdded=24 cpuPlaced=66 cpuCapacity=72 cpuRoom=920", unknownRoom, isUnknown}},
		// No node has both the cores of the first and the memory of the second.
		{"the largest cores and the largest memory are on two nodes", asking("6", "20Gi"), 6, []machine{{cores: 8, memory: 16, placed: 8}, {cores: 4, memory: 64, placed: 4}, {cores: 8, memory: 64, placed: 8, closed: true}}, "", one("cpu: 1000, memory: 10Ti"),
			[]string{"N-AUTO Watch: cpuShortfall=24 cpuAdded=24 cpuPlaced=20 cpuCapacity=20 cpuRoom=920 memoryWithoutPlace=85899345920 memoryRoom=10651518894080", unknownRoom, isUnknown}},

		{"the room is the control plane's: no autoscaler", ready, 0.5, control, "", "", []string{shut, isUnknown}},
		{"the room is the control plane's: a pool", ready, 0.5, control, "", one("cpu: 1000"), []string{placeless("920"), isReady}},
		{"the room is the control plane's: the autoscaler", ready, 0.5, control, fmt.Sprintf(cas, 100, 8), "", []string{placeless("920") + " nodeRoom=92", isReady}},
		{"the room is the control plane's: a pool without a limit", ready, 0.5, control, "", one("nodes: 100"), []string{placeless("unbounded") + " nodeRoom=80", unknownRoom, isUnknown}},
		{"the room is the control plane's: a static pool", ready, 0.5, control, "", pool("general", "replicas: 3", used, "True"), []string{shut, isUnknown}},
		{"the room is the control plane's: a pool too small", ready, 0.5, control, "", one("cpu: 81"), []string{shut, isUnknown}},

		{"the room is in pieces: no autoscaler", ready, 0.5, scraps, "", "", []string{pieces, isUnknown}},
		{"the room is in pieces: a pool", ready, 0.5, scraps, "", one("cpu: 1000"), []string{placeless("920"), isReady}},
		{"the room is in pieces: the autoscaler", ready, 0.5, scraps, fmt.Sprintf(cas, 112, 20), "", []string{placeless("920") + " nodeRoom=92", isReady}},
		{"the room is in pieces: a pool that does not bound the cores", ready, 0.5, scraps, "", one("memory: 10Ti"),
			[]string{"N-AUTO Watch: podsWithoutPlace=4 podsToPlace=4 cpuWithoutPlace=2 cpuRoom=unbounded memoryWithoutPlace=1073741824 memoryRoom=10651518894080", unknownRoom, isUnknown}},
		{"the room is in pieces: a pool too small", ready, 0.5, scraps, "", one("cpu: 81"), []string{pieces, isUnknown}},
		{"the room is in pieces: a pool that is not read", ready, 0.5, scraps, "", one("cpu: plenty"),
			[]string{pieces, "AnswerUnknown kubernetes:NodePool/general: [N-CAP N-HEAD N-AUTO]", isUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := loaded(t, 300)
			in.Clusters[0].Endpoint.CoachNodePools = tc.pools != ""
			got := ofNodes(t, reviewed(t, in, tc.objects+tc.pools, onNodes(tc.machines, across(collect.QueryNodeAutoscaler, tc.scaler), busy(tc.cores))))
			slices.Sort(got)
			slices.Sort(tc.want)
			expect(t, "the nodes", got, tc.want)
		})
	}
}

// A pod may name the node it goes to, and ask there for more than the node
// holds: that node is full, and no other has less room.
func TestNodeAskedForMoreThanItHolds(t *testing.T) {
	const (
		shut = "AnswerUnknown nodes: room on nodes that take no ordinary pod: " + nodeLayer
		// Each has ten cores, 64 GiB and 110 pods, and node-01 takes any pod.
		half  = "node-00/cpu 5, node-01/cpu 5, node-00/memory 1e+09, node-01/memory 1e+09"
		quiet = "node-00/false 8, node-00/true 2, node-01/false 8, node-01/true 2"
	)
	asked := func(from, to string) string { return strings.Replace(half, from, to, 1) }
	for _, tc := range []struct {
		name            string
		firstOpen       bool
		requested, pods string
		want            []string
	}{
		{"nothing of the kind", false, half, quiet, []string{isReady}},
		{"bytes past any node's, on the closed one", false, asked("node-00/memory 1e+09", "node-00/memory 2e+15"), quiet, []string{isReady}},
		{"bytes past any number's, on the closed one", false, asked("node-00/memory 1e+09", "node-00/memory 1e+300"), quiet, []string{isReady}},
		{"bytes past any node's, on an open one", true, asked("node-00/memory 1e+09", "node-00/memory 2e+15"), quiet, []string{isReady}},
		{"a thousand cores on the closed one", false, asked("node-00/cpu 5", "node-00/cpu 1000"), quiet, []string{isReady}},
		{"a thousand cores on an open one", true, asked("node-00/cpu 5", "node-00/cpu 1000"), quiet, []string{isReady}},
		{"900 pods on the closed one", false, half, "node-00/false 900, node-01/false 8", []string{isReady}},
		{"900 pods on an open one", true, half, "node-00/false 900, node-01/false 8", []string{isReady}},
		{"900 pods on its host's network", false, half, "node-00/true 900, node-00/false 8, node-01/false 8", []string{isReady}},
		{"on the only node with room", false, asked("node-01/cpu 5", "node-01/cpu 1000"), quiet, []string{shut, isUnknown}},
		{"bytes past any node's, and too few cores", false, "node-00/cpu 9.5, node-01/cpu 9, node-00/memory 2e+15, node-01/memory 1e+09", quiet,
			[]string{"N-CAP Gives: cpuShortfall=0.5 cpuAdded=2 cpuPlaced=18.5 cpuCapacity=20", unknownRoom, shut, isNotReady}},
		{"an endless amount is none", false, asked("node-00/memory 1e+09", "node-00/memory +Inf"), quiet, []string{"AnswerUnknown prometheus:Q-NREQ: [N-CAP N-HEAD N-AUTO]", isUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := []machine{{cores: 10, memory: 64, closed: !tc.firstOpen}, {cores: 10, memory: 64}}
			got := ofNodes(t, reviewed(t, loaded(t, 300), ready, onNodes(nodes, across(collect.QueryNodeRequested, tc.requested), across(collect.QueryNodePods, tc.pods))))
			slices.Sort(got)
			slices.Sort(tc.want)
			expect(t, "the nodes", got, tc.want)
		})
	}
}

// Pods may name a node whose range has fewer addresses than it has places:
// those past its range take none, and no other node has fewer for that. The
// first has 13 addresses, the second 110 with 20 taken, and four pods come,
// six with the margin.
func TestNodeAskedForMoreThanItsRange(t *testing.T) {
	const full = 110
	for _, pods := range []int{13, full, 900} {
		for _, closed := range []bool{true, false} {
			t.Run(fmt.Sprintf("%d pods, closed %t", pods, closed), func(t *testing.T) {
				nodes := []machine{{cores: 10, memory: 64, placed: 5, closed: closed}, {cores: 10, memory: 64, placed: 5}}
				res := reviewed(t, loaded(t, 300), ready, onNodes(nodes, across(collect.QueryNodeRanges, "node-00/10.42.0.0/28 1, node-01/10.42.1.0/25 1"),
					across(collect.QueryNodePods, fmt.Sprintf("node-00/false %d, node-01/false 20", pods))))
				expect(t, "the nodes", ofNodes(t, res), []string{isReady})
			})
		}
	}
}

// More room on the nodes, or an autoscaler with more of it, never makes a
// peak less ready. Each axis of the table goes from less room to more, and
// each cluster is compared with the next one on every axis.
//
// AtRisk and Unknown count for the same here: a margin that surely lacks
// room is AtRisk, and one that may have it is Unknown. Two more cases are out
// of the table, and in the spec: an autoscaler whose bound goes away (rule
// 4), and pods of several sizes, which another order might place.
func TestMoreRoomIsNeverWorse(t *testing.T) {
	rank := map[string]int{isNotReady: 0, isUnknown: 1, isAtRisk: 1, isReady: 2}
	limits := func(s string) string {
		return pool("general", "limits: {"+s+"}", "resources: {cpu: '24', memory: 96Gi}, nodes: 6", "True")
	}
	shapes := []struct {
		cpu, memory string
		cores       float64
	}{{"500m", "256Mi", 0.5}, {"500m", "4Gi", 0.5}, {"2500m", "256Mi", 2.5}}
	// What each of the five workers has left, in cores and in GiB.
	workers := [][2]float64{{0, 0.5}, {0.4, 0.5}, {0.4, 3}, {0.5, 3}, {0.5, 5}, {1, 5}, {2.6, 9}, {4, 15}}
	closed := []float64{0, 0.4, 3.1}
	// The first bound the nodes, then all their memory; the last three, cores.
	few := []string{"", pool("general", "replicas: 6", used, "True"), limits("cpu: 1000, memory: 10Ti, nodes: 6"), limits("cpu: 1000, memory: 10Ti, nodes: 7"), limits("cpu: 1000, memory: 10Ti, nodes: 8"),
		limits("cpu: 1000, memory: 10Ti, nodes: 10"), limits("cpu: 1000, memory: 10Ti, nodes: 12"), limits("cpu: 1000, memory: 10Ti")}
	small := []string{"", limits("cpu: 24, memory: 10Ti"), limits("cpu: 24300m, memory: 10Ti"), limits("cpu: 25500m, memory: 10Ti"), limits("cpu: 30, memory: 10Ti"), limits("cpu: 40, memory: 10Ti"), limits("cpu: 1000, memory: 10Ti")}
	var mu sync.Mutex
	seen := map[string]int{}
	t.Run("table", func(t *testing.T) {
		for _, s := range shapes {
			for bound, pools := range map[string][]string{"nodes": few, "cores": small} {
				t.Run(fmt.Sprintf("pods of %s and %s, a bound on %s", s.cpu, s.memory, bound), func(t *testing.T) {
					t.Parallel()
					at := map[[3]int]string{}
					for w, free := range workers {
						for c, kept := range closed {
							for p, objects := range pools {
								nodes := append(times(5, machine{cores: 4, memory: 16, placed: 4 - free[0], used: 16 - free[1]}), machine{cores: 4, memory: 16, placed: 4 - kept, closed: true})
								in := loaded(t, 300)
								in.Clusters[0].Endpoint.CoachNodePools = objects != ""
								at[[3]int{w, c, p}] = string(reviewed(t, in, asking(s.cpu, s.memory)+objects, onNodes(nodes, busy(s.cores))).Verdicts[0].Verdict)
							}
						}
					}
					for now, here := range at {
						mu.Lock()
						seen[here]++
						mu.Unlock()
						for i := range now {
							before := now
							before[i]--
							if less, there := at[before]; there && rank[less] > rank[here] {
								t.Errorf("%v is %s, and %v, with more room, is %s", before, less, now, here)
							}
						}
					}
				})
			}
		}
	})
	for v := range rank {
		if seen[v] == 0 {
			t.Errorf("no cluster of the table is %s: it proves nothing of it", v)
		}
	}
}

// Nodes of one type differ by a MiB: each type keeps a size among the ten, the
// one with the least memory. A room that pays for no node of the largest type
// is then a proof for the pods that one holds, and still a doubt for those
// that only the larger ones of a type hold.
func TestNodesOfOneTypeAlmostAlike(t *testing.T) {
	const mib = 1.0 / 1024
	machines := append(make([]machine, 0, 25), machine{cores: 32, memory: 128, placed: 32, used: 128})
	for i := range 12 {
		for _, m := range []machine{{cores: 2, memory: 8}, {cores: 4, memory: 16}} {
			m.memory += float64(i) * mib
			m.placed, m.used = m.cores, m.memory
			machines = append(machines, m)
		}
	}
	// 104 cores, and 25 more: six nodes of 4.
	room := pool("general", "limits: {cpu: 129, memory: 10Ti}", "resources: {cpu: '104', memory: 417Gi}, nodes: 25", "True")
	for memory, want := range map[string]string{"1Gi": isReady, "16Gi": isReady, "16387Mi": isUnknown} {
		in := loaded(t, 300)
		in.Clusters[0].Endpoint.CoachNodePools = true
		res := reviewed(t, in, asking("3500m", memory)+room, onNodes(machines, busy(3.5)))
		if got := string(res.Verdicts[0].Verdict); got != want {
			t.Errorf("pods of %s: %s, want %s: %q", memory, got, want, ofNodes(t, res))
		}
	}
}

// atItsEnd is a review's context whose end is always now, and never passed:
// half of the time it has left is none.
type atItsEnd struct{ context.Context }

func (atItsEnd) Deadline() (time.Time, bool) { return time.Now(), true }

// When the time to search the nodes that may come is over, the review still
// ends, and the peak says that their room is not known.
func TestReviewEndsWithoutTheSearch(t *testing.T) {
	nodes := append(times(4, machine{cores: 4, memory: 16, placed: 3.5}), times(10, machine{cores: 4, memory: 16, placed: 3.6})...)
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want []string
	}{
		{"time to search", t.Context(), []string{isReady}},
		{"no time to search", atItsEnd{t.Context()}, []string{"N-AUTO Watch: podsWithoutPlace=2 podsToPlaceWithMargin=6 cpuWithoutPlace=1 cpuRoom=992 memoryWithoutPlace=536870912 memoryRoom=unbounded", unknownRoom, isUnknown}},
	} {
		in := loaded(t, 300)
		in.Clusters[0].Endpoint.CoachNodePools = true
		expect(t, tc.name, ofNodes(t, reviewedIn(tc.ctx, t, in, ready+pool("general", "limits: {cpu: 1000}", used, "True"), onNodes(nodes))), tc.want)
	}
}

// A pod that a vertical autoscaler makes larger is looked for a place beside
// the one it replaces, and the review says so.
func TestRunningPodsToReplace(t *testing.T) {
	objects := strings.Replace(workload("api", requested), "status: {replicas: 2}", tenPods, 1) + pdb("api", "api", fine) +
		vpa("api", "Recreate", "", "{containerRecommendations: [{containerName: app, target: {cpu: 600m, memory: 256Mi}}]}")
	got := ofNodes(t, reviewed(t, loaded(t, 100), objects, onNodes(times(3, machine{cores: 4, memory: 16, placed: 3.5}))))
	expect(t, "the nodes", got, []string{"AnswerUnknown nodes: a place for 0 of 2 pods, 2 of them running pods to replace by larger ones: [N-CAP N-HEAD]", isUnknown})
}

// How many pods a new node holds is not known, nor so whether it has a place
// for those that only the closed node's leaves.
func TestPlacesForPodsOnNodesToCome(t *testing.T) {
	in := loaded(t, 300)
	in.Clusters[0].Endpoint.CoachNodePools = true
	nodes := []machine{{cores: 10, memory: 64, placed: 5, closed: true}, {cores: 10, memory: 64, placed: 5}}
	got := ofNodes(t, reviewed(t, in, ready+pool("general", "limits: {cpu: 1000, memory: 10Ti}", used, "True"), onNodes(nodes, across(collect.QueryNodePods, "node-00/false 8, node-01/false 110"))))
	expect(t, "the nodes", got, []string{"N-AUTO Watch: podsWithoutPlace=4 podsToPlace=4 cpuWithoutPlace=2 cpuRoom=992 memoryWithoutPlace=1073741824 memoryRoom=10960756539392", unknownRoom, isUnknown})
}

// Pods on the host's network past what their node holds free no address on
// the others.
func TestHostPodsPastWhatANodeHolds(t *testing.T) {
	nodes := []machine{{cores: 10, memory: 64, placed: 5, closed: true}, {cores: 10, memory: 64, placed: 5}}
	// A /28 has 13 addresses, of which 8 are taken, and six pods come.
	got := ofNodes(t, reviewed(t, loaded(t, 300), ready, onNodes(nodes, across(collect.QueryNodePods, "node-00/true 900, node-00/false 8, node-01/false 8"),
		across(collect.QueryNodeRanges, "node-00/10.42.0.0/24 1, node-01/10.42.1.0/28 1"))))
	expect(t, "the nodes", got, []string{"N-ADDR Tight: podsShortfall=1 podsAddedWithMargin=6 podsPlaced=8 podsCapacity=13 podAddresses=assumes pod addresses from each node's pod range (host-local allocation)", isAtRisk})
}

// Where the margin alone has no place, and the room for it is not known, the
// review says what it relies on.
func TestMarginWithoutAPlace(t *testing.T) {
	nodes := append(times(4, machine{cores: 4, memory: 16, placed: 3.5}), times(10, machine{cores: 4, memory: 16, placed: 3.6})...)
	for _, tc := range []struct {
		limits string
		want   []string
	}{
		{"limits: {cpu: 1000}", []string{isReady}},
		{"limits: {cpu: 1000, ephemeral-storage: 0}", []string{"N-AUTO Watch: podsWithoutPlace=2 podsToPlaceWithMargin=6 cpuWithoutPlace=1 cpuRoom=992 memoryWithoutPlace=536870912 memoryRoom=unbounded", unknownRoom, isUnknown}},
	} {
		in := loaded(t, 300)
		in.Clusters[0].Endpoint.CoachNodePools = true
		expect(t, tc.limits, ofNodes(t, reviewed(t, in, ready+pool("general", tc.limits, used, "True"), onNodes(nodes))), tc.want)
	}
}
