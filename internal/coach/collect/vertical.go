// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const groupVPA = "autoscaling.k8s.io"

// verticalChecks are the layer's, and several those that are blind on a
// workload several VPAs act on, which V-MULTI says: V-HPA, which is not
// computed, and those on its need, made on the template's request, which is
// not what runs.
var (
	verticalChecks = []v1alpha1.PeakCheck{v1alpha1.CheckVPAMax, v1alpha1.CheckVPAWithHPA, v1alpha1.CheckVPAMultiple}
	several        = append(slices.Clone(needChecks), v1alpha1.CheckVPAWithHPA)
)

// policy is the container's own policy, the first of them, else the one for
// every container, the last of them, as the VPA picks it (VPA 1.8.1,
// GetContainerResourcePolicy).
func (v *vpa) policy(container string) vpaPolicy {
	var every vpaPolicy
	for _, p := range v.policies {
		switch p.ContainerName {
		case container:
			return p
		case anyContainer:
			every = p
		}
	}
	return every
}

// moves says whether the VPA sets the container's request for r. It never
// touches an init container, sidecars included (VPA 1.8.1,
// GetContainersResources).
func (v *vpa) moves(c container, r corev1.ResourceName) bool {
	p := v.policy(c.name)
	return v.mode != vpaOff && !c.sidecar && p.Mode != vpaOff && (p.ControlledResources == nil || slices.Contains(p.ControlledResources, r))
}

// sets says whether it does so today: without a recommendation, it moves
// nothing.
func (v *vpa) sets(c container, r corev1.ResourceName) bool {
	return v.moves(c, r) && v.targets[c.name].of(r) != nil
}

// vpa is the workload's one VPA; nil with none, or with several, whose
// effect upstream calls undefined.
func (w *workload) vpa() *vpa {
	if len(w.vpas) == 1 {
		return w.vpas[0]
	}
	return nil
}

// vertical runs V-MULTI and V-HPA on every workload of the namespace, and
// notes a deprecated mode.
func (s *space) vertical(ctx context.Context, rv *review) error {
	for _, v := range s.vpas {
		if v.target == nil {
			rv.blindObject(v1alpha1.PeakBlindAnswerUnknown, s.ref(kindVPA[1]), v.name, verticalChecks)
		}
	}
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		if n := len(w.vpas); n > 1 {
			rv.find(v1alpha1.CheckVPAMultiple, w.ref, s.reference(groupVPA, kindVPA, w.vpas[0].name), count("verticalPodAutoscalers", n, "spec.targetRef"))
			rv.blindObject(v1alpha1.PeakBlindAnswerUnknown, s.ref(string(w.ref.Kind)), w.ref.Name, several)
		}
		v := w.vpa()
		if v == nil {
			continue
		}
		if v.mode == vpaAuto {
			rv.note("", v1alpha1.NoteVPAAutoDeprecated, w.ref)
		}
		if shared := w.shared(v); len(shared) > 0 {
			rv.find(v1alpha1.CheckVPAWithHPA, w.ref, s.reference(groupVPA, kindVPA, v.name), shared...)
		}
	}
	return nil
}

// ranged runs R-LIM at a peak on the workloads not projected there: what
// their VPA alone says.
func (s *space) ranged(ctx context.Context, rv *review, peak v1alpha1.PeakName) error {
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, projected := s.needs[peak][w]; !projected {
			s.above(rv, peak, w, w.vpa(), nil)
		}
	}
	return nil
}

// shared counts, per resource, the autoscalers' metrics on a request the
// VPA moves.
func (w *workload) shared(v *vpa) []v1alpha1.PeakFact {
	var facts []v1alpha1.PeakFact
	for _, r := range resources {
		moved := slices.DeleteFunc(slices.Clone(w.containers), func(c container) bool { return !v.moves(c, r) })
		n := 0
		for _, h := range w.hpas {
			for _, m := range h.metrics {
				if m.resource == r && slices.ContainsFunc(moved, func(c container) bool { return m.container == "" || m.container == c.name }) {
					n++
				}
			}
		}
		if n > 0 {
			facts = append(facts, count(sharedMetrics[r], n, "spec.metrics"))
		}
	}
	return facts
}

var sharedMetrics = map[corev1.ResourceName]string{corev1.ResourceCPU: "sharedCpuMetrics", corev1.ResourceMemory: "sharedMemoryMetrics"}

// bound is the least amount of r a container gets or needs, or the whole
// pod, and the fact that says so.
type bound struct {
	fact  v1alpha1.PeakFact
	r     corev1.ResourceName
	least *quantity
	pod   bool
}

// lower are the bounds a VPA's minAllowed set, one per policy and resource.
func (w *workload) lower(v *vpa) []bound {
	if v == nil {
		return nil
	}
	var out []bound
	for _, c := range w.containers {
		p := v.policy(c.name)
		for _, r := range resources {
			from := "spec.resourcePolicy.containerPolicies[" + p.ContainerName + "].minAllowed." + string(r)
			if q := p.MinAllowed.of(r); q != nil && v.moves(c, r) && !slices.ContainsFunc(out, func(b bound) bool { return b.fact.From == from }) {
				out = append(out, bound{fact: v1alpha1.PeakFact{Name: "minAllowed", Value: amount(r, q), From: from}, r: r, least: q})
			}
		}
	}
	return out
}

// fact names the VPA beside what it does to the finding, read at a field.
func (v *vpa) fact(from string) v1alpha1.PeakFact {
	return v1alpha1.PeakFact{Name: "verticalPodAutoscaler", Value: v.name, From: from}
}

// above is R-LIM: where a range's maximum is under what the VPA sets at the
// least, or under one of the needs given, one bound then range after the
// other. The VPA's own policy wins over the range, whose admission then
// refuses the pod (VPA 1.8.1, docs/features.md). The finding names the first
// range by name; a maximum read from another one says which.
func (s *space) above(rv *review, peak v1alpha1.PeakName, w *workload, v *vpa, needed []bound) {
	set := w.lower(v)
	conflicts := func(bounds []bound) func(*limitRange) bool {
		return func(l *limitRange) bool {
			return slices.ContainsFunc(l.items, func(i limitItem) bool { return slices.ContainsFunc(bounds, i.under) })
		}
	}
	bounds := slices.Concat(set, needed)
	first := slices.IndexFunc(s.ranges, conflicts(bounds))
	if first < 0 {
		return
	}
	var found facts
	if slices.ContainsFunc(s.ranges, conflicts(set)) {
		found.list = []v1alpha1.PeakFact{v.fact("spec.targetRef")}
	}
	for _, b := range bounds {
		said := false
		for n, l := range s.ranges {
			for _, i := range l.items {
				if !i.under(b) {
					continue
				}
				found.add(func() []v1alpha1.PeakFact {
					from := "spec.limits[" + string(i.Type) + "].max." + string(b.r)
					if n != first {
						from = kindLimitRange[1] + "/" + l.name + ": " + from
					}
					pair := []v1alpha1.PeakFact{{Name: "limitRangeMax", Value: amount(b.r, i.Max.of(b.r)), From: shorten(from)}}
					if !said {
						said = true
						pair = slices.Insert(pair, 0, b.fact)
					}
					return pair
				})
			}
		}
	}
	list := found.list
	if found.cut {
		list = found.counted(factConflicts, "spec.limits")
	}
	rv.findAt(peak, v1alpha1.CheckLimitRange, v1alpha1.PeakGives, w.ref, s.reference("", kindLimitRange, s.ranges[first].name), list...)
}

// under says whether the item's maximum is below a bound of a container, or
// a pod's below one of the pod itself.
func (i limitItem) under(b bound) bool {
	most := i.Max.of(b.r)
	return most != nil && (i.Type == corev1.LimitTypePod || i.Type == corev1.LimitTypeContainer && !b.pod) && b.least.Cmp(most.Quantity) > 0
}

// amount writes a quantity in cores or in bytes; one too large to count
// in thousandths, as Kubernetes writes it.
func amount(r corev1.ResourceName, q *quantity) string {
	switch {
	case q.CmpInt64(math.MaxInt64/1000) > 0:
		return q.String()
	case r == corev1.ResourceCPU:
		return written(r, q.MilliValue())
	}
	return written(r, q.Value())
}

// written is an amount in thousandths of a core, or in bytes, as a fact
// says it: in cores, or in bytes.
func written(r corev1.ResourceName, n int64) string {
	if r == corev1.ResourceCPU {
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%d.%03d", n/1000, n%1000), "0"), ".")
	}
	return strconv.FormatInt(n, 10)
}
