// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
	"fmt"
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
	// from is the query that says how many pods are added.
	from string
	// spaces counts the namespaces projected, and uncounted says that a
	// workload is missing: the sums are the least.
	spaces    int
	uncounted bool
	fits      []fit
}

// fit is a pod of a workload at the peak: what it requests.
type fit struct {
	w       *workload
	request [2]int64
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
	d.waiting[ofPods] = plus(d.waiting[ofPods], waiting)
	for i, r := range resources {
		cost, _, _ := s.cost(w, figures, r, false)
		asked.request[i] = cost[0]
		d.waiting[i] = plus(d.waiting[i], ratio(waiting, cost[0], 1, true))
	}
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

// capacity is what the nodes hold today: their allocatable, and what the
// pods placed on them request.
type capacity struct {
	total, placed [3]int64
	// known says which of the resources can be compared.
	known [3]bool
	// largest is the most one node has of a resource.
	largest [2]int64
	// addresses are those the nodes' ranges leave to pods, no more on a node
	// than it holds, and addressed the pods placed that take one. rangeless
	// are the nodes that have no range.
	addresses, addressed int64
	rangeless            []string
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

// capacityOf sums the nodes. It is nil when a node that the other series
// name has not its three resources in Q-NALLOC: what it holds is not known.
func capacityOf(read map[QueryID]answer) *capacity {
	type node struct {
		has              int
		pods, host, most int64
		bound, rangeless bool
	}
	c := &capacity{known: [3]bool{read[QueryNodeRequested] != nil, read[QueryNodeRequested] != nil, read[QueryNodePods] != nil}}
	nodes := map[string]*node{}
	for s, v := range read[QueryNodeAllocatable] {
		i := slices.IndexFunc(nodeResources[:], func(n nodeResource) bool { return n.name == s.resource })
		if i < 0 {
			return nil
		}
		n := nodes[s.name]
		if n == nil {
			n = &node{}
			nodes[s.name] = n
		}
		holds := amountOf(i, v, false)
		n.has++
		c.total[i] = plus(c.total[i], holds)
		if i == ofPods {
			n.pods = holds
		} else {
			c.largest[i] = max(c.largest[i], holds)
		}
	}
	for id, values := range read {
		for s, v := range values {
			n := nodes[s.name]
			switch {
			case id == QueryNodeAutoscaler, id == QueryNodeAllocatable:
			case n == nil:
				return nil
			case id == QueryNodeRequested && s.resource == string(corev1.ResourceCPU):
				c.placed[ofCPU] = plus(c.placed[ofCPU], amountOf(ofCPU, v, true))
			case id == QueryNodeRequested:
				c.placed[ofMemory] = plus(c.placed[ofMemory], amountOf(ofMemory, v, true))
			case id == QueryNodePods:
				pods := amountOf(ofPods, v, true)
				c.placed[ofPods] = plus(c.placed[ofPods], pods)
				if s.kind == "true" {
					n.host = pods
				} else {
					c.addressed = plus(c.addressed, pods)
				}
			case id == QueryNodeRanges && s.container == "":
				n.rangeless = true
			case id == QueryNodeRanges:
				if size, binds := addresses(s.container); binds && (!n.bound || size < n.most) {
					n.bound, n.most = true, size
				}
			}
		}
	}
	for name, n := range nodes {
		if n.has != len(nodeResources) {
			return nil
		}
		// What a node holds beside those on the host's network.
		most := max(n.pods-n.host, 0)
		if n.bound {
			most = min(most, n.most)
		}
		c.addresses = plus(c.addresses, most)
		if n.rangeless {
			c.rangeless = append(c.rangeless, name)
		}
	}
	slices.Sort(c.rangeless)
	return c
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
		if a == nil && c.short(d) {
			var err error
			if a, err = m.autoscaling(ctx, rv, in, scaler); err != nil {
				return err
			}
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

// short says whether a peak lacks anything, its margin included.
func (c *capacity) short(d *demand) bool {
	for i := range nodeResources {
		if c.known[i] && c.lacks(i, d, 1, 0).short > 0 {
			return true
		}
	}
	return false
}

// fit runs N-FIT at a peak.
func (rv *review) fit(peak v1alpha1.PeakName, c *capacity, d *demand) {
	for _, f := range d.fits {
		var facts []v1alpha1.PeakFact
		for i, r := range resources {
			if f.request[i] > c.largest[i] {
				name := nodeResources[i].name
				facts = append(facts, v1alpha1.PeakFact{Name: name + "PeakRequest", Value: written(r, f.request[i]), From: fieldPodSpec},
					v1alpha1.PeakFact{Name: name + "LargestNode", Value: written(r, c.largest[i]), From: string(QueryNodeAllocatable)})
			}
		}
		if len(facts) > 0 {
			rv.findAt(peak, v1alpha1.CheckNodeFit, v1alpha1.PeakGives, f.w.ref, f.w.object(), facts...)
		}
	}
}

// placed runs N-FIT, N-CAP, N-HEAD, N-AUTO and N-ADDR at a peak. a is nil
// when no peak so far lacks anything.
func (rv *review) placed(peak v1alpha1.PeakName, c *capacity, d *demand, a *autoscaling) {
	rv.fit(peak, c, d)
	if d.uncounted {
		rv.blindAt(peak, v1alpha1.PeakBlindAnswerUnknown, refNodes+": workloads not counted", nodeChecks)
	}
	found := map[v1alpha1.PeakCheck][]v1alpha1.PeakFact{}
	add := func(check v1alpha1.PeakCheck, i, margin int, s shortage) {
		found[check] = append(found[check], a.facts(d, i, margin, s)...)
	}
	var missing [3]int64
	lacks, unknown, waits := false, false, false
	for i := range nodeResources {
		if !c.known[i] {
			continue
		}
		bare, spare := c.lacks(i, d, 0, 0), c.lacks(i, d, 1, 0)
		waits = waits || d.waiting[i] > 0 && c.lacks(i, d, 1, d.waiting[i]).short > 0
		if spare.short <= 0 {
			continue
		}
		lacks = true
		if bare.short > 0 && bare.alone {
			add(v1alpha1.CheckPodAddresses, i, 0, bare)
		}
		if spare.alone {
			if bare.short <= 0 {
				add(v1alpha1.CheckPodAddresses, i, 1, spare)
			}
			continue
		}
		if bare.short > 0 && !bare.alone {
			covered, unsure := a.covers(i, bare.short)
			unknown = unknown || unsure
			if !covered {
				add(v1alpha1.CheckNodeCapacity, i, 0, bare)
				missing[i] = spare.short - a.has(i)
				continue
			}
			add(v1alpha1.CheckNodeAutoscaling, i, 0, bare)
		}
		covered, unsure := a.covers(i, spare.short)
		unknown = unknown || unsure
		if !covered {
			add(v1alpha1.CheckNodeHeadroom, i, 1, spare)
			missing[i] = spare.short - a.has(i)
		}
	}
	if waits {
		rv.blindAt(peak, v1alpha1.PeakBlindAnswerUnknown, refNodes+": pods not ready yet", nodeChecks)
	}
	if lacks {
		for _, f := range a.failed {
			rv.blindAt(peak, f.Reason, f.Ref, f.Checks)
		}
	}
	if unknown {
		rv.blindAt(peak, v1alpha1.PeakBlindNodeAutoscalingUnknown, refNodes, nodeAnswers[len(nodeAnswers)-1].checks)
	}
	for _, check := range nodeChecks {
		facts := found[check]
		if len(facts) == 0 {
			continue
		}
		if check != v1alpha1.CheckPodAddresses {
			facts = a.named(facts)
		}
		rv.findAt(peak, check, rules[check].severity, v1alpha1.WorkloadRef{}, v1alpha1.ObjectReference{}, facts...)
		if change := a.change(rv, peak, missing); change != nil && !d.uncounted && !waits &&
			(check == v1alpha1.CheckNodeCapacity || check == v1alpha1.CheckNodeHeadroom) {
			rv.propose(peak, check, v1alpha1.WorkloadRef{}, *change)
		}
	}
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
