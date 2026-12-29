// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import "testing"

// The most nodes a review reads, each of a size that no other passes, and
// more pods, one a node, than the nodes that may come hold: the search ends
// soon.
func TestPackingIsBounded(t *testing.T) {
	c := capacity{known: [3]bool{true, true, true}}
	for i := range int64(166) {
		n := &node{total: [3]int64{1000 + i, 1000 - i, 110}, placed: [3]int64{1000 + i, 1000 - i, 0}}
		c.nodes, c.total = append(c.nodes, n), [3]int64{c.total[0] + n.total[0], c.total[1] + n.total[1], c.total[2] + 110}
	}
	d := &demand{}
	for range 5000 {
		d.fits = append(d.fits, fit{request: [2][2]int64{{600, 600}, {600, 600}}, count: [2]int64{1, 1}})
	}
	a := &autoscaling{adds: true, room: [2]int64{largest, largest}, offers: []offer{{left: [2]int64{largest, largest}, nodes: largest, adds: true, firm: true}}}
	pods := c.pods(d, 0)
	covered, unsure := a.holds(c.pack(pods), c.lacking(pods), c.sizes())
	if !covered || !unsure || len(c.sizes()) != maxSizes {
		t.Errorf("covered %v, unsure %v, %d sizes; want a room that is unsure, of %d", covered, unsure, len(c.sizes()), maxSizes)
	}
}

// Past ten sizes, the largest and the smallest are kept: nodes of one type
// often differ by a few bytes.
func TestSizesKept(t *testing.T) {
	c := capacity{}
	for i := range int64(20) {
		c.nodes = append(c.nodes, &node{total: [3]int64{4000, 16000 + i, 110}})
	}
	small, large := [3]int64{2000, 8000, 110}, [3]int64{8000, 32000, 110}
	c.nodes = append(c.nodes, &node{total: small}, &node{total: large}, &node{total: large})
	got := c.sizes()
	if len(got) != maxSizes || got[0] != large || got[1] != small {
		t.Errorf("%d sizes, %v; want %d, %v then %v first", len(got), got, maxSizes, large, small)
	}
}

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
			left := sum(c.pack(c.pods(&demand{fits: tc.fits}, 0)))
			if want := [3]int64{tc.rest[ofCPU], tc.rest[ofMemory], tc.left}; left != want {
				t.Errorf("without a place: %v, want %v", left, want)
			}
		})
	}
}
