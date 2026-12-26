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
			rv.blindObject(v1alpha1.PeakBlindAnswerUnknown, s.ref(kindHPA[1]), h.name, append(slices.Clone(hpaChecks), v1alpha1.CheckVPAWithHPA))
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

// missing is H-REQ: the requests without which the workload's autoscalers
// compute no utilization, by container then resource. The first of those
// autoscalers is the one named.
func (s *space) missing(rv *review, w *workload) {
	var found facts
	first, from := len(w.hpas), "spec.template.spec.containers"
	pooled := map[corev1.ResourceName]bool{}
	for _, r := range resources {
		pooled[r] = s.pooled(w, r)
	}
	for _, c := range w.containers {
		for _, r := range resources {
			if s.requested(w, c, r) {
				continue
			}
			wanting := slices.IndexFunc(w.hpas, func(h *autoscaler) bool {
				return slices.ContainsFunc(h.metrics, func(m metric) bool {
					return m.targetType == targetUtilization && m.resource == r &&
						(m.container == c.name || m.container == "" && !pooled[r])
				})
			})
			if wanting < 0 {
				continue
			}
			first = min(first, wanting)
			if c.sidecar {
				from = "spec.template.spec"
			}
			found.add(func() []v1alpha1.PeakFact {
				return []v1alpha1.PeakFact{count(missingRequest[r], 1, c.path+".resources.requests."+string(r))}
			})
		}
	}
	if found.n > 0 {
		rv.find(v1alpha1.CheckHPARequest, w.ref, s.reference("autoscaling", kindHPA, w.hpas[first].name),
			found.counted("missingRequests", from)...)
	}
}

// requested says whether the pods' container has a request for r, as the
// autoscaler sees it: the template's, the one a VPA sets, or the one a
// LimitRange fills.
func (s *space) requested(w *workload, c container, r corev1.ResourceName) bool {
	v := w.vpa()
	return c.resources.requested(r) || s.filled[r] || v != nil && v.sets(c, r)
}

// pooled says whether the pod itself has a request for r, which then
// stands for every container's, except for a metric on one container. With
// pod-level resources, a resource they leave out takes the sum of the
// containers that request it (replica_calculator.go, PodRequests).
func (s *space) pooled(w *workload, r corev1.ResourceName) bool {
	return w.pod.requested(r) || (w.pod.requested(corev1.ResourceCPU) || w.pod.requested(corev1.ResourceMemory)) &&
		slices.ContainsFunc(w.containers, func(c container) bool { return s.requested(w, c, r) })
}

// projections notes the workloads the linear model projects by their
// replicas, as far as the objects say so (spec 19 §5): a container without
// a CPU request, or an autoscaler that does not scale on the pods' CPU
// utilization, or not on it alone among CPU targets, or whose CPU request
// a VPA moves.
func (s *space) projections(ctx context.Context, rv *review) error {
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		bare := !s.partial[kindLimitRange] && !s.pooled(w, corev1.ResourceCPU) && slices.ContainsFunc(w.containers, func(c container) bool {
			return !s.requested(w, c, corev1.ResourceCPU)
		})
		v := w.vpa()
		moved := v != nil && slices.ContainsFunc(w.containers, func(c container) bool { return v.sets(c, corev1.ResourceCPU) })
		if bare || len(w.hpas) > 0 && moved || slices.ContainsFunc(w.hpas, (*autoscaler).byReplicas) {
			rv.note(v1alpha1.NoteProjectionByReplicas, w.ref)
		}
	}
	return nil
}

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
