// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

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
	covered, unsure := a.holds(t.Context(), c.pack(pods), c.lacking(pods), c.sizes())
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

// looked counts how often a search looks at its context, once per autoscaler
// tried.
type looked struct {
	context.Context
	times int
}

func (l *looked) Err() error {
	l.times++
	return l.Context.Err()
}

// The search gives up a size as soon as a pod does not fit an empty node of
// it, and ends with its context: the room is then unsure, never proven.
func TestSearchEnds(t *testing.T) {
	c := &capacity{known: [3]bool{true, true, true}}
	for i := range int64(10) {
		full := [3]int64{4000 + i, 16000 - i, 110}
		// Its cores and its memory are taken, not its places for pods.
		c.nodes = append(c.nodes, &node{total: full, placed: [3]int64{full[0], full[1], 0}})
		c.total = [3]int64{c.total[0] + full[0], c.total[1] + full[1], c.total[2] + full[2]}
	}
	c.placed = [3]int64{c.total[0], c.total[1], 0}
	a := &autoscaling{read: true}
	for range 100 {
		a.leave(offer{left: [2]int64{1 << 30, 1 << 30}, nodes: 500, adds: true, firm: true})
	}
	ended, end := context.WithCancel(t.Context())
	end()
	for name, tc := range map[string]struct {
		ctx    context.Context
		cores  int64
		tried  int
		unsure bool
	}{
		"pods that fit":                     {t.Context(), 1000, 1, false},
		"pods that fit, and no time":        {ended, 1000, 10, true},
		"one pod too large for every size":  {t.Context(), 5000, 0, true},
		"the same, and no time to try them": {ended, 5000, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			d := &demand{}
			for range 1000 {
				d.fits = append(d.fits, fit{w: &workload{}, request: [2][2]int64{{1000, 1000}, {1000, 1000}}, count: [2]int64{1, 1}})
			}
			d.fits[999].request = [2][2]int64{{tc.cores, 1000}, {tc.cores, 1000}}
			ctx, pods := &looked{Context: tc.ctx}, c.pods(d, 0)
			covered, unsure := a.holds(ctx, c.pack(pods), c.lacking(pods), c.sizes())
			if !covered || unsure != tc.unsure || ctx.times != tc.tried {
				t.Errorf("covered %v, unsure %v, %d autoscalers tried; want true, %v, %d", covered, unsure, ctx.times, tc.unsure, tc.tried)
			}
			if o := c.compare(tc.ctx, d, a); o.unknown != tc.unsure {
				t.Errorf("the peak's room is unknown: %v, want %v", o.unknown, tc.unsure)
			}
		})
	}
}

// The search has half of the review's time.
func TestSearchLeavesTime(t *testing.T) {
	free, done := searching(t.Context())
	defer done()
	if _, bounded := free.Deadline(); bounded {
		t.Error("a review without an end bounds the search")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	half, done := searching(ctx)
	defer done()
	if end, _ := half.Deadline(); time.Until(end) > 30*time.Minute || time.Until(end) < 25*time.Minute {
		t.Errorf("the search has %s of an hour", time.Until(end))
	}
}

// What the ten sizes hold, all the sizes do: those left out are never what a
// room is sure without. The seed is fixed.
func TestSizesLeftOutProveNothing(t *testing.T) {
	rng := rand.New(rand.NewPCG(19, 11)) //nolint:gosec // a test's table, the same at each run
	sure, cut := 0, 0
	for n := range 3000 {
		c := &capacity{}
		for _, cores := range []int64{2, 4, 8, 32} {
			memory := cores * []int64{2, 4, 8}[rng.IntN(3)] * 1024
			for range 1 + rng.IntN(8) {
				c.nodes = append(c.nodes, &node{total: [3]int64{cores * 1000, memory + rng.Int64N(12), 110}})
			}
		}
		all := make([][3]int64, 0, len(c.nodes))
		for _, n := range c.nodes {
			all = append(all, n.total)
		}
		of := c.nodes[rng.IntN(len(c.nodes))].total
		pods := []alike{{[3]int64{of[ofCPU] * 7 / 8, of[ofMemory] - rng.Int64N(12), 1}, 1 + rng.Int64N(6)}}
		a := &autoscaling{}
		a.leave(offer{left: [2]int64{rng.Int64N(60_000), rng.Int64N(400_000)}, nodes: -1, adds: true, firm: true})
		covered, unsure := a.holds(t.Context(), pods, [3]bool{true, true}, c.sizes())
		_, never := a.holds(t.Context(), pods, [3]bool{true, true}, all)
		switch {
		case covered && !unsure && never:
			t.Errorf("cluster %d: %v is sure on %v, and on no size of its nodes", n, pods, c.sizes())
		case covered && !unsure:
			sure++
		case covered && !never:
			cut++
		}
		if slices.ContainsFunc(c.sizes(), func(s [3]int64) bool { return !slices.Contains(all, s) }) {
			t.Errorf("cluster %d: a size that no node has", n)
		}
	}
	if sure < 100 || cut == 0 {
		t.Errorf("%d clusters are sure, %d in doubt for a size left out: too few to prove anything", sure, cut)
	}
}
