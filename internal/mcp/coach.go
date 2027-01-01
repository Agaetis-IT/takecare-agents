// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync/atomic"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// CoachKinds are the namespaced kinds the Coach's collector lists and gets
// through a cluster connector, in the namespaces of its scope (spec 19
// §4.1). The last two are read only when the connector's extraResources
// grant them.
var CoachKinds = [][2]string{
	{appsV1, "Deployment"}, {appsV1, "StatefulSet"},
	{"autoscaling/v2", "HorizontalPodAutoscaler"},
	{"v1", "ResourceQuota"}, {"v1", "LimitRange"},
	{"policy/v1", "PodDisruptionBudget"},
	{"autoscaling.k8s.io/v1", "VerticalPodAutoscaler"},
}

// CoachNodePool is the one cluster-scoped kind the collector lists and
// gets, on an endpoint with CoachNodePools only (spec 19 §4.1).
var CoachNodePool = [2]string{"karpenter.sh/v1", "NodePool"}

// CallRule is the rule a route carries (a *callrule.Rule), whose client
// side Allowed runs too.
type CallRule interface {
	// Tool is the one tool it admits, Admits whether a call passes, and
	// Canaries the calls to that tool it must refuse, made from one it
	// admits and from the namespaces gone from its scope.
	Tool() string
	Admits(tool string, args map[string]any) bool
	Canaries(admitted map[string]any, gone []string) ([]map[string]any, error)
}

// Bounds of what one call reads over all its HTTP responses.
const (
	// maxBody is for objects, lists of them, rules and the Map's index: an
	// object is at most etcd's 1.5 MiB, and an answer holds it twice, once
	// as escaped text.
	maxBody = 8 << 20
	// maxEntryBody is for one entry of the Map at a date: the answer holds
	// the key of each entry that points to it, and 10,000 keys of the
	// longest take under 3 MiB.
	maxEntryBody = 4 << 20
	// maxShortBody is for a post, answered by a short text and its outcome,
	// and for one entry of the Map as it is now.
	maxShortBody = 256 << 10
)

// callBody is the bound of a call of tool, whatever its connector's types.
// map_at with a key answers one entry, without one the whole index.
func callBody(tool string, args map[string]any) int64 {
	_, oneEntry := args["key"]
	switch {
	case tool == PostTool, tool == MapEntryTool:
		return maxShortBody
	case tool == MapListTool && oneEntry:
		return maxEntryBody
	}
	return maxBody
}

// ErrCoachBody ends a call, on a Coach endpoint or another, past its bound.
var ErrCoachBody = errors.New("the answer is past the bound of one call")

// bounded holds one call, its handshake included, to limit bytes: past it,
// the context it returns ends. done frees it.
func (c *Client) bounded(ctx context.Context, ep Endpoint, limit int64) (_ context.Context, _ Endpoint, done func()) {
	ctx, end := context.WithCancelCause(ctx)
	ep.HTTP = withBodyLimit(cmp.Or(ep.HTTP, c.HTTP), limit, end)
	return ctx, ep, func() { end(nil) }
}

// boundedCall is bounded, and within Timeout when the caller set no
// deadline: a server may end each stream with one more to resume, for ever.
func (c *Client) boundedCall(ctx context.Context, ep Endpoint, limit int64) (_ context.Context, _ Endpoint, done func()) {
	cancel := func() {}
	if _, set := ctx.Deadline(); !set {
		ctx, cancel = context.WithTimeout(ctx, c.timeout())
	}
	ctx, ep, end := c.bounded(ctx, ep, limit)
	return ctx, ep, func() { end(); cancel() }
}

// withBodyLimit wraps the client so that its responses are read up to limit
// bytes, all together. Past it, end is called, and no stream is asked for
// again: go-sdk takes a failed read for a lost connection, and resumes it.
func withBodyLimit(c *http.Client, limit int64, end context.CancelCauseFunc) *http.Client {
	wrapped := *c
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	var read atomic.Int64
	wrapped.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet && read.Load() > limit {
			return nil, ErrCoachBody
		}
		res, err := base.RoundTrip(r)
		if err == nil {
			res.Body = &limitedBody{ReadCloser: res.Body, read: &read, limit: limit, end: end}
		}
		return res, err
	})
	return &wrapped
}

// limitedBody is a response's body, counted with the call's others.
type limitedBody struct {
	io.ReadCloser
	read  *atomic.Int64
	limit int64
	end   context.CancelCauseFunc
}

func (b *limitedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.read.Add(int64(n)) > b.limit {
		b.end(ErrCoachBody)
		return 0, ErrCoachBody
	}
	return n, err
}

// coachAllowed is Allowed on a Coach endpoint: resources_list and
// resources_get on a cluster connector, each classed read and state by
// discovery, on CoachKinds in a namespace of the endpoint, an object by a
// name Kubernetes admits, with no other key. Nothing else, whatever the
// caller asks: no Pod, no Secret, no ConfigMap, no other kind, no list
// across namespaces. With CoachNodePools, CoachNodePool too, by the same
// two tools, and never with a namespace.
//
// With CoachQueries, the instant query tool on a metrics connector
// instead, classed the same, with the arguments the rule of the Coach's
// metrics route admits (spec 19 §11): no range query, no query of the
// caller's own, no namespace outside the scope.
func (ep Endpoint) coachAllowed(tool string, args map[string]any) bool {
	if ep.CoachQueries != nil {
		return ep.StateTools[tool] && slices.Contains(ep.Types, v1alpha1.ConnectorMetrics) && ep.CoachQueries.Admits(tool, args)
	}
	if !ep.StateTools[tool] || !slices.Contains(ep.Types, v1alpha1.ConnectorCluster) {
		return false
	}
	keys := []string{"apiVersion", "kind"}
	switch tool {
	case collectorList:
	case collectorGet:
		name, ok := args["name"].(string)
		if !ok || len(validation.IsDNS1123Subdomain(name)) > 0 {
			return false
		}
		keys = append(keys, "name")
	default:
		return false
	}
	apiVersion, ok1 := args["apiVersion"].(string)
	kind, ok2 := args["kind"].(string)
	if !ok1 || !ok2 {
		return false
	}
	asked := [2]string{apiVersion, kind}
	if ep.CoachNodePools && asked == CoachNodePool {
		return exactKeys(args, keys...)
	}
	return slices.Contains(CoachKinds, asked) && exactKeys(args, append(keys, "namespace")...) && ep.inScope(args["namespace"])
}
