// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
	"math"
	"slices"
	"strconv"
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
	// The API's defaults, for a spec that has none.
	defaultHeadroom = 20
	defaultWarmup   = time.Hour
)

// baselines is what a baseline is asked for.
var baselines = reading{empty: v1alpha1.PeakBlindNoBaselineData, feeds: []feed{
	{QueryCPU, needChecks},
	{QueryReplicas, needChecks},
	// The next ones say whether the baseline was held back.
	{QueryThrottled, needChecks},
	{QueryAtMaximum, needChecks},
	{QueryPending, needChecks},
	// Only this one says whether QueryCPU's total is whole.
	{QueryCPUByContainer, needChecks},
	{QueryMemory, memoryChecks},
}}

// pods is a count of them, and what says so.
type pods struct {
	n    int
	from string
}

// most is the larger of two counts, the first of equal ones.
func most(a, b pods) pods {
	if b.n > a.n {
		return b
	}
	return a
}

// need is how many pods a workload needs at a peak, and how many can run:
// an autoscaler stops at its maximum, and nothing adds a fixed one's.
type need struct{ needed, able pods }

// need is the larger of the workload's replicas today and its projected
// pods at the peak, when they are known.
func (s *space) need(peak v1alpha1.PeakName, w *workload) need {
	today, n := pods{w.replicas, fieldReplicas}, s.needs[peak][w]
	return need{most(today, n.needed), most(today, n.able)}
}

// forecast projects a workload. fixed is a count no load moves; without it
// there is one part per autoscaler, or one for a workload without any.
type forecast struct {
	fixed bool
	parts []part
}

// part is a use that grows with the load, of which each pod takes per.
type part struct {
	from     QueryID
	use, per int64
}

// pods are those the i-th part gives at a load in percent.
func (f forecast) pods(i int, load int32) pods {
	p := f.parts[i]
	if f.fixed {
		return pods{int(p.use), string(p.from)}
	}
	n := p.use * int64(load)
	return pods{int(min((n+p.per-1)/p.per, maxPods)), string(p.from)}
}

// project computes what the usage makes of each workload at its peaks, and
// runs on it the checks on its need: its pods', its containers', then what
// they all add to the namespace's quotas. It writes the peaks' floor.
func (s *space) project(ctx context.Context, rv *review, u *usage) error {
	tolls := map[v1alpha1.PeakName]*toll{}
	for _, p := range u.peaks {
		tolls[p] = &toll{uncounted: len(s.unread) > 0 || s.hpaUnread || s.partial[kindDeployment] || s.partial[kindStatefulSet]}
	}
	defer func() { rv.partly = false }()
	for _, w := range s.workloads {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.unscaled(w) {
			for _, p := range u.peaks {
				tolls[p].uncounted = true
				rv.blindWorkload(p, v1alpha1.PeakBlindAnswerUnknown, w.ref, needChecks)
			}
			continue
		}
		f, why := s.forecast(w, u)
		held, known := s.heldBack(w, u)
		row := series{kind: string(w.ref.Kind), name: w.ref.Name}
		idle := w.replicas == 0 && why == v1alpha1.PeakBlindNoBaselineData && !u.answers[QueryCPU].has(row) && !u.answers[QueryReplicas].has(row)
		// The total sums the series of the containers: one without its own is
		// missing from it too, and without the answer any may be.
		partly := u.partly[row] || !u.answers[QueryCPU].has(row) || slices.ContainsFunc(w.containers, func(c container) bool {
			return !u.answers[QueryCPUByContainer].has(series{kind: row.kind, name: row.name, container: c.name})
		})
		// Under several VPAs, or one not read, the request that runs may not
		// be the template's.
		rv.partly = partly || !held && !known || len(w.vpas) > 1 || s.vpasUnread
		for _, p := range u.peaks {
			if idle {
				// Nothing ran then, nothing is asked for now.
				continue
			}
			rv.unsure(p, w, why, partly && u.read(QueryCPU) && u.read(QueryCPUByContainer), held, known)
			if why != "" {
				tolls[p].uncounted = true
				continue
			}
			needed := s.compare(rv, p, w, f)
			figures := s.weigh(rv, p, w, u, needed.n)
			s.charge(rv, p, tolls[p], w, figures, needed)
			tolls[p].uncounted = tolls[p].uncounted || rv.partly
			rv.keep(p, w.ref, s.capacity(rv, p, w, u, f, figures))
		}
	}
	for _, p := range u.peaks {
		s.quota(rv, p, tolls[p])
		rv.demand(p).take(tolls[p])
	}
	return nil
}

// unsure says what a workload's projection at a peak does not know: why it
// has none, a part of its baseline that is missing, and whether the CPU was
// held back then.
func (rv *review) unsure(peak v1alpha1.PeakName, w *workload, why v1alpha1.PeakBlindSpotReason, partly, held, known bool) {
	switch {
	case why == reasonUnread:
	case why != "":
		rv.blindWorkload(peak, why, w.ref, needChecks)
	case partly:
		rv.blindWorkload(peak, v1alpha1.PeakBlindNoBaselineData, w.ref, needChecks)
	}
	if held {
		rv.note(peak, v1alpha1.NoteBaselineSaturated, w.ref)
	} else if !known && why == "" {
		rv.blindWorkload(peak, v1alpha1.PeakBlindNoSeries, w.ref, needChecks)
	}
}

// compare holds a workload's projected pods at a peak, which it returns,
// against its bounds.
func (s *space) compare(rv *review, peak v1alpha1.PeakName, w *workload, f forecast) pods {
	load, headroom := rv.load(peak), rv.headroom
	var n need
	for i := range f.parts {
		p := f.pods(i, load)
		n.needed = most(n.needed, p)
		if i < len(w.hpas) {
			if h := w.hpas[i]; p.n > h.most {
				p = pods{h.most, shorten(kindHPA[1] + "/" + h.name + ": " + fieldMaxReplicas)}
			}
			n.able = most(n.able, p)
		}
	}
	if s.needs == nil {
		s.needs = map[v1alpha1.PeakName]map[*workload]need{}
	}
	if s.needs[peak] == nil {
		s.needs[peak] = map[*workload]need{}
	}
	s.needs[peak][w] = n
	if f.fixed {
		return n.needed
	}
	raise := func(check v1alpha1.PeakCheck, kind v1alpha1.PeakChangeKind, object v1alpha1.ObjectReference, field string, now, pods int) {
		// The field holds an int32: past it, no value would do.
		if to := (pods*(100+headroom) + 99) / 100; to <= math.MaxInt32 {
			rv.propose(peak, check, w.ref, *rv.change(peak, kind, object, field, strconv.Itoa(now), strconv.Itoa(to)))
		}
	}
	if len(w.hpas) == 0 && n.needed.n > w.replicas {
		rv.findAt(peak, v1alpha1.CheckFixedReplicas, v1alpha1.PeakTight, w.ref, w.object(),
			count(factProjected, n.needed.n, n.needed.from), count("replicas", w.replicas, fieldReplicas))
		raise(v1alpha1.CheckFixedReplicas, v1alpha1.ChangeRaiseReplicas, w.object(), fieldReplicas, w.replicas, n.needed.n)
	}
	for i, h := range w.hpas {
		p := f.pods(i, load)
		bound := count("maxReplicas", h.most, fieldMaxReplicas)
		object := s.reference("autoscaling", kindHPA, h.name)
		switch {
		case p.n > h.most:
			rv.findAt(peak, v1alpha1.CheckHPAMax, v1alpha1.PeakGives, w.ref, object, count(factProjected, p.n, p.from), bound)
			raise(v1alpha1.CheckHPAMax, v1alpha1.ChangeRaiseHPAMax, object, fieldMaxReplicas, h.most, p.n)
		case p.n*(100+headroom) > h.most*100:
			rv.findAt(peak, v1alpha1.CheckHPAHeadroom, v1alpha1.PeakTight, w.ref, object, count(factProjected, p.n, p.from),
				count("podsWithMargin", (p.n*(100+headroom)+99)/100, p.from), bound)
			raise(v1alpha1.CheckHPAHeadroom, v1alpha1.ChangeRaiseHPAMax, object, fieldMaxReplicas, h.most, p.n)
		}
	}
	return n.needed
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
	case s.partial[kindLimitRange] && w.pod.Requests.CPU == nil && slices.ContainsFunc(w.containers, bare):
		// A LimitRange not read may give the request that is missing.
		return forecast{}, v1alpha1.PeakBlindAnswerUnknown
	case !s.undivided(w) && len(w.hpas) == 0 && w.movedCPU() && v.mode != vpaInitial:
		// The VPA grows each pod, not their count: one scaled to zero since
		// has none to carry the use.
		if w.replicas == 0 && u.answers[QueryCPU].has(row) {
			return forecast{}, v1alpha1.PeakBlindAnswerUnknown
		}
		return forecast{fixed: true, parts: []part{{from: QueryCPU, use: int64(w.replicas)}}}, measured(QueryCPU)
	}
	replicas := part{QueryReplicas, int64(math.Ceil(u.answers[QueryReplicas][row])), 100}
	cpu := part{QueryCPU, micros(u.answers[QueryCPU][row]), s.podRequest(w) * 100}
	if s.undivided(w) {
		cpu = replicas
	}
	var f forecast
	if len(w.hpas) == 0 {
		f.parts = []part{cpu}
	}
	for _, h := range w.hpas {
		// Each autoscaler counts its own way.
		p := cpu
		switch {
		case h.byReplicas():
			p = replicas
		case p.from == QueryCPU:
			p.per = p.per / 100 * h.target100()
		}
		f.parts = append(f.parts, p)
	}
	for _, p := range f.parts {
		if p.per <= 0 {
			return forecast{}, v1alpha1.PeakBlindAnswerUnknown
		}
		if why := measured(p.from); why != "" {
			return f, why
		}
	}
	return f, ""
}

// target100 is the autoscaler's CPU utilization target in percent: of
// several, the lowest asks for the most pods.
func (h *autoscaler) target100() int64 {
	target := int32(1e6)
	for _, m := range h.metrics {
		if m.resource == corev1.ResourceCPU {
			target = min(target, m.utilization)
		}
	}
	return int64(target)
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
	if own := s.podAsked(w, corev1.ResourceCPU); own != nil {
		return micro(own)
	}
	sum := int64(0)
	for _, c := range w.containers {
		q := c.resources.request(corev1.ResourceCPU)
		if q == nil {
			q = s.filled[corev1.ResourceCPU]
		}
		if v := w.vpa(); (q == nil || q.IsZero()) && v != nil && v.sets(c, corev1.ResourceCPU) {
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
		limited := c.resources.Limits.CPU != nil || w.pod.Limits.CPU != nil || s.bounded[corev1.ResourceCPU] != nil || s.partial[kindLimitRange]
		known = known && (!limited || throttled.has(series{kind: string(w.ref.Kind), name: w.ref.Name, container: c.name}))
	}
	return held, known
}

// future reads the peaks' baselines, a window then a namespace after the
// other, and projects the workloads: no more than one namespace's answers
// are held at once.
func (m *meters) future(ctx context.Context, rv *review, spaces []*space, now time.Time) error {
	for _, sp := range rv.spans(baselines, now, true) {
		for _, s := range spaces {
			if len(s.workloads) == 0 || s.partial[kindHPA] && !s.hpaUnread {
				// Without the list of autoscalers no workload can be
				// projected: a blind spot already, from the objects.
				continue
			}
			u, err := m.usage(ctx, rv, baselines, s.name, sp)
			if err != nil {
				return err
			}
			if u == nil {
				continue
			}
			if err := s.project(ctx, rv, u); err != nil {
				return err
			}
		}
	}
	return nil
}

// past reads the past peaks and says what gave, then, once every namespace
// was replayed, what the record compares with the baseline.
func (m *meters) past(ctx context.Context, rv *review, k *keeper, in Input) error {
	covered := Covered(in.Spec.Scope.Namespaces, in.Clusters)
	spans := rv.spans(replayed, in.Now, false)
	for _, ns := range in.Spec.Scope.Namespaces {
		if len(spans) > 0 && !slices.Contains(covered, ns) {
			rv.blind(v1alpha1.PeakBlindConnectorNotReady, string(ns), pastChecks)
		}
	}
	for _, sp := range spans {
		for _, ns := range covered {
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
			if k != nil {
				k.series(ns, u)
			}
		}
	}
	if k != nil {
		return k.compare(ctx, m, covered, in.Now)
	}
	return nil
}
