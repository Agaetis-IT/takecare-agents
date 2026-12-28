// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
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
func (s *space) charge(t *toll, w *workload, figures []figure, pods int, from string, headroom int) {
	if figures == nil || s.partial[kindLimitRange] || slices.ContainsFunc(figures, func(f figure) bool { return f.moved && !f.known }) {
		t.uncounted = true
		return
	}
	for _, h := range w.hpas {
		pods = max(pods, h.least)
	}
	v := w.vpa()
	marginal := pods
	if len(w.hpas) > 0 || v == nil || v.mode == vpaInitial || !w.movedCPU() {
		marginal = int(ratio(int64(pods), int64(100+headroom), 100, true))
	}
	added, more := int64(max(pods-w.replicas, 0)), int64(max(marginal-w.replicas, 0))
	if t.from == "" && more > 0 {
		t.from = from
	}
	c := t.of("", false)
	c.added, c.marginal = plus(c.added, added), plus(c.marginal, more)
	for _, r := range resources {
		for _, limits := range []bool{false, true} {
			c := t.of(r, limits)
			cost, rise, said := s.cost(w, figures, r, limits)
			c.added = plus(c.added, plus(ratio(added, cost[0], 1, true), ratio(int64(w.replicas), rise[0], 1, true)))
			c.marginal = plus(c.marginal, plus(ratio(more, cost[1], 1, true), ratio(int64(w.replicas), rise[1], 1, true)))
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

// cost is what a new pod of the workload counts for r, as Kubernetes sums it
// (PodRequests, PodLimits): the pod's own, else the larger of what its
// containers and sidecars take together and of what an init container takes
// beside the sidecars before it. rise is what a running pod takes more once
// its VPA followed the need. Each is without, then with, the margin. said is
// false when a container does not say its own.
func (s *space) cost(w *workload, figures []figure, r corev1.ResourceName, limits bool) (cost, rise [2]int64, said bool) {
	own := w.pod.request(r)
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
		at, given := [2]int64{f.peak, f.marginal}, f.asked != nil || f.moved
		if limits {
			at, given = [2]int64{f.peakLimit, f.marginalLimit}, f.limit != nil
		}
		said = said && given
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
		said = said && q != nil
		beside := units(r, q)
		for _, at := range sidecars[:st.sidecars] {
			beside = plus(beside, at[0])
		}
		cost[0], cost[1] = max(cost[0], beside), max(cost[1], beside)
	}
	return cost, rise, said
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
			var change *v1alpha1.PeakChange
			if to := plus(now, c.marginal); !t.uncounted && c.spare == 0 && to < largest {
				if a.r == corev1.ResourceMemory {
					to = whole(to)
				}
				value := quantityOf(cmp.Or(a.r, corev1.ResourcePods), to)
				change = rv.change(peak, v1alpha1.ChangeRaiseQuota, s.reference("", kindQuota, q.name), "spec.hard["+string(a.name)+"]", text(hard), value.String())
			}
			switch {
			case c.refused > 0:
				gives.add(nil, append(group, v1alpha1.PeakFact{Name: "refusedPods", Value: written("", c.refused), From: from})...)
			case plus(now, c.added) > most:
				gives.add(change, append(group, v1alpha1.PeakFact{Name: "projectedAdded", Value: written(a.r, c.added), From: from})...)
			case c.spare > 0:
				tight.add(nil, append(group, v1alpha1.PeakFact{Name: "refusedPods", Value: written("", c.spare), From: from})...)
			case plus(now, c.marginal) > most:
				tight.add(change, append(group, v1alpha1.PeakFact{Name: "addedWithMargin", Value: written(a.r, c.marginal), From: from})...)
			}
		}
		if blind || q.scoped && gives.facts.n+tight.facts.n > 0 {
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
