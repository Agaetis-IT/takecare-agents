// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
)

// drawn is a cluster drawn at random, in thousandths of a core and in MiB:
// six pods to place with the margin, the open nodes, and what one autoscaler
// may still add.
type drawn struct {
	pod   [2]int64
	nodes [][2]int64
	free  [][2]int64
	room  [2]int64
	most  int64
}

// takes is how many of the pods fit in an amount.
func (d drawn) takes(of [2]int64) int64 { return min(of[0]/d.pod[0], of[1]/d.pod[1]) }

// lack is how many pods have no place on the nodes there are.
func (d drawn) lack() int64 {
	left := int64(6)
	for _, f := range d.free {
		left -= d.takes(f)
	}
	return max(left, 0)
}

// fits says whether whole new nodes, each of the size of an open one, hold so
// many pods within the room: every mix of sizes is tried, or one size at a
// time.
func (d drawn) fits(left, most int64, room [2]int64, mixed bool) bool {
	if left <= 0 {
		return true
	}
	for i, n := range d.nodes {
		if most < 1 || d.takes(n) == 0 || n[0] > room[0] || n[1] > room[1] || slices.Contains(d.nodes[:i], n) {
			continue
		}
		one := d
		if !mixed {
			one.nodes = [][2]int64{n}
		}
		if one.fits(left-d.takes(n), most-1, [2]int64{room[0] - n[0], room[1] - n[1]}, mixed) {
			return true
		}
	}
	return false
}

// A peak is Ready only when whole nodes hold its pods. Each cluster, of
// nodes of several sizes, is compared with an exact count, worked out here
// from the drawn figures alone. The seed is fixed.
func TestReadyAgainstAnExactCount(t *testing.T) {
	const clusters, usedCores, usedGiB = 1200, 24, 96
	var (
		rng    = rand.New(rand.NewPCG(19, 5)) //nolint:gosec // a test's table, the same at each run
		sizes  = [][2]int64{{2, 8}, {4, 16}, {4, 32}, {8, 16}, {8, 32}}
		pods   = [][2]int64{{500, 256}, {500, 4096}, {1000, 6144}, {2500, 256}, {2500, 7168}}
		cores  = []int64{0, 300, 600, 1200, 1900}
		memory = []int64{100, 3072, 4608, 6656}
	)
	pick := func(of []int64) int64 { return of[rng.IntN(len(of))] }
	var mu sync.Mutex
	seen := map[string]int{}
	// The clusters are drawn one after the other, and reviewed in parallel.
	var reviews [clusters]func(t *testing.T)
	for n := range clusters {
		d := drawn{pod: pods[rng.IntN(len(pods))], room: [2]int64{rng.Int64N(30_000), rng.Int64N(120 * 1024)}, most: rng.Int64N(8)}
		open := 2 + rng.IntN(4)
		machines := make([]machine, 0, open+1)
		for range open {
			size := sizes[rng.IntN(len(sizes))]
			free := [2]int64{pick(cores), pick(memory)}
			d.nodes, d.free = append(d.nodes, [2]int64{size[0] * 1000, size[1] * 1024}), append(d.free, free)
			machines = append(machines, machine{cores: float64(size[0]), memory: float64(size[1]), placed: float64(size[0]*1000-free[0]) / 1000, used: float64(size[1]*1024-free[1]) / 1024})
		}
		// A size that only a closed node has is none of a new node's.
		machines = append(machines, machine{cores: 64, memory: 256, placed: 64, used: 256, closed: true})
		reviews[n] = func(t *testing.T) {
			in := loaded(t, 300)
			var pools, scaler string
			if n%2 == 0 {
				in.Clusters[0].Endpoint.CoachNodePools = true
				pools = pool("general", fmt.Sprintf("limits: {cpu: %dm, memory: %dMi, nodes: %d}", usedCores*1000+d.room[0], usedGiB*1024+d.room[1], 6+d.most),
					fmt.Sprintf("resources: {cpu: '%d', memory: %dGi}, nodes: 6", usedCores, usedGiB), "True")
			} else {
				scaler = fmt.Sprintf("max_nodes_count %d, nodes_count/ready 6, cpu_limits_cores/maximum %g, cluster_cpu_current_cores %d, memory_limits_bytes/maximum %d, cluster_memory_current_bytes %d",
					6+d.most, float64(usedCores*1000+d.room[0])/1000, usedCores, (usedGiB*1024+d.room[1])<<20, int64(usedGiB)<<30)
			}
			objects := asking(fmt.Sprintf("%dm", d.pod[0]), fmt.Sprintf("%dMi", d.pod[1])) + pools
			got := string(reviewed(t, in, objects, onNodes(machines, across(collect.QueryNodeAutoscaler, scaler), busy(float64(d.pod[0])/1000))).Verdicts[0].Verdict)

			lack := d.lack()
			holds, alike := d.fits(lack, d.most, d.room, true), d.fits(lack, d.most, d.room, false)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case got == isReady && !holds:
				t.Errorf("cluster %d is Ready, and whole nodes do not hold its pods: %+v", n, d)
			case got != isReady && alike:
				t.Errorf("cluster %d is %s, and nodes of one size hold its pods: %+v", n, got, d)
			case lack == 0:
				seen["room today"]++
			case holds:
				seen["whole nodes hold them"]++
			case lack <= d.takes(d.room):
				seen["the room does, and whole nodes do not"]++
			default:
				seen["no room"]++
			}
		}
	}
	t.Run("clusters", func(t *testing.T) {
		const batch = 100
		for first := 0; first < clusters; first += batch {
			t.Run(fmt.Sprintf("from %d", first), func(t *testing.T) {
				t.Parallel()
				for _, review := range reviews[first:min(first+batch, clusters)] {
					review(t)
				}
			})
		}
	})
	for _, kind := range []string{"room today", "whole nodes hold them", "the room does, and whole nodes do not", "no room"} {
		if seen[kind] < clusters/50 {
			t.Errorf("%d clusters of the kind %q: too few to prove anything of it", seen[kind], kind)
		}
	}
}
