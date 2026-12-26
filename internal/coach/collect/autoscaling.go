// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The autoscaler's conditions H-ACT reads.
const (
	conditionAble   = "AbleToScale"
	conditionActive = "ScalingActive"
)

// missingRequest names H-REQ's facts.
var missingRequest = map[corev1.ResourceName]string{corev1.ResourceCPU: "missingCpuRequest", corev1.ResourceMemory: "missingMemoryRequest"}

// reference is an object of the namespace, as a finding names it.
func (s *space) reference(group string, kind [2]string, name string) v1alpha1.ObjectReference {
	return v1alpha1.ObjectReference{Group: group, Kind: kind[1], Namespace: s.name, Name: name}
}

// autoscaling runs H-ACT and H-REQ on every autoscaler of the namespace.
func (s *space) autoscaling(rv *review) {
	for _, h := range s.hpas {
		if h.target == nil {
			// It scales a kind the Coach does not read, and the API cannot
			// name that workload.
			rv.blind(v1alpha1.PeakBlindAnswerUnknown, s.ref(kindHPA)+"/"+h.name, append(slices.Clone(hpaChecks), v1alpha1.CheckVPAWithHPA))
			continue
		}
		object := s.reference("autoscaling", kindHPA, h.name)
		s.active(rv, h, object)
		if w := s.workload(*h.target); w != nil && !s.partial[kindLimitRange] {
			if missing := s.missing(w, h); len(missing) > 0 {
				rv.find(v1alpha1.CheckHPARequest, w.ref, object,
					append([]v1alpha1.PeakFact{count("missingRequests", len(missing), "spec.template.spec.containers")}, missing...)...)
			}
		}
	}
}

// active is H-ACT: one condition False is enough to give; one absent or
// Unknown, with none False, leaves the check blind.
func (s *space) active(rv *review, h *autoscaler, object v1alpha1.ObjectReference) {
	var facts []v1alpha1.PeakFact
	known := true
	for _, c := range []struct {
		fact, condition string
		status          metav1.ConditionStatus
	}{{"ableToScale", conditionAble, h.able}, {"scalingActive", conditionActive, h.active}} {
		if c.status == metav1.ConditionFalse {
			facts = append(facts, count(c.fact, 0, "status.conditions["+c.condition+"].status"))
		}
		known = known && c.status == metav1.ConditionTrue
	}
	switch {
	case len(facts) > 0:
		rv.find(v1alpha1.CheckHPAActive, *h.target, object, facts...)
	case !known:
		rv.blind(v1alpha1.PeakBlindAnswerUnknown, s.ref(kindHPA)+"/"+h.name, []v1alpha1.PeakCheck{v1alpha1.CheckHPAActive})
	}
}

// missing lists, as facts, the requests without which the autoscaler
// computes no utilization, by container then resource.
func (s *space) missing(w *workload, h *autoscaler) []v1alpha1.PeakFact {
	var facts []v1alpha1.PeakFact
	for _, c := range w.containers {
		for _, r := range resources {
			wanted := slices.ContainsFunc(h.metrics, func(m metric) bool {
				return m.targetType == targetUtilization && m.resource == r &&
					// A pod-level request stands for every container's, except
					// for a metric on one container.
					(m.container == c.name || m.container == "" && !w.pod.requested(r))
			})
			if wanted && !s.requested(w, c, r) {
				facts = append(facts, count(missingRequest[r], 1, c.path+".resources.requests."+string(r)))
			}
		}
	}
	return facts
}

// requested says whether the pods' container has a request for r, as the
// autoscaler sees it: the template's, the one a VPA sets, or the one a
// LimitRange fills.
func (s *space) requested(w *workload, c container, r corev1.ResourceName) bool {
	if v := s.vpa(w); v != nil && v.sets(c, r) {
		return true
	}
	return c.resources.requested(r) || slices.ContainsFunc(s.ranges, func(l *limitRange) bool {
		return slices.ContainsFunc(l.items, func(i limitItem) bool {
			// The API server derives a default request from the default
			// limit, and that one from the maximum.
			return i.Type == corev1.LimitTypeContainer && (i.DefaultRequest.of(r) != nil || i.Default.of(r) != nil || i.Max.of(r) != nil)
		})
	})
}

// projections notes the workloads the linear model projects by their
// replicas, as far as the objects say so (spec 19 §5): a container without
// a CPU request, or an autoscaler that does not scale on the pods' CPU
// utilization, or not on it alone among CPU targets, or whose CPU request
// a VPA moves.
func (s *space) projections(rv *review) {
	for _, w := range s.workloads {
		bare := !s.partial[kindLimitRange] && !w.pod.requested(corev1.ResourceCPU) && slices.ContainsFunc(w.containers, func(c container) bool {
			return !s.requested(w, c, corev1.ResourceCPU)
		})
		if bare || slices.ContainsFunc(s.hpas, func(h *autoscaler) bool {
			return h.target != nil && *h.target == w.ref && s.byReplicas(w, h)
		}) {
			rv.note(v1alpha1.NoteProjectionByReplicas, w.ref)
		}
	}
}

func (s *space) byReplicas(w *workload, h *autoscaler) bool {
	utilization, other := false, false
	for _, m := range h.metrics {
		if m.resource == corev1.ResourceCPU {
			pod := m.container == "" && m.targetType == targetUtilization
			utilization, other = utilization || pod, other || !pod
		}
	}
	v := s.vpa(w)
	return !utilization || other || v != nil && slices.ContainsFunc(w.containers, func(c container) bool { return v.sets(c, corev1.ResourceCPU) })
}

// count is a fact that counts.
func count(name string, n int, from string) v1alpha1.PeakFact {
	return v1alpha1.PeakFact{Name: name, Value: strconv.Itoa(n), From: from}
}
