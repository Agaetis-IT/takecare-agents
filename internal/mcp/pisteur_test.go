// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"maps"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	kAPIVersion = "apiVersion"
	kNamespace  = "namespace"
	kKind       = "kind"
)

// TestPisteurAllowed is the table of the Pisteur collector's shapes (spec
// 17 §5.3): each call it sends is admitted, anything around it is not.
func TestPisteurAllowed(t *testing.T) {
	ep := Endpoint{
		Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, Pisteur: true, Namespaces: []string{scoped},
		StateTools: map[string]bool{collectorList: true, collectorGet: true},
	}
	pod := map[string]any{kAPIVersion: "v1", kKind: "Pod", kNamespace: scoped}
	with := func(base map[string]any, k string, v any) map[string]any {
		out := maps.Clone(base)
		if v == nil {
			delete(out, k)
		} else {
			out[k] = v
		}
		return out
	}
	crb := map[string]any{kAPIVersion: "rbac.authorization.k8s.io/v1", kKind: "ClusterRoleBinding"}
	for _, tc := range []struct {
		name string
		ep   Endpoint
		tool string
		args map[string]any
		want bool
	}{
		{"pods listed in scope", ep, collectorList, pod, true},
		{"a pod got by name", ep, collectorGet, with(pod, kName, "agent-0"), true},
		{"each namespaced kind", ep, collectorList, map[string]any{kAPIVersion: "kagent.dev/v1alpha2", kKind: "RemoteMCPServer", kNamespace: scoped}, true},
		{"ClusterRoleBindings listed with no namespace", ep, collectorList, crb, true},
		{"a ClusterRole got by name", ep, collectorGet, map[string]any{kAPIVersion: "rbac.authorization.k8s.io/v1", kKind: "ClusterRole", kName: "view"}, true},
		{"a namespace out of scope", ep, collectorList, with(pod, kNamespace, foreign), false},
		{"a namespaced kind with no namespace", ep, collectorList, with(pod, kNamespace, nil), false},
		{"a cluster kind with a namespace", ep, collectorList, with(crb, kNamespace, scoped), false},
		{"Secrets", ep, collectorList, map[string]any{kAPIVersion: "v1", kKind: "Secret", kNamespace: scoped}, false},
		{"ConfigMaps", ep, collectorGet, map[string]any{kAPIVersion: "v1", kKind: "ConfigMap", kNamespace: scoped, kName: "x"}, false},
		{"a Pod at another version", ep, collectorList, with(pod, kAPIVersion, "v2"), false},
		{"an extra key", ep, collectorList, with(pod, "labelSelector", "app=x"), false},
		{"a get with no name", ep, collectorGet, pod, false},
		{"a name too long", ep, collectorGet, with(pod, kName, string(make([]byte, 254))), false},
		{"another tool", ep, "pods_log", with(pod, kName, "x"), false},
		{"a tool not classed state", Endpoint{Types: ep.Types, Pisteur: true, Namespaces: ep.Namespaces, StateTools: map[string]bool{collectorGet: true}}, collectorList, pod, false},
		{"a connector not of type cluster", Endpoint{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorLogs}, Pisteur: true, Namespaces: ep.Namespaces, StateTools: ep.StateTools}, collectorList, pod, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.ep.Allowed(tc.tool, tc.args); got != tc.want {
				t.Errorf("Allowed(%s, %v) = %t, want %t", tc.tool, tc.args, got, tc.want)
			}
		})
	}
}
