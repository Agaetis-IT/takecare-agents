// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

// sentinel is the operator's token in these tests: it must reach the
// gateway on every request of a Bib endpoint, and nothing else.
const sentinel = "sentinel-operator-token-4b1d"

// bearers is a gateway in front of the server that records each
// request's method and Authorization header, and answers a tools/call
// with forbid's status when set.
type bearers struct {
	mu   sync.Mutex
	seen []string
	url  string
}

func (b *bearers) all() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.seen...)
}

func recordingGateway(t *testing.T, server string, forbid bool) *bearers {
	t.Helper()
	target, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	b := &bearers{}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: target.Scheme, Host: target.Host})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		b.seen = append(b.seen, r.Method+" "+r.Header.Get("Authorization"))
		b.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if forbid && bytes.Contains(body, []byte(`"tools/call"`)) {
			http.Error(w, "authorization failed", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	b.url = srv.URL + target.Path
	return b
}

func tokenFile(t *testing.T, token string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A Bib endpoint carries the operator's token on every request of its
// session, the canaries' included; any other endpoint never does.
func TestBibEndpointCarriesTheToken(t *testing.T) {
	server := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.RulesTool, ReadOnly: true, Reply: "rules"})
	c := &mcp.Client{HTTP: http.DefaultClient, Bib: bib.TokenSource{Path: tokenFile(t, sentinel)}}
	ctx := context.Background()

	gw := recordingGateway(t, server.URL, false)
	if _, err := c.ListTools(ctx, mcp.Endpoint{URL: gw.url, Bib: true}); err != nil {
		t.Fatal(err)
	}
	if v, _ := c.CallRuleCanary(ctx, mcp.Endpoint{URL: gw.url, Bib: true}); v != mcp.CanaryLetThrough {
		t.Fatalf("canary through an open gateway = %s", v)
	}
	seen := gw.all()
	if len(seen) == 0 {
		t.Fatal("no request reached the gateway")
	}
	for _, s := range seen {
		if !strings.HasSuffix(s, " Bearer "+sentinel) {
			t.Errorf("request %q does not carry the operator's token", s)
		}
	}

	plain := recordingGateway(t, server.URL, false)
	if _, err := c.ListTools(ctx, mcp.Endpoint{URL: plain.url}); err != nil {
		t.Fatal(err)
	}
	for _, s := range plain.all() {
		if strings.Contains(s, "Bearer") {
			t.Errorf("a connector endpoint carried a bearer: %q", s)
		}
	}
}

// AC 6: with the operator's token, a 403 from the call rule is the
// canary refused, on both canaries.
func TestBibCanariesRefusedByTheRule(t *testing.T) {
	server := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.RulesTool, ReadOnly: true}, mcptest.ToolSpec{Name: mcp.ProposeTool})
	c := &mcp.Client{HTTP: http.DefaultClient, Bib: bib.TokenSource{Path: tokenFile(t, sentinel)}}
	gw := recordingGateway(t, server.URL, true)
	if v, status := c.CallRuleCanary(context.Background(), mcp.Endpoint{URL: gw.url, Bib: true}); v != mcp.CanaryRefused || status != http.StatusForbidden {
		t.Errorf("call rule canary = %s %d, want refused 403", v, status)
	}
	if v, status := c.ProposeCanary(context.Background(), mcp.Endpoint{URL: gw.url, Bib: true}); v != mcp.CanaryRefused || status != http.StatusForbidden {
		t.Errorf("propose canary = %s %d, want refused 403", v, status)
	}
	for _, s := range gw.all() {
		if !strings.HasSuffix(s, " Bearer "+sentinel) {
			t.Errorf("request %q does not carry the operator's token", s)
		}
	}
}

// A Bib endpoint whose token cannot be read is never called, and the
// error names the path, never a token.
func TestBibEndpointWithoutToken(t *testing.T) {
	server := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.RulesTool, ReadOnly: true})
	gw := recordingGateway(t, server.URL, false)
	missing := filepath.Join(t.TempDir(), "token")
	for name, c := range map[string]*mcp.Client{
		"no token source": {HTTP: http.DefaultClient},
		"no token file":   {HTTP: http.DefaultClient, Bib: bib.TokenSource{Path: missing}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.ListTools(context.Background(), mcp.Endpoint{URL: gw.url, Bib: true})
			if err == nil {
				t.Fatal("ListTools without a token succeeded")
			}
			if v, _ := c.CallRuleCanary(context.Background(), mcp.Endpoint{URL: gw.url, Bib: true}); v != mcp.CanaryPending {
				t.Errorf("canary without a token = %s, want pending", v)
			}
			if c.Bib != nil && !strings.Contains(err.Error(), missing) {
				t.Errorf("error %q does not name the token's path", err)
			}
		})
	}
	if n := len(gw.all()); n != 0 {
		t.Errorf("%d requests reached the gateway without the token", n)
	}
}
