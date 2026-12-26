// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const groupVPA = "autoscaling.k8s.io"

// policy is the container's own policy, else the one for every container,
// as the VPA picks it (VPA 1.8.1, GetContainerResourcePolicy).
func (v *vpa) policy(container string) vpaPolicy {
	for _, name := range []string{container, anyContainer} {
		if i := slices.IndexFunc(v.policies, func(p vpaPolicy) bool { return p.ContainerName == name }); i >= 0 {
			return v.policies[i]
		}
	}
	return vpaPolicy{}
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

// targeting are the VPAs that act on the workload: one in Off only
// recommends.
func (s *space) targeting(w *workload) []*vpa {
	var out []*vpa
	for _, v := range s.vpas {
		if v.target != nil && *v.target == w.ref && v.mode != vpaOff {
			out = append(out, v)
		}
	}
	return out
}

// vpa is the workload's one VPA; nil with none, or with several, whose
// effect upstream calls undefined.
func (s *space) vpa(w *workload) *vpa {
	if all := s.targeting(w); len(all) == 1 {
		return all[0]
	}
	return nil
}

// vertical runs V-MULTI, V-HPA and R-LIM on every workload of the
// namespace, and notes a deprecated mode.
func (s *space) vertical(rv *review) {
	for _, w := range s.workloads {
		all := s.targeting(w)
		if len(all) > 1 {
			rv.find(v1alpha1.CheckVPAMultiple, w.ref, s.reference(groupVPA, kindVPA, all[0].name), count("verticalPodAutoscalers", len(all), "spec.targetRef"))
		}
		if len(all) != 1 {
			continue
		}
		v := all[0]
		if v.mode == vpaAuto {
			rv.note(v1alpha1.NoteVPAAutoDeprecated, w.ref)
		}
		if shared := s.shared(w, v); len(shared) > 0 {
			rv.find(v1alpha1.CheckVPAWithHPA, w.ref, s.reference(groupVPA, kindVPA, v.name), shared...)
		}
		for _, l := range s.ranges {
			if above := l.below(w, v); len(above) > 0 {
				rv.find(v1alpha1.CheckLimitRange, w.ref, s.reference("", kindLimitRange, l.name), above...)
			}
		}
	}
}

// shared counts, per resource, the autoscalers' metrics on a request the
// VPA moves.
func (s *space) shared(w *workload, v *vpa) []v1alpha1.PeakFact {
	var facts []v1alpha1.PeakFact
	for _, r := range resources {
		n := 0
		for _, h := range s.hpas {
			if h.target == nil || *h.target != w.ref {
				continue
			}
			for _, m := range h.metrics {
				if m.resource == r && slices.ContainsFunc(w.containers, func(c container) bool {
					return (m.container == "" || m.container == c.name) && v.moves(c, r)
				}) {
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

// below lists where the range's maximum is under what the VPA sets at the
// least: the VPA's own policy wins over the range, whose admission then
// refuses the pod (VPA 1.8.1, docs/features.md).
func (l *limitRange) below(w *workload, v *vpa) []v1alpha1.PeakFact {
	var facts []v1alpha1.PeakFact
	for _, c := range w.containers {
		p := v.policy(c.name)
		for _, r := range resources {
			least := p.MinAllowed.of(r)
			if least == nil || !v.moves(c, r) {
				continue
			}
			for _, i := range l.items {
				if most := i.Max.of(r); most != nil && i.Type != corev1.LimitTypePersistentVolumeClaim && least.Cmp(*most) > 0 {
					facts = append(facts,
						v1alpha1.PeakFact{Name: "minAllowed", Value: amount(r, least), From: "spec.resourcePolicy.containerPolicies[" + p.ContainerName + "].minAllowed." + string(r)},
						v1alpha1.PeakFact{Name: "limitRangeMax", Value: amount(r, most), From: "spec.limits[" + string(i.Type) + "].max." + string(r)})
				}
			}
		}
	}
	return facts
}

// amount writes a quantity in cores or in bytes.
func amount(r corev1.ResourceName, q *resource.Quantity) string {
	if r == corev1.ResourceCPU {
		return strconv.FormatFloat(float64(q.MilliValue())/1000, 'f', -1, 64)
	}
	return strconv.FormatInt(q.Value(), 10)
}
