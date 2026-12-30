// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// secretive is an address whose user, password and query are not to be
// shown.
func secretive(address string) string {
	return strings.Replace(address, "://", "://someone:hunter@", 1) + "/mcp?key=hunter"
}

// A failed call names its server by scheme, host and path, and its failure
// by a class, whatever go-sdk, the HTTP client or the server says.
func TestAFailedCallNamesNoMoreThanTheAddress(t *testing.T) {
	serve := func(h http.HandlerFunc) string {
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		return srv.URL
	}
	slow := serve(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // read whole, or the client's leaving is not seen
		<-r.Context().Done()
	})
	c := &Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
	hasty := &Client{HTTP: &http.Client{Timeout: 100 * time.Millisecond}}
	for name, tc := range map[string]struct {
		client  *Client
		address string
		want    string
	}{
		"refused": {c, "http://127.0.0.1:1", "the connection was refused"},
		"slow":    {hasty, slow, "no answer in time"},
		"a status": {c, serve(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "hunter", http.StatusUnauthorized) }),
			"the server answered HTTP 401 Unauthorized"},
		"a redirect": {c, serve(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://hunter.example/", http.StatusFound)
		}),
			"the server answered HTTP 302 Found"},
		"a JSON-RPC error": {c, serve(func(w http.ResponseWriter, r *http.Request) {
			var req struct{ ID json.RawMessage }
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"hunter"}}`, req.ID)
		}), "the server answered the JSON-RPC error -32603"},
		"no MCP answer": {c, serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("hunter"))
		}), "the server's answer could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			ep := Endpoint{URL: secretive(tc.address), Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}}
			_, listed := tc.client.ListTools(t.Context(), ep)
			_, called := tc.client.Call(t.Context(), ep, toolPost, nil)
			for _, err := range []error{listed, called} {
				if want := "connect at " + tc.address + "/mcp: " + tc.want; err == nil || err.Error() != want {
					t.Errorf("error %v, want %q", err, want)
				}
			}
		})
	}
}

// pages serves a tools/list of one tool a page, more for ever, each page
// after wait, and counts the pages.
func pages(t *testing.T, wait time.Duration, asked *atomic.Int64) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := `{"protocolVersion":"` + ProtocolRevision + `","capabilities":{"tools":{}},"serverInfo":{"name":"pages","version":"0"}}`
		if req.Method == "tools/list" {
			n := asked.Add(1)
			select {
			case <-time.After(wait):
			case <-r.Context().Done():
			}
			result = fmt.Sprintf(`{"tools":[{"name":"t%d","inputSchema":{"type":"object"}}],"nextCursor":"c%d"}`, n, n)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A server that always has one more page ends the list at the bound of
// pages or of time, with an error and no part of the list.
func TestAListOfToolsEnds(t *testing.T) {
	var asked atomic.Int64
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c := &Client{HTTP: &http.Client{Timeout: 10 * time.Second}}
	tools, err := c.ListTools(ctx, Endpoint{URL: secretive(pages(t, 0, &asked))})
	if !errors.Is(err, errListPages) || tools != nil || asked.Load() != maxListPages || strings.Contains(err.Error(), "hunter") {
		t.Errorf("%d tools after %d pages, error %v", len(tools), asked.Load(), err)
	}
	c.ListTimeout = 300 * time.Millisecond
	tools, err = c.ListTools(ctx, Endpoint{URL: pages(t, 50*time.Millisecond, &asked)})
	if !errors.Is(err, context.DeadlineExceeded) || tools != nil || !strings.HasSuffix(err.Error(), ": no answer in time") {
		t.Errorf("%d tools, error %v", len(tools), err)
	}
}
