// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"net/netip"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The resources a node has, in the facts' order.
const (
	ofCPU = iota
	ofMemory
	ofPods
)

// nodeResource is one of them: its name in the series, the one the checks
// give it, none for the pods, and how many units are in one.
type nodeResource struct {
	name string
	r    corev1.ResourceName
	unit float64
}

var nodeResources = [3]nodeResource{{"cpu", corev1.ResourceCPU, 1000}, {"memory", corev1.ResourceMemory, 1}, {"pods", "", 1}}

const (
	// reserved are the addresses of a range that no pod gets: the
	// network's, the gateway's and the broadcast's (spec 19 §5.5).
	reserved = 3
	// podRanges is what a count of pod addresses rests on, as the spec
	// writes it.
	podRanges = "assumes pod addresses from each node's pod range (host-local allocation)"
	// refNodes is the ref of a blind spot on what the nodes will hold.
	refNodes = "nodes"
	// The fields several checks name.
	fieldPodSpec = "spec.template.spec"
	fieldLimits  = "spec.limits"
)

// demand is what the scope's workloads ask of the nodes at a peak, over all
// its namespaces.
type demand struct {
	// added is what the projection adds beyond the pods there are, without
	// then with the margin, and hosted the pods of it on the host's network.
	added  [2][3]int64
	hosted [2]int64
	// waiting is what the pods that may not be on a node yet ask for: the
	// nodes' series do not hold them.
	waiting [3]int64
	// untold is what the pods there are ask for and Q-NREQ does not hold:
	// their pod-level requests, and an init container that asks for more than
	// the others together.
	untold [3]int64
	// from is the query that says how many pods are added.
	from string
	// spaces counts the namespaces projected, and uncounted says that a
	// workload is missing: the sums are the least.
	spaces    int
	uncounted bool
	fits      []fit
}

// fit is a pod of a workload at the peak, without then with the margin: what
// it requests, and how many of it find a place. Those are the new ones, those
// that may not be on a node yet, and all of them where a VPA makes them grow:
// each is then taken as a new one, beside the one it replaces.
type fit struct {
	w       *workload
	request [2][2]int64
	count   [2]int64
}

func (rv *review) demand(peak v1alpha1.PeakName) *demand {
	if rv.demands == nil {
		rv.demands = map[v1alpha1.PeakName]*demand{}
	}
	if rv.demands[peak] == nil {
		rv.demands[peak] = &demand{}
	}
	return rv.demands[peak]
}

// take adds what a namespace's workloads add at the peak.
func (d *demand) take(t *toll) {
	d.spaces++
	d.uncounted = d.uncounted || t.uncounted
	if d.from == "" {
		d.from = t.from
	}
	for i, n := range nodeResources {
		c := t.of(n.r, false)
		d.added[0][i], d.added[1][i] = plus(d.added[0][i], c.added), plus(d.added[1][i], c.marginal)
	}
}

// place adds to the peak's demand what its namespace's toll does not say of
// a workload.
func (s *space) place(rv *review, peak v1alpha1.PeakName, w *workload, figures []figure, added, more int64) {
	d := rv.demand(peak)
	waiting, asked := int64(max(w.running-w.ready, 0)), fit{w: w}
	here := [2]int64{waiting, waiting}
	d.waiting[ofPods] = plus(d.waiting[ofPods], waiting)
	for i, r := range resources {
		cost, rise, _ := s.cost(w, figures, r, false)
		shown := units(r, w.overhead.of(r))
		for k := range figures {
			if figures[k].r == r {
				shown = plus(shown, figures[k].peak)
			}
		}
		d.waiting[i] = plus(d.waiting[i], ratio(waiting, cost[0], 1, true))
		d.untold[i] = plus(d.untold[i], ratio(int64(w.running), max(cost[0]-shown, 0), 1, true))
		for n := range here {
			asked.request[n][i] = cost[n]
			if rise[n] > 0 {
				here[n] = int64(w.running)
			}
		}
	}
	asked.count = [2]int64{plus(added, here[0]), plus(more, here[1])}
	if added > 0 || w.running > 0 {
		d.fits = append(d.fits, asked)
	}
	if more > 0 && s.untold(w, map[filling]bool{{r: corev1.ResourceCPU}: true, {r: corev1.ResourceMemory}: true}) {
		d.uncounted = true
	}
	if w.host {
		d.hosted[0], d.hosted[1] = plus(d.hosted[0], added), plus(d.hosted[1], more)
	}
}

// node is what one node holds, by resource, and what the pods placed on it
// request.
type node struct {
	name          string
	total, placed [3]int64
	// has counts its allocatable amounts. host and own are its pods on the
	// host's network and off it, and most the addresses its range leaves.
	has             int
	host, own, most int64
	// ranged says that Q-NCIDR names it, and bound that its range counts.
	ranged, bound, rangeless bool
	// closed: it takes no ordinary pod, or nothing says that it does.
	closed bool
}

// free is the room it has left of a resource.
func (n *node) free(i int) int64 { return max(n.total[i]-n.placed[i], 0) }

// addresses are those it has for pods, no more than the pods it holds beside
// those on the host's network.
func (n *node) addresses() int64 {
	most := max(n.total[ofPods]-n.host, 0)
	if n.bound {
		most = min(most, n.most)
	}
	return most
}

// capacity is what the nodes hold today: their allocatable, and what the
// pods placed on them request.
type capacity struct {
	total, placed [3]int64
	// known says which of the resources can be compared.
	known [3]bool
	// largest is the most one node that takes pods has of a resource.
	largest [2]int64
	// addresses are those the nodes' ranges leave to pods, no more on a node
	// than it holds, and addressed the pods placed that take one. rangeless
	// are the nodes that have no range, and unlisted those that a series
	// names without what they hold.
	addresses, addressed int64
	rangeless, unlisted  []string
	nodes                []*node
}

// amountOf is a measured amount in units, rounded up or down less the
// float's own noise.
func amountOf(i int, v float64, up bool) int64 {
	v *= nodeResources[i].unit
	if up {
		v = math.Ceil(v - noise)
	} else {
		v = math.Floor(v + noise)
	}
	if v >= largest {
		return largest
	}
	return int64(v)
}

// capacityOf sums the nodes. One that has not its three amounts in Q-NALLOC
// is left out with the pods placed on it: what it holds is not known. It is
// nil when no node has them.
func capacityOf(read map[QueryID]answer) *capacity {
	c := &capacity{known: [3]bool{read[QueryNodeRequested] != nil, read[QueryNodeRequested] != nil, read[QueryNodePods] != nil}}
	nodes := map[string]*node{}
	for id, values := range read {
		if id == QueryNodeAutoscaler {
			continue
		}
		for s, v := range values {
			n := nodes[s.name]
			if n == nil {
				n = &node{name: s.name, closed: read[QueryNodeTaints] != nil}
				nodes[s.name] = n
			}
			i := slices.IndexFunc(nodeResources[:], func(r nodeResource) bool { return r.name == s.resource })
			switch id {
			case QueryNodeAllocatable, QueryNodeRequested:
				if i < 0 {
					return nil
				}
				if id == QueryNodeRequested {
					n.placed[i] = amountOf(i, v, true)
					continue
				}
				n.has++
				n.total[i] = amountOf(i, v, false)
			case QueryNodePods:
				pods := amountOf(ofPods, v, true)
				n.placed[ofPods] = plus(n.placed[ofPods], pods)
				if s.kind == "true" {
					n.host = pods
				} else {
					n.own = pods
				}
			case QueryNodeTaints:
				n.closed = v != 0
			case QueryNodeRanges:
				n.ranged, n.rangeless = true, n.rangeless || s.container == ""
				if size, binds := addresses(s.container); binds && (!n.bound || size < n.most) {
					n.bound, n.most = true, size
				}
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(nodes)) {
		n := nodes[name]
		if n.has != len(nodeResources) {
			c.unlisted = append(c.unlisted, name)
			continue
		}
		c.nodes = append(c.nodes, n)
		for i := range nodeResources {
			c.total[i], c.placed[i] = plus(c.total[i], n.total[i]), plus(c.placed[i], n.placed[i])
			if i != ofPods && n.total[ofPods] > 0 {
				c.largest[i] = max(c.largest[i], n.total[i])
			}
		}
		c.addresses, c.addressed = plus(c.addresses, n.addresses()), plus(c.addressed, n.own)
		if n.rangeless || read[QueryNodeRanges] != nil && !n.ranged {
			c.rangeless = append(c.rangeless, name)
		}
	}
	if len(c.nodes) == 0 {
		return nil
	}
	return c
}

// open is the capacity without the free room of the closed nodes, and
// without them in the list.
func (c *capacity) open() *capacity {
	out := *c
	out.nodes = nil
	for _, n := range c.nodes {
		if !n.closed {
			out.nodes = append(out.nodes, n)
			continue
		}
		for i := range out.total {
			out.total[i] -= n.free(i)
		}
		out.addresses -= max(n.addresses()-n.own, 0)
	}
	return &out
}

// holds says whether one node has all that a pod requests, and a place for
// a pod.
func (c *capacity) holds(request [2]int64) bool {
	return slices.ContainsFunc(c.nodes, func(n *node) bool {
		return n.total[ofCPU] >= request[ofCPU] && n.total[ofMemory] >= request[ofMemory] && n.total[ofPods] > 0
	})
}

// pack puts a peak's pods one after the other in the room each node has, the
// largest first. It returns how many there are, how many find no place, and
// what those request. A place for each is a proof that they fit; the lack of
// one is none that they do not, with several workloads: another order might
// do.
func (c *capacity) pack(d *demand, margin int) (all, left int64, rest [2]int64) {
	free := make([][3]int64, len(c.nodes))
	for k, n := range c.nodes {
		for i := range free[k] {
			if free[k][i] = largest; c.known[i] {
				free[k][i] = n.free(i)
			}
		}
	}
	size := func(f fit) float64 {
		return max(times(f.request[margin][ofCPU], c.total[ofCPU]), times(f.request[margin][ofMemory], c.total[ofMemory]))
	}
	fits := slices.Clone(d.fits)
	slices.SortStableFunc(fits, func(a, b fit) int { return cmp.Compare(size(b), size(a)) })
	for _, f := range fits {
		n, asks := f.count[margin], [3]int64{f.request[margin][ofCPU], f.request[margin][ofMemory], 1}
		all = plus(all, n)
		for k := range free {
			here := n
			for i, ask := range asks {
				if ask > 0 {
					here = min(here, free[k][i]/ask)
				}
			}
			for i, ask := range asks {
				free[k][i] -= here * ask
			}
			n -= here
		}
		left = plus(left, n)
		for i := range rest {
			rest[i] = plus(rest[i], ratio(n, asks[i], 1, true))
		}
	}
	return all, left, rest
}

// addresses is how many pods a range has an address for. One in IPv6 never
// binds before the pods a node allows.
func addresses(cidr string) (n int64, binds bool) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || !p.Addr().Is4() {
		return 0, false
	}
	return max(int64(1)<<(32-p.Bits())-reserved, 0), true
}

// shortage is what one resource lacks at a peak, and what makes it.
type shortage struct {
	short, added, placed, capacity int64
	// ranges says that the pods' addresses make it, and alone that without
	// them nothing would lack.
	ranges, alone bool
}

// lacks compares a resource with the nodes, without the margin or with it,
// and with more on top.
func (c *capacity) lacks(i int, d *demand, margin int, more int64) shortage {
	added := plus(d.added[margin][i], more)
	out := shortage{added: added, placed: c.placed[i], capacity: c.total[i]}
	out.short = plus(added, c.placed[i]) - c.total[i]
	if i != ofPods {
		return out
	}
	own := max(added-d.hosted[margin], 0)
	if short := plus(own, c.addressed) - c.addresses; short > max(out.short, 0) {
		return shortage{short: short, added: own, placed: c.addressed, capacity: c.addresses, ranges: true, alone: out.short <= 0}
	}
	return out
}

// nodeAnswers are the queries on the nodes, and the checks without which
// each leaves the review.
var nodeAnswers = []feed{
	{QueryNodeAllocatable, nodeChecks},
	{QueryNodeRequested, []v1alpha1.PeakCheck{v1alpha1.CheckNodeCapacity, v1alpha1.CheckNodeHeadroom, v1alpha1.CheckNodeAutoscaling}},
	{QueryNodePods, []v1alpha1.PeakCheck{v1alpha1.CheckNodeCapacity, v1alpha1.CheckNodeHeadroom, v1alpha1.CheckNodeAutoscaling, v1alpha1.CheckPodAddresses}},
	{QueryNodeTaints, without(nodeChecks, v1alpha1.CheckPodAddresses)},
	{QueryNodeRanges, []v1alpha1.PeakCheck{v1alpha1.CheckNodeCapacity, v1alpha1.CheckPodAddresses}},
	{QueryNodeAutoscaler, []v1alpha1.PeakCheck{v1alpha1.CheckNodeCapacity, v1alpha1.CheckNodeHeadroom, v1alpha1.CheckNodeAutoscaling}},
}

// nodes runs the checks on the nodes at every future peak, once the scope's
// workloads are projected. Without what they read, the review is one
// without its node layer: a blind spot that names them.
func (m *meters) nodes(ctx context.Context, rv *review, in Input, spaces []*space) error {
	blind := func(why v1alpha1.PeakBlindSpotReason, ref string, checks []v1alpha1.PeakCheck) {
		for _, p := range rv.future {
			rv.blindAt(p, why, ref, checks)
		}
	}
	if len(in.Spec.Connectors.Cluster) > 1 || len(in.Clusters) > 1 {
		// No series says which cluster a node is of.
		blind(v1alpha1.PeakBlindNoSeries, rv.metrics+": the nodes of several clusters", nodeChecks)
		return nil
	}
	if why := m.spent("", len(nodeAnswers), len(rv.hits)+len(rv.unseen)+len(rv.notes)+rv.raised); why != "" {
		blind(why, rv.metrics, nodeChecks)
		return nil
	}
	at := in.Now.UTC().Truncate(time.Minute)
	questions := make([]*question, len(nodeAnswers))
	for i, f := range nodeAnswers {
		questions[i] = &question{id: f.id, in: window{at.Add(-time.Minute), at}}
	}
	if err := m.run(ctx, "", questions); err != nil {
		return err
	}
	read, scaler := map[QueryID]answer{}, questions[len(questions)-1]
	for i, q := range questions {
		switch {
		case q == scaler:
			// Only a peak that lacks something needs it.
		case q.why != "":
			blind(q.why, rv.metrics+":"+string(q.id), nodeAnswers[i].checks)
		case len(q.values) == 0 && i == 0:
			blind(v1alpha1.PeakBlindNoSeries, rv.metrics, nodeChecks)
			return nil
		case len(q.values) == 0:
			// Some pods are placed and request something in any cluster that
			// exposes them.
			blind(v1alpha1.PeakBlindNoSeries, rv.metrics+":"+string(q.id), nodeAnswers[i].checks)
		default:
			read[q.id] = q.values
		}
	}
	if read[QueryNodeAllocatable] == nil {
		return nil
	}
	c := capacityOf(read)
	if c == nil {
		blind(v1alpha1.PeakBlindNoSeries, rv.metrics+":"+string(QueryNodeAllocatable), nodeChecks)
		return nil
	}
	if len(c.rangeless) > 0 {
		blind(v1alpha1.PeakBlindPodIPsNotRead, rv.metrics+":nodes/"+named(c.rangeless), []v1alpha1.PeakCheck{v1alpha1.CheckPodAddresses})
	}
	var a *autoscaling
	for _, p := range rv.future {
		d := rv.demand(p)
		d.uncounted = d.uncounted || rv.unlisted || d.spaces < projectable(spaces)
		if a == nil && c.lackAt(d, 1) {
			var err error
			if a, err = m.autoscaling(ctx, rv, in, scaler); err != nil {
				return err
			}
			a.largest = c.largest
		}
		rv.placed(p, c, d, a)
	}
	return nil
}

// projectable counts the namespaces that may hold a workload.
func projectable(spaces []*space) int {
	n := 0
	for _, s := range spaces {
		if len(s.workloads)+len(s.unread) > 0 || s.partial[kindDeployment] || s.partial[kindStatefulSet] {
			n++
		}
	}
	return n
}

// named lists some names, and says how many more there are.
func named(names []string) string {
	if more := len(names) - maxNamed; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:maxNamed], ", "), more)
	}
	return strings.Join(names, ", ")
}

// lackAt says whether the sums lack anything, without the margin or with it.
func (c *capacity) lackAt(d *demand, margin int) bool {
	for i := range nodeResources {
		if c.known[i] && c.lacks(i, d, margin, 0).short > 0 {
			return true
		}
	}
	return false
}

// fit runs N-FIT at a peak, and says whether it found something.
func (rv *review) fit(peak v1alpha1.PeakName, c *capacity, d *demand) bool {
	found := false
	for _, f := range d.fits {
		asks := f.request[0]
		if c.holds(asks) {
			continue
		}
		var facts []v1alpha1.PeakFact
		fact := func(i int, name string, v int64, from string) {
			facts = append(facts, v1alpha1.PeakFact{Name: nodeResources[i].name + name, Value: written(nodeResources[i].r, v), From: from})
		}
		for i := range resources {
			if asks[i] > c.largest[i] {
				fact(i, "PeakRequest", asks[i], fieldPodSpec)
				fact(i, "LargestNode", c.largest[i], string(QueryNodeAllocatable))
			}
		}
		if len(facts) == 0 {
			// Each amount is on a node, and no node has both.
			for i, name := range [2]string{"LargestNodeWithMemory", "LargestNodeWithCpu"} {
				most := int64(0)
				for _, n := range c.nodes {
					if n.total[1-i] >= asks[1-i] && n.total[ofPods] > 0 {
						most = max(most, n.total[i])
					}
				}
				fact(i, "PeakRequest", asks[i], fieldPodSpec)
				fact(i, name, most, string(QueryNodeAllocatable))
			}
		}
		found = true
		rv.findAt(peak, v1alpha1.CheckNodeFit, v1alpha1.PeakGives, f.w.ref, f.w.object(), facts...)
	}
	return found
}

// outcome is what the comparisons of a peak with the nodes say.
type outcome struct {
	found   map[v1alpha1.PeakCheck][]v1alpha1.PeakFact
	missing [3]int64
	// short: the sums lack something. unknown: what may come is not known.
	// waits and untold: pods not ready yet, or requests that no series gives,
	// would make them lack something.
	short, unknown, waits, untold bool
	// shut and scattered are those of capacity.scattered.
	shut      bool
	scattered string
}

// compare compares the sums, then the nodes one by one. a is nil when no
// peak so far lacks anything.
func (c *capacity) compare(d *demand, a *autoscaling) *outcome {
	o := &outcome{found: map[v1alpha1.PeakCheck][]v1alpha1.PeakFact{}}
	add := func(check v1alpha1.PeakCheck, i, margin int, s shortage) {
		o.found[check] = append(o.found[check], a.facts(d, i, margin, s)...)
	}
	for i := range nodeResources {
		if !c.known[i] {
			continue
		}
		bare, spare := c.lacks(i, d, 0, 0), c.lacks(i, d, 1, 0)
		o.waits = o.waits || d.waiting[i] > 0 && c.lacks(i, d, 1, d.waiting[i]).short > 0
		o.untold = o.untold || d.untold[i] > 0 && c.lacks(i, d, 1, d.untold[i]).short > 0
		if spare.short <= 0 {
			continue
		}
		o.short = true
		if bare.short > 0 && bare.alone {
			add(v1alpha1.CheckPodAddresses, i, 0, bare)
		}
		if spare.alone {
			if bare.short <= 0 {
				add(v1alpha1.CheckPodAddresses, i, 1, spare)
			}
			continue
		}
		relies := bare.short > 0 && !bare.alone
		if relies {
			covered, unsure := a.covers(i, bare.short)
			o.unknown = o.unknown || unsure
			if !covered {
				add(v1alpha1.CheckNodeCapacity, i, 0, bare)
				o.missing[i] = spare.short - a.has(i)
				continue
			}
			add(v1alpha1.CheckNodeAutoscaling, i, 0, bare)
		}
		covered, unsure := a.covers(i, spare.short)
		o.unknown = o.unknown || unsure
		switch {
		case !covered:
			add(v1alpha1.CheckNodeHeadroom, i, 1, spare)
			o.missing[i] = spare.short - a.has(i)
		case unsure && !relies:
			// Without it, nothing would say what the unknown room is for.
			add(v1alpha1.CheckNodeAutoscaling, i, 1, spare)
		}
	}
	o.shut, o.scattered = c.scattered(d, a, len(o.found[v1alpha1.CheckNodeCapacity]) > 0, len(o.found[v1alpha1.CheckNodeHeadroom]) > 0)
	return o
}

// nodeSpots says what a peak's comparisons could not see. tooLarge says that
// N-FIT found a pod no node holds.
func (rv *review) nodeSpots(peak v1alpha1.PeakName, c *capacity, o *outcome, a *autoscaling, tooLarge bool) {
	if o.waits {
		rv.blindAt(peak, v1alpha1.PeakBlindAnswerUnknown, refNodes+": pods not ready yet", nodeChecks)
	}
	if o.untold {
		rv.blindAt(peak, v1alpha1.PeakBlindAnswerUnknown, refNodes+": requests that no series gives", nodeChecks)
	}
	if o.shut {
		rv.blindAt(peak, v1alpha1.PeakBlindAnswerUnknown, refNodes+": room on nodes that take no ordinary pod", nodeChecks)
	}
	if o.scattered != "" && !o.shut && !o.waits && !o.unknown {
		rv.blindAt(peak, v1alpha1.PeakBlindAnswerUnknown, o.scattered, []v1alpha1.PeakCheck{v1alpha1.CheckNodeCapacity, v1alpha1.CheckNodeHeadroom})
	}
	if len(c.unlisted) > 0 && (tooLarge || o.short || o.waits || o.untold || o.shut || o.scattered != "") {
		// What such a node holds could only add room.
		rv.blindAt(peak, v1alpha1.PeakBlindNoSeries, rv.metrics+":"+string(QueryNodeAllocatable)+"/nodes/"+named(c.unlisted), nodeChecks)
	}
	if o.short {
		for _, f := range a.failed {
			rv.blindAt(peak, f.Reason, f.Ref, f.Checks)
		}
	}
	if o.unknown {
		rv.blindAt(peak, v1alpha1.PeakBlindNodeAutoscalingUnknown, refNodes, nodeAnswers[len(nodeAnswers)-1].checks)
	}
}

// placed runs N-FIT, N-CAP, N-HEAD, N-AUTO and N-ADDR at a peak. a is nil
// when no peak so far lacks anything.
func (rv *review) placed(peak v1alpha1.PeakName, c *capacity, d *demand, a *autoscaling) {
	tooLarge := rv.fit(peak, c, d)
	if d.uncounted {
		rv.blindAt(peak, v1alpha1.PeakBlindAnswerUnknown, refNodes+": workloads not counted", nodeChecks)
	}
	o := c.compare(d, a)
	rv.nodeSpots(peak, c, o, a, tooLarge)
	// A change that adds room is proposed only where the shortfall is sure.
	sure := !d.uncounted && !o.waits && !o.untold && !o.shut
	for _, check := range nodeChecks {
		facts := o.found[check]
		if len(facts) == 0 {
			continue
		}
		if check != v1alpha1.CheckPodAddresses {
			facts = a.named(facts)
		}
		rv.findAt(peak, check, rules[check].severity, v1alpha1.WorkloadRef{}, v1alpha1.ObjectReference{}, facts...)
		if change := a.change(rv, peak, o.missing); change != nil && sure &&
			(check == v1alpha1.CheckNodeCapacity || check == v1alpha1.CheckNodeHeadroom) {
			rv.propose(peak, check, v1alpha1.WorkloadRef{}, *change)
		}
	}
}

// scattered looks at the room node by node where the sums are enough, or
// node autoscaling covers what they lack. shut says that the peak needs the
// room of nodes that take no ordinary pod, which its pods may tolerate or
// not; scattered, that not every pod finds a place, and how many do. gives
// and tight say what the sums already found.
func (c *capacity) scattered(d *demand, a *autoscaling, gives, tight bool) (shut bool, scattered string) {
	open := c.open()
	for i := range nodeResources {
		s, all := open.lacks(i, d, 1, 0), c.lacks(i, d, 1, 0)
		if !c.known[i] || s.short <= max(all.short, 0) || s.alone {
			continue
		}
		in, unsure := false, false
		if all.short > 0 {
			in, unsure = a.covers(i, s.short)
		}
		shut = shut || !in || unsure
	}
	for margin, said := range [2]bool{gives, gives || tight} {
		if said {
			break
		}
		all, left, rest := open.pack(d, margin)
		if left == 0 {
			continue
		}
		// Where the sums lack something, the nodes that may come may hold them.
		comes := c.lackAt(d, margin)
		for i := range resources {
			if comes && rest[i] > 0 {
				in, unsure := a.covers(i, rest[i])
				comes = in && (!unsure || c.lacks(i, d, margin, 0).short <= 0)
			}
		}
		if comes {
			continue
		}
		if _, still, _ := c.pack(d, margin); still == 0 {
			return true, ""
		}
		return shut, fmt.Sprintf("%s: a place for %d of %d pods", refNodes, all-left, all)
	}
	return shut, ""
}

// facts are what one resource lacks, and what makes it so.
func (a *autoscaling) facts(d *demand, i, margin int, s shortage) []v1alpha1.PeakFact {
	n := nodeResources[i]
	added, from := n.name+"Added", d.from
	if margin > 0 {
		added += "WithMargin"
	}
	if from == "" {
		from = string(QueryReplicas)
	}
	fact := func(name string, v int64, from string) v1alpha1.PeakFact {
		return v1alpha1.PeakFact{Name: name, Value: written(n.r, v), From: from}
	}
	placed, capacity := QueryNodeRequested, QueryNodeAllocatable
	if i == ofPods {
		placed = QueryNodePods
	}
	if s.ranges {
		capacity = QueryNodeRanges
	}
	out := []v1alpha1.PeakFact{fact(n.name+"Shortfall", s.short, from), fact(added, s.added, from),
		fact(n.name+"Placed", s.placed, string(placed)), fact(n.name+"Capacity", s.capacity, string(capacity))}
	if s.ranges {
		out = append(out, v1alpha1.PeakFact{Name: "podAddresses", Value: podRanges, From: string(QueryNodeRanges)})
	}
	if i != ofPods && a.read {
		room := fact(n.name+"Room", a.has(i), shorten(strings.Join(a.from, ", ")))
		if a.unbounded[i] {
			room.Value = "unbounded"
		}
		out = append(out, room)
	}
	return out
}
