// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"slices"

	corev1 "k8s.io/api/core/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// room is what one workload has in a peak's floor: its line, or why it has
// none.
type room struct {
	line *v1alpha1.FloorLine
	why  v1alpha1.FloorIncompleteReason
}

// ledger is a peak's floor while the review runs. Past the review's bound of
// lines the peak has none, and they are dropped at once.
type ledger struct {
	rooms map[v1alpha1.WorkloadRef]room
	over  bool
}

// capacity is a workload's line at a peak (spec 19 §6.3): what the projection
// needs, without the margin and whatever today's settings are.
func (s *space) capacity(rv *review, peak v1alpha1.PeakName, w *workload, u *usage, f forecast, figures []figure) room {
	switch {
	case s.byReplicas(w):
		return room{why: v1alpha1.FloorProjectionByReplicas}
	case rv.partly, s.hpaUnread, figures == nil, slices.ContainsFunc(w.hpas, (*autoscaler).stopped), slices.ContainsFunc(figures, func(f figure) bool { return f.r == corev1.ResourceMemory && (!f.known || f.low) }):
		return room{why: v1alpha1.FloorProjectionBlind}
	case len(w.containers) > v1alpha1.MaxFloorContainers:
		return room{why: v1alpha1.FloorTooLarge}
	}
	load := int64(rv.load(peak))
	use := micros(u.answers[QueryCPU][series{kind: string(w.ref.Kind), name: w.ref.Name}])
	line := &v1alpha1.FloorLine{Peak: peak, Workload: w.ref, Window: rv.window(peak)}
	var total, each int64
	if len(w.hpas) == 0 {
		pods := max(f.pods(0, rv.load(peak)).n, 1)
		minimum := int32(min(pods, 1<<31-1)) //nolint:gosec // bounded here
		line.MinPods = &minimum
		total = ratio(use, load, 100*1000, true)
		each = ratio(total, 1, int64(minimum), true)
	}
	for _, h := range w.hpas {
		// The requests that keep each pod's use at the target.
		needed := ratio(use, load, h.target100()*1000, true)
		total, each = max(total, needed), max(each, ratio(needed, 1, int64(h.most), true))
	}
	line.CPURequests, line.CPURequestPerPodMin = quantityOf(corev1.ResourceCPU, total), quantityOf(corev1.ResourceCPU, each)
	for i := range figures {
		if c := &figures[i]; c.r == corev1.ResourceMemory {
			line.Containers = append(line.Containers, v1alpha1.FloorContainer{Name: c.name, Memory: quantityOf(c.r, c.need)})
		}
	}
	return room{line: line}
}

// keep writes a workload's room in a peak's floor.
func (rv *review) keep(peak v1alpha1.PeakName, w v1alpha1.WorkloadRef, r room) {
	if rv.floors == nil {
		rv.floors = map[v1alpha1.PeakName]*ledger{}
	}
	l := rv.floors[peak]
	if l == nil {
		l = &ledger{rooms: map[v1alpha1.WorkloadRef]room{}}
		rv.floors[peak] = l
	}
	if l.over {
		return
	}
	l.rooms[w] = r
	if len(l.rooms) > v1alpha1.MaxFloorLines {
		l.over, l.rooms = true, nil
	}
}

// close gives the workloads without a room at a peak theirs: what was not
// projected is a blind spot, never nothing to protect.
func (rv *review) close(spaces []*space) {
	for _, peak := range rv.future {
		for _, s := range spaces {
			refs := slices.Clone(s.unread)
			for _, w := range s.workloads {
				refs = append(refs, w.ref)
			}
			for _, ref := range refs {
				l := rv.floors[peak]
				if l == nil || !l.over && l.rooms[ref] == (room{}) {
					rv.keep(peak, ref, room{why: v1alpha1.FloorProjectionBlind})
				}
			}
		}
	}
}

// floor is the review's: the nearest peak first, at most
// v1alpha1.MaxFloorLines lines and entries of a workload, and
// v1alpha1.MaxReviewFloorBytes with the entries that stand for a whole peak,
// whose room is kept. A peak that would pass one has such an entry,
// FloorTooLarge, instead of its lines; so has one of which nothing is known,
// ProjectionBlind.
func (rv *review) floor() ([]v1alpha1.FloorLine, []v1alpha1.FloorIncomplete) {
	var lines []v1alpha1.FloorLine
	var gaps []v1alpha1.FloorIncomplete
	entry := func(peak v1alpha1.PeakName, w *v1alpha1.WorkloadRef, why v1alpha1.FloorIncompleteReason) v1alpha1.FloorIncomplete {
		return v1alpha1.FloorIncomplete{Peak: peak, Workload: w, Window: rv.window(peak), Reason: why}
	}
	// Two empty lists, and every peak's own entry at the longest reason.
	bytes, count := 4, 0
	for _, peak := range rv.future {
		bytes += size(entry(peak, nil, v1alpha1.FloorProjectionByReplicas)) + 1
	}
	for _, peak := range rv.future {
		l := rv.floors[peak]
		switch {
		case rv.unlisted, l == nil:
			gaps = append(gaps, entry(peak, nil, v1alpha1.FloorProjectionBlind))
			continue
		case l.over, count+len(l.rooms) > v1alpha1.MaxFloorLines:
			gaps = append(gaps, entry(peak, nil, v1alpha1.FloorTooLarge))
			continue
		}
		var own []v1alpha1.FloorLine
		var without []v1alpha1.FloorIncomplete
		more := 0
		for ref, r := range l.rooms {
			if r.line != nil {
				own = append(own, *r.line)
				more += size(*r.line) + 1
				continue
			}
			without = append(without, entry(peak, &ref, r.why))
			more += size(without[len(without)-1]) + 1
		}
		if bytes+more > v1alpha1.MaxReviewFloorBytes {
			gaps = append(gaps, entry(peak, nil, v1alpha1.FloorTooLarge))
			continue
		}
		bytes, count = bytes+more, count+len(l.rooms)
		slices.SortFunc(own, func(a, b v1alpha1.FloorLine) int { return byWorkload(a.Workload, b.Workload) })
		slices.SortFunc(without, func(a, b v1alpha1.FloorIncomplete) int { return byWorkload(*a.Workload, *b.Workload) })
		lines, gaps = append(lines, own...), append(gaps, without...)
	}
	return lines, gaps
}
