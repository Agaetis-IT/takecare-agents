// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"net/http"
	"slices"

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

// maxCoachBody bounds the body of one response on a Coach endpoint: an
// object is at most etcd's 1.5 MiB, and an answer holds it twice, once as
// escaped text.
const maxCoachBody = 8 << 20

// withBodyLimit wraps the client so that reading a response past limit
// bytes fails, and the call with it.
func withBodyLimit(c *http.Client, limit int64) *http.Client {
	wrapped := *c
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	wrapped.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		res, err := base.RoundTrip(r)
		if err == nil {
			res.Body = http.MaxBytesReader(nil, res.Body, limit)
		}
		return res, err
	})
	return &wrapped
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
