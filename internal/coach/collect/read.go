// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

const (
	toolList = "resources_list"
	toolGet  = "resources_get"
	// callTimeout bounds one call: past it, its answer counts as cut.
	callTimeout = 30 * time.Second
	// maxGets bounds the objects one review gets one by one, all
	// connectors together.
	maxGets = 2000
	// maxBytes bounds the answers one review reads, and so what it keeps
	// of them: 32 KiB for each of maxGets objects, several times a usual
	// workload's, in an operator limited to 512 MiB by default. What one
	// answer may weigh is the client's to bound.
	maxBytes = 64 << 20
	// readConcurrency is how many calls run at once.
	readConcurrency = 8
	// readWave is how many calls are charged to maxBytes together, in
	// their own order: the same answers are cut at the same place.
	readWave = 8 * readConcurrency
	// maxTogether is the most one of the calls that run at once may read,
	// 2 MiB for them all. A larger answer is asked for again, alone.
	maxTogether = 256 << 10
)

// reasonGone is an object deleted between its list and its get: it no
// longer exists, which is no blind spot. Never in a result.
const reasonGone v1alpha1.PeakBlindSpotReason = "gone"

// space is what was read of one namespace, each list sorted by name.
type space struct {
	connector string
	name      string
	workloads []*workload
	hpas      []*autoscaler
	quotas    []*quota
	ranges    []*limitRange
	budgets   []*budget
	vpas      []*vpa
	// partial are the kinds not fully read: "there is none" cannot be said
	// of them.
	partial map[[2]string]bool
	// hpaUnread says that an autoscaler of the list was not read, and not
	// the whole kind: a workload without one may be the one it scales.
	hpaUnread bool
	// filled are the requests a LimitRange gives a container without one,
	// and bounded the limits: the smallest of several. split are those of
	// several that differ, whose one Kubernetes does not say. Set by link.
	// givers are the fields these come from.
	filled, bounded map[corev1.ResourceName]*quantity
	split           map[filling]bool
	givers          map[filling]string
	// bars are what the LimitRanges together hold a container or a pod to.
	// Set by link, which drops the ranges: no check goes through them.
	bars map[barred]bar
	// held are the amounts a quota of the namespace bounds. Set by link.
	held map[filling]bool
	// unread are the workloads named by their list and not read.
	// vpasUnread says that a VPA may act on the namespace and was not read.
	unread     []v1alpha1.WorkloadRef
	vpasUnread bool
	// selected says that disruption matched each workload with the budgets,
	// and needs are the projected pods it counts at each peak.
	selected bool
	needs    map[v1alpha1.PeakName]map[*workload]need
}

// link gives each workload what scales it and what acts on it, so that no
// check goes through the whole namespace for each workload.
func (s *space) link() {
	byRef := make(map[v1alpha1.WorkloadRef]*workload, len(s.workloads))
	for _, w := range s.workloads {
		byRef[w.ref] = w
	}
	for _, h := range s.hpas {
		if h.target != nil && byRef[*h.target] != nil {
			w := byRef[*h.target]
			w.hpas = append(w.hpas, h)
		}
		if h.named != nil && byRef[*h.named] != nil {
			byRef[*h.named].unsure = true
		}
	}
	for _, v := range s.vpas {
		if v.target != nil && v.mode != vpaOff && byRef[*v.target] != nil {
			w := byRef[*v.target]
			w.vpas = append(w.vpas, v)
		}
	}
	s.reduce()
}

// filling is an amount of a container: its limit, or its request.
type filling struct {
	r     corev1.ResourceName
	limit bool
}

// barred is what a type of item bounds: a container's resource, or a pod's.
type barred struct {
	in corev1.LimitType
	r  corev1.ResourceName
}

// given is an amount of a LimitRange's item, and its field.
type given struct {
	field string
	q     *quantity
}

// bar is what the items of one type hold a resource to: their lowest
// maximum, the first one by name of the range that has it, the lowest one
// that is not zero, since the VPA takes zero as none, and their highest
// minimum.
type bar struct {
	most, cap, least *quantity
	in, capIn        string
}

// reduce keeps of the LimitRanges what the checks need, and of the quotas
// which amounts they bound, once: what a check costs then depends neither on
// how many ranges there are nor on the peaks.
func (s *space) reduce() {
	s.filled, s.bounded = map[corev1.ResourceName]*quantity{}, map[corev1.ResourceName]*quantity{}
	s.split, s.givers, s.bars = map[filling]bool{}, map[filling]string{}, map[barred]bar{}
	// fill keeps the first of the item's fields that is set.
	fill := func(into map[corev1.ResourceName]*quantity, r corev1.ResourceName, limit bool, in string, fields ...given) {
		i := slices.IndexFunc(fields, func(g given) bool { return g.q != nil })
		if i < 0 {
			return
		}
		had, q := into[r], fields[i].q
		if had == nil || q.Cmp(had.Quantity) < 0 {
			into[r] = q
			s.givers[filling{r, limit}] = shorten(kindLimitRange[1] + "/" + in + ": spec.limits[Container]." + fields[i].field + "." + string(r))
		}
		if had != nil && q.Cmp(had.Quantity) != 0 {
			s.split[filling{r, limit}] = true
		}
	}
	for _, l := range s.ranges {
		for _, i := range l.items {
			for _, r := range resources {
				if i.Type == corev1.LimitTypeContainer {
					// The API server derives a default limit from the maximum,
					// and a default request from that limit, else from the
					// minimum (defaults.go, SetDefaults_LimitRangeItem).
					limit, most := given{"default", i.Default.of(r)}, given{"max", i.Max.of(r)}
					fill(s.bounded, r, true, l.name, limit, most)
					fill(s.filled, r, false, l.name, given{"defaultRequest", i.DefaultRequest.of(r)}, limit, most, given{"min", i.Min.of(r)})
				}
				k := barred{i.Type, r}
				b := s.bars[k]
				if q := i.Max.of(r); q != nil {
					if b.most == nil || q.Cmp(b.most.Quantity) < 0 {
						b.most, b.in = q, l.name
					}
					if !q.IsZero() && (b.cap == nil || q.Cmp(b.cap.Quantity) < 0) {
						b.cap, b.capIn = q, l.name
					}
				}
				if q := i.Min.of(r); q != nil && (b.least == nil || q.Cmp(b.least.Quantity) > 0) {
					b.least = q
				}
				s.bars[k] = b
			}
		}
	}
	s.ranges = nil
	s.held = map[filling]bool{}
	for _, q := range s.quotas {
		for _, a := range counted {
			if a.r != "" && q.hard[string(a.name)] != nil {
				s.held[filling{a.r, a.limits}] = true
			}
		}
	}
}

func (s *space) keep(o any) {
	switch o := o.(type) {
	case *workload:
		s.workloads = append(s.workloads, o)
	case *autoscaler:
		s.hpas = append(s.hpas, o)
	case *quota:
		s.quotas = append(s.quotas, o)
	case *limitRange:
		s.ranges = append(s.ranges, o)
	case *budget:
		s.budgets = append(s.budgets, o)
	case *vpa:
		s.vpas = append(s.vpas, o)
	}
}

// batch is one kind of one namespace: its list, then a get per name. why
// is how the list failed, empty when it was read.
type batch struct {
	cluster *Cluster
	space   *space
	kind    [2]string
	why     v1alpha1.PeakBlindSpotReason
	names   []string
	gets    []*job
	// bounded is the review's.
	bounded bool
}

// job is one call of a batch: its list when it has no name, else the get
// of that object. why is how it failed, empty when it was read.
type job struct {
	batch  *batch
	name   string
	size   int
	why    v1alpha1.PeakBlindSpotReason
	names  []string
	object any
	// alone is a call that must not run beside another: its answer is
	// large, or nothing says how large it is.
	alone bool
}

// read reads these kinds of the scope through its clusters, and declares in rv what it
// could not. A namespace is read by the first connector that has it: a
// workload's reference names no cluster, so the same namespace on another
// one is ConnectorNotReady there. An error only when ctx ended, and for a
// bounded review only when it was canceled: past its deadline, each call left
// is cut.
func read(ctx context.Context, caller Caller, in Input, kinds [][2]string, rv *review) ([]*space, error) {
	var spaces []*space
	var batches []*batch
	var lists []*job
	// The cluster each namespace is left to.
	taken := map[string]*Cluster{}
	for i := range in.Clusters {
		cl := &in.Clusters[i]
		for _, ns := range cl.Namespaces {
			if !slices.Contains(in.Spec.Scope.Namespaces, v1alpha1.Namespace(ns)) {
				continue
			}
			by := taken[ns]
			if by == cl {
				continue
			}
			if by == nil {
				taken[ns] = cl
			}
			if cl.NotReady || by != nil {
				rv.unlisted = true
				rv.blind(v1alpha1.PeakBlindConnectorNotReady, cl.Connector+":"+ns, objectChecks)
				continue
			}
			s := &space{connector: cl.Connector, name: ns, partial: map[[2]string]bool{}}
			spaces = append(spaces, s)
			for _, kind := range kinds {
				b := &batch{cluster: cl, space: s, kind: kind, bounded: rv.bounded}
				batches, lists = append(batches, b), append(lists, &job{batch: b})
			}
		}
	}
	for _, ns := range in.Spec.Scope.Namespaces {
		if taken[string(ns)] == nil {
			rv.unlisted = true
			rv.blind(v1alpha1.PeakBlindConnectorNotReady, string(ns), objectChecks)
		}
	}
	r := &reader{caller: caller, left: maxBytes}
	// The gets are still to come: what a namespace's lists leave of its part
	// is not another's yet.
	if err := r.run(ctx, lists, false); err != nil {
		return nil, err
	}
	for _, j := range lists {
		j.batch.why, j.batch.names = j.why, j.names
	}
	budgetGets(batches, maxGets)
	var gets []*job
	for _, b := range batches {
		for _, name := range b.names {
			b.gets = append(b.gets, &job{batch: b, name: name})
		}
		gets = append(gets, b.gets...)
	}
	if err := r.run(ctx, gets, true); err != nil {
		return nil, err
	}
	for _, b := range batches {
		b.settle(rv)
	}
	for _, s := range spaces {
		s.link()
	}
	return spaces, nil
}

// budgetGets cuts each batch whose objects would pass the bound: nothing
// of it is read, so that a part is never taken for the whole. Namespaces
// share the bound: each may use an equal part, and what the smaller ones
// leave goes to the larger ones.
func budgetGets(batches []*batch, limit int) {
	needs := map[*space]int{}
	var spaces []*space
	for _, b := range batches {
		if _, known := needs[b.space]; !known {
			spaces = append(spaces, b.space)
		}
		needs[b.space] += len(b.names)
	}
	slices.SortStableFunc(spaces, func(a, b *space) int { return needs[a] - needs[b] })
	for i, s := range spaces {
		part := limit / (len(spaces) - i)
		for _, b := range batches {
			if b.space != s {
				continue
			}
			if len(b.names) > part {
				b.why, b.names = v1alpha1.PeakBlindAnswerCut, nil
			}
			part -= len(b.names)
			limit -= len(b.names)
		}
	}
}

// reader runs a review's calls. left is how many bytes of answers it may
// still keep, and used how many each namespace took.
type reader struct {
	caller Caller
	left   int
	used   map[*space]int
}

// run runs the calls within the byte budget, which the namespaces share as
// they do the objects (budgetGets): each may use an equal part, and with
// share, what those that are done leave goes to the others, call by call in
// their order. What does not fit is cut.
func (r *reader) run(ctx context.Context, jobs []*job, share bool) error {
	if r.used == nil {
		r.used = map[*space]int{}
	}
	for n := len(spacesOf(jobs)); n > 0; {
		part := r.left
		for s := range spacesOf(jobs) {
			part += r.used[s]
		}
		over, err := r.round(ctx, jobs, part/n)
		if err != nil {
			return err
		}
		left := len(spacesOf(over))
		if share && n > 1 && left == n {
			// None is done: each had its part, and the rest goes in order.
			if over, err = r.round(ctx, over, math.MaxInt); err != nil {
				return err
			}
		}
		if !share || left == n {
			for _, j := range over {
				j.why = v1alpha1.PeakBlindAnswerCut
			}
			return nil
		}
		jobs, n = over, left
	}
	return nil
}

func spacesOf(jobs []*job) map[*space]bool {
	out := map[*space]bool{}
	for _, j := range jobs {
		out[j.batch.space] = true
	}
	return out
}

// round runs the calls, some at once, and those with a large answer one at a
// time, each charged before the next. It returns those of each namespace from
// the first that would take it past its part: not called, or dropped when it
// was. Only the operator's own client says how much a call reads: through any
// other caller, each is alone.
func (r *reader) round(ctx context.Context, jobs []*job, part int) ([]*job, error) {
	_, measured := r.caller.(*mcp.Client)
	full := map[*space]bool{}
	var over []*job
	for wave := range slices.Chunk(jobs, readWave) {
		g, gctx := errgroup.WithContext(ctx)
		g.SetLimit(readConcurrency)
		for _, j := range wave {
			if j.alone = !measured; measured && !full[j.batch.space] {
				g.Go(func() error { return j.do(gctx, r.caller, maxTogether) })
			}
		}
		if err := g.Wait(); err != nil {
			return nil, err
		}
		for _, j := range wave {
			s := j.batch.space
			room := min(part-r.used[s], r.left)
			if full[s] = full[s] || room <= 0; j.alone && !full[s] {
				if err := j.do(ctx, r.caller, int64(room)); err != nil {
					return nil, err
				}
			}
			if full[s] = full[s] || j.alone || j.size > room; full[s] {
				*j = job{batch: j.batch, name: j.name}
				over = append(over, j)
				continue
			}
			r.used[s] += j.size
			r.left -= j.size
		}
	}
	return over, nil
}

// do calls and parses, so that no answer outlives its call. Past limit the
// answer is not read, and the job is left to run alone.
func (j *job) do(ctx context.Context, caller Caller, limit int64) error {
	b, tool, alone := j.batch, toolList, j.alone
	if j.name != "" {
		tool = toolGet
	}
	m := &meter{limit: limit}
	res, why, err := b.call(ctx, caller, m, tool, j.name)
	if j.alone = why != "" && m.over(); j.alone {
		return err
	}
	j.size, j.why = len(res.Text)+len(res.Structured), why
	if alone {
		// A refused answer was read too.
		j.size = max(j.size, int(m.read.Load()))
	}
	if err != nil || why != "" {
		return err
	}
	if tool == toolList {
		j.names, err = parseList(res, b.kind, b.space.name)
	} else {
		j.object, err = parseObject(res.Structured, b.kind, b.space.name, j.name)
	}
	switch {
	case errors.Is(err, errPart):
		j.why = v1alpha1.PeakBlindAnswerCut
	case err != nil:
		j.why = v1alpha1.PeakBlindAnswerUnknown
	}
	return nil
}

// call runs a tool and says why it gave nothing, if so. Neither the call's
// error nor the server's text goes further. An error only when ctx ended, as
// read says.
func (b *batch) call(ctx context.Context, caller Caller, m *meter, tool, name string) (mcp.Result, v1alpha1.PeakBlindSpotReason, error) {
	args := map[string]any{"apiVersion": b.kind[0], "kind": b.kind[1]}
	if b.space.name != "" {
		args["namespace"] = b.space.name
	}
	if name != "" {
		args["name"] = name
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	ep := b.cluster.Endpoint
	if c, ok := caller.(*mcp.Client); ok {
		m.end = cancel
		ep = m.endpoint(c, ep)
	}
	res, err := caller.Call(cctx, ep, tool, args)
	switch {
	case ctx.Err() != nil && (!b.bounded || !errors.Is(ctx.Err(), context.DeadlineExceeded)):
		return mcp.Result{}, "", ctx.Err()
	case err != nil && (cctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, mcp.ErrCoachBody)):
		return mcp.Result{}, v1alpha1.PeakBlindAnswerCut, nil
	case err != nil:
		return mcp.Result{}, v1alpha1.PeakBlindConnectorNotReady, nil
	case !res.IsError:
		return res, "", nil
	// The error texts of kubernetes-mcp-server v0.0.67 (testdata).
	case strings.Contains(res.Text, " is forbidden: "), strings.Contains(res.Text, "no matches for kind"):
		return res, cmp.Or(notListed[b.kind], v1alpha1.PeakBlindConnectorNotReady), nil
	case tool == toolGet && strings.HasSuffix(strings.TrimSpace(res.Text), " not found"):
		return res, reasonGone, nil
	}
	return res, v1alpha1.PeakBlindAnswerUnknown, nil
}

// notListed is why a kind that needs the connector's extraResources, a
// values choice, is not read without them: one blind spot per connector.
var notListed = map[[2]string]v1alpha1.PeakBlindSpotReason{
	kindPDB: v1alpha1.PeakBlindPDBNotListed, kindVPA: v1alpha1.PeakBlindVPANotListed,
}

// settle keeps what the batch read and declares what it did not. A list
// whose objects are all gone is not one of an empty namespace: something
// is wrong with the answers.
func (b *batch) settle(rv *review) {
	if len(b.gets) > 0 && !slices.ContainsFunc(b.gets, func(j *job) bool { return j.why != reasonGone }) {
		b.why = v1alpha1.PeakBlindAnswerUnknown
	}
	if b.why != "" {
		b.unread(rv, b.why, "")
	}
	for _, j := range b.gets {
		switch j.why {
		case "":
			b.space.keep(j.object)
		case reasonGone:
		default:
			b.unread(rv, j.why, j.name)
		}
	}
}

// unread declares an object, or the whole kind when it has no name.
func (b *batch) unread(rv *review, why v1alpha1.PeakBlindSpotReason, name string) {
	b.space.partial[b.kind] = true
	b.space.hpaUnread = b.space.hpaUnread || b.kind == kindHPA && name != ""
	checks := blinds[b.kind]
	switch {
	case b.kind == kindVPA && why != notListed[kindVPA]:
		// One is there that may move the request the projection divides by.
		b.space.vpasUnread = true
		checks = append(slices.Clone(checks), needChecks...)
	case b.kind != kindDeployment && b.kind != kindStatefulSet:
	case name == "":
		rv.unlisted = true
	default:
		b.space.unread = append(b.space.unread, v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(b.space.name), Kind: v1alpha1.PeakWorkloadKind(b.kind[1]), Name: name})
	}
	switch {
	case why == notListed[b.kind]:
		rv.blind(why, b.space.connector, checks)
	case name == "":
		rv.blind(why, b.space.ref(b.kind[1]), checks)
	default:
		rv.blindObject(why, b.space.ref(b.kind[1]), name, checks)
	}
}

// ref is a kind of the namespace, in a blind spot.
func (s *space) ref(kind string) string {
	return s.connector + ":" + s.name + "/" + kind
}
