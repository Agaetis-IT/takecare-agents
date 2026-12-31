// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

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

// Every list of tools is held to the bound of one call, and says so; of the
// canaries, a Coach endpoint's alone.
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
		want := CanaryLetThrough
		if coach {
			want = CanaryPending
		}
		if v, code := c.canary(t.Context(), Endpoint{URL: answers.URL, Coach: coach}, toolPodsList, map[string]any{}); v != want || code != http.StatusOK {
			t.Errorf("Coach %t: the canary is %s (%d), want %s", coach, v, code, want)
		}
	}
}

// The bound holds from the handshake on: a call whose connect passes it ends
// there, at once, and says so with the server's address and nothing the
// server answered. A call on another endpoint has no such bound.
func TestAConnectPastTheBound(t *testing.T) {
	const wait = 30 * time.Second
	var after atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method != "initialize" {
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
	_, called := c.Call(t.Context(), coach, collectorList, map[string]any{kAPIVersion: "v1", kKind: "LimitRange", kNamespace: scoped})
	for step, err := range map[string]error{"ListTools": listed, "a Coach's call": called} {
		if want := "connect at " + srv.URL + "/mcp: " + ErrCoachBody.Error(); !errors.Is(err, ErrCoachBody) || err.Error() != want {
			t.Errorf("%s: error %v, want %q", step, err, want)
		}
	}
	if n := after.Load(); n != 0 {
		t.Errorf("%d requests after the connect", n)
	}
	if took := time.Since(start); took > wait/2 {
		t.Errorf("the two calls took %v", took)
	}
	// Unbounded, the same handshake is read whole: the next request is sent.
	_, _ = c.Call(t.Context(), ep, toolPost, nil)
	if after.Load() == 0 {
		t.Error("another endpoint's connect was held to the bound")
	}
}
