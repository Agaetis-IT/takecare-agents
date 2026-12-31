// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

// secretive is an address whose user, password and query are not to be
// shown.
func secretive(address string) string {
	return strings.Replace(address, "://", "://someone:hunter@", 1) + "?key=hunter"
}

// said is every condition's message, which must hold no part of secretive.
func said(t *testing.T, st *status) string {
	t.Helper()
	all := make([]string, 0, len(st.conditions))
	for _, c := range st.conditions {
		all = append(all, c.Type+": "+c.Message)
	}
	out := strings.Join(all, "\n")
	if strings.Contains(out, "hunter") || strings.Contains(out, "someone") {
		t.Errorf("the conditions show the address as written:\n%s", out)
	}
	return out
}

// Discovery names the server by its scheme, host and path, reached or not.
func TestDiscoveryNamesTheAddressAlone(t *testing.T) {
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: toolPodsList, ReadOnly: true})
	r := &Reconciler{MCP: &mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}}
	for address, want := range map[string]string{
		srv.URL:                  "tools/list succeeded at " + srv.URL,
		"http://127.0.0.1:1/mcp": "connect at http://127.0.0.1:1/mcp: the connection was refused",
	} {
		st := &status{}
		r.discover(t.Context(), &v1alpha1.TakeCareConnector{}, st, mcp.Endpoint{URL: secretive(address)})
		if got := said(t, st); !strings.Contains(got, want) {
			t.Errorf("conditions:\n%s\nwant %q", got, want)
		}
	}
}

// The front's guard is asked at its own address only, and an answer that
// never came is said without the address.
func TestTheGuardsAddressIsNotShown(t *testing.T) {
	var reached atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Store(true)
		_, _ = w.Write([]byte(cleanGuard))
	}))
	defer elsewhere.Close()
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, secretive(elsewhere.URL), http.StatusFound)
	}))
	defer away.Close()
	for address, want := range map[string]string{
		"http://127.0.0.1:1/mcp":          "no verdict: the connection was refused",
		"http://hunter.invalid:1x/hunter": "no verdict: the connector's url is not a URL",
		away.URL:                          "no verdict: HTTP 302",
	} {
		c := &v1alpha1.TakeCareConnector{}
		c.Spec.MCP.URL, c.Spec.Kubernetes = secretive(address), &v1alpha1.KubernetesSpec{}
		st := &status{}
		(&Reconciler{}).remoteGuard(t.Context(), c, &http.Client{Timeout: 5 * time.Second}, st)
		if got := said(t, st); !strings.HasSuffix(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
	if reached.Load() {
		t.Error("the redirect was followed")
	}
}
