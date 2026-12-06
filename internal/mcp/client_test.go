// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

const (
	toolDelete   = "resources_delete"
	toolPost     = "post_message"
	nsList       = "namespaces_list"
	toolPodsList = "pods_list"
	toolPodsLog  = "pods_log"
	toolEvents   = "events_list"
	typeObject   = "object"
	argNamespace = "namespace"
)

// objectSchema is a fresh JSON Schema object, with the required properties
// given.
func objectSchema(required ...any) map[string]any {
	s := map[string]any{"type": typeObject}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func TestListToolsReportsAnnotations(t *testing.T) {
	srv := mcptest.Start(t,
		mcptest.ToolSpec{Name: toolPodsList, ReadOnly: true},
		mcptest.ToolSpec{Name: toolDelete, ReadOnly: false},
		mcptest.ToolSpec{Name: "mystery", Unannotated: true},
	)
	c := &Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
	tools, err := c.ListTools(context.Background(), Endpoint{URL: srv.URL, Headers: http.Header{"Authorization": {"Bearer t"}}})
	if err != nil {
		t.Fatal(err)
	}
	object := objectSchema()
	want := []Tool{
		{Name: "mystery", Description: "fake mystery", InputSchema: object},
		{Name: toolPodsList, Description: "fake pods_list", InputSchema: object, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}, Annotated: true, ReadOnlyHint: true},
		{Name: toolDelete, Description: "fake resources_delete", InputSchema: object, Annotations: &sdk.ToolAnnotations{}, Annotated: true},
	}
	if diff := cmp.Diff(want, tools); diff != "" {
		t.Errorf("tools (-want +got):\n%s", diff)
	}
	if got := srv.LastAuthorization.Load().(string); got != "Bearer t" {
		t.Errorf("Authorization header = %q, want the endpoint's", got)
	}
}

// ListTools keeps every field the tool-set digest pins (spec 18 §3.2), as
// go-sdk decodes them, every page followed, and a name sent twice twice.
func TestListToolsKeepsThePinnedFields(t *testing.T) {
	yes := true
	server := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "0"}, &sdk.ServerOptions{PageSize: 1})
	full := &sdk.Tool{
		Name: toolPodsList, Title: "List pods", Description: "Lists the pods.",
		InputSchema:  objectSchema(argNamespace, "label"),
		OutputSchema: objectSchema(),
		Annotations:  &sdk.ToolAnnotations{Title: "Pods", ReadOnlyHint: true, OpenWorldHint: &yes},
		Icons:        []sdk.Icon{{Source: "https://example.com/icon.png"}},
		Meta:         sdk.Meta{"vendor": "x"},
	}
	handler := func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{}, nil
	}
	server.AddTool(full, handler)
	server.AddTool(&sdk.Tool{Name: toolEvents, InputSchema: objectSchema()}, handler)
	srv := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(srv.Close)
	c := &Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
	tools, err := c.ListTools(context.Background(), Endpoint{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	want := []Tool{
		{Name: toolEvents, InputSchema: objectSchema()},
		{
			Name: toolPodsList, Title: "List pods", Description: "Lists the pods.",
			InputSchema:  objectSchema(argNamespace, "label"),
			OutputSchema: objectSchema(),
			Annotations:  &sdk.ToolAnnotations{Title: "Pods", ReadOnlyHint: true, OpenWorldHint: &yes},
			Annotated:    true, ReadOnlyHint: true,
		},
	}
	if diff := cmp.Diff(want, tools); diff != "" {
		t.Errorf("tools (-want +got):\n%s", diff)
	}
}

// A name split across two pages is kept twice, one tool per page, so that
// the tool-set digest sees it and refuses the server (spec 18 §3.2). The
// SDK's server keeps one tool per name: a middleware renames the first
// page's tool.
func TestListToolsKeepsANameTwiceAcrossPages(t *testing.T) {
	server := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "0"}, &sdk.ServerOptions{PageSize: 1})
	handler := func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{}, nil
	}
	server.AddTool(&sdk.Tool{Name: toolEvents, Description: "first page", InputSchema: objectSchema()}, handler)
	server.AddTool(&sdk.Tool{Name: toolPodsList, Description: "second page", InputSchema: objectSchema()}, handler)
	var pages atomic.Int32
	server.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			res, err := next(ctx, method, req)
			if list, ok := res.(*sdk.ListToolsResult); ok && err == nil {
				pages.Add(1)
				for i, tool := range list.Tools {
					if tool.Name == toolEvents {
						renamed := *tool
						renamed.Name = toolPodsList
						list.Tools[i] = &renamed
					}
				}
			}
			return res, err
		}
	})
	srv := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(srv.Close)
	c := &Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
	tools, err := c.ListTools(context.Background(), Endpoint{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if got := pages.Load(); got != 2 {
		t.Fatalf("%d pages listed, want 2: the name is not split across pages", got)
	}
	want := []Tool{
		{Name: toolPodsList, Description: "first page", InputSchema: objectSchema()},
		{Name: toolPodsList, Description: "second page", InputSchema: objectSchema()},
	}
	if diff := cmp.Diff(want, tools); diff != "" {
		t.Errorf("tools (-want +got):\n%s", diff)
	}
}

// The operator calls a tool in three cases only; everything else is
// refused before any request leaves, whatever the caller asks.
func TestCallIsLockedToReportProbeAndEntry(t *testing.T) {
	srv := mcptest.Start(t,
		mcptest.ToolSpec{Name: toolPost, Reply: "ok"},
		mcptest.ToolSpec{Name: ProbeTool, ReadOnly: true, Reply: "[]"},
		mcptest.ToolSpec{Name: toolDelete, Reply: "deleted"},
		mcptest.ToolSpec{Name: MapEntryTool, ReadOnly: true, Reply: "{}"},
		mcptest.ToolSpec{Name: MapListTool, ReadOnly: true, Reply: "[]"},
		mcptest.ToolSpec{Name: "broken", ReadOnly: true, Reply: "boom", IsError: true},
		mcptest.ToolSpec{Name: nsList, ReadOnly: true, Reply: "APIVERSION   KIND   NAME"},
		mcptest.ToolSpec{Name: toolPodsList, ReadOnly: true, Reply: "[]"},
		mcptest.ToolSpec{Name: toolPodsLog, ReadOnly: true, Reply: "log"},
	)
	c := &Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
	ctx := context.Background()
	ep := func(types ...v1alpha1.ConnectorType) Endpoint { return Endpoint{URL: srv.URL, Types: types} }
	addon := func(readProbe bool, types ...v1alpha1.ConnectorType) Endpoint {
		e := ep(types...)
		e.Addon = true
		e.ReadTools = map[string]bool{ProbeTool: readProbe}
		return e
	}
	stateOn := func(typ v1alpha1.ConnectorType, state ...string) Endpoint {
		e := ep(typ)
		e.StateTools = map[string]bool{}
		for _, s := range state {
			e.StateTools[s] = true
		}
		return e
	}
	discovery := func(addon bool, state ...string) Endpoint {
		e := stateOn(v1alpha1.ConnectorCluster, state...)
		e.Addon = addon
		return e
	}
	mapEP := func(readEntry bool) Endpoint {
		e := ep(v1alpha1.ConnectorMap)
		e.ReadTools = map[string]bool{MapEntryTool: readEntry, MapListTool: readEntry, toolDelete: true}
		return e
	}
	tests := []struct {
		name      string
		ep        Endpoint
		tool      string
		forbidden bool
	}{
		{"report: any tool", ep(v1alpha1.ConnectorReport), toolPost, false},
		{"cluster add-on, probe classed read: the probe", addon(true, v1alpha1.ConnectorCluster, v1alpha1.ConnectorLogs), ProbeTool, false},
		{"cluster add-on, probe not classed read: refused", addon(false, v1alpha1.ConnectorCluster), ProbeTool, true},
		{"cluster add-on: a write", addon(true, v1alpha1.ConnectorCluster), toolDelete, true},
		{"cluster by url (a customer's server): not even the probe", ep(v1alpha1.ConnectorCluster), ProbeTool, true},
		{"tickets (a customer's url connector): nothing", ep(v1alpha1.ConnectorTickets), toolPost, true},
		{"metrics add-on: not the probe either", addon(true, v1alpha1.ConnectorMetrics), ProbeTool, true},
		{"no type: nothing", ep(), ProbeTool, true},
		{"map, entry classed read: entry, add-on or url", mapEP(true), MapEntryTool, false},
		{"map, entry not classed read: refused", mapEP(false), MapEntryTool, true},
		{"map: not another tool", mapEP(true), toolDelete, true},
		{"map, map_at classed read: the Map's list", mapEP(true), MapListTool, false},
		{"map, map_at not classed read: refused", mapEP(false), MapListTool, true},
		{"cluster, discovery tool classed read, not content: allowed, add-on or url", discovery(false, nsList), nsList, false},
		{"cluster add-on, discovery tool: resources_list", discovery(true, ProbeTool), ProbeTool, false},
		{"cluster, discovery tool classed content (not a state tool): refused", discovery(true), nsList, true},
		{"cluster, a read tool outside the discovery list: refused", discovery(true, nsList, toolPodsList), toolPodsList, true},
		{"cluster, a content tool marked state by mistake: refused, not on the list", discovery(true, toolPodsLog), toolPodsLog, true},
		{"metrics, a discovery tool: refused", stateOn(v1alpha1.ConnectorMetrics, nsList), nsList, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := srv.Calls[tt.tool].Load()
			_, err := c.Call(ctx, tt.ep, tt.tool, nil)
			if tt.forbidden {
				if !errors.Is(err, ErrCallForbidden) {
					t.Fatalf("err = %v, want ErrCallForbidden", err)
				}
				if srv.Calls[tt.tool].Load() != before {
					t.Fatal("a forbidden call reached the server")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if srv.Calls[tt.tool].Load() != before+1 {
				t.Fatal("the call did not reach the server")
			}
		})
	}
	res, err := c.Call(ctx, ep(v1alpha1.ConnectorReport), "broken", nil)
	if err != nil || !res.IsError || res.Text != "boom" {
		t.Errorf("a tool error is reported, not an error: %+v, %v", res, err)
	}
}

func TestUnreachableServerIsAnError(t *testing.T) {
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: "x", ReadOnly: true})
	srv.Close()
	c := &Client{HTTP: &http.Client{Timeout: 2 * time.Second}}
	if _, err := c.ListTools(context.Background(), Endpoint{URL: srv.URL}); err == nil {
		t.Fatal("want an error from a closed server")
	}
}

// RulesArgsCase is one row of testdata/rules-args.json: get_rules'
// arguments and whether they are admitted. The operator's client check and
// the gateway's rule on the metrics route (intendant.RulesCallCEL, and the
// chart smoke on a real gateway) are tested against this one table, so
// they cannot drift.
type rulesArgsCase struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
	Want bool           `json:"want"`
}

func rulesArgsCases(t *testing.T) []rulesArgsCase {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "rules-args.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []rulesArgsCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("testdata/rules-args.json holds no case")
	}
	return cases
}

// get_rules on a metrics connector: the alerting rules only, never the
// firing alerts, never another Prometheus or tenant (spec 10 §4, §8).
func TestRulesToolArgs(t *testing.T) {
	metrics := Endpoint{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics}, StateTools: map[string]bool{RulesTool: true}}
	cases := rulesArgsCases(t)
	// The canary is the table's own row, refused: the gateway's rule is
	// tested against it with the rest, so a rule that admits it cannot pass.
	canary := slices.IndexFunc(cases, func(c rulesArgsCase) bool { return c.Name == "the canary" })
	if canary < 0 || cases[canary].Want || !cmp.Equal(cases[canary].Args, canaryArgs()) {
		t.Errorf("testdata/rules-args.json's row \"the canary\" is not canaryArgs(), refused")
	}
	for _, tt := range cases {
		t.Run(tt.Name, func(t *testing.T) {
			if got := metrics.Allowed(RulesTool, tt.Args); got != tt.Want {
				t.Errorf("Allowed(%v) = %v, want %v", tt.Args, got, tt.Want)
			}
		})
	}
	ok := map[string]any{"type": "alert", "exclude_alerts": true}
	with := func(k string, v any) map[string]any { a := maps.Clone(ok); a[k] = v; return a }
	tests := []struct {
		name string
		ep   Endpoint
		args map[string]any
		want bool
	}{
		{"by name, as Go strings", metrics, with("rule_name", []string{"HighErrorRate"}), true},
		{"by group, as Go strings", metrics, with("rule_group", []string{"corpus-12"}), true},
		{"not a state tool", Endpoint{Types: metrics.Types}, ok, false},
		{"on a cluster connector", Endpoint{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, StateTools: metrics.StateTools}, ok, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.ep.Allowed(RulesTool, tt.args); got != tt.want {
				t.Errorf("Allowed = %v, want %v", got, tt.want)
			}
		})
	}
}
