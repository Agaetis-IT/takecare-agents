// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"bytes"
	"context"
	"fmt"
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

	"github.com/go-logr/logr/funcr"
	"github.com/google/go-cmp/cmp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// The Mécano's model route admits its agent alone; every MCP route, the
// collector's and the propose route included, its agent and the operator;
// its A2A route the operator alone, applied at once (ADR 0030, decision
// 5; lot B3).
func TestBibRoutes(t *testing.T) {
	m := &v1alpha1.TakeCareMecano{Name: "m", Namespace: "takecare-system"}
	b := binding{routes: []routes.MCP{{Connector: "cluster"}, {Connector: "propose"}, {Connector: "releases"}}}
	const agent, op = "AGENT", "OP"
	got := bibRoutes(RoleOf(m), b, "default", agent, op)
	want := []roleagent.Route{
		{Name: "role-mecano-1-m-model-7-default", Subjects: []string{agent}},
		{Name: "role-mecano-1-m-a2a", Subjects: []string{op}, OperatorOnly: true},
		{Name: "role-mecano-1-m-mcp-7-cluster", Subjects: []string{op, agent}},
		{Name: "role-mecano-1-m-mcp-7-propose", Subjects: []string{op, agent}},
		{Name: "role-mecano-1-m-mcp-8-releases", Subjects: []string{op, agent}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("routes and subjects (-want +got):\n%s", diff)
	}
}

// sentinelToken is the operator's token in this test: it must reach the
// gateway on the propose canary once the route's Bib is in force, and
// never a log line, a span or an error.
const sentinelToken = "sentinel-operator-token-9c2e"

// The propose canary presents the operator's token once the route's Bib
// policy is in force, and only then (open question 4); a 403 from the
// rule is the canary refused (AC 6); the token reaches no log line and
// no span, a failed read included.
func TestProposeCanaryWithTheOperatorToken(t *testing.T) {
	var mu sync.Mutex
	var bearers []string
	server := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.ProposeTool})
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: target.Scheme, Host: target.Host})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		bearers = append(bearers, r.Header.Get("Authorization"))
		mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.Contains(body, []byte(`"tools/call"`)) {
			http.Error(w, "authorization failed", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(gw.Close)
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte(sentinelToken), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &v1alpha1.TakeCareMecano{Name: "m", Namespace: "takecare-system"}
	route := routes.MCPRouteName(RoleOf(m), "propose")

	var logs strings.Builder
	ctx := log.IntoContext(context.Background(), funcr.New(func(prefix, args string) { logs.WriteString(prefix + " " + args + "\n") }, funcr.Options{Verbosity: 9}))
	spans := tracetest.NewInMemoryExporter()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	scheme.AddKnownTypeWithName(bib.PolicyGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(bib.PolicyGVK.GroupVersion().WithKind(bib.PolicyGVK.Kind+"List"), &unstructured.UnstructuredList{})
	run := func(path string, inForce bool) mcp.CanaryVerdict {
		t.Helper()
		b := fake.NewClientBuilder().WithScheme(scheme)
		if inForce {
			p := bib.AgentPolicy(m.Namespace, route, bib.Keys{Issuer: "https://k", JWKS: "{}"}, []string{"OP"})
			p.SetGeneration(1)
			p.Object["status"] = map[string]any{"ancestors": []any{map[string]any{"conditions": []any{map[string]any{
				"type": "Accepted", "status": "True", "reason": "Accepted", "observedGeneration": int64(1),
			}}}}}
			b = b.WithObjects(p)
		}
		w := &Runner{
			Client: b.Build(), Canary: &mcp.Client{HTTP: gw.Client(), Bib: bib.TokenSource{Path: path}},
			Tracer: sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)).Tracer("test"),
		}
		return w.canary(ctx, m, "propose", gw.URL+"/mcp")
	}

	if v := run(token, false); v != mcp.CanaryRefused {
		t.Errorf("before the Bib: %s, want refused", v)
	}
	mu.Lock()
	for _, b := range bearers {
		if b != "" {
			t.Errorf("a bearer was sent before the route's Bib is in force: %q", b)
		}
	}
	bearers = nil
	mu.Unlock()

	if v := run(token, true); v != mcp.CanaryRefused {
		t.Errorf("with the Bib: %s, want refused (403 from the rule)", v)
	}
	mu.Lock()
	if len(bearers) == 0 || bearers[0] != "Bearer "+sentinelToken {
		t.Errorf("bearers %q, want the operator's token", bearers)
	}
	mu.Unlock()

	missing := filepath.Join(dir, "gone")
	if v := run(missing, true); v != mcp.CanaryPending {
		t.Errorf("no token file: %s, want pending", v)
	}

	var seen strings.Builder
	for _, s := range spans.GetSpans() {
		fmt.Fprintf(&seen, "%s %v %v %v\n", s.Name, s.Attributes, s.Status, s.Events)
	}
	for what, text := range map[string]string{"logs": logs.String(), "spans": seen.String()} {
		if strings.Contains(text, sentinelToken) {
			t.Errorf("the operator's token appears in the %s", what)
		}
	}
	if len(spans.GetSpans()) == 0 {
		t.Error("no span recorded: the check did not run")
	}
}
