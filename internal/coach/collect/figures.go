// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"math"
	"math/big"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	// largest is the most the checks count of anything, in thousandths of a
	// core or in bytes: ten times it still holds in an integer. A larger
	// amount is taken as it, which is past what any cluster holds.
	largest = math.MaxInt64 / 16
	// vpaMargin is the recommender's default safety margin over the use, in
	// percent of it, the use included (VPA 1.8.1, docs/flags.md).
	vpaMargin = 115
	// mebibyte is what a proposed amount of memory is rounded up to.
	mebibyte = 1 << 20
	// surgePercent is what a default rolling update runs beside a
	// Deployment's pods, in percent of them, rounded up (its maxSurge). A
	// baseline's highest count holds any update made in it, for a moment: up
	// to there it is not taken for a larger workload. A StatefulSet's update
	// runs no extra pod (spec 19 §5).
	surgePercent = 25
)

// ratio is a × b / d, rounded up or down, at most largest. a and b are not
// negative, and d is positive.
func ratio(a, b, d int64, up bool) int64 {
	n := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	if up {
		n.Add(n, big.NewInt(d-1))
	}
	if n.Quo(n, big.NewInt(d)); !n.IsInt64() {
		return largest
	}
	return min(n.Int64(), largest)
}

// plus adds two amounts, at most largest.
func plus(a, b int64) int64 { return min(a+b, largest) }

// units is a quantity in thousandths of a core or in bytes, rounded up as
// Kubernetes reads it; zero without one.
func units(r corev1.ResourceName, q *quantity) int64 {
	switch {
	case q == nil:
		return 0
	case r == corev1.ResourceCPU && q.CmpInt64(largest/1000) < 0:
		return q.MilliValue()
	case r != corev1.ResourceCPU && q.CmpInt64(largest) < 0:
		return q.Value()
	}
	return largest
}

// quantityOf is an amount in units as Kubernetes writes it.
func quantityOf(r corev1.ResourceName, n int64) resource.Quantity {
	if r == corev1.ResourceCPU {
		return *resource.NewMilliQuantity(n, resource.DecimalSI)
	}
	return *resource.NewQuantity(n, resource.BinarySI)
}

// micros is a measured use of CPU in millionths of a core, rounded up less
// the float's own noise.
func micros(v float64) int64 { return int64(math.Ceil(v*microCores - noise*microCores)) }

// figure is what the checks compare of one container's resource at a peak,
// or of the whole pod's when it has its own. The amounts are in units.
type figure struct {
	container
	r corev1.ResourceName
	// need is the projected use of one pod, read from a query; known says
	// that it was read, and lost that its series is missing.
	need        int64
	from        string
	known, lost bool
	// low says that the need may be higher: more pods carried the
	// baseline's load than will carry the peak's, or nothing says how many
	// did. What it finds holds, and no value is proposed from it.
	low bool
	// asked and limit are what a pod created today would have, a LimitRange's
	// default included; nil without one. given says that the request is the
	// VPA's, for want of any other.
	asked, limit *quantity
	given        bool
	// base is the limit a VPA keeps in proportion: a LimitRange's default
	// for one written as zero too (VPA 1.8.1, limit_and_request_scaling.go).
	// vague says that it, or the request, is one of several defaults.
	base  *quantity
	vague bool
	// lift is the change that raises the limit, once it is proposed.
	lift *v1alpha1.PeakChange
	// moved says that a VPA sets the request of a pod it creates, and
	// follows that it changes the running ones too. peak and peakLimit are
	// then those of such a pod at the peak; today's otherwise. marginal and
	// marginalLimit are the same with the review's margin on the need.
	moved, follows          bool
	peak, peakLimit         int64
	marginal, marginalLimit int64
	// cap is the most the LimitRange lets the VPA ask for, and least what it
	// raises it to; zero without one.
	cap, least int64
}

// name of the figure's place in a query, or in the pod.
func (f *figure) fact(name string) v1alpha1.PeakFact {
	return v1alpha1.PeakFact{Name: name, Value: written(f.r, f.need), From: f.from}
}

// figures are the workload's at a load, for pods that share its use: each
// container's resources, the pod's containers first, then its sidecars.
//
// A container's CPU per pod is the larger of its part of the workload's
// projected CPU over the pods, and of its own highest use, which grows with
// the load when no pod is added. Its memory is its highest working set, which
// grows the same way; on a workload without an autoscaler whose baseline ran
// more pods than will share the peak, the surge of a Deployment's rolling
// update aside, that is the least it needs (spec 19 §5).
func (s *space) figures(w *workload, u *usage, load int32, pods, headroom int) []figure {
	alone := int64(100)
	if len(w.hpas) == 0 {
		alone = int64(load)
	}
	row := series{kind: string(w.ref.Kind), name: w.ref.Name}
	total := micros(u.answers[QueryCPU][row]) * int64(load)
	// Without one of the containers' use, the others' parts are not known.
	sum, parted := int64(0), u.answers[QueryCPU].has(row)
	in := func(c container) series { s := row; s.container = c.name; return s }
	for _, c := range w.containers {
		sum += micros(u.answers[QueryCPUByContainer][in(c)])
		parted = parted && u.answers[QueryCPUByContainer].has(in(c))
	}
	then := u.answers[QueryReplicas]
	updating := int64(pods)
	if w.ref.Kind != v1alpha1.WorkloadStatefulSet {
		updating = plus(updating, ratio(updating, surgePercent, 100, true))
	}
	fewer := len(w.hpas) == 0 && (!then.has(row) || int64(math.Ceil(then[row]-noise)) > updating)
	v := w.vpa()
	out := make([]figure, 0, len(w.containers)*len(resources))
	for _, c := range w.containers {
		for _, r := range resources {
			id := map[corev1.ResourceName]QueryID{corev1.ResourceCPU: QueryCPUByContainer, corev1.ResourceMemory: QueryMemory}[r]
			f := figure{container: c, r: r, from: string(id) + "[" + c.name + "]", known: u.answers[id].has(in(c)),
				asked: s.asked(c.resources, r), limit: s.limitOf(c.resources, r)}
			f.lost, f.base = u.read(id) && !f.known, cmp.Or(f.limit, s.bounded[r])
			switch used := u.answers[id][in(c)]; {
			case !f.known:
			case r == corev1.ResourceMemory:
				f.need, f.low = ratio(int64(math.Ceil(used)), alone, 100, true), fewer
			default:
				own := micros(used)
				f.need = ratio(own, alone, 100*1000, true)
				if sum > 0 {
					f.need = max(f.need, ratio(ratio(total, own, sum, true), 1, 100*1000*int64(max(pods, 1)), true))
				}
				f.known = parted
			}
			if f.moved = v != nil && v.sets(c, r); f.moved {
				f.follows = v.mode != vpaInitial
				f.vague = s.torn(c.resources, r, false) || s.torn(c.resources, r, true)
				if f.given = f.asked == nil || f.asked.IsZero(); f.asked == nil {
					f.asked = v.targets[c.name].of(r)
				}
			}
			marginal := f.need
			if len(w.hpas) == 0 {
				marginal = withMargin(f.need, headroom)
			}
			bar := s.bars[barred{corev1.LimitTypeContainer, r}]
			if f.least = units(r, bar.least); bar.cap != nil {
				f.cap = f.mostAsked(units(r, bar.cap))
			}
			f.peak, f.peakLimit = f.at(v, f.need)
			f.marginal, f.marginalLimit = f.at(v, marginal)
			out = append(out, f)
		}
	}
	return out
}

// withMargin adds the review's margin, rounded up.
func withMargin(n int64, headroom int) int64 { return ratio(n, int64(100+headroom), 100, true) }

// asked is the request the pod's container has for r, a LimitRange's
// default included.
func (s *space) asked(q requirements, r corev1.ResourceName) *quantity {
	if own := q.request(r); own != nil {
		return own
	}
	return s.filled[r]
}

// limitOf is its limit; one of zero is none.
func (s *space) limitOf(q requirements, r corev1.ResourceName) *quantity {
	limit := q.Limits.of(r)
	if limit == nil {
		limit = s.bounded[r]
	}
	if limit != nil && limit.IsZero() {
		return nil
	}
	return limit
}

// askedIn is the field that has the figure's request: its own, else its
// limit, else a LimitRange's default; its containers' for a pod whose own
// limit does not stand for them.
func (s *space) askedIn(w *workload, f *figure) string {
	at := f.path + ".resources.requests." + string(f.r)
	switch {
	case f.resources.Requests.of(f.r) != nil:
		return at
	case f.name == "" && s.podAsked(w, f.r) == nil:
		return "spec.template.spec.containers[*].resources.requests." + string(f.r)
	case f.resources.Limits.of(f.r) != nil:
		return f.path + ".resources.limits." + string(f.r)
	}
	return cmp.Or(s.givers[filling{f.r, false}], at)
}

// limitIn is the field that has the figure's limit: its own, else a
// LimitRange's default.
func (s *space) limitIn(f *figure) string {
	at := f.path + ".resources.limits." + string(f.r)
	if f.name == "" || f.resources.Limits.of(f.r) != nil {
		return at
	}
	return cmp.Or(s.givers[filling{f.r, true}], at)
}

// torn says whether the container takes its request, or its limit, from one
// of several LimitRanges whose defaults differ.
func (s *space) torn(q requirements, r corev1.ResourceName, limit bool) bool {
	if own := q.Limits.of(r); limit && (own != nil && !own.IsZero()) || !limit && q.request(r) != nil {
		return false
	}
	return s.split[filling{r, limit}]
}

// mostAsked is the largest request whose limit, in proportion, stays within
// the LimitRange's maximum: where the VPA stops (VPA 1.8.1,
// GetBoundaryRequest).
func (f *figure) mostAsked(most int64) int64 {
	asked, limit := units(f.r, f.asked), units(f.r, f.base)
	if asked == 0 || limit == 0 {
		return most
	}
	return ratio(asked, most, limit, false)
}

// at is the request of a pod created at a peak where the container needs so
// much, and its limit: the peak request (spec 19 §5.8), in the order VPA
// 1.8.1 bounds it (capping.go), or today's when no VPA sets it.
func (f *figure) at(v *vpa, need int64) (request, limit int64) {
	if !f.moved {
		return units(f.r, f.asked), units(f.r, f.limit)
	}
	p := v.policy(f.name)
	// The range's minimum holds for the request, and so for a limit above it.
	request = max(units(f.r, v.targets[f.name].of(f.r)), ratio(need, vpaMargin, 100, true), f.least)
	if f.cap > 0 {
		request = min(request, f.cap)
	}
	request = max(request, units(f.r, p.MinAllowed.of(f.r)))
	if most := units(f.r, p.MaxAllowed.of(f.r)); most > 0 {
		request = min(request, most)
	}
	if fixed := units(f.r, f.limit); p.ControlledValues == requestsOnly && fixed > 0 {
		return min(request, fixed), fixed
	}
	return request, f.scaled(request)
}

// scaled is the limit in the proportion it has to the request today.
func (f *figure) scaled(request int64) int64 {
	asked, limit := units(f.r, f.asked), units(f.r, f.base)
	switch {
	case limit == 0:
		return 0
	case asked == 0, asked == limit:
		return request
	}
	return ratio(limit, request, asked, false)
}

// running is what a pod that runs today has at the least: the VPA may have
// set its request under the template's already.
func (f *figure) running(v *vpa) (request, limit int64) {
	request, limit = units(f.r, f.asked), units(f.r, f.limit)
	target := units(f.r, v.targets[f.name].of(f.r))
	if request == 0 || target < request {
		request = target
		if v.policy(f.name).ControlledValues != requestsOnly {
			limit = f.scaled(target)
		}
	}
	return request, limit
}

// leveled says whether the pod has resources of its own.
func (w *workload) leveled() bool {
	return slices.ContainsFunc(resources, func(r corev1.ResourceName) bool {
		return w.pod.request(r) != nil || w.pod.Limits.of(r) != nil
	})
}

// podAsked is the pod's own request for r. Its limit stands for a missing
// one only where no container has a request, a LimitRange's included; nil
// otherwise: the pod then asks for what its containers do (Kubernetes 1.37,
// defaultPodRequests).
func (s *space) podAsked(w *workload, r corev1.ResourceName) *quantity {
	if own := w.pod.Requests.of(r); own != nil {
		return own
	}
	if s.filled[r] != nil || slices.ContainsFunc(w.containers, func(c container) bool { return c.resources.request(r) != nil }) ||
		slices.ContainsFunc(w.starters, func(st starter) bool { return st.resources.request(r) != nil }) {
		return nil
	}
	return w.pod.Limits.of(r)
}

// whole is the figure of the pod's own request and limit for r, against
// what its containers need together.
func (s *space) whole(w *workload, figures []figure, r corev1.ResourceName) figure {
	f := figure{r: r, known: true, asked: s.podAsked(w, r), limit: w.pod.Limits.of(r)}
	if f.asked == nil {
		sum := int64(0)
		for i := range figures {
			if c := &figures[i]; c.r == r {
				sum = plus(sum, units(r, c.asked))
			}
		}
		f.asked = &quantity{quantityOf(r, sum)}
	}
	f.path, f.resources = fieldPodSpec, w.pod
	if f.limit != nil && f.limit.IsZero() {
		f.limit = nil
	}
	for i := range figures {
		if c := &figures[i]; c.r == r {
			f.need, f.known, f.from = plus(f.need, c.need), f.known && c.known, c.from[:len(c.from)-len(c.name)-2]
			f.low = f.low || c.low
		}
	}
	return f
}
