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

// choose matches every workload with the budgets that select its pods,
// once for all the peaks.
func (s *space) choose(ctx context.Context) error {
	if s.selected {
		return nil
	}
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.budgets = nil
		for i, b := range s.budgets {
			if b.selector.Matches(w.labels) {
				w.budgets = append(w.budgets, i)
			}
		}
	}
	s.selected = true
	return nil
}

// disruption runs D-ZERO, D-NONE and D-OVER on every workload of the
// namespace, at the pods it needs at the peak; without one, at the replicas
// it asks for today, the same at every peak.
func (s *space) disruption(ctx context.Context, rv *review, peak v1alpha1.PeakName) error {
	if err := s.choose(ctx); err != nil {
		return err
	}
	find := func(check v1alpha1.PeakCheck, w *workload, object v1alpha1.ObjectReference, facts ...v1alpha1.PeakFact) {
		rv.findAt(peak, check, rules[check].severity, w.ref, object, facts...)
	}
	// What each budget selects: a projected count, when there is one, says
	// where the sum comes from.
	pods := make([]need, len(s.budgets))
	for _, w := range s.workloads {
		n := s.need(peak, w)
		for _, i := range w.budgets {
			pods[i].pods += n.pods
			if pods[i].from == "" || n.from != fieldReplicas {
				pods[i].from = n.from
			}
		}
	}
	counted := !s.partial[kindDeployment] && !s.partial[kindStatefulSet]
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		own := s.need(peak, w)
		if own.pods == 0 {
			continue
		}
		var blocking string
		var zero facts
		for _, i := range w.budgets {
			if b := s.budgets[i]; b.blocks(pods[i].pods, counted) {
				blocking = cmp.Or(blocking, b.name)
				zero.add(func() []v1alpha1.PeakFact { return zeroFacts(w, b, pods[i], zero.list) })
			}
		}
		if zero.n > 0 {
			list := zero.list
			if zero.cut {
				list = zero.counted(factBudgets, "spec.selector")
			}
			find(v1alpha1.CheckPDBZero, w, s.reference(groupPolicy, kindPDB, blocking), list...)
		}
		switch {
		case len(w.budgets) > 1:
			find(v1alpha1.CheckPDBOverlap, w, s.reference(groupPolicy, kindPDB, s.budgets[w.budgets[0]].name),
				count(factBudgets, len(w.budgets), "spec.selector"))
		case len(w.budgets) == 0 && own.pods >= 2 && !s.partial[kindPDB]:
			find(v1alpha1.CheckPDBNone, w, v1alpha1.ObjectReference{Group: "apps", Kind: string(w.ref.Kind), Namespace: s.name, Name: w.ref.Name},
				count(factPods, own.pods, own.from))
		}
	}
	return nil
}

// zeroFacts are a budget's that said does not hold yet. They name the VPA
// whose evictions the budget blocks too.
func zeroFacts(w *workload, b *budget, pods need, said []v1alpha1.PeakFact) []v1alpha1.PeakFact {
	list := []v1alpha1.PeakFact{count(factPods, pods.pods, pods.from), count(b.field, b.limit(pods.pods), "spec."+b.field)}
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
