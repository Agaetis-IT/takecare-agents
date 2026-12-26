// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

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
	// readConcurrency is how many calls run at once.
	readConcurrency = 8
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
	ranges    []*limitRange
	budgets   []*budget
	vpas      []*vpa
	// partial are the kinds not fully read: "there is none" cannot be said
	// of them.
	partial map[[2]string]bool
}

// workload finds a workload read in the namespace; nil when it was not.
func (s *space) workload(ref v1alpha1.WorkloadRef) *workload {
	i := slices.IndexFunc(s.workloads, func(w *workload) bool { return w.ref == ref })
	if i < 0 {
		return nil
	}
	return s.workloads[i]
}

func (s *space) keep(o any) {
	switch o := o.(type) {
	case *workload:
		s.workloads = append(s.workloads, o)
	case *autoscaler:
		s.hpas = append(s.hpas, o)
	case *limitRange:
		s.ranges = append(s.ranges, o)
	case *budget:
		s.budgets = append(s.budgets, o)
	case *vpa:
		s.vpas = append(s.vpas, o)
	}
}

// batch is one kind of one namespace: its names, then its objects. why is
// how its list failed, fails how each get did, both empty when read.
type batch struct {
	cluster *Cluster
	space   *space
	kind    [2]string
	why     v1alpha1.PeakBlindSpotReason
	names   []string
	objects []any
	fails   []v1alpha1.PeakBlindSpotReason
}

// read reads the scope through its clusters, and declares in rv what it
// could not. A namespace is read by the first connector that has it: a
// workload's reference names no cluster, so the same namespace on another
// one is ConnectorNotReady there. An error only when ctx ended.
func read(ctx context.Context, caller Caller, in Input, rv *review) ([]*space, error) {
	var spaces []*space
	var batches []*batch
	taken := map[string]bool{}
	for i := range in.Clusters {
		cl := &in.Clusters[i]
		for _, ns := range cl.Namespaces {
			if !slices.Contains(in.Spec.Scope.Namespaces, v1alpha1.Namespace(ns)) {
				continue
			}
			s := &space{connector: cl.Connector, name: ns, partial: map[[2]string]bool{}}
			for _, kind := range mcp.CoachKinds {
				b := &batch{cluster: cl, space: s, kind: kind}
				if cl.NotReady || taken[ns] {
					b.why = v1alpha1.PeakBlindConnectorNotReady
				}
				batches = append(batches, b)
			}
			if !taken[ns] {
				spaces = append(spaces, s)
			}
			taken[ns] = true
		}
	}
	for _, ns := range in.Spec.Scope.Namespaces {
		if !taken[string(ns)] {
			rv.blind(v1alpha1.PeakBlindConnectorNotReady, string(ns), objectChecks)
		}
	}
	if err := listAll(ctx, caller, batches); err != nil {
		return nil, err
	}
	budgetGets(batches, maxGets)
	if err := getAll(ctx, caller, batches); err != nil {
		return nil, err
	}
	for _, b := range batches {
		b.settle(rv)
	}
	return spaces, nil
}

func listAll(ctx context.Context, caller Caller, batches []*batch) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(readConcurrency)
	for _, b := range batches {
		if b.why != "" {
			continue
		}
		g.Go(func() error {
			res, why, err := b.call(gctx, caller, toolList, "")
			if err != nil || why != "" {
				b.why = why
				return err
			}
			if b.names, err = parseList(res, b.kind, b.space.name); err != nil {
				b.why = v1alpha1.PeakBlindAnswerUnknown
			}
			return nil
		})
	}
	return g.Wait()
}

// budgetGets cuts each batch whose objects would pass the bound: nothing
// of it is read, so that a part is never taken for the whole.
func budgetGets(batches []*batch, limit int) {
	for _, b := range batches {
		if len(b.names) > limit {
			b.why, b.names = v1alpha1.PeakBlindAnswerCut, nil
		}
		limit -= len(b.names)
	}
}

func getAll(ctx context.Context, caller Caller, batches []*batch) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(readConcurrency)
	for _, b := range batches {
		b.objects = make([]any, len(b.names))
		b.fails = make([]v1alpha1.PeakBlindSpotReason, len(b.names))
		for i, name := range b.names {
			g.Go(func() error {
				res, why, err := b.call(gctx, caller, toolGet, name)
				if err != nil || why != "" {
					b.fails[i] = why
					return err
				}
				// Parsed here, so that no answer outlives its call.
				if b.objects[i], err = parseObject(res.Structured, b.kind, b.space.name, name); err != nil {
					b.fails[i] = v1alpha1.PeakBlindAnswerUnknown
				}
				return nil
			})
		}
	}
	return g.Wait()
}

// call runs a tool and says why it gave nothing, if so. Neither the call's
// error nor the server's text goes further. An error only when ctx ended.
func (b *batch) call(ctx context.Context, caller Caller, tool, name string) (mcp.Result, v1alpha1.PeakBlindSpotReason, error) {
	args := map[string]any{"apiVersion": b.kind[0], "kind": b.kind[1], "namespace": b.space.name}
	if name != "" {
		args["name"] = name
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := caller.Call(cctx, b.cluster.Endpoint, tool, args)
	switch {
	case ctx.Err() != nil:
		return mcp.Result{}, "", ctx.Err()
	case err != nil && (cctx.Err() != nil || errors.Is(err, context.DeadlineExceeded)):
		return mcp.Result{}, v1alpha1.PeakBlindAnswerCut, nil
	case err != nil:
		return mcp.Result{}, v1alpha1.PeakBlindConnectorNotReady, nil
	case !res.IsError:
		return res, "", nil
	// The error texts of kubernetes-mcp-server v0.0.67 (testdata).
	case strings.Contains(res.Text, " is forbidden: "), strings.Contains(res.Text, "no matches for kind"):
		return mcp.Result{}, cmp.Or(notListed[b.kind], v1alpha1.PeakBlindConnectorNotReady), nil
	case tool == toolGet && strings.HasSuffix(strings.TrimSpace(res.Text), " not found"):
		return mcp.Result{}, reasonGone, nil
	}
	return mcp.Result{}, v1alpha1.PeakBlindAnswerUnknown, nil
}

// notListed is why a kind that needs the connector's extraResources, a
// values choice, is not read without them: one blind spot per connector.
var notListed = map[[2]string]v1alpha1.PeakBlindSpotReason{
	kindPDB: v1alpha1.PeakBlindPDBNotListed, kindVPA: v1alpha1.PeakBlindVPANotListed,
}

// settle keeps what the batch read and declares what it did not.
func (b *batch) settle(rv *review) {
	if b.why != "" {
		b.unread(rv, b.why, "")
	}
	for i, name := range b.names {
		switch b.fails[i] {
		case "":
			b.space.keep(b.objects[i])
		case reasonGone:
		default:
			b.unread(rv, b.fails[i], "/"+name)
		}
	}
}

func (b *batch) unread(rv *review, why v1alpha1.PeakBlindSpotReason, name string) {
	b.space.partial[b.kind] = true
	ref, checks := b.space.ref(b.kind)+name, blinds[b.kind]
	if why == notListed[b.kind] {
		// VPANotListed leaves R-LIM out, so that it leaves the verdict as
		// it is (spec 19 §6.2).
		ref, checks = b.space.connector, without(checks, v1alpha1.CheckLimitRange)
	}
	rv.blind(why, ref, checks)
}

// ref is a kind of the namespace, in a blind spot.
func (s *space) ref(kind [2]string) string {
	return s.connector + ":" + s.name + "/" + kind[1]
}
