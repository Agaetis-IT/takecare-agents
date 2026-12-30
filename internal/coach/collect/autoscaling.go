// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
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

// autoscaling runs H-ACT on every autoscaler of the namespace, then H-REQ
// on every workload they scale.
func (s *space) autoscaling(ctx context.Context, rv *review) error {
	for _, h := range s.hpas {
		if h.target == nil {
			// It scales a kind the Coach does not read, and the API cannot
			// name that workload.
			checks := append(slices.Clone(hpaChecks), v1alpha1.CheckVPAWithHPA)
			if h.named != nil {
				// It scales a workload of the scope all the same.
				checks = append(checks, needChecks...)
			}
			rv.blindObject(v1alpha1.PeakBlindAnswerUnknown, s.ref(kindHPA[1]), h.name, checks)
			continue
		}
		s.active(rv, h)
	}
	if s.partial[kindLimitRange] {
		return nil
	}
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.missing(rv, w)
	}
	return nil
}

// active is H-ACT: one condition False is enough to give; one absent or
// Unknown, with none False, leaves the check blind.
func (s *space) active(rv *review, h *autoscaler) {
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
		rv.find(v1alpha1.CheckHPAActive, *h.target, s.reference("autoscaling", kindHPA, h.name), facts...)
	case !known:
		rv.blindObject(v1alpha1.PeakBlindAnswerUnknown, s.ref(kindHPA[1]), h.name, []v1alpha1.PeakCheck{v1alpha1.CheckHPAActive})
	}
}

// stopped says that the autoscaler does not scale today, as H-ACT gives.
func (h *autoscaler) stopped() bool {
	return h.able == metav1.ConditionFalse || h.active == metav1.ConditionFalse
}

// missing is H-REQ: the requests without which the workload's autoscalers
// compute no utilization, by container then resource. The first of those
// autoscalers is the one named.
func (s *space) missing(rv *review, w *workload) {
	var found facts
	first, from := len(w.hpas), "spec.template.spec.containers"
	for _, m := range s.wanting(w) {
		first = min(first, m.hpa)
		if m.c.sidecar {
			from = fieldPodSpec
		}
		found.add(func() []v1alpha1.PeakFact {
			return []v1alpha1.PeakFact{count(missingRequest[m.r], 1, m.c.path+".resources.requests."+string(m.r))}
		})
	}
	if found.n > 0 {
		rv.find(v1alpha1.CheckHPARequest, w.ref, s.reference("autoscaling", kindHPA, w.hpas[first].name),
			found.counted(factRequests, from)...)
	}
}

// want is a request a workload's autoscaler, the first of them, needs and
// does not have.
type want struct {
	c   container
	r   corev1.ResourceName
	hpa int
}

// wanting are H-REQ's missing requests.
func (s *space) wanting(w *workload) []want {
	var out []want
	lacks := map[corev1.ResourceName]func(container) bool{}
	for _, r := range resources {
		lacks[r] = s.lacking(w, r)
	}
	for _, c := range w.containers {
		for _, r := range resources {
			if _, some := s.request(w, c, r); some {
				continue
			}
			lack := lacks[r](c)
			first := slices.IndexFunc(w.hpas, func(h *autoscaler) bool {
				return slices.ContainsFunc(h.metrics, func(m metric) bool {
					return m.targetType == targetUtilization && m.resource == r &&
						(m.container == c.name || m.container == "" && lack)
				})
			})
			if first >= 0 {
				out = append(out, want{c, r, first})
			}
		}
	}
	return out
}

// request says whether the pods' container has a request for r, as the
// autoscaler sees it, and whether it is more than zero: the one a VPA
// sets, the template's, or the one a LimitRange fills.
func (s *space) request(w *workload, c container, r corev1.ResourceName) (has, some bool) {
	if v := w.vpa(); v != nil && v.sets(c, r) {
		return true, true
	}
	// A zero is one that is set: Kubernetes fills only what is absent, from
	// the limit (defaults.go, SetDefaults_Pod) or a LimitRange (admission.go,
	// mergeContainerResources), at 1.36 and 1.37 alike.
	if own := c.resources.request(r); own != nil {
		return true, !own.IsZero()
	}
	given := s.filled[r]
	return given != nil, given != nil && !given.IsZero()
}

// lacking says which containers leave the pods without the sum of requests
// for r that a utilization divides by: those without a request, and every
// one when the sum is zero, which the controller refuses the same way
// (replica_calculator.go, GetResourceUtilizationRatio).
//
// None does when the pod itself has a request, which then stands for every
// container's. With pod-level resources, a resource they leave out takes
// the sum of the containers that request it (PodRequests).
func (s *space) lacking(w *workload, r corev1.ResourceName) func(container) bool {
	sum := slices.ContainsFunc(w.containers, func(c container) bool { _, some := s.request(w, c, r); return some })
	own := s.podAsked(w, r)
	leveled := w.pod.request(corev1.ResourceCPU) != nil || w.pod.request(corev1.ResourceMemory) != nil
	if own != nil && !own.IsZero() || leveled && sum {
		return func(container) bool { return false }
	}
	return func(c container) bool { has, _ := s.request(w, c, r); return !has || !sum }
}

// unscaled says that how the workload scales is not known: an autoscaler that
// may be its own was not read.
func (s *space) unscaled(w *workload) bool {
	return w.unsure || len(w.hpas) == 0 && s.hpaUnread
}

// projections notes the workloads projected by their replicas at a peak.
// Without a peak no series was read: the objects alone say how each would be.
func (s *space) projections(ctx context.Context, rv *review, peak v1alpha1.PeakName) error {
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, projected := s.needs[peak][w]
		if peak == "" {
			projected = !s.unscaled(w)
		}
		if projected && s.byReplicas(w) {
			rv.note(peak, v1alpha1.NoteProjectionByReplicas, w.ref)
		}
	}
	return nil
}

// byReplicas says whether the linear model projects the workload by its
// replicas, for one of its autoscalers at least, as far as the objects say
// so (spec 19 §5).
func (s *space) byReplicas(w *workload) bool {
	return s.undivided(w) || slices.ContainsFunc(w.hpas, (*autoscaler).byReplicas)
}

// undivided says whether the workload has no CPU request to divide its use
// by, whatever scales it: a container has none, or a VPA moves the one its
// autoscalers measure against.
func (s *space) undivided(w *workload) bool {
	bare := !s.partial[kindLimitRange] && slices.ContainsFunc(w.containers, s.lacking(w, corev1.ResourceCPU))
	return bare || len(w.hpas) > 0 && w.movedCPU()
}

// movedCPU says whether a VPA sets the CPU request of a container today.
func (w *workload) movedCPU() bool {
	v := w.vpa()
	return v != nil && slices.ContainsFunc(w.containers, func(c container) bool { return v.sets(c, corev1.ResourceCPU) })
}

// byReplicas: it does not scale on the pods' CPU utilization, or not on it
// alone among CPU targets.
func (h *autoscaler) byReplicas() bool {
	utilization, other := false, false
	for _, m := range h.metrics {
		if m.resource == corev1.ResourceCPU {
			pod := m.container == "" && m.targetType == targetUtilization
			utilization, other = utilization || pod, other || !pod
		}
	}
	return !utilization || other
}

// count is a fact that counts.
func count(name string, n int, from string) v1alpha1.PeakFact {
	return v1alpha1.PeakFact{Name: name, Value: strconv.Itoa(n), From: from}
}
