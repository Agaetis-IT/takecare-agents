// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

// methodInitialize is MCP's first request.
const methodInitialize = "initialize"

// A server that never answers a GET holds no call: the client opens no
// standalone stream, which go-sdk waits for, detached from the call's
// context.
func TestAServerThatNeverAnswersAGet(t *testing.T) {
	const wait = 2 * time.Second
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: toolPost, Reply: "ok"})
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var gets atomic.Int64
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: target.Scheme, Host: target.Host})
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			gets.Add(1)
			<-r.Context().Done()
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer front.Close()
	c := &Client{HTTP: &http.Client{Timeout: wait}}
	ep := Endpoint{URL: front.URL + target.Path, Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}}
	for name, call := range map[string]func() error{
		"Call":      func() error { _, err := c.Call(t.Context(), ep, toolPost, map[string]any{}); return err },
		"ListTools": func() error { _, err := c.ListTools(t.Context(), ep); return err },
		"a canary": func() error {
			if v, _ := c.canary(t.Context(), ep, toolPost, map[string]any{}); v != CanaryLetThrough {
				return errors.New("the canary is " + string(v))
			}
			return nil
		},
	} {
		start := time.Now()
		if err := call(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if took := time.Since(start); took >= wait {
			t.Errorf("%s took %v", name, took)
		}
	}
	if n := gets.Load(); n != 0 {
		t.Errorf("%d GET requests", n)
	}
}

// Every list of tools and every canary is held to its bound, and a list says
// so.
func TestCoachBodyOfAListAndACanary(t *testing.T) {
	const wait = 30 * time.Second
	large := strings.Repeat("x", maxBody+1)
	server := sdk.NewServer(&sdk.Implementation{Name: "large", Version: "0"}, nil)
	server.AddTool(&sdk.Tool{Name: toolPodsList, Description: large, InputSchema: objectSchema()}, nil)
	lists := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{Stateless: true}))
	defer lists.Close()
	answers := mcptest.Start(t, mcptest.ToolSpec{Name: toolPodsList, Reply: large})
	c := &Client{HTTP: &http.Client{Timeout: wait}}
	for _, coach := range []bool{true, false} {
		tools, err := c.ListTools(t.Context(), Endpoint{URL: lists.URL, Coach: coach})
		if !errors.Is(err, ErrCoachBody) || tools != nil {
			t.Errorf("Coach %t: %d tools, %v", coach, len(tools), err)
		}
		if v, code := c.canary(t.Context(), Endpoint{URL: answers.URL, Coach: coach}, toolPodsList, map[string]any{}); v != CanaryPending || code != http.StatusOK {
			t.Errorf("Coach %t: the canary is %s (%d), want %s", coach, v, code, CanaryPending)
		}
	}
}

// listing serves these tools, perPage a page, and the address of the server.
func listing(t *testing.T, perPage int, tools ...string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct{ Cursor string }
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := `{"protocolVersion":"` + ProtocolRevision + `","capabilities":{"tools":{}},"serverInfo":{"name":"list","version":"0"}}`
		if req.Method == "tools/list" {
			from, _ := strconv.Atoi(req.Params.Cursor)
			to, next := from+perPage, ""
			if to < len(tools) {
				next = strconv.Itoa(to)
			}
			result = fmt.Sprintf(`{"tools":[%s],"nextCursor":%q}`, strings.Join(tools[from:min(to, len(tools))], ","), next)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// named are n tools whose names are size bytes long.
func named(n, size int) []string {
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, fmt.Sprintf(`{"name":"%0*d","inputSchema":{"type":"object"}}`, size, i))
	}
	return out
}

// dense is a tool whose schema is size bytes of the smallest objects, the
// form that takes the most memory for its bytes.
func dense(size int) string {
	const one = `{"":1}`
	return `{"name":"dense","inputSchema":{"type":"object","enum":[` + strings.TrimSuffix(strings.Repeat(one+",", size/(len(one)+1)), ",") + `]}}`
}

// A list is taken whole up to its bounds, and not at all past one of them:
// its bytes, its tools over all its pages, and the length of a name.
func TestAListOfToolsIsBounded(t *testing.T) {
	c := &Client{HTTP: &http.Client{Timeout: 30 * time.Second}}
	for name, tc := range map[string]struct {
		tools   []string
		perPage int
		want    error
	}{
		"as many tools, with names as long, as admitted": {named(maxTools, maxToolName), maxTools, nil},
		"one tool more":                 {named(maxTools+1, 4), maxTools + 1, errListTools},
		"one tool more, on a last page": {named(maxTools+1, 4), 100, errListTools},
		"a name one byte longer":        {named(1, maxToolName+1), 1, errToolName},
		"a dense schema":                {[]string{dense(maxListBody / 2)}, 1, nil},
		"a dense schema past the bytes": {[]string{dense(maxListBody)}, 1, ErrCoachBody},
		"the bytes over the pages":      {[]string{dense(maxListBody / 2), dense(maxListBody / 2), dense(maxListBody / 2)}, 1, ErrCoachBody},
	} {
		t.Run(name, func(t *testing.T) {
			tools, err := c.ListTools(t.Context(), Endpoint{URL: listing(t, tc.perPage, tc.tools...)})
			if !errors.Is(err, tc.want) || (tc.want == nil && len(tools) != len(tc.tools)) || (tc.want != nil && tools != nil) {
				t.Errorf("%d tools of %d, error %v, want %v", len(tools), len(tc.tools), err, tc.want)
			}
		})
	}
}

// Every call is held to a bound: a short one for a post, whatever else the
// connector is, and for one entry of the Map, a longer one for an entry at a
// date, that of an object for the others.
func TestEveryCallIsBounded(t *testing.T) {
	c := &Client{HTTP: &http.Client{Timeout: 30 * time.Second}}
	report := Endpoint{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}}
	both := Endpoint{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorReport, v1alpha1.ConnectorTickets}}
	theMap := Endpoint{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMap}, ReadTools: map[string]bool{MapEntryTool: true, MapListTool: true}}
	for name, tc := range map[string]struct {
		ep   Endpoint
		tool string
		args map[string]any
		size int
		past bool
	}{
		"a post":                              {report, toolPost, nil, maxShortBody / 2, false},
		"a post past its bound":               {report, toolPost, nil, maxShortBody, true},
		"a post of a connector of two types":  {both, toolPost, nil, maxShortBody / 2, false},
		"one past its bound":                  {both, toolPost, nil, maxShortBody, true},
		"an entry of the Map":                 {theMap, MapEntryTool, nil, maxShortBody / 2, false},
		"an entry past its bound":             {theMap, MapEntryTool, nil, maxShortBody, true},
		"an entry at a date":                  {theMap, MapListTool, map[string]any{"key": "service/a"}, maxEntryBody - 4<<10, false},
		"an entry at a date past its bound":   {theMap, MapListTool, map[string]any{"key": "service/a"}, maxEntryBody, true},
		"the Map's index":                     {theMap, MapListTool, map[string]any{"date": "2026-12-31"}, maxBody / 2, false},
		"the Map's index past the long bound": {theMap, MapListTool, map[string]any{"date": "2026-12-31"}, maxBody, true},
	} {
		t.Run(name, func(t *testing.T) {
			tc.ep.URL = mcptest.Start(t, mcptest.ToolSpec{Name: tc.tool, ReadOnly: true, Reply: strings.Repeat("x", tc.size)}).URL
			res, err := c.Call(t.Context(), tc.ep, tc.tool, tc.args)
			if errors.Is(err, ErrCoachBody) != tc.past || (!tc.past && (err != nil || len(res.Text) != tc.size)) {
				t.Errorf("%d bytes read, error %v, want it past the bound: %t", len(res.Text), err, tc.past)
			}
		})
	}
}

// A call and a canary whose caller set no deadline end at the client's,
// whatever a server that ends each stream with one more to resume does; a
// caller's own deadline stands.
func TestACallHasADeadline(t *testing.T) {
	var streams atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch {
		case req.Method == methodInitialize:
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":%q,"capabilities":{"tools":{}},"serverInfo":{"name":"s","version":"0"}}}`, req.ID, ProtocolRevision)
		case r.Method == http.MethodGet || req.Method == "tools/call":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "id: %d\nretry: 1\ndata: \n\n", streams.Add(1))
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer srv.Close()
	ep := Endpoint{URL: srv.URL, Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}}
	c := &Client{HTTP: &http.Client{Timeout: 5 * time.Second}, Timeout: 300 * time.Millisecond}
	guard, cancel := context.WithCancel(t.Context())
	defer time.AfterFunc(10*time.Second, cancel).Stop() // without a deadline of its own, the call would not end
	if _, err := c.Call(guard, ep, toolPost, nil); !errors.Is(err, context.DeadlineExceeded) || streams.Load() < 2 {
		t.Errorf("after %d streams: %v", streams.Load(), err)
	}
	if v, _ := c.canary(guard, ep, toolPost, map[string]any{}); v != CanaryPending || guard.Err() != nil {
		t.Errorf("the canary is %s, stopped by the test: %v", v, guard.Err())
	}
	longer, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	start := time.Now()
	if _, err := c.Call(longer, ep, toolPost, nil); err == nil || time.Since(start) < 900*time.Millisecond {
		t.Errorf("the caller's second was cut to %v: %v", time.Since(start), err)
	}
}

// The bound holds from the handshake on: a call whose connect passes it ends
// there, at once, and says so with the server's address and nothing the
// server answered.
func TestAConnectPastTheBound(t *testing.T) {
	const wait = 30 * time.Second
	var after atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method != methodInitialize {
			after.Add(1)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":%q,"capabilities":{"tools":{}},"serverInfo":{"name":"hunter%s","version":"0"}}}`,
			req.ID, ProtocolRevision, strings.Repeat("x", maxBody))
	}))
	defer srv.Close()
	c := &Client{HTTP: &http.Client{Timeout: wait}}
	ep := Endpoint{URL: secretive(srv.URL), Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}}
	coach := Endpoint{
		URL: ep.URL, Coach: true, Namespaces: []string{scoped}, StateTools: map[string]bool{collectorList: true},
		Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster},
	}
	start := time.Now()
	_, listed := c.ListTools(t.Context(), ep)
	_, called := c.Call(t.Context(), coach, collectorList, map[string]any{kAPIVersion: "v1", kKind: kindLimits, kNamespace: scoped})
	_, posted := c.Call(t.Context(), ep, toolPost, nil)
	for step, err := range map[string]error{"ListTools": listed, "a Coach's call": called, "a post": posted} {
		if want := "connect at " + srv.URL + "/mcp: " + ErrCoachBody.Error(); !errors.Is(err, ErrCoachBody) || err.Error() != want {
			t.Errorf("%s: error %v, want %q", step, err, want)
		}
	}
	if n := after.Load(); n != 0 {
		t.Errorf("%d requests after the connect", n)
	}
	if took := time.Since(start); took > wait/2 {
		t.Errorf("the three calls took %v", took)
	}
}
