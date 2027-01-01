// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"math"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// factPassed counts the bounds one finding passes, past the facts it holds.
const factPassed = "boundsPassed"

// factMemoryLimit is a container's memory limit, in a finding and a record.
const factMemoryLimit = "memoryLimit"

// passed gathers what one check found on one object: each bound's facts, and
// the changes that raise it. open says that one has none: the changes of the
// others would not close the finding, and are not proposed.
type passed struct {
	bounds []over
	raise  []v1alpha1.PeakChange
	open   bool
}

// over is one bound passed: its facts, and how many times it what passes it
// is.
type over struct {
	facts []v1alpha1.PeakFact
	times float64
}

// times is a over a bound, past any other for one of zero.
func times(a, bound int64) float64 {
	if bound <= 0 {
		return math.Inf(1)
	}
	return float64(a) / float64(bound)
}

func (p *passed) add(times float64, raise []v1alpha1.PeakChange, group ...v1alpha1.PeakFact) {
	p.bounds = append(p.bounds, over{group, times})
	p.open = p.open || len(raise) == 0
	p.raise = append(p.raise, raise...)
}

// worst are the facts after those given, of every bound in their order.
// Where they pass what a finding holds, the ones passed the most come first
// and stay, then by what the first fact is read from, which names the
// container; and name counts them all.
func worst(first []v1alpha1.PeakFact, bounds []over, name, from string) []v1alpha1.PeakFact {
	n := len(first)
	for _, b := range bounds {
		n += len(b.facts)
	}
	found := facts{list: first}
	if n >= maxFacts {
		slices.SortStableFunc(bounds, func(a, b over) int {
			return cmp.Or(cmp.Compare(b.times, a.times), cmp.Compare(a.facts[0].From, b.facts[0].From))
		})
	}
	for _, b := range bounds {
		found.add(func() []v1alpha1.PeakFact { return b.facts })
	}
	if found.cut {
		return found.counted(name, cmp.Or(from, found.list[0].From))
	}
	return found.list
}

// passes records what was gathered, if anything, and says whether its
// changes are proposed.
func (rv *review) passes(peak v1alpha1.PeakName, check v1alpha1.PeakCheck, w v1alpha1.WorkloadRef, object v1alpha1.ObjectReference, p passed) bool {
	if len(p.bounds) == 0 {
		return false
	}
	rv.findAt(peak, check, rules[check].severity, w, object, worst(nil, p.bounds, factPassed, "")...)
	return !p.open && rv.propose(peak, check, w, p.raise...)
}

// propose keeps the changes that close a finding together, or none, and says
// which.
func (rv *review) propose(peak v1alpha1.PeakName, check v1alpha1.PeakCheck, w v1alpha1.WorkloadRef, raise ...v1alpha1.PeakChange) bool {
	if rv.partly {
		return false
	}
	if rv.raised+len(raise) > maxKept {
		rv.unraised += len(raise)
		return false
	}
	if rv.fixes == nil {
		rv.fixes = map[string][]v1alpha1.PeakChange{}
	}
	id := place{peak, check, w}.id(peak)
	rv.fixes[id] = append(rv.fixes[id], raise...)
	rv.raised += len(raise)
	return true
}

// change raises one field for a peak, from its preparation to its end.
func (rv *review) change(peak v1alpha1.PeakName, kind v1alpha1.PeakChangeKind, target v1alpha1.ObjectReference, field, from, to string) *v1alpha1.PeakChange {
	window := rv.window(peak)
	return &v1alpha1.PeakChange{Kind: kind, Target: &target, Field: field, From: from, To: to, Window: &window, Class: v1alpha1.ActionReversible}
}

// window is the peak's, its preparation included.
func (rv *review) window(peak v1alpha1.PeakName) v1alpha1.PeakWindow {
	p := rv.peaks[rv.peakRank(peak)]
	return v1alpha1.PeakWindow{From: metav1.NewTime(p.Start.Add(-rv.warmup)), To: p.End}
}

// load is the peak's, in percent of its baseline.
func (rv *review) load(peak v1alpha1.PeakName) int32 { return rv.peaks[rv.peakRank(peak)].LoadPercent }

// object is the workload's own.
func (w *workload) object() v1alpha1.ObjectReference {
	return v1alpha1.ObjectReference{Group: "apps", Kind: string(w.ref.Kind), Namespace: string(w.ref.Namespace), Name: w.ref.Name}
}

// text is a quantity as its object writes it; empty without one.
func text(q *quantity) string {
	if q == nil {
		return ""
	}
	return q.String()
}

// enough is the need with the margin, and at the least what leaves U-LIM
// nothing to find: a limit above the CPU used, and memory under nine tenths
// of it.
func (f *figure) enough(headroom int) int64 {
	if f.r == corev1.ResourceCPU {
		return max(withMargin(f.need, headroom), f.need+1)
	}
	return whole(max(withMargin(f.need, headroom), ratio(f.need, 10, 9, false)+1))
}

// whole rounds memory up to a mebibyte.
func whole(n int64) int64 { return min(ratio(n, 1, mebibyte, true), largest/mebibyte) * mebibyte }

// raiseRequest proposes the container's need with the margin, at least one
// unit, as its request, and returns that value beside the change. It goes
// past a limit only where U-LIM really raises that one, at least as high,
// and then with that change: neither stays without the other.
func (rv *review) raiseRequest(peak v1alpha1.PeakName, w *workload, f *figure) ([]v1alpha1.PeakChange, int64) {
	to := max(withMargin(f.need, rv.headroom), 1)
	if f.r == corev1.ResourceMemory {
		to = whole(to)
	}
	var raise []v1alpha1.PeakChange
	if limit := units(f.r, f.limit); limit > 0 && to > limit {
		if f.lift == nil {
			to = limit
		} else {
			raise = append(raise, *f.lift)
		}
	}
	q := quantityOf(f.r, to)
	return append(raise, *rv.change(peak, v1alpha1.ChangeRaiseRequest, w.object(), f.path+".resources.requests."+string(f.r), text(f.resources.Requests.of(f.r)), q.String())), to
}

// reaches says whether the need reaches a CPU limit, or comes within a tenth
// of a memory limit.
func (f *figure) reaches(limit int64) bool {
	if f.r == corev1.ResourceCPU {
		return f.need >= limit
	}
	return 10*f.need >= 9*limit
}

// weigh runs the checks that need each container's use on a workload at a
// peak where it needs so many pods: U-REQ, U-LIM, V-MAX and R-LIM, with what
// H-REQ's missing requests should be. It returns the figures, none when they
// cannot be told.
func (s *space) weigh(rv *review, peak v1alpha1.PeakName, w *workload, u *usage, pods int) []figure {
	v := w.vpa()
	figures := s.figures(w, u, rv.load(peak), s.sharing(w, pods), rv.headroom)
	if slices.ContainsFunc(figures, func(f figure) bool { return f.lost }) {
		rv.blindWorkload(peak, v1alpha1.PeakBlindNoBaselineData, w.ref, boxChecks)
	}
	if u.read(QueryReplicas) && slices.ContainsFunc(figures, func(f figure) bool { return f.low }) {
		// Without the answer, the blind spot is the query's.
		why := v1alpha1.PeakBlindNoBaselineData
		if !u.answers[QueryReplicas].has(series{kind: string(w.ref.Kind), name: w.ref.Name}) {
			why = v1alpha1.PeakBlindNoSeries
		}
		rv.blindWorkload(peak, why, w.ref, memoryChecks)
	}
	if w.leveled() && slices.ContainsFunc(figures, func(f figure) bool { return f.moved }) {
		// VPA 1.8.1 bounds a container's request without the pod's own.
		rv.blindWorkload(peak, v1alpha1.PeakBlindAnswerUnknown, w.ref, boxChecks)
		s.above(rv, peak, w, v, nil)
		return nil
	}
	if slices.ContainsFunc(figures, func(f figure) bool { return f.vague }) {
		// The VPA keeps a proportion to a default, and nothing says which.
		rv.blindWorkload(peak, v1alpha1.PeakBlindAnswerUnknown, w.ref, boxChecks)
	}
	compared := figures
	for _, r := range resources {
		if w.pod.request(r) != nil {
			compared = append(slices.Clip(compared), s.whole(w, figures, r))
		}
	}

	var request, limit, most passed
	var bounds []bound
	for i := range compared {
		f := &compared[i]
		if !f.known {
			continue
		}
		s.vpaMax(rv, peak, v, f, &most)
		if f.r == corev1.ResourceMemory && f.name != "" {
			need := quantityOf(f.r, f.need)
			bounds = append(bounds, bound{fact: f.fact("projectedMemory"), r: f.r, least: &quantity{need}})
		}
		if raised := s.limitUse(rv, peak, w, v, f, pods > w.running, &limit); raised != nil {
			bounds = append(bounds, *raised)
		}
	}
	// The limits first: a request may pass one only once it is really raised.
	lifted := rv.passes(peak, v1alpha1.CheckLimitUse, w.ref, w.object(), limit)
	for i := range compared {
		f := &compared[i]
		if !lifted {
			f.lift = nil
		}
		if f.known {
			s.requestUse(rv, peak, w, v, f, &request)
		}
	}
	rv.passes(peak, v1alpha1.CheckRequestUse, w.ref, w.object(), request)
	if v != nil {
		rv.passes(peak, v1alpha1.CheckVPAMax, w.ref, s.reference(groupVPA, kindVPA, v.name), most)
	}
	s.above(rv, peak, w, v, bounds)
	s.requestMissing(rv, peak, w, compared)
	s.shares(rv, peak, w, figures)
	return figures
}

// sharing is how many pods share the workload's use at the peak: a fixed
// workload's own, and as many as it needs when it has none today; an
// autoscaler's projected pods, at least its minimum.
func (s *space) sharing(w *workload, pods int) int {
	if len(w.hpas) == 0 && w.replicas > 0 {
		return w.replicas
	}
	for _, h := range w.hpas {
		pods = max(pods, h.least)
	}
	return max(pods, 1)
}

// waiting names the VPA that will set a request once it recommends one:
// until then today's holds.
func waiting(v *vpa, f *figure) []v1alpha1.PeakFact {
	if v == nil || f.moved || f.name == "" || !v.moves(f.container, f.r) {
		return nil
	}
	return []v1alpha1.PeakFact{v.fact("status.recommendation")}
}

// raisable says whether a value of the figure may be proposed: in a pod that
// has resources of its own, a container's must stay within them, so only the
// pod's are.
func (w *workload) raisable(f *figure) bool { return f.name == "" || !w.leveled() }

// requestUse is U-REQ: the CPU needed is more than half as much again as the
// request the scheduler counts, the pod's own when it has one.
func (s *space) requestUse(rv *review, peak v1alpha1.PeakName, w *workload, v *vpa, f *figure, found *passed) {
	asked := units(f.r, f.asked)
	if f.given {
		asked = units(f.r, v.targets[f.name].of(f.r))
	}
	if f.r != corev1.ResourceCPU || f.follows || f.name != "" && w.pod.request(f.r) != nil || 2*f.need <= 3*asked {
		return
	}
	var raise []v1alpha1.PeakChange
	// A LimitRange not read may give a limit that the request must not pass.
	unbound := s.partial[kindLimitRange] && f.name != "" && f.resources.Limits.of(f.r) == nil
	if !f.moved && w.raisable(f) && !unbound {
		// One that stops at the limit too far under the need closes nothing.
		if with, to := rv.raiseRequest(peak, w, f); 2*f.need <= 3*to {
			raise = with
		}
	}
	group := append([]v1alpha1.PeakFact{f.fact("projectedCpu"),
		{Name: "cpuRequest", Value: written(f.r, asked), From: s.askedIn(w, f)}}, waiting(v, f)...)
	if f.given {
		group[1].From = "status.recommendation"
		group = append(group, v.fact("spec.targetRef"))
	}
	found.add(times(f.need, asked), raise, group...)
}

// limitUse is U-LIM, on the limit of the pods that run and, where the
// projection adds some that a VPA sizes, on theirs. It returns the limit its
// change would set, for R-LIM.
func (s *space) limitUse(rv *review, peak v1alpha1.PeakName, w *workload, v *vpa, f *figure, adds bool, found *passed) *bound {
	limit, own := units(f.r, f.limit), !f.moved || v.policy(f.name).ControlledValues == requestsOnly
	created := f.follows || f.moved && adds && !f.reaches(limit)
	if created {
		limit = f.peakLimit
	}
	if limit == 0 || !f.reaches(limit) {
		return nil
	}
	names := map[corev1.ResourceName][2]string{corev1.ResourceCPU: {"projectedCpu", "cpuLimit"}, corev1.ResourceMemory: {"projectedMemory", factMemoryLimit}}[f.r]
	field := f.path + ".resources.limits." + string(f.r)
	group := append([]v1alpha1.PeakFact{f.fact(names[0]), {Name: names[1], Value: written(f.r, limit), From: s.limitIn(f)}}, waiting(v, f)...)
	if !own {
		// The VPA sets the limit too: its maximum is what may rise, for the
		// pods it changes, unless the LimitRange stops it first.
		var raise []v1alpha1.PeakChange
		if created && !f.low && (f.cap == 0 || f.enough(rv.headroom) <= f.cap) {
			raise = s.raiseVPA(rv, peak, v, f)
		}
		found.add(times(f.need, limit), raise, append(group, v.fact("spec.resourcePolicy"))...)
		return nil
	}
	if f.low || !w.raisable(f) {
		found.add(times(f.need, limit), nil, group...)
		return nil
	}
	to := quantityOf(f.r, f.enough(rv.headroom))
	f.lift = rv.change(peak, v1alpha1.ChangeRaiseLimit, w.object(), field, text(f.resources.Limits.of(f.r)), to.String())
	found.add(times(f.need, limit), []v1alpha1.PeakChange{*f.lift}, group...)
	return &bound{fact: v1alpha1.PeakFact{Name: "raisedLimit", Value: written(f.r, f.enough(rv.headroom)), From: field}, r: f.r, least: &quantity{to}, pod: f.name == ""}
}

// maxField is where a VPA's maximum for the figure is.
func (v *vpa) maxField(f *figure) string {
	return "spec.resourcePolicy.containerPolicies[" + v.policy(f.name).ContainerName + "].maxAllowed." + string(f.r)
}

// raiseVPA lets the VPA follow the need, with the margin; nothing when its
// own maximum does not stop it.
func (s *space) raiseVPA(rv *review, peak v1alpha1.PeakName, v *vpa, f *figure) []v1alpha1.PeakChange {
	own, to := v.policy(f.name).MaxAllowed.of(f.r), f.enough(rv.headroom)
	if most := units(f.r, own); most == 0 || most >= to {
		return nil
	}
	q := quantityOf(f.r, to)
	return []v1alpha1.PeakChange{*rv.change(peak, v1alpha1.ChangeRaiseVPAMax, s.reference(groupVPA, kindVPA, v.name), v.maxField(f), text(own), q.String())}
}

// vpaMax is V-MAX: the need passes what the VPA may ask for, its own maximum
// or the LimitRange's, which nothing here raises.
func (s *space) vpaMax(rv *review, peak v1alpha1.PeakName, v *vpa, f *figure, found *passed) {
	if !f.moved {
		return
	}
	p := v.policy(f.name)
	own, ranged := units(f.r, p.MaxAllowed.of(f.r)), max(f.cap, units(f.r, p.MinAllowed.of(f.r)))
	overOwn, overRange := own > 0 && f.need > own, f.cap > 0 && f.need > ranged
	if !overOwn && !overRange {
		return
	}
	name := map[corev1.ResourceName]string{corev1.ResourceCPU: "projectedCpu", corev1.ResourceMemory: "projectedMemory"}[f.r]
	group := []v1alpha1.PeakFact{f.fact(name)}
	if overOwn {
		group = append(group, v1alpha1.PeakFact{Name: "maxAllowed", Value: written(f.r, own), From: v.maxField(f)})
	}
	if f.cap > 0 && f.enough(rv.headroom) > ranged {
		b := s.bars[barred{corev1.LimitTypeContainer, f.r}]
		group = append(group, v1alpha1.PeakFact{Name: "limitRangeMax", Value: amount(f.r, b.cap),
			From: shorten(kindLimitRange[1] + "/" + b.capIn + ": spec.limits[Container].max." + string(f.r))},
			v1alpha1.PeakFact{Name: "requestAtRangeMax", Value: written(f.r, ranged), From: f.path + ".resources"})
	}
	var raise []v1alpha1.PeakChange
	if !overRange && !f.low {
		raise = s.raiseVPA(rv, peak, v, f)
	}
	least := ranged
	if overOwn && (!overRange || own < ranged) {
		least = own
	}
	found.add(times(f.need, least), raise, group...)
}

// shares declares what a pod's maximum and minimum in a LimitRange do to the
// requests a VPA sets: it lowers or raises them together (VPA 1.8.1,
// applyPodLimitRange), by how much is not modeled.
func (s *space) shares(rv *review, peak v1alpha1.PeakName, w *workload, figures []figure) {
	lowered := slices.ContainsFunc(resources, func(r corev1.ResourceName) bool {
		_, limits, moved := together(figures, r)
		most := units(r, s.bars[barred{corev1.LimitTypePod, r}].cap)
		return moved && most > 0 && limits > most
	})
	if lowered || s.lifted(figures) {
		rv.blindWorkload(peak, v1alpha1.PeakBlindAnswerUnknown, w.ref, boxChecks)
	}
}

// lifted says whether a pod's minimum raises the requests a VPA sets: the
// peak request is then too low. The VPA does so only where there is a limit.
func (s *space) lifted(figures []figure) bool {
	return slices.ContainsFunc(resources, func(r corev1.ResourceName) bool {
		requests, limits, moved := together(figures, r)
		return moved && limits > 0 && units(r, s.bars[barred{corev1.LimitTypePod, r}].least) > min(requests, limits)
	})
}

// together sums the peak requests and limits of a pod's containers, sidecars
// left out as the VPA does, and says whether it moves one.
func together(figures []figure, r corev1.ResourceName) (requests, limits int64, moved bool) {
	for i := range figures {
		if f := &figures[i]; f.r == r && !f.sidecar {
			requests, limits, moved = plus(requests, f.peak), plus(limits, f.peakLimit), moved || f.moved
		}
	}
	return requests, limits, moved
}

// requestMissing proposes the requests H-REQ finds missing, once each one's
// need is known.
func (s *space) requestMissing(rv *review, peak v1alpha1.PeakName, w *workload, figures []figure) {
	if s.partial[kindLimitRange] || w.leveled() {
		return
	}
	var raise []v1alpha1.PeakChange
	for _, m := range s.wanting(w) {
		i := slices.IndexFunc(figures, func(f figure) bool { return f.name == m.c.name && f.r == m.r })
		if !figures[i].known {
			return
		}
		with, _ := rv.raiseRequest(peak, w, &figures[i])
		raise = append(raise, with...)
	}
	if len(raise) > 0 {
		rv.propose(peak, v1alpha1.CheckHPARequest, w.ref, raise...)
	}
}
