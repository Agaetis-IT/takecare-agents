// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

const kindLimits = "LimitRange"

// A response past the bound fails the call, on a Coach endpoint or another;
// one under it is read, its texts counted.
func TestCoachBody(t *testing.T) {
	args := map[string]any{kAPIVersion: "v1", kKind: kindLimits, kNamespace: scoped}
	for _, tc := range []struct {
		name         string
		size         int
		coach, fails bool
	}{
		{"past the bound", maxBody + 1, true, true},
		{"past it on another endpoint", maxBody + 1, false, true},
		{"half of it on another endpoint", maxBody / 2, false, false},
		{"half of it", maxBody / 2, true, false},
		{"an empty text", 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.Start(t, mcptest.ToolSpec{Name: collectorList, ReadOnly: true, Reply: strings.Repeat("x", tc.size)})
			ep := Endpoint{
				URL: srv.URL, Coach: tc.coach, Namespaces: []string{scoped}, StateTools: map[string]bool{collectorList: true},
				Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster, v1alpha1.ConnectorReport},
			}
			res, err := (&Client{HTTP: &http.Client{Timeout: 30 * time.Second}}).Call(t.Context(), ep, collectorList, args)
			if tc.fails != (err != nil) {
				t.Fatalf("Call = %v, want an error: %t", err, tc.fails)
			}
			if err == nil && (len(res.Text) != tc.size || res.Texts != 1) {
				t.Errorf("%d bytes in %d texts, want %d in one", len(res.Text), res.Texts, tc.size)
			}
		})
	}
}

// The bound holds for a whole call, over the responses its answer comes in,
// and ends it at once: nothing is asked for again.
func TestCoachBodyOfACall(t *testing.T) {
	const wait = 20 * time.Second
	for _, tc := range []struct {
		name string
		// each is the size of one response; the answer comes in the last.
		each, responses int
		coach, fails    bool
		resumed         int64
	}{
		{"one response past it", maxBody + 1, 1, true, true, 0},
		{"three responses past it together", maxBody*2/5 + 1, 3, true, true, 2},
		{"three on another endpoint", maxBody*2/5 + 1, 3, false, true, 2},
		{"three within it", maxBody / 4, 3, true, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var resumed atomic.Int64
			var id atomic.Value
			// One response is an event stream: where it resumes, then a
			// notification or the answer.
			respond := func(w http.ResponseWriter, n int) {
				w.Header().Set("Content-Type", "text/event-stream")
				text := strings.Repeat("x", tc.each)
				_, _ = fmt.Fprintf(w, "id: %d_0\nretry: 1\ndata: \n\n", n)
				if n < tc.responses {
					_, _ = fmt.Fprintf(w, "id: %d_1\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{\"level\":\"info\",\"data\":%q}}\n\n", n, text)
					return
				}
				_, _ = fmt.Fprintf(w, "id: %d_1\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":%q}]}}\n\n", n, id.Load(), text)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				switch {
				case r.Method == http.MethodGet && r.Header.Get("Last-Event-ID") != "":
					respond(w, int(resumed.Add(1))+1)
				case r.Method != http.MethodPost:
					w.WriteHeader(http.StatusMethodNotAllowed)
				case json.NewDecoder(r.Body).Decode(&req) != nil || len(req.ID) == 0:
					w.WriteHeader(http.StatusAccepted)
				case req.Method == "tools/call":
					id.Store(string(req.ID))
					respond(w, 1)
				default:
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"protocolVersion":"`+ProtocolRevision+`","capabilities":{"tools":{}},"serverInfo":{"name":"s","version":"1"}}}`)
				}
			}))
			defer srv.Close()
			ep := Endpoint{
				URL: srv.URL, Coach: tc.coach, Namespaces: []string{scoped}, StateTools: map[string]bool{collectorList: true},
				Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster, v1alpha1.ConnectorReport},
			}
			start := time.Now()
			res, err := (&Client{HTTP: &http.Client{Timeout: wait}}).Call(t.Context(), ep, collectorList, map[string]any{kAPIVersion: "v1", kKind: kindLimits, kNamespace: scoped})
			switch {
			case tc.fails != errors.Is(err, ErrCoachBody) || tc.fails != (err != nil):
				t.Errorf("Call = %v, want the bound's error: %t", err, tc.fails)
			case err == nil && len(res.Text) != tc.each:
				t.Errorf("%d bytes, want %d", len(res.Text), tc.each)
			}
			if n := resumed.Load(); n != tc.resumed {
				t.Errorf("resumed %d times, want %d", n, tc.resumed)
			}
			if took := time.Since(start); took > wait/2 {
				t.Errorf("the call took %v", took)
			}
		})
	}
}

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
	without := func(args map[string]any) map[string]any {
		delete(args, kNamespace)
		return args
	}
	noNamespace := without(ask(appsV1, deployment, nil))
	// Karpenter's NodePools: with the opt-in only, and never in a namespace.
	pools := ep
	pools.CoachNodePools = true
	pool := func(more map[string]any) map[string]any { return without(ask("karpenter.sh/v1", "NodePool", more)) }
	if !pools.Allowed(collectorList, pool(nil)) || !pools.Allowed(collectorGet, pool(named)) {
		t.Error("a NodePool is refused with the opt-in")
	}
	if !pools.Allowed(collectorList, ask(appsV1, deployment, nil)) {
		t.Error("a Deployment is refused with the opt-in")
	}
	poolsUnclassed, poolsLogs := pools, pools
	poolsUnclassed.StateTools = nil
	poolsLogs.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorLogs}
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
		{"a name Kubernetes refuses", ep, collectorGet, ask(appsV1, deployment, map[string]any{kName: "checkout api"})},
		{"a name that is a path", ep, collectorGet, ask(appsV1, deployment, map[string]any{kName: "../checkout-api"})},
		{"a name that is no string", ep, collectorGet, ask(appsV1, deployment, map[string]any{kName: 1})},
		{"another tool", ep, toolPodsLog, ask(appsV1, deployment, named)},
		{"a tool not classed state", unclassed, collectorList, ask(appsV1, deployment, nil)},
		{"a connector not of type cluster", logs, collectorList, ask(appsV1, deployment, nil)},
		{"NodePools without the opt-in", ep, collectorList, pool(nil)},
		{"a NodePool without the opt-in", ep, collectorGet, pool(named)},
		{"NodePools in a namespace", pools, collectorList, ask("karpenter.sh/v1", "NodePool", nil)},
		{"NodePools at another version", pools, collectorList, without(ask("karpenter.sh/v1beta1", "NodePool", nil))},
		{"NodeClaims", pools, collectorList, without(ask("karpenter.sh/v1", "NodeClaim", nil))},
		{"Nodes", pools, collectorList, without(ask("v1", "Node", nil))},
		{"NodePools by a label", pools, collectorList, pool(map[string]any{"labelSelector": "app=x"})},
		{"a name on a list of NodePools", pools, collectorList, pool(named)},
		{"a NodePool with no name", pools, collectorGet, pool(nil)},
		{"a NodePool by a path", pools, collectorGet, pool(map[string]any{kName: "../default"})},
		{"a NodePool by another tool", pools, toolPodsLog, pool(named)},
		{"every Deployment with the opt-in", pools, collectorList, noNamespace},
		{"NodePools by a tool not classed state", poolsUnclassed, collectorList, pool(nil)},
		{"NodePools on a connector not of type cluster", poolsLogs, collectorList, pool(nil)},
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
