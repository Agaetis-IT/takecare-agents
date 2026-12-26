// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"context"
	"slices"

	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	groupPolicy   = "policy"
	factPods      = "pods"
	factBudgets   = "podDisruptionBudgets"
	fieldReplicas = "spec.replicas"
)

// limit is the budget's value in pods, a percentage rounded up as the
// disruption controller does.
func (b *budget) limit(pods int) int {
	// The parser took only values this cannot refuse.
	n, _ := intstr.GetScaledValueFromIntOrPercent(&b.value, pods, true)
	return n
}

// blocks says whether the budget lets no pod go among pods. counted is
// false when a workload it may select was not read: only a budget that
// blocks at any count then does for sure.
func (b *budget) blocks(pods int, counted bool) bool {
	if b.field == fieldMaxUnavailable {
		return b.limit(pods) == 0
	}
	return b.limit(pods) >= pods && (counted || b.value.String() == "100%")
}

// disruption runs D-ZERO, D-NONE and D-OVER on every workload of the
// namespace, at the replicas it asks for today.
func (s *space) disruption(ctx context.Context, rv *review) error {
	pods := make([]int, len(s.budgets))
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		for i, b := range s.budgets {
			if b.selector.Matches(w.labels) {
				pods[i] += w.replicas
			}
		}
	}
	counted := !s.partial[kindDeployment] && !s.partial[kindStatefulSet]
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		if w.replicas == 0 {
			continue
		}
		var selecting []string
		var blocking string
		var zero facts
		for i, b := range s.budgets {
			if !b.selector.Matches(w.labels) {
				continue
			}
			selecting = append(selecting, b.name)
			if b.blocks(pods[i], counted) {
				blocking = cmp.Or(blocking, b.name)
				zero.add(func() []v1alpha1.PeakFact { return zeroFacts(w, b, pods[i], zero.list) })
			}
		}
		if zero.n > 0 {
			list := zero.list
			if zero.cut {
				list = zero.counted(factBudgets, "spec.selector")
			}
			rv.find(v1alpha1.CheckPDBZero, w.ref, s.reference(groupPolicy, kindPDB, blocking), list...)
		}
		switch {
		case len(selecting) > 1:
			rv.find(v1alpha1.CheckPDBOverlap, w.ref, s.reference(groupPolicy, kindPDB, selecting[0]),
				count(factBudgets, len(selecting), "spec.selector"))
		case len(selecting) == 0 && w.replicas >= 2 && !s.partial[kindPDB]:
			rv.find(v1alpha1.CheckPDBNone, w.ref, v1alpha1.ObjectReference{Group: "apps", Kind: string(w.ref.Kind), Namespace: s.name, Name: w.ref.Name},
				count(factPods, w.replicas, fieldReplicas))
		}
	}
	return nil
}

// zeroFacts are a budget's that said does not hold yet. They name the VPA
// whose evictions the budget blocks too.
func zeroFacts(w *workload, b *budget, pods int, said []v1alpha1.PeakFact) []v1alpha1.PeakFact {
	list := []v1alpha1.PeakFact{count(factPods, pods, fieldReplicas), count(b.field, b.limit(pods), "spec."+b.field)}
	if v := w.vpa(); v != nil && slices.Contains([]string{vpaRecreate, vpaAuto, vpaInPlace}, v.mode) {
		list = append(list, v1alpha1.PeakFact{Name: "verticalPodAutoscaler", Value: v.name, From: "spec.updatePolicy.updateMode"})
	}
	return slices.DeleteFunc(list, func(f v1alpha1.PeakFact) bool { return slices.Contains(said, f) })
}

// addPDB is D-NONE's change: a budget named after the workload that lets
// one pod go at a time. It lasts, so it closes the finding at every peak.
func addPDB(f v1alpha1.PeakFinding) v1alpha1.PeakChange {
	return v1alpha1.PeakChange{
		Kind:   v1alpha1.ChangeAddPDB,
		Target: &v1alpha1.ObjectReference{Group: groupPolicy, Kind: kindPDB[1], Namespace: f.Object.Namespace, Name: f.Object.Name},
		Field:  "spec." + fieldMaxUnavailable, To: "1", Class: v1alpha1.ActionReversible,
	}
}
