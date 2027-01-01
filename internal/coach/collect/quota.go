// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"math"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// counted are the amounts of a quota the projection adds to, by the name a
// quota writes them under, in the facts' order: a pod's requests or limits
// of a resource, or, without one, the pods themselves.
var counted = []struct {
	name   corev1.ResourceName
	r      corev1.ResourceName
	limits bool
}{
	{name: corev1.ResourceRequestsCPU, r: corev1.ResourceCPU},
	{name: corev1.ResourceCPU, r: corev1.ResourceCPU},
	{name: corev1.ResourceRequestsMemory, r: corev1.ResourceMemory},
	{name: corev1.ResourceMemory, r: corev1.ResourceMemory},
	{name: corev1.ResourceLimitsCPU, r: corev1.ResourceCPU, limits: true},
	{name: corev1.ResourceLimitsMemory, r: corev1.ResourceMemory, limits: true},
	{name: corev1.ResourcePods},
	{name: "count/pods"},
}

// charged is one amount: what the projection adds, the same with the margin,
// and the new pods that do not say theirs, which a quota on it refuses,
// without and with the margin.
type charged struct{ added, marginal, refused, spare int64 }

// toll is what a namespace's workloads add to its quotas at a peak.
type toll struct {
	// by is per resource, its requests then its limits; no resource is the
	// pods.
	by map[corev1.ResourceName]*[2]charged
	// from is the query that says how many pods are added, or how much
	// each grows.
	from string
	// uncounted says that a workload is missing: the sums are the least.
	uncounted bool
}

func (t *toll) of(r corev1.ResourceName, limits bool) *charged {
	if t.by == nil {
		t.by = map[corev1.ResourceName]*[2]charged{}
	}
	if t.by[r] == nil {
		t.by[r] = &[2]charged{}
	}
	if limits {
		return &t.by[r][1]
	}
	return &t.by[r][0]
}

// charge adds what a workload that needs so many pods at the peak takes from
// the quotas: its new pods at their peak request, and what a VPA adds to
// those that run.
func (s *space) charge(rv *review, peak v1alpha1.PeakName, t *toll, w *workload, figures []figure, needed pods) {
	if figures == nil || s.partial[kindLimitRange] || slices.ContainsFunc(figures, func(f figure) bool { return f.moved && !f.known }) {
		t.uncounted = true
		return
	}
	if slices.ContainsFunc(figures, func(f figure) bool { return f.vague || f.moved && f.low }) || s.lifted(figures) {
		// weigh said it.
		t.uncounted = true
	}
	pods, from, headroom := needed.n, needed.from, rv.headroom
	for _, h := range w.hpas {
		pods = max(pods, h.least)
	}
	v := w.vpa()
	marginal := pods
	if len(w.hpas) > 0 || v == nil || v.mode == vpaInitial || !w.movedCPU() {
		marginal = int(ratio(int64(pods), int64(100+headroom), 100, true))
	}
	// The quota's use counts the pods there are, not those asked for: one it
	// refused already is still to come.
	added, more := int64(max(pods-w.running, 0)), int64(max(marginal-w.running, 0))
	if t.from == "" && more > 0 {
		t.from = from
	}
	s.place(rv, peak, w, figures, added, more)
	if more > 0 && s.unpriced(w) {
		rv.blindWorkload(peak, v1alpha1.PeakBlindAnswerUnknown, w.ref, blinds[kindQuota])
		t.uncounted = true
	}
	c := t.of("", false)
	c.added, c.marginal = plus(c.added, added), plus(c.marginal, more)
	for _, r := range resources {
		for _, limits := range []bool{false, true} {
			c := t.of(r, limits)
			cost, rise, said := s.cost(w, figures, r, limits)
			c.added = plus(c.added, plus(ratio(added, cost[0], 1, true), ratio(int64(w.running), rise[0], 1, true)))
			c.marginal = plus(c.marginal, plus(ratio(more, cost[1], 1, true), ratio(int64(w.running), rise[1], 1, true)))
			if rise[1] > 0 && t.from == "" {
				t.from = string(QueryCPUByContainer)
				if r == corev1.ResourceMemory {
					t.from = string(QueryMemory)
				}
			}
			if !said {
				c.refused, c.spare = plus(c.refused, added), plus(c.spare, more)
			}
		}
	}
}

// unpriced says that what a new pod counts for a quota of the namespace is
// not known: a RuntimeClass may add to it, several LimitRanges fill it
// otherwise, or a LimitRange's request may replace the pod's limit as its
// request, which Kubernetes does from 1.37 on.
func (s *space) unpriced(w *workload) bool { return s.untold(w, s.held) }

// untold is unpriced for some amounts.
func (s *space) untold(w *workload, held map[filling]bool) bool {
	taken := make([]requirements, 0, len(w.containers)+len(w.starters))
	for _, c := range w.containers {
		taken = append(taken, c.resources)
	}
	for _, st := range w.starters {
		taken = append(taken, st.resources)
	}
	for a := range held {
		pod, own := w.pod.Requests.of(a.r), func(q requirements) bool { return q.request(a.r) != nil }
		if a.limit {
			pod, own = w.pod.Limits.of(a.r), func(q requirements) bool { return q.Limits.of(a.r) != nil }
		}
		bare := slices.ContainsFunc(taken, func(q requirements) bool { return !own(q) })
		switch {
		case w.unweighed, pod == nil && bare && s.split[a]:
			return true
		case pod == nil && !a.limit && w.pod.Limits.of(a.r) != nil && s.filled[a.r] != nil && !slices.ContainsFunc(taken, own):
			return true
		}
	}
	return false
}

// states says whether the container has an amount for r, zero included:
// what a quota on it asks for.
func (s *space) states(q requirements, r corev1.ResourceName, limits bool) bool {
	if limits {
		return q.Limits.of(r) != nil || s.bounded[r] != nil
	}
	return s.asked(q, r) != nil
}

// cost is what a new pod of the workload counts for r, as Kubernetes sums it
// (PodRequests, PodLimits): the pod's own, else the larger of what its
// containers and sidecars take together and of what an init container takes
// beside the sidecars before it; then its overhead, on a limit only where
// there is one. rise is what a running pod takes more once its VPA followed
// the need. Each is without, then with, the margin. said is false when a
// container does not say its own, which a pod with resources of its own may
// leave out (evaluator/core/pods.go, Constraints).
func (s *space) cost(w *workload, figures []figure, r corev1.ResourceName, limits bool) (cost, rise [2]int64, said bool) {
	defer func() {
		for n := range cost {
			if !limits || cost[n] > 0 {
				cost[n] = plus(cost[n], units(r, w.overhead.of(r)))
			}
		}
	}()
	own := s.podAsked(w, r)
	if limits {
		own = w.pod.Limits.of(r)
	}
	if own != nil {
		return [2]int64{units(r, own), units(r, own)}, rise, true
	}
	said = true
	v := w.vpa()
	var sidecars [][2]int64
	for i := range figures {
		f := &figures[i]
		if f.r != r {
			continue
		}
		at := [2]int64{f.peak, f.marginal}
		if limits {
			at = [2]int64{f.peakLimit, f.marginalLimit}
		}
		said = said && (s.states(f.resources, r, limits) || f.moved && !limits)
		var now int64
		if f.follows {
			request, limit := f.running(v)
			if now = request; limits {
				now = limit
			}
		}
		for n := range at {
			cost[n] = plus(cost[n], at[n])
			if f.follows {
				rise[n] = plus(rise[n], max(at[n]-now, 0))
			}
		}
		if f.sidecar {
			sidecars = append(sidecars, at)
		}
	}
	for _, st := range w.starters {
		q := s.asked(st.resources, r)
		if limits {
			q = s.limitOf(st.resources, r)
		}
		said = said && s.states(st.resources, r, limits)
		beside := units(r, q)
		for _, at := range sidecars[:st.sidecars] {
			beside = plus(beside, at[0])
		}
		cost[0], cost[1] = max(cost[0], beside), max(cost[1], beside)
	}
	return cost, rise, said || w.leveled()
}

// quota runs R-QUO and R-HEAD on every quota of the namespace: what it
// allows, against what it counts today and what the workloads add. A quota
// that counts some pods only is a blind spot where it could give, and so is
// one of something a pod takes and the Coach does not read.
func (s *space) quota(rv *review, peak v1alpha1.PeakName, t *toll) {
	rv.partly = false
	from := cmp.Or(t.from, string(QueryCPU))
	for _, q := range s.quotas {
		blind := t.of("", false).marginal > 0 && q.other()
		var gives, tight passed
		for _, a := range counted {
			hard, used := q.hard[string(a.name)], q.used[string(a.name)]
			if hard == nil {
				continue
			}
			c := *t.of(a.r, a.limits)
			most, now := units(a.r, hard), units(a.r, used)
			group := []v1alpha1.PeakFact{
				{Name: "quotaHard", Value: written(a.r, most), From: "status.hard[" + string(a.name) + "]"},
				{Name: "quotaUsed", Value: written(a.r, now), From: "status.used[" + string(a.name) + "]"},
			}
			var raise []v1alpha1.PeakChange
			if to := plus(now, c.marginal); !t.uncounted && c.spare == 0 && to < largest {
				if a.r == corev1.ResourceMemory {
					to = whole(to)
				}
				value := quantityOf(cmp.Or(a.r, corev1.ResourcePods), to)
				raise = append(raise, *rv.change(peak, v1alpha1.ChangeRaiseQuota, s.reference("", kindQuota, q.name), "spec.hard["+string(a.name)+"]", text(hard), value.String()))
			}
			refused := math.Inf(1)
			switch {
			case c.refused > 0:
				gives.add(refused, nil, append(group, v1alpha1.PeakFact{Name: "refusedPods", Value: written("", c.refused), From: from})...)
			case plus(now, c.added) > most:
				gives.add(times(plus(now, c.added), most), raise, append(group, v1alpha1.PeakFact{Name: "projectedAdded", Value: written(a.r, c.added), From: from})...)
			case c.spare > 0:
				tight.add(refused, nil, append(group, v1alpha1.PeakFact{Name: "refusedPods", Value: written("", c.spare), From: from})...)
			case plus(now, c.marginal) > most:
				tight.add(times(plus(now, c.marginal), most), raise, append(group, v1alpha1.PeakFact{Name: "addedWithMargin", Value: written(a.r, c.marginal), From: from})...)
			}
		}
		if blind || q.scoped && len(gives.bounds)+len(tight.bounds) > 0 {
			// An object of the cluster's, at this peak alone.
			kind := s.ref(kindQuota[1])
			rv.unseen = append(rv.unseen, unseen{Peak: peak, Reason: v1alpha1.PeakBlindAnswerUnknown, Ref: kind + "/" + q.name, Checks: blinds[kindQuota], kind: kind})
		}
		if q.scoped {
			continue
		}
		ref := v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(s.name), Kind: v1alpha1.PeakWorkloadKind(kindQuota[1]), Name: q.name}
		rv.passes(peak, v1alpha1.CheckQuota, ref, s.reference("", kindQuota, q.name), gives)
		rv.passes(peak, v1alpha1.CheckQuotaHeadroom, ref, s.reference("", kindQuota, q.name), tight)
	}
}

// other says whether the quota bounds something a new pod may take that the
// Coach does not read: storage, a device, huge pages.
func (q *quota) other() bool {
	for name := range q.hard {
		known := slices.ContainsFunc(counted, func(a struct {
			name   corev1.ResourceName
			r      corev1.ResourceName
			limits bool
		}) bool {
			return string(a.name) == name
		})
		if !known && (name == string(corev1.ResourceEphemeralStorage) || name == string(corev1.ResourcePersistentVolumeClaims) ||
			strings.HasPrefix(name, "requests.") || strings.HasPrefix(name, "limits.") || strings.HasPrefix(name, "hugepages-") ||
			strings.Contains(name, ".storageclass.storage.k8s.io/")) {
			return true
		}
	}
	return false
}
