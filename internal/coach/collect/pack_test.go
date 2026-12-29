// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import "testing"

// A workload finds only the room that those before it leave on each node, and
// the largest pods go first, whatever the order of the workloads. The sums
// are enough in every case.
func TestPodsOfSeveralWorkloadsOnTheNodes(t *testing.T) {
	const core, gib = 1000, 1 << 30
	pods := func(count, cores, memory int64) fit {
		return fit{request: [2][2]int64{{cores * core, memory * gib}}, count: [2]int64{count}}
	}
	// open has cores, GiB and pods free, beside as much that is taken.
	open := func(cores, memory, places int64) *node {
		taken := [3]int64{cores * core, memory * gib, places}
		return &node{placed: taken, total: [3]int64{2 * taken[0], 2 * taken[1], 2 * taken[2]}}
	}
	for _, tc := range []struct {
		name  string
		nodes []*node
		fits  []fit
		left  int64
		rest  [2]int64
	}{
		{"the first takes the only node large enough", []*node{open(4, 64, 100), open(2, 64, 100)}, []fit{pods(1, 3, 1), pods(1, 3, 2)}, 1, [2]int64{3 * core, 2 * gib}},
		{"the first takes the memory", []*node{open(8, 4, 100), open(8, 2, 100)}, []fit{pods(1, 1, 3), pods(1, 1, 3)}, 1, [2]int64{core, 3 * gib}},
		{"the first takes the last place for a pod", []*node{open(8, 64, 1)}, []fit{pods(1, 1, 1), pods(1, 1, 1)}, 1, [2]int64{core, gib}},
		{"the largest goes first", []*node{open(3, 64, 100), open(1, 64, 100)}, []fit{pods(1, 1, 1), pods(1, 3, 1)}, 0, [2]int64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := capacity{nodes: tc.nodes, known: [3]bool{true, true, true}}
			for _, n := range tc.nodes {
				for i := range c.total {
					c.total[i] += n.total[i]
				}
			}
			all, left, rest := c.pack(&demand{fits: tc.fits}, 0)
			if all != 2 || left != tc.left || rest != tc.rest {
				t.Errorf("%d pods, %d without a place, which request %v; want 2, %d, %v", all, left, rest, tc.left, tc.rest)
			}
		})
	}
}
