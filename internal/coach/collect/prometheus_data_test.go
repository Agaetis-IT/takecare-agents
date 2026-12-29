// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build guardcorpus

package collect_test

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	labelNamespace = "namespace"
	labelResource  = "resource"
	labelAddress   = "internal_ip"
	replicaSetKind = "ReplicaSet"
	// jobName is a label's name, a workload's and a container's.
	jobName             = "job"
	appBox              = "app"
	apiSet              = "api-1"
	nodeA, nodeB, nodeC = "node-a", "node-b", "node-c"
)

// The window every case is read over: two hours, ending at windowEnd. The
// samples start an hour before it.
var (
	windowEnd   = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	windowStart = windowEnd.Add(-2 * time.Hour)
	dataStart   = windowStart.Add(-time.Hour)
)

// minute is an instant of the window, before it when negative.
func minute(n int) time.Time { return windowStart.Add(time.Duration(n) * time.Minute) }

// ksm is one instance of kube-state-metrics: its address is on every
// series it exposes, so that two of them expose two series for one fact.
type ksm struct {
	d        *tsdb
	instance string
	from, to time.Time
}

func (k ksm) series(name string, labels map[string]string, from, to time.Time, value func(time.Time) float64) {
	if from.Before(k.from) {
		from = k.from
	}
	if to.After(k.to) {
		to = k.to
	}
	all := maps.Clone(labels)
	all["instance"], all[jobName] = k.instance, "kube-state-metrics"
	k.d.series(name, all, from, to, value)
}

func step(at time.Time, before, after float64) func(time.Time) float64 {
	return func(t time.Time) float64 {
		if t.Before(at) {
			return before
		}
		return after
	}
}

// between is one value within [from, to), another out of it.
func between(from, to time.Time, in, out float64) func(time.Time) float64 {
	return func(t time.Time) float64 {
		if t.Before(from) || !t.Before(to) {
			return out
		}
		return in
	}
}

// pod is one pod of a workload, as kube-state-metrics and cAdvisor show it.
type pod struct {
	ns, name, ownerKind, owner string
	from, to                   time.Time
	containers                 []box
	// pending is how long it stays so, from its start.
	pending time.Duration
	// after is its phase once running; Running when empty.
	after string
	node  string
	// host: on its node's own network.
	host bool
	// overhead is what its runtime class adds, in cores; as many GiB.
	overhead float64
	// uid tells two pods of one name apart; the name when empty.
	uid string
	// kubelets are the jobs that scrape its kubelet, when more than one do.
	kubelets []string
}

// box is a container: its rate in cores, its working set, its share of
// throttled periods.
type box struct {
	name          string
	cores, memory func(time.Time) float64
	throttled     func(time.Time) float64
	cpu, limit    float64
	// ends are when and why it ended, and started again at once.
	ends []end
	// bytes is the memory it requests, 256 MiB when zero. init: it is an init
	// container, and sidecar one that always restarts.
	bytes         float64
	init, sidecar bool
	// noUse: cAdvisor shows nothing of it. noCount: kube-state-metrics does
	// not say how often it restarted.
	noUse, noCount bool
}

// end is why a container ended; without a reason, no series says it.
type end struct {
	at     time.Time
	reason string
}

// oom and crash are the ends at each minute of the window.
func oom(minutes ...int) []end   { return ends("OOMKilled", minutes) }
func crash(minutes ...int) []end { return ends("Error", minutes) }

func ends(reason string, minutes []int) []end {
	out := make([]end, 0, len(minutes))
	for _, m := range minutes {
		out = append(out, end{minute(m), reason})
	}
	return out
}

func (p pod) write(d *tsdb, states ...ksm) {
	id := map[string]string{labelNamespace: p.ns, "pod": p.name}
	uid := cmp.Or(p.uid, p.name)
	with := func(more ...string) map[string]string {
		all := maps.Clone(id)
		for i := 0; i < len(more); i += 2 {
			all[more[i]] = more[i+1]
		}
		return all
	}
	started := p.from.Add(p.pending)
	running := p.after
	if running == "" {
		running = "Running"
	}
	for _, k := range states {
		k.series("kube_pod_owner", with("owner_kind", p.ownerKind, "owner_name", p.owner, "owner_is_controller", "true", "uid", uid), p.from, p.to, constant(1))
		k.series("kube_pod_info", with(labelNode, p.node, "host_network", strconv.FormatBool(p.host), "pod_ip", "10.1.0.1", "created_by_name", p.owner, "uid", uid), p.from, p.to, constant(1))
		for _, phase := range []string{"Pending", "Running", "Succeeded", "Failed", "Unknown"} {
			before, after := 0.0, 0.0
			if phase == "Pending" {
				before = 1
			}
			if phase == running {
				after = 1
			}
			k.series("kube_pod_status_phase", with("phase", phase, "uid", uid), p.from, p.to, step(started, before, after))
		}
		if p.overhead > 0 {
			k.series("kube_pod_overhead_cpu_cores", with("uid", uid), p.from, p.to, constant(p.overhead))
			k.series("kube_pod_overhead_memory_bytes", with("uid", uid), p.from, p.to, constant(p.overhead*(1<<30)))
		}
		for _, c := range p.containers {
			of := func(more ...string) map[string]string {
				return with(append(more, "container", c.name, "uid", uid)...)
			}
			node := p.node
			requests := "kube_pod_container_resource_requests"
			if c.init || c.sidecar {
				requests = "kube_pod_init_container_resource_requests"
				policy := ""
				if c.sidecar {
					policy = "Always"
				}
				k.series("kube_pod_init_container_info", of("restart_policy", policy, "image", "registry/app:1"), p.from, p.to, constant(1))
			}
			if c.cpu > 0 {
				k.series(requests, of(labelResource, "cpu", "unit", "core", labelNode, node), p.from, p.to, constant(c.cpu))
				k.series(requests, of(labelResource, "memory", "unit", "byte", labelNode, node), p.from, p.to, constant(cmp.Or(c.bytes, 256<<20)))
			}
			if c.limit > 0 {
				k.series("kube_pod_container_resource_limits", of(labelResource, "cpu", "unit", "core", labelNode, node), p.from, p.to, constant(c.limit))
				k.series("kube_pod_container_resource_limits", of(labelResource, "memory", "unit", "byte", labelNode, node), p.from, p.to, constant(512<<20))
			}
			// The last end's reason alone is shown, one series for as long as
			// it stays the same.
			for i := 0; i < len(c.ends); {
				next, until := i+1, p.to
				for next < len(c.ends) && c.ends[next].reason == c.ends[i].reason {
					next++
				}
				if next < len(c.ends) {
					until = c.ends[next].at.Add(-scrape)
				}
				if c.ends[i].reason != "" {
					k.series("kube_pod_container_status_last_terminated_reason", of("reason", c.ends[i].reason), c.ends[i].at, until, constant(1))
				}
				i = next
			}
			if c.noCount {
				continue
			}
			k.series("kube_pod_container_status_restarts_total", of(), p.from, p.to, func(t time.Time) float64 {
				return float64(len(slices.DeleteFunc(slices.Clone(c.ends), func(e end) bool { return e.at.After(t) })))
			})
		}
	}
	kubelets := p.kubelets
	if len(kubelets) == 0 {
		kubelets = []string{"kubelet"}
	}
	for _, kubelet := range kubelets {
		shown := func(more ...string) map[string]string { return with(append(more, jobName, kubelet)...) }
		for _, c := range p.containers {
			if !c.noUse {
				c.write(d, "/"+uid, shown, started, p.to)
			}
		}
		// What cAdvisor shows of the pod itself and of its pause container.
		d.series("container_cpu_usage_seconds_total", shown("container", "", "id", "/"+uid, "image", ""), started, p.to, counter(started, constant(9)))
		d.series("container_memory_working_set_bytes", shown("container", "", "id", "/"+uid, "image", ""), started, p.to, constant(9<<30))
	}
}

func (c box) write(d *tsdb, cgroup string, with func(...string) map[string]string, from, to time.Time) {
	// A restarted container is another cgroup: other series, from zero.
	start := from
	for i := range len(c.ends) + 1 {
		until := to
		if i < len(c.ends) {
			until = c.ends[i].at.Add(-scrape)
		}
		labels := with("container", c.name, "id", fmt.Sprintf("%s/%s/%d", cgroup, c.name, i), "image", "registry/app:1", "name", fmt.Sprintf("%s-%d", c.name, i))
		d.series("container_cpu_usage_seconds_total", labels, start, until, counter(start, c.cores))
		d.series("container_memory_working_set_bytes", labels, start, until, c.memory)
		if c.throttled != nil {
			d.series("container_cpu_cfs_periods_total", labels, start, until, counter(start, constant(10)))
			d.series("container_cpu_cfs_throttled_periods_total", labels, start, until, counter(start, func(t time.Time) float64 { return 10 * c.throttled(t) }))
		}
		start = until.Add(scrape)
	}
}

// counter adds up a rate, minute by minute, from zero.
func counter(from time.Time, rate func(time.Time) float64) func(time.Time) float64 {
	return func(t time.Time) float64 {
		sum := 0.0
		for at := from; at.Before(t); at = at.Add(scrape) {
			sum += rate(at) * scrape.Seconds()
		}
		return math.Round(sum*1000) / 1000
	}
}

func (k ksm) replicaSet(ns, name, deployment string, from, to time.Time) {
	k.series("kube_replicaset_owner", map[string]string{labelNamespace: ns, "replicaset": name, "owner_kind": "Deployment", "owner_name": deployment, "owner_is_controller": "true"}, from, to, constant(1))
}

func (k ksm) autoscaler(ns, name string, most float64, current func(time.Time) float64) {
	labels := map[string]string{labelNamespace: ns, "horizontalpodautoscaler": name}
	k.series("kube_horizontalpodautoscaler_spec_max_replicas", labels, dataStart, windowEnd, constant(most))
	k.series("kube_horizontalpodautoscaler_status_current_replicas", labels, dataStart, windowEnd, current)
}

func (k ksm) quota(ns, resource string, hard float64, used func(time.Time) float64) {
	labels := func(kind string) map[string]string {
		return map[string]string{labelNamespace: ns, "resourcequota": "team", labelResource: resource, "type": kind}
	}
	k.series("kube_resourcequota", labels("hard"), dataStart, windowEnd, constant(hard))
	k.series("kube_resourcequota", labels("used"), dataStart, windowEnd, used)
}

// oneDeployment is a Deployment api of one pod in ns, for all the data.
func oneDeployment(d *tsdb, ns string, ends []end, states ...ksm) {
	for _, k := range states {
		k.replicaSet(ns, apiSet, "api", dataStart, windowEnd)
	}
	pod{ns: ns, name: "api-1-x", ownerKind: replicaSetKind, owner: apiSet, from: dataStart, to: windowEnd, node: nodeA,
		containers: []box{{name: appBox, cores: constant(0.5), memory: constant(100 << 20), cpu: 0.25, limit: 1, throttled: constant(0), ends: ends}}}.write(d, states...)
}

// The namespaces of the cases: shop holds the workloads, the others one
// fault of the series each.
const (
	nsTwin  = "twin"  // two kube-state-metrics for three minutes, as in its own rollout
	nsPair  = "pair"  // two for the whole window
	nsHeir  = "heir"  // one after the other, and a minute with none
	nsMany  = "many"  // more series than the limit
	nsLong  = "long"  // more text than the add-on gives
	nsKills = "kills" // containers that ended, and why

	nsMesh   = "mesh"   // a pod with a sidecar, an init container and an overhead
	nsGhosts = "ghosts" // pods on nodes that do not exist
	nsTwice  = "twice"  // a kubelet two jobs scrape
	nsEmpty  = "empty"  // nothing
	nsLate   = "late"   // samples in the last half hour only
)

func dataset() *tsdb {
	d := &tsdb{at: map[int64][]sample{}}
	one := ksm{d, "10.0.0.1:8080", dataStart, windowEnd}

	// web: two pods at 0.5 core, replaced at minute 55 to 60 by two at 0.8.
	one.replicaSet(shop, "web-1", "web", dataStart, windowEnd)
	one.replicaSet(shop, "web-2", "web", minute(55), windowEnd)
	for i := range 2 {
		app := box{name: appBox, cores: constant(0.5), memory: constant(200 << 20), cpu: 0.5, limit: 1, throttled: constant(0)}
		pod{ns: shop, name: fmt.Sprintf("web-1-%d", i), ownerKind: replicaSetKind, owner: "web-1", from: dataStart, to: minute(60), containers: []box{app}, node: nodeA}.write(d, one)
		app.cores, app.memory, app.cpu = constant(0.8), constant(300<<20), 0.75
		pod{ns: shop, name: fmt.Sprintf("web-2-%d", i), ownerKind: replicaSetKind, owner: "web-2", from: minute(55), to: windowEnd, containers: []box{app}, node: nodeB}.write(d, one)
	}
	// api: one pod of two containers; app is killed for its memory at 30.
	one.replicaSet(shop, apiSet, "api", dataStart, windowEnd)
	pod{ns: shop, name: "api-1-0", ownerKind: replicaSetKind, owner: apiSet, from: dataStart, to: windowEnd, node: nodeA, containers: []box{
		{name: appBox, cores: constant(0.4), memory: step(minute(30), 400<<20, 100<<20), cpu: 0.25, limit: 0.5, throttled: constant(0), ends: oom(30)},
		{name: "proxy", cores: constant(0.1), memory: constant(50 << 20), cpu: 0.1},
	}}.write(d, one)
	// db: throttled on 40 % of its periods for ten minutes. Its second pod
	// waits seven minutes for a node, its third four.
	for i, waits := range []time.Duration{0, 7 * time.Minute, 4 * time.Minute} {
		from := dataStart
		if waits > 0 {
			from = minute(80)
		}
		pod{ns: shop, name: fmt.Sprintf("db-%d", i), ownerKind: statefulSetKind, owner: "db", from: from, to: windowEnd, pending: waits, node: nodeB, containers: []box{
			{name: "db", cores: constant(0.2), memory: constant(1 << 30), cpu: 1, limit: 2, throttled: between(minute(40), minute(50), 0.4, 0.05)},
		}}.write(d, one)
	}
	// blank: running, and cAdvisor shows nothing of it.
	one.replicaSet(shop, "blank-1", "blank", dataStart, windowEnd)
	pod{ns: shop, name: "blank-1-0", ownerKind: replicaSetKind, owner: "blank-1", from: dataStart, to: windowEnd, node: nodeA, containers: []box{{name: appBox, cpu: 0.1, noUse: true}}}.write(d, one)
	// A finished Job's pod: no workload, and nothing on its node.
	pod{ns: shop, name: "job-0", ownerKind: "Job", owner: jobName, from: dataStart, to: windowEnd, after: "Succeeded", node: nodeA, containers: []box{{name: jobName, cpu: 3, noUse: true}}}.write(d, one)

	one.autoscaler(shop, "web", 4, between(minute(56), minute(63), 4, 2))
	one.quota(shop, "requests.cpu", 4, between(minute(56), minute(58), 3.8, 2))
	one.quota(shop, "pods", 0, constant(0))
	one.quota(shop, "limits.cpu", 0, constant(1))

	first, second := ksm{d, "10.0.0.2:8080", dataStart, minute(62)}, ksm{d, "10.0.0.3:8080", minute(60), windowEnd}
	before, after := ksm{d, "10.0.0.6:8080", dataStart, minute(59)}, ksm{d, "10.0.0.7:8080", minute(61), windowEnd}
	// The same objects, whatever shows them: api, killed for its memory at
	// minute 60, and at the maximum of its autoscaler and near its quota from
	// 56 to 63, while a pod of db waits.
	for ns, states := range map[string][]ksm{
		nsTwin: {first, second},
		nsPair: {{d, "10.0.0.4:8080", dataStart, windowEnd}, {d, "10.0.0.5:8080", dataStart, windowEnd}},
		nsHeir: {before, after},
	} {
		oneDeployment(d, ns, oom(60), states...)
		pod{ns: ns, name: "db-0", ownerKind: statefulSetKind, owner: "db", from: minute(56), to: windowEnd, pending: 8 * time.Minute}.write(d, states...)
		for _, k := range states {
			k.autoscaler(ns, "api", 3, between(minute(56), minute(64), 3, 1))
			k.quota(ns, "pods", 10, between(minute(56), minute(64), 9, 2))
		}
	}

	// Each Deployment ends its one container otherwise.
	for name, ends := range map[string][]end{
		"older":  append(oom(-30), crash(40)...), // for its memory before the window, for another reason in it
		"before": oom(-30),                       // before the window only
		"start":  oom(0),                         // as the window opens: the window before it holds this one
		"first":  oom(1),                         // at the first minute
		"last":   oom(120),                       // at the last one
		"again":  oom(-30, 40),                   // before and in it
		"mixed":  append(oom(40), crash(41)...),  // then for another reason, a step later
		"wrong":  crash(40, 50),                  // for another reason only
		"untold": ends("", []int{40}),            // for a reason no series tells
		"told":   append(ends("", []int{40}), oom(50)...),
		"mute":   oom(40), // and no series counts its restarts
	} {
		one.replicaSet(nsKills, name+"-1", name, dataStart, windowEnd)
		pod{ns: nsKills, name: name + "-1-x", ownerKind: replicaSetKind, owner: name + "-1", from: dataStart, to: windowEnd,
			containers: []box{{name: appBox, ends: ends, noUse: true, noCount: name == "mute"}}}.write(d, one)
	}
	// A pod of a StatefulSet that failed often, then the next of its name.
	db := pod{ns: nsKills, name: "db-0", uid: "old", ownerKind: statefulSetKind, owner: "db", from: dataStart, to: minute(49), containers: []box{{name: "db", ends: crash(10, 20, 30), noUse: true}}}
	db.write(d, one)
	db.uid, db.from, db.to, db.containers = "new", minute(50), windowEnd, []box{{name: "db", ends: oom(52), noUse: true}}
	db.write(d, one)
	// The same name again, seen by two instances for five minutes: the one
	// that lags still shows the pod killed for its memory before the window,
	// the other one the next, which restarts for another reason.
	lags := ksm{d, "10.0.0.11:8080", dataStart, minute(55)}
	swap := pod{ns: nsKills, name: "swap-0", uid: "swapped", ownerKind: statefulSetKind, owner: "swap", from: dataStart, to: minute(55), containers: []box{{name: "db", ends: oom(-30), noUse: true}}}
	swap.write(d, lags)
	swap.uid, swap.from, swap.to, swap.containers = "swapping", minute(50), windowEnd, []box{{name: "db", ends: crash(52), noUse: true}}
	swap.write(d, one)

	// Two instances again: one pod of a node's network, and a pod that ended
	// on node-a, which one of them still shows beside the next of its name.
	pair := []ksm{{d, "10.0.0.4:8080", dataStart, windowEnd}, {d, "10.0.0.5:8080", dataStart, windowEnd}}
	pod{ns: nsPair, name: "agent-0", ownerKind: "DaemonSet", owner: "agent", from: dataStart, to: windowEnd, node: nodeA, host: true}.write(d, pair...)
	moved := pod{ns: nsPair, name: "moved-0", uid: "ended", ownerKind: "Job", owner: "moved", from: dataStart, to: windowEnd, after: "Failed", node: nodeA}
	moved.write(d, pair[0])
	moved.uid, moved.after, moved.node = "next", "", nodeB
	moved.write(d, pair[1])

	one.replicaSet(nsTwice, apiSet, "api", dataStart, windowEnd)
	pod{ns: nsTwice, name: "api-1-x", ownerKind: replicaSetKind, owner: apiSet, from: dataStart, to: windowEnd, kubelets: []string{"kubelet", "cadvisor"},
		containers: []box{{name: appBox, cores: constant(0.5), memory: constant(100 << 20), throttled: constant(0.2)}}}.write(d, one)
	late := ksm{d, "10.0.0.8:8080", minute(90), windowEnd}
	oneDeployment(d, nsLate, nil, late)

	for ns, n := range map[string]int{nsMany: 600, nsLong: 450} {
		name := "c%03d"
		if ns == nsLong {
			name = "a-container-whose-name-is-as-long-as-one-may-well-be-in-use-%03d"
		}
		one.replicaSet(ns, apiSet, "api", minute(110), windowEnd)
		boxes := make([]box, n)
		for i := range boxes {
			boxes[i] = box{name: fmt.Sprintf(name, i), cores: constant(0.01), memory: constant(float64(1<<20 + i)), cpu: 0.01}
		}
		pod{ns: ns, name: "api-1-0", ownerKind: replicaSetKind, owner: apiSet, from: minute(110), to: windowEnd, node: nodeA, containers: boxes}.write(d, one)
	}

	for node, cores := range map[string]float64{nodeA: 4, nodeB: 8} {
		for resource, v := range map[string]float64{"cpu": cores, "memory": 16 << 30, "pods": 110} {
			one.series("kube_node_status_allocatable", map[string]string{labelNode: node, labelResource: resource}, dataStart, windowEnd, constant(v))
		}
	}
	// Two instances of kube-state-metrics show one node.
	for _, k := range []ksm{one, {d, "10.0.0.9:8080", dataStart, windowEnd}} {
		k.series("kube_node_status_allocatable", map[string]string{labelNode: nodeC, labelResource: "cpu"}, dataStart, windowEnd, constant(4))
		k.series("kube_node_info", map[string]string{labelNode: nodeC, labelRange: "fd00:0:0:1::/64", labelAddress: "10.2.0.3"}, dataStart, windowEnd, constant(1))
	}
	// Two instances show a pod of node-b that has a sidecar, an init container
	// that ends, and an overhead. One of them has not seen its node yet.
	mesh := pod{ns: nsMesh, name: "mesh-0", ownerKind: "DaemonSet", owner: "mesh", from: dataStart, to: windowEnd, overhead: 0.25, containers: []box{
		{name: appBox, cpu: 0.5, noUse: true}, {name: "proxy", cpu: 0.3, noUse: true, sidecar: true}, {name: "setup", cpu: 3, noUse: true, init: true}}}
	mesh.write(d, pair[0])
	mesh.node = nodeB
	mesh.write(d, pair[1])
	// Anyone may write a pod that names a node: these 500 name none there is,
	// and one of them asks for more than a node ever has.
	for i := range 500 {
		pod{ns: nsGhosts, name: fmt.Sprintf("ghost-%03d", i), from: minute(119), to: windowEnd, pending: time.Hour, node: fmt.Sprintf("ghost-%03d", i),
			containers: []box{{name: appBox, cpu: 0.001, bytes: map[int]float64{0: 2e15}[i], noUse: true}}}.write(d, one)
	}

	// node-a has a taint that keeps nothing off, node-b one that does, as two
	// instances show, node-c is cordoned, and node-d is not ready.
	for node, taints := range map[string][]string{nodeA: {"PreferNoSchedule"}, nodeB: {"NoSchedule", "PreferNoSchedule"}, nodeC: nil, "node-d": {"NoExecute"}} {
		for _, k := range pair {
			k.series("kube_node_spec_unschedulable", map[string]string{labelNode: node}, dataStart, windowEnd, constant(map[string]float64{nodeC: 1}[node]))
			for _, effect := range taints {
				k.series("kube_node_spec_taint", map[string]string{labelNode: node, "key": "team", "value": "gpu", "effect": effect}, dataStart, windowEnd, constant(1))
			}
		}
	}
	// node-b has no pod range: its pods' addresses are the cloud's.
	one.series("kube_node_info", map[string]string{labelNode: nodeA, labelRange: "10.42.0.0/24", labelAddress: "10.2.0.1"}, dataStart, windowEnd, constant(1))
	one.series("kube_node_info", map[string]string{labelNode: nodeB, labelRange: "", labelAddress: "10.2.0.2"}, dataStart, windowEnd, constant(1))

	// The cluster autoscaler, scraped twice, with a series that is not read.
	for _, scraper := range []string{"autoscaler", "pods"} {
		for name, rows := range map[string]map[string]float64{
			"cpu_limits_cores":             {"direction=minimum": 0, "direction=maximum": 320000},
			"cluster_cpu_current_cores":    {"": 16},
			"memory_limits_bytes":          {"direction=minimum": 0, "direction=maximum": 6.4e15},
			"cluster_memory_current_bytes": {"": 48 << 30},
			"max_nodes_count":              {"": 10},
			"nodes_count":                  {"state=ready": 3, "state=unready": 0},
			"node_group_max_count":         {"node_group=pool-1": 10},
			"node_group_target_count":      {"node_group=pool-1": 3},
			"unschedulable_pods_count":     {"type=unschedulable": 7},
		} {
			for label, v := range rows {
				labels := map[string]string{jobName: scraper, labelNamespace: "kube-system", "pod": "cluster-autoscaler-0"}
				if key, value, ok := strings.Cut(label, "="); ok {
					labels[key] = value
				}
				d.series("cluster_autoscaler_"+name, labels, dataStart, windowEnd, constant(v))
			}
		}
	}
	return d
}
