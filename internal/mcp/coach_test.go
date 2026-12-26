// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"errors"
	"maps"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// TestCoachAllowed is the table of the Coach collector's shapes (spec 19
// §4.1): each call it sends is admitted, anything around it is not.
func TestCoachAllowed(t *testing.T) {
	ep := Endpoint{
		Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, Coach: true, Namespaces: []string{scoped},
		StateTools: map[string]bool{collectorList: true, collectorGet: true, toolPodsLog: true},
	}
	ask := func(apiVersion, kind string, more map[string]any) map[string]any {
		out := map[string]any{kAPIVersion: apiVersion, kKind: kind, kNamespace: scoped}
		maps.Copy(out, more)
		return out
	}
	named := map[string]any{kName: "checkout-api"}
	const deployment = "Deployment"
	if len(CoachKinds) != 7 {
		t.Errorf("the collector reads %d kinds, want spec 19 §4.1's seven", len(CoachKinds))
	}
	for _, k := range CoachKinds {
		if !ep.Allowed(collectorList, ask(k[0], k[1], nil)) || !ep.Allowed(collectorGet, ask(k[0], k[1], named)) {
			t.Errorf("%s is refused", k)
		}
	}
	noNamespace := ask(appsV1, deployment, nil)
	delete(noNamespace, kNamespace)
	unclassed := ep
	unclassed.StateTools = map[string]bool{collectorGet: true}
	logs := ep
	logs.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorLogs}
	for _, tc := range []struct {
		name string
		ep   Endpoint
		tool string
		args map[string]any
	}{
		{"Secrets", ep, collectorList, ask("v1", "Secret", nil)},
		{"a Secret", ep, collectorGet, ask("v1", "Secret", named)},
		{"every Pod", ep, collectorList, ask("v1", "Pod", nil)},
		{"a Pod", ep, collectorGet, ask("v1", "Pod", named)},
		{"ConfigMaps", ep, collectorList, ask("v1", "ConfigMap", nil)},
		{"a ConfigMap", ep, collectorGet, ask("v1", "ConfigMap", named)},
		{"a kind at another version", ep, collectorList, ask("apps/v1beta1", deployment, nil)},
		{"another namespace", ep, collectorList, ask(appsV1, deployment, map[string]any{kNamespace: foreign})},
		{"an empty namespace", ep, collectorList, ask(appsV1, deployment, map[string]any{kNamespace: ""})},
		{"no namespace", ep, collectorList, noNamespace},
		{"an extra key on a list", ep, collectorList, ask(appsV1, deployment, map[string]any{"labelSelector": "app=x"})},
		{"an extra key on a get", ep, collectorGet, ask(appsV1, deployment, map[string]any{kName: "x", "output": "yaml"})},
		{"a name on a list", ep, collectorList, ask(appsV1, deployment, named)},
		{"a get with no name", ep, collectorGet, ask(appsV1, deployment, nil)},
		{"a name past the bound", ep, collectorGet, ask(appsV1, deployment, map[string]any{kName: string(make([]byte, 254))})},
		{"another tool", ep, toolPodsLog, ask(appsV1, deployment, named)},
		{"a tool not classed state", unclassed, collectorList, ask(appsV1, deployment, nil)},
		{"a connector not of type cluster", logs, collectorList, ask(appsV1, deployment, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.ep.Allowed(tc.tool, tc.args) {
				t.Errorf("Allowed(%s, %v) = true", tc.tool, tc.args)
			}
			// Refused before any request: the endpoint has no address.
			if _, err := (&Client{}).Call(t.Context(), tc.ep, tc.tool, tc.args); !errors.Is(err, ErrCallForbidden) {
				t.Errorf("Call = %v, want ErrCallForbidden", err)
			}
		})
	}
}
