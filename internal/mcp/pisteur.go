// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"slices"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// API versions of the kinds the Pisteur reads.
const (
	apiRBAC   = "rbac.authorization.k8s.io/v1"
	apiKagent = "kagent.dev/v1alpha2"
)

// PisteurKinds are the namespaced kinds the Pisteur's collector lists and
// gets through a cluster connector, in the namespaces of its scope (spec 17
// §5, §8): the agents' and MCP servers' pods, Services and NetworkPolicies,
// the Roles and RoleBindings their ServiceAccounts are bound by, and the
// kagent kinds the add-on reads with extraResources.
var PisteurKinds = [][2]string{
	{"v1", "Pod"}, {"v1", "Service"}, {"networking.k8s.io/v1", "NetworkPolicy"},
	{apiRBAC, "Role"}, {apiRBAC, "RoleBinding"},
	{apiKagent, "Agent"}, {apiKagent, "SandboxAgent"}, {apiKagent, "ModelConfig"}, {apiKagent, "RemoteMCPServer"},
}

// PisteurClusterKinds are the cluster-scoped kinds it lists and gets, with
// the add-on's readRBAC opt-in: listed with no namespace.
var PisteurClusterKinds = [][2]string{{apiRBAC, "ClusterRole"}, {apiRBAC, "ClusterRoleBinding"}}

// pisteurAllowed is Allowed on a Pisteur endpoint: resources_list and
// resources_get on a cluster connector, each classed read and state by
// discovery, on PisteurKinds in a namespace of the endpoint or on
// PisteurClusterKinds with no namespace, with no other key. Nothing else,
// whatever the caller asks: no Secret, no ConfigMap, no other kind.
func (ep Endpoint) pisteurAllowed(tool string, args map[string]any) bool {
	if !ep.StateTools[tool] || !slices.Contains(ep.Types, v1alpha1.ConnectorCluster) {
		return false
	}
	keys := []string{"apiVersion", "kind"}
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
	if !ok1 || !ok2 {
		return false
	}
	pair := [2]string{apiVersion, kind}
	switch {
	case slices.Contains(PisteurClusterKinds, pair):
		return exactKeys(args, keys...)
	case slices.Contains(PisteurKinds, pair):
		return exactKeys(args, append(keys, "namespace")...) && ep.inScope(args["namespace"])
	}
	return false
}
