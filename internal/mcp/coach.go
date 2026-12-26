// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"slices"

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

// coachAllowed is Allowed on a Coach endpoint: resources_list and
// resources_get on a cluster connector, each classed read and state by
// discovery, on CoachKinds in a namespace of the endpoint, with no other
// key. Nothing else, whatever the caller asks: no Pod, no Secret, no
// ConfigMap, no other kind, no list across namespaces.
func (ep Endpoint) coachAllowed(tool string, args map[string]any) bool {
	if !ep.StateTools[tool] || !slices.Contains(ep.Types, v1alpha1.ConnectorCluster) {
		return false
	}
	keys := []string{"apiVersion", "kind", "namespace"}
	switch tool {
	case collectorList:
	case collectorGet:
		if !bounded(args["name"]) {
			return false
		}
		keys = append(keys, "name")
	default:
		return false
	}
	apiVersion, ok1 := args["apiVersion"].(string)
	kind, ok2 := args["kind"].(string)
	return ok1 && ok2 && slices.Contains(CoachKinds, [2]string{apiVersion, kind}) &&
		exactKeys(args, keys...) && ep.inScope(args["namespace"])
}
