// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
	"math"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	factProjected = "projectedPods"
	// microCores are in a core. The projection counts in integers: every
	// float is rounded up into them, less its own noise, and every division
	// is rounded up, so that no rounding hides a pod.
	microCores = 1e6
	// maxPods holds the products of a count of pods in an integer. It is
	// far past what an autoscaler's maximum can be.
	maxPods = 1 << 40
	// defaultHeadroom is the API's, for a spec that has none.
	defaultHeadroom = 20
)

// baselines is what a baseline is asked for.
var baselines = reading{empty: v1alpha1.PeakBlindNoBaselineData, feeds: []feed{
	{QueryCPU, projectionChecks},
	{QueryReplicas, projectionChecks},
	// The next ones say whether the baseline was held back.
	{QueryThrottled, projectionChecks},
	{QueryAtMaximum, projectionChecks},
	{QueryPending, projectionChecks},
}}

// need is how many pods a workload runs at a peak, and what says so.
type need struct {
	pods int
	from string
}

// need is the larger of the workload's replicas today and its projected
// pods at the peak, when they are known.
func (s *space) need(peak v1alpha1.PeakName, w *workload) need {
	n := need{w.replicas, fieldReplicas}
	if p, ok := s.needs[peak][w]; ok && p.pods > n.pods {
		return p
	}
	return n
}

// forecast projects a workload: use grows with the load, and each pod, or
// each autoscaler's pod, takes per of it. fixed is a count no load moves.
type forecast struct {
	from  QueryID
	use   int64
	per   []int64
	fixed bool
}

// pods are those the i-th divisor gives at a load in percent.
func (f forecast) pods(i int, load int32) int {
	if f.fixed {
		return int(f.use)
	}
	n := f.use * int64(load)
	return int(min((n+f.per[i]-1)/f.per[i], maxPods))
}

// project computes what the usage makes of each workload at its peaks, and
// runs H-MAX, H-HEAD and H-FIX on it.
func (s *space) project(ctx context.Context, rv *review, u *usage, headroom int) error {
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, why := s.forecast(w, u)
		held, known := s.heldBack(w, u)
		row := series{kind: string(w.ref.Kind), name: w.ref.Name}
		idle := w.replicas == 0 && why == v1alpha1.PeakBlindNoBaselineData && !u.answers[QueryCPU].has(row) && !u.answers[QueryReplicas].has(row)
		for _, p := range u.peaks {
			switch {
			case idle:
				// Nothing ran then, nothing is asked for now.
				continue
			case why == reasonUnread:
			case why != "":
				rv.blindWorkload(p, why, w.ref, projectionChecks)
			case u.partly[row] || u.read(QueryCPU) && !u.answers[QueryCPU].has(row):
				rv.blindWorkload(p, v1alpha1.PeakBlindNoBaselineData, w.ref, projectionChecks)
			}
			if held {
				rv.note(p, v1alpha1.NoteBaselineSaturated, w.ref)
			} else if !known && why == "" {
				rv.blindWorkload(p, v1alpha1.PeakBlindNoSeries, w.ref, projectionChecks)
			}
			if why == "" {
				s.compare(rv, p, w, f, headroom)
			}
		}
	}
	return nil
}

// compare holds a workload's projected pods at a peak against its bounds.
func (s *space) compare(rv *review, peak v1alpha1.PeakName, w *workload, f forecast, headroom int) {
	load := rv.peaks[rv.peakRank(peak)].LoadPercent
	most := 0
	for i := range max(len(f.per), 1) {
		most = max(most, f.pods(i, load))
	}
	if s.needs == nil {
		s.needs = map[v1alpha1.PeakName]map[*workload]need{}
	}
	if s.needs[peak] == nil {
		s.needs[peak] = map[*workload]need{}
	}
	from := string(f.from)
	s.needs[peak][w] = need{most, from}
	if f.fixed {
		return
	}
	if len(w.hpas) == 0 && most > w.replicas {
		rv.findAt(peak, v1alpha1.CheckFixedReplicas, v1alpha1.PeakTight, w.ref,
			v1alpha1.ObjectReference{Group: "apps", Kind: string(w.ref.Kind), Namespace: s.name, Name: w.ref.Name},
			count(factProjected, most, from), count("replicas", w.replicas, fieldReplicas))
	}
	for i, h := range w.hpas {
		pods := f.pods(min(i, len(f.per)-1), load)
		bound := count("maxReplicas", h.most, "spec.maxReplicas")
		object := s.reference("autoscaling", kindHPA, h.name)
		switch {
		case pods > h.most:
			rv.findAt(peak, v1alpha1.CheckHPAMax, v1alpha1.PeakGives, w.ref, object, count(factProjected, pods, from), bound)
		case pods*(100+headroom) > h.most*100:
			rv.findAt(peak, v1alpha1.CheckHPAHeadroom, v1alpha1.PeakTight, w.ref, object, count(factProjected, pods, from),
				count("podsWithMargin", (pods*(100+headroom)+99)/100, from), bound)
		}
	}
}

// reasonUnread is a query not read, already a blind spot of the namespace.
// Never in a result.
const reasonUnread v1alpha1.PeakBlindSpotReason = "unread"

// forecast says how the workload follows the load (spec 19 §5), or why it
// cannot be said.
func (s *space) forecast(w *workload, u *usage) (forecast, v1alpha1.PeakBlindSpotReason) {
	row := series{kind: string(w.ref.Kind), name: w.ref.Name}
	measured := func(id QueryID) v1alpha1.PeakBlindSpotReason {
		switch {
		case !u.read(id):
			return reasonUnread
		case !u.answers[id].has(row):
			return v1alpha1.PeakBlindNoBaselineData
		}
		return ""
	}
	bare := func(c container) bool { return c.resources.request(corev1.ResourceCPU) == nil }
	switch v := w.vpa(); {
	case s.partial[kindLimitRange] && w.pod.request(corev1.ResourceCPU) == nil && slices.ContainsFunc(w.containers, bare):
		// A LimitRange not read may give the request that is missing.
		return forecast{}, v1alpha1.PeakBlindAnswerUnknown
	case s.byReplicas(w):
		return forecast{from: QueryReplicas, use: int64(math.Ceil(u.answers[QueryReplicas][row])), per: []int64{100}}, measured(QueryReplicas)
	case len(w.hpas) == 0 && w.movedCPU() && v.mode != vpaInitial:
		// The VPA grows each pod, not their count.
		return forecast{from: QueryCPU, use: int64(w.replicas), fixed: true}, measured(QueryCPU)
	}
	request := s.podRequest(w)
	if request <= 0 {
		return forecast{}, v1alpha1.PeakBlindAnswerUnknown
	}
	f := forecast{from: QueryCPU, use: int64(math.Ceil(u.answers[QueryCPU][row]*microCores - noise*microCores))}
	for _, h := range w.hpas {
		// Of several CPU targets the lowest asks for the most pods.
		target := int32(1e6)
		for _, m := range h.metrics {
			if m.resource == corev1.ResourceCPU {
				target = min(target, m.utilization)
			}
		}
		f.per = append(f.per, request*int64(target))
	}
	if len(w.hpas) == 0 {
		f.per = []int64{request * 100}
	}
	return f, measured(QueryCPU)
}

// podRequest is a pod's CPU request in millionths of a core: its own, else
// the sum of its containers'. A container without one adds what a
// LimitRange or a VPA gives it, or nothing, the side that counts more pods.
func (s *space) podRequest(w *workload) int64 {
	micro := func(q *quantity) int64 {
		if q == nil {
			return 0
		}
		if q.CmpInt64(maxCores) > 0 {
			return maxCores * microCores
		}
		// Thousandths, as the autoscaler reads it.
		return q.MilliValue() * 1000
	}
	if own := w.pod.request(corev1.ResourceCPU); own != nil {
		return micro(own)
	}
	sum := int64(0)
	for _, c := range w.containers {
		q := c.resources.request(corev1.ResourceCPU)
		if q == nil {
			q = s.filled[corev1.ResourceCPU]
		}
		if v := w.vpa(); q == nil && v != nil && v.sets(c, corev1.ResourceCPU) {
			q = v.targets[c.name].CPU
		}
		sum = min(sum+micro(q), maxCores*microCores)
	}
	return sum
}

// heldBack says whether the workload was at its autoscaler's maximum,
// throttled or Pending over the window, which then under-measures its need
// (spec 19 §3.2). known is false when nothing says it was, and a series
// that would is missing.
func (s *space) heldBack(w *workload, u *usage) (held, known bool) {
	known = true
	is := func(row series) bool { return row.kind == string(w.ref.Kind) && row.name == w.ref.Name }
	if u.read(QueryPending) && u.read(QueryReplicas) {
		// The pods' phases are one series: without a Running pod in it, that
		// none was Pending is not known.
		known = u.answers[QueryReplicas].has(series{kind: string(w.ref.Kind), name: w.ref.Name})
	}
	for _, h := range w.hpas {
		row := series{name: h.name}
		held = held || u.in.lasted(u.answers[QueryAtMaximum][row]) >= longEnough
		known = known && (!u.read(QueryAtMaximum) || u.answers[QueryAtMaximum].has(row))
	}
	for row, steps := range u.answers[QueryPending] {
		held = held || is(row) && u.in.lasted(steps) >= longEnough
	}
	throttled := u.answers[QueryThrottled]
	for row, share := range throttled {
		held = held || is(row) && share+noise > throttledShare
	}
	if !u.read(QueryThrottled) {
		return held, known
	}
	for _, c := range w.containers {
		limited := c.resources.Limits.CPU != nil || w.pod.Limits.CPU != nil || s.limited || s.partial[kindLimitRange]
		known = known && (!limited || throttled.has(series{kind: string(w.ref.Kind), name: w.ref.Name, container: c.name}))
	}
	return held, known
}

// future reads the peaks' baselines, a window then a namespace after the
// other, and projects the workloads: no more than one namespace's answers
// are held at once.
func (m *meters) future(ctx context.Context, rv *review, spaces []*space, now time.Time, headroom int) error {
	for _, sp := range rv.spans(baselines, now, true) {
		for _, s := range spaces {
			if len(s.workloads) == 0 || s.partial[kindHPA] {
				// Without its autoscalers no workload can be projected: a
				// blind spot already, from the objects.
				continue
			}
			u, err := m.usage(ctx, rv, baselines, s.name, sp)
			if err != nil {
				return err
			}
			if u == nil {
				continue
			}
			if err := s.project(ctx, rv, u, headroom); err != nil {
				return err
			}
		}
	}
	return nil
}

// past reads the past peaks and says what gave.
func (m *meters) past(ctx context.Context, rv *review, scope []v1alpha1.Namespace, now time.Time) error {
	for _, sp := range rv.spans(replayed, now, false) {
		for _, ns := range scope {
			u, err := m.usage(ctx, rv, replayed, string(ns), sp)
			if err != nil {
				return err
			}
			if u == nil {
				continue
			}
			for _, p := range u.peaks {
				rv.replay(string(ns), u, p)
			}
		}
	}
	return nil
}
