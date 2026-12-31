// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

const (
	// maxPools bounds the NodePools a review reads: with more, none is.
	maxPools = 100
	// maxComing bounds the new nodes a peak's pods are put on, for one
	// autoscaler: three times those a review reads. More are no more proof.
	maxComing = 500
	// maxSizes bounds the sizes those nodes are tried with.
	maxSizes = 10
	// The defaults of the cluster autoscaler's --cores-total and
	// --memory-total: a bound at or above them is none (spec 19 §5.5).
	coresUnbounded = 320_000
	bytesUnbounded = 6.4e15
	// casPrefix starts the name of the cluster autoscaler's series.
	casPrefix  = "cluster_autoscaler_"
	casMaximum = "maximum"
	casNodes   = "max_nodes_count"
	// nodeRoomFact is how many nodes an autoscaler may add.
	nodeRoomFact = "nodeRoom"
)

// nodePool is what is kept of a Karpenter NodePool.
type nodePool struct {
	name string
	// limits bound what its nodes hold, used is that today; nodes are the
	// count of them.
	limits, used           amounts
	nodesLimit, nodesCount *quantity
	static, leaving        bool
	// others says that a limit bounds something else, which is not compared.
	others bool
	ready  metav1.ConditionStatus
}

func parseNodePool(raw json.RawMessage, name string) (*nodePool, error) {
	type counted struct {
		amounts
		Nodes *quantity `json:"nodes"`
	}
	o, err := decode[struct {
		Metadata struct {
			DeletionTimestamp *string `json:"deletionTimestamp"`
		} `json:"metadata"`
		Spec struct {
			Replicas *int64               `json:"replicas"`
			Limits   map[string]*quantity `json:"limits"`
		} `json:"spec"`
		Status struct {
			Resources  counted   `json:"resources"`
			Nodes      *quantity `json:"nodes"`
			Conditions []struct {
				Type   string                 `json:"type"`
				Status metav1.ConditionStatus `json:"status"`
			} `json:"conditions"`
		} `json:"status"`
	}](raw)
	if err != nil || tooMany(len(o.Status.Conditions)) {
		return nil, errShape
	}
	limits := o.Spec.Limits
	p := &nodePool{name: name, limits: amounts{limits["cpu"], limits["memory"]}, used: o.Status.Resources.amounts, nodesLimit: limits["nodes"], nodesCount: o.Status.Nodes,
		static: o.Spec.Replicas != nil, leaving: o.Metadata.DeletionTimestamp != nil}
	for name := range limits {
		p.others = p.others || !slices.Contains([]string{"cpu", "memory", "nodes"}, name)
	}
	if p.nodesCount == nil {
		p.nodesCount = o.Status.Resources.Nodes
	}
	for _, c := range o.Status.Conditions {
		if c.Type == "Ready" {
			p.ready = c.Status
		}
	}
	return p, nil
}

// offer is what one autoscaler may add: CPU and memory, and nodes, each less
// than zero without a bound. adds says that it can add a node, sure that what
// says so was read, and firm that no other limit may stop it before.
type offer struct {
	left             [2]int64
	nodes            int64
	adds, sure, firm bool
}

// room is what the pool's limits leave. Where what says so is missing, no
// room is counted.
func (p *nodePool) room() offer {
	switch {
	case p.static, p.leaving, p.ready == metav1.ConditionFalse:
		return offer{sure: true}
	case p.ready != metav1.ConditionTrue, p.nodesLimit != nil && p.nodesCount == nil:
		return offer{}
	case p.nodesLimit != nil && p.nodesCount.Cmp(p.nodesLimit.Quantity) >= 0:
		return offer{sure: true}
	}
	out := offer{nodes: -1, adds: true, sure: true, firm: !p.others}
	if p.nodesLimit != nil {
		out.nodes = max(units("", p.nodesLimit)-units("", p.nodesCount), 0)
	}
	for i, r := range resources {
		limit, used := p.limits.of(r), p.used.of(r)
		switch {
		case limit == nil, limit.CmpInt64([2]int64{coresUnbounded, bytesUnbounded}[i]) >= 0:
			out.left[i] = -1
			continue
		case used == nil:
			return offer{}
		}
		out.left[i] = max(units(r, limit)-units(r, used), 0)
		out.adds = out.adds && out.left[i] > 0
	}
	return out
}

// autoscaling is what may add nodes, as far as the cluster shows it.
type autoscaling struct {
	// read says that one was, adds that one can add a node, and unsure that
	// one may have room that nothing shows.
	read, adds, unsure bool
	// room is what they may add of CPU and memory together, and unbounded
	// says that some of it has no bound.
	room      [2]int64
	unbounded [2]bool
	// offers are what each that can add a node may add.
	offers []offer
	// from names them, places says how many nodes the cluster autoscaler
	// may add, in all then by node group.
	from   []string
	places []v1alpha1.PeakFact
	// pooled is how many nodes the NodePools with a limit on them may add,
	// and limited names those.
	pooled  int64
	limited []string
	// bounds are what stops them, and failed what was not read.
	bounds []stop
	failed []v1alpha1.PeakBlindSpot
}

// stop is what stops an autoscaler, for each resource: a field of an
// object, or a series without one.
type stop struct {
	target *v1alpha1.ObjectReference
	fields [3]string
}

// covers applies the rules of spec 19 §5.5 to a shortfall, in their order:
// whether node autoscaling may cover it, and whether that is unsure. What is
// covered here has yet to hold each pod.
func (a *autoscaling) covers(i int, short int64) (covered, unsure bool) {
	switch {
	case !a.read:
		return false, true
	case !a.adds:
		return false, a.unsure
	case i == ofPods, a.unbounded[i]:
		return true, true
	case short > a.room[i]:
		return false, a.unsure
	}
	return true, false
}

// holds says whether node autoscaling has the room that the pods without a
// place ask for, and whether it is unsure that each finds one there. It is
// sure when the nodes that may come, all of the size of one there is and
// empty, hold them all: a new node may be of another size, so too few of
// them, or too small, are no proof that they do not. It is unsure too when
// ctx ends before the search does.
func (a *autoscaling) holds(ctx context.Context, left []alike, lacking [3]bool, sizes [][3]int64) (covered, unsure bool) {
	asked := sum(left)
	for i := range resources {
		if !a.adds || !a.unbounded[i] && asked[i] > a.room[i] {
			return false, false
		}
	}
	return true, !slices.ContainsFunc(sizes, func(size [3]int64) bool {
		// A pod too large for an empty node finds a place on none of them.
		if slices.ContainsFunc(left, func(p alike) bool {
			return p.asks[ofCPU] > size[ofCPU] || p.asks[ofMemory] > size[ofMemory] || p.asks[ofPods] > size[ofPods]
		}) {
			return false
		}
		still := left
		for _, o := range a.offers {
			if len(still) == 0 {
				break
			}
			if ctx.Err() != nil {
				return false
			}
			if o.bounds(lacking) {
				still = o.hold(still, size)
			}
		}
		return len(still) == 0
	})
}

// bounds says whether the offer shows its bound on all that leaves a pod
// without a place, and on CPU or memory at least. None shows how many pods
// its nodes hold, and one that is not firm may be stopped before.
func (o offer) bounds(lacking [3]bool) bool {
	cpu, memory := o.left[ofCPU] >= 0, o.left[ofMemory] >= 0
	return o.firm && !lacking[ofPods] && (cpu || memory) && (cpu || !lacking[ofCPU]) && (memory || !lacking[ofMemory])
}

// hold puts pods on the empty nodes of a size that the offer may bring, and
// returns those without a place.
func (o offer) hold(pods []alike, size [3]int64) []alike {
	nodes := int64(maxComing)
	if o.nodes >= 0 {
		nodes = min(nodes, o.nodes)
	}
	for i, n := range o.left {
		// A limit counts whole nodes, whatever their pods ask for. It pays for
		// a machine's full capacity, and size is what one can allocate, which
		// is less: this may count too many nodes, by the share of a node that
		// is not allocatable. 20 GiB pay for five machines of 4 GiB, and
		// count for six where each has 3.3 allocatable.
		if n >= 0 && size[i] > 0 {
			nodes = min(nodes, n/size[i])
		}
	}
	return pack(pods, slices.Repeat([][3]int64{size}, int(nodes)))
}

// has is the room counted of a resource.
func (a *autoscaling) has(i int) int64 {
	if i == ofPods {
		return 0
	}
	return a.room[i]
}

// named adds the node groups' room to a finding's facts, or their number
// when they do not fit.
func (a *autoscaling) named(facts []v1alpha1.PeakFact) []v1alpha1.PeakFact {
	if len(a.limited) > 0 {
		facts = append(facts, v1alpha1.PeakFact{Name: nodeRoomFact, Value: written("", a.pooled), From: shorten(strings.Join(a.limited, ", ") + ": spec.limits.nodes")})
	}
	if len(facts)+len(a.places) <= maxFacts {
		return append(facts, a.places...)
	}
	return append(facts, a.places[0], count("nodeGroups", len(a.places)-1, string(QueryNodeAutoscaler)))
}

// change says what the nodes lack at a peak, the margin included, beyond
// what may be added, and what stops it when one thing alone does. Nil when
// nothing would say it.
func (a *autoscaling) change(rv *review, peak v1alpha1.PeakName, missing [3]int64) *v1alpha1.PeakChange {
	var parts []string
	first := -1
	for i, n := range missing {
		if n <= 0 {
			continue
		}
		if first < 0 {
			first = i
		}
		if i == ofMemory {
			n = whole(n)
		}
		parts = append(parts, written(nodeResources[i].r, n)+" "+[3]string{"cores", "bytes", "pods"}[i])
	}
	to := strings.Join(parts, ", ")
	if to == "" || len(to) > 63 {
		return nil
	}
	during := rv.window(peak)
	out := &v1alpha1.PeakChange{Kind: v1alpha1.ChangeAddNodeCapacity, To: to, Window: &during, Class: v1alpha1.ActionReversible}
	if len(a.bounds) == 1 {
		out.Target, out.Field = a.bounds[0].target, a.bounds[0].fields[first]
	}
	return out
}

// autoscaling reads what may add nodes: the cluster autoscaler's answer, and
// the NodePools where the one connector's opt-in lets them be read.
func (m *meters) autoscaling(ctx context.Context, rv *review, in Input, scaler *question) (*autoscaling, error) {
	a, checks := &autoscaling{}, nodeAnswers[len(nodeAnswers)-1].checks
	if scaler.why != "" {
		a.unsure = true
		a.failed = append(a.failed, v1alpha1.PeakBlindSpot{Reason: scaler.why, Ref: rv.metrics + ":" + string(scaler.id), Checks: checks})
	}
	a.cluster(scaler.values)
	if len(in.Clusters) != 1 || in.Clusters[0].NotReady || !in.Clusters[0].Endpoint.CoachNodePools {
		return a, nil
	}
	cl := &in.Clusters[0]
	b := &batch{cluster: cl, space: &space{connector: cl.Connector}, kind: mcp.CoachNodePool}
	list := &job{batch: b}
	r := &reader{caller: m.caller, left: maxPools * maxBytes / maxGets}
	if err := r.run(ctx, []*job{list}, false); err != nil {
		return nil, err
	}
	if len(list.names) > maxPools {
		list.why, list.names = v1alpha1.PeakBlindAnswerCut, nil
	}
	for _, name := range list.names {
		b.gets = append(b.gets, &job{batch: b, name: name})
	}
	if err := r.run(ctx, b.gets, false); err != nil {
		return nil, err
	}
	for _, j := range append([]*job{list}, b.gets...) {
		switch {
		case j.why == "" && j.name != "":
			if p, ok := j.object.(*nodePool); ok {
				a.pool(p)
			}
		case j.why != "" && j.why != reasonGone:
			ref := cl.Connector + ":" + b.kind[1]
			if j.name != "" {
				ref += "/" + j.name
			}
			a.unsure = true
			a.failed = append(a.failed, v1alpha1.PeakBlindSpot{Reason: j.why, Ref: ref, Checks: checks})
		}
	}
	return a, nil
}

// pool adds a NodePool.
func (a *autoscaling) pool(p *nodePool) {
	kind := mcp.CoachNodePool[1]
	o := p.room()
	a.read, a.unsure = true, a.unsure || !o.sure
	a.from = append(a.from, kind+"/"+p.name+": spec.limits")
	if !p.static && !p.leaving && p.ready == metav1.ConditionTrue && (p.nodesLimit != nil || p.limits != amounts{}) {
		group, _, _ := strings.Cut(mcp.CoachNodePool[0], "/")
		a.bounds = append(a.bounds, stop{&v1alpha1.ObjectReference{Group: group, Kind: kind, Name: p.name}, [3]string{fieldLimits, fieldLimits, fieldLimits}})
	}
	if p.nodesLimit != nil {
		a.limited = append(a.limited, kind+"/"+p.name)
		a.pooled = plus(a.pooled, max(o.nodes, 0))
	}
	a.leave(o)
}

// leave adds the room of one that can add a node.
func (a *autoscaling) leave(o offer) {
	if !o.adds {
		return
	}
	a.adds, a.offers = true, append(a.offers, o)
	for i, n := range o.left {
		if n < 0 {
			a.unbounded[i] = true
			continue
		}
		a.room[i] = plus(a.room[i], n)
	}
}

// cluster adds the cluster autoscaler, when it has series.
func (a *autoscaling) cluster(rows answer) {
	if len(rows) == 0 {
		return
	}
	of := func(name, state, direction string) (float64, bool) {
		v, there := rows[series{kind: casPrefix + name, container: state, resource: direction}]
		return v, there
	}
	places, room, sure := nodeRoom(rows, of)
	a.places = places
	adds, stopped := room > 0, false
	nodes := casPrefix + casNodes
	stops := stop{fields: [3]string{casPrefix + "cpu_limits_cores", casPrefix + "memory_limits_bytes", nodes}}
	if !adds {
		stops.fields = [3]string{nodes, nodes, nodes}
	}
	var left [2]int64
	for i, s := range [2]struct {
		limit, now string
		none       float64
	}{{"cpu_limits_cores", "cluster_cpu_current_cores", coresUnbounded}, {"memory_limits_bytes", "cluster_memory_current_bytes", bytesUnbounded}} {
		limit, bounded := of(s.limit, "", casMaximum)
		now, there := of(s.now, "", "")
		switch {
		case bounded && limit >= s.none:
			left[i] = -1
		case !bounded || !there:
			sure = false
		default:
			left[i] = max(amountOf(i, limit, false)-amountOf(i, now, true), 0)
			if left[i] == 0 && !stopped {
				// Whatever lacks, no node comes past this one.
				stopped = true
				stops.fields = [3]string{casPrefix + s.limit, casPrefix + s.limit, casPrefix + s.limit}
			}
		}
	}
	a.bounds = append(a.bounds, stops)
	a.from = append(a.from, string(QueryNodeAutoscaler))
	a.read = true
	// One at a limit of its own adds nothing, whatever else is missing.
	a.unsure = a.unsure || !sure && !stopped
	a.leave(offer{left: left, nodes: room, adds: adds && !stopped, firm: true})
}

// nodeRoom is how many nodes the cluster autoscaler may add, in all then in
// each node group that says its own. It is not sure when a series it needs
// is missing, and when the cluster's own count leaves none: the nodes
// outside the node groups are in that count, and not in the bound.
func nodeRoom(rows answer, of func(name, state, direction string) (float64, bool)) (places []v1alpha1.PeakFact, room int64, sure bool) {
	const group = casPrefix + "node_group_max_count"
	var most, nodes int64
	counted, grouped, from := false, false, string(QueryNodeAutoscaler)+": "
	sure = true
	for _, s := range rows.sorted() {
		n := amountOf(ofPods, rows[s], s.kind != group)
		switch s.kind {
		case casPrefix + "nodes_count":
			nodes, counted = plus(nodes, n), true
		case group:
			own := int64(0)
			if target, there := rows[series{kind: casPrefix + "node_group_target_count", name: s.name}]; there {
				own = max(n-amountOf(ofPods, target, true), 0)
			} else {
				sure = false
			}
			grouped, most, room = true, plus(most, n), plus(room, own)
			places = append(places, v1alpha1.PeakFact{Name: "nodeGroupRoom", Value: written("", own), From: shorten(from + "node_group " + s.name)})
		}
	}
	total, bounded := of(casNodes, "", "")
	bound := amountOf(ofPods, total, false)
	switch {
	case !grouped:
		from += casNodes + " less nodes_count; nodes outside the node groups may hold the places"
		if bounded && counted {
			room = max(bound-nodes, 0)
		}
		sure = room > 0
	case !bounded:
		from += "node_group_max_count less node_group_target_count"
		room, sure = 0, false
	case bound < most:
		from += casNodes + " less nodes_count, ready"
		ready, there := of("nodes_count", "ready", "")
		room, sure = min(room, max(bound-amountOf(ofPods, ready, true), 0)), sure && there
		if !there {
			room = 0
		}
	default:
		from += "node_group_max_count less node_group_target_count"
	}
	return slices.Insert(places, 0, v1alpha1.PeakFact{Name: nodeRoomFact, Value: written(corev1.ResourcePods, room), From: from}), room, sure
}
