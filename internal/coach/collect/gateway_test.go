// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build guardcorpus

package collect_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// metricsServer is the server behind the gateway: it keeps the calls.
type metricsServer struct {
	mu    sync.Mutex
	calls []map[string]any
}

func (s *metricsServer) handle(args map[string]any) (string, any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, args)
	return "ok", nil, false
}

// take returns the calls since the last take.
func (s *metricsServer) take() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.calls
	s.calls = nil
	return out
}

// denying is a server in front of another that answers a tools/call with a
// 403 of its own, once it is told the body to give, and nothing otherwise.
func denying(t *testing.T, server string) (string, *atomic.Pointer[string]) {
	t.Helper()
	target, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	var body atomic.Pointer[string]
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(&url.URL{Scheme: target.Scheme, Host: target.Host})
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(sent))
		if says := body.Load(); says != nil && bytes.Contains(sent, []byte(`"`+toolsCall+`"`)) {
			if strings.HasPrefix(*says, "{") {
				w.Header().Set("Content-Type", "application/json")
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, *says)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + target.Path, &body
}

// startGateway runs the pinned image with the routes, by path: each has the
// rule (none when empty) and its tool list, in front of the server.
func startGateway(t *testing.T, server string, rules map[string][2]string) string {
	t.Helper()
	target, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	// The container reaches the host on another address than the test
	// server's own, which it refuses by its Host.
	l, err := net.Listen("tcp", "0.0.0.0:0") //nolint:gosec // the gateway's container reaches it through the host
	if err != nil {
		t.Fatal(err)
	}
	proxy := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(&url.URL{Scheme: target.Scheme, Host: target.Host})
	}}}
	go func() { _ = proxy.Serve(l) }()
	t.Cleanup(func() { _ = proxy.Close() })

	upstream := fmt.Sprintf("http://host.docker.internal:%d/mcp", l.Addr().(*net.TCPAddr).Port)
	const kind = "mcp"
	list := make([]any, 0, len(rules))
	for path, r := range rules {
		policies := map[string]any{"mcpAuthorization": map[string]any{"rules": []any{r[1]}}}
		if r[0] != "" {
			policies["authorization"] = map[string]any{"rules": []any{map[string]any{"require": r[0]}}}
		}
		list = append(list, map[string]any{
			"matches":  []any{map[string]any{"path": map[string]any{"exact": path}}},
			"policies": policies,
			"backends": []any{map[string]any{kind: map[string]any{"targets": []any{map[string]any{"name": "metrics", kind: map[string]any{"host": upstream}}}}}},
		})
	}
	raw, err := yaml.Marshal(map[string]any{"binds": []any{map[string]any{"port": 4000, "listeners": []any{map[string]any{"routes": list}}}}})
	if err != nil {
		t.Fatal(err)
	}
	// The gateway replaces the variables of its file ("$1" is one), and only
	// there: in a cluster its controller sends the rule as it is.
	raw = []byte(strings.ReplaceAll(string(raw), "$", "$$"))
	// The image runs as a user of its own: it reads the config only if all
	// may. It holds no secret.
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // as above
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), raw, 0o644); err != nil { //nolint:gosec // as above
		t.Fatal(err)
	}
	versions, err := os.ReadFile("../../../hack/versions.env")
	if err != nil {
		t.Fatal(err)
	}
	pin := regexp.MustCompile(`(?m)^AGENTGATEWAY_VERSION=(\S+)$`).FindSubmatch(versions)
	if pin == nil {
		t.Fatal("AGENTGATEWAY_VERSION is not in hack/versions.env")
	}
	image := "cr.agentgateway.dev/agentgateway:" + string(pin[1])
	out, err := exec.Command("docker", "run", "-d", "--add-host", "host.docker.internal:host-gateway", "-p", "127.0.0.1::4000", //nolint:gosec // the pinned image
		"-v", dir+":/config:ro", image, "-f", "/config/config.yaml").Output()
	if err != nil {
		t.Fatalf("docker run %s: %v", image, err)
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", id).Run() }) //nolint:gosec // the container started above
	out, err = exec.Command("docker", "port", id, "4000/tcp").Output()     //nolint:gosec // as above
	if err != nil {
		logs, _ := exec.Command("docker", "logs", id).CombinedOutput() //nolint:gosec // as above
		t.Fatalf("%s exited: %v\n%s", image, err, logs)
	}
	address := "http://" + strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if res, err := http.Get(address + "/none"); err == nil { //nolint:gosec // the test's own gateway
			_ = res.Body.Close()
			t.Logf("the rule runs on %s", image)
			return address
		}
	}
	logs, _ := exec.Command("docker", "logs", id).CombinedOutput() //nolint:gosec // as above
	t.Fatalf("%s did not answer:\n%s", image, logs)
	return ""
}

// session is an MCP session on a route, spoken by hand so that a body goes
// out byte for byte.
type session struct{ url, id string }

func openSession(t *testing.T, at string) session {
	t.Helper()
	s := session{url: at}
	res, _ := s.post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolRevision+`","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("initialize on %s: %s", at, res.Status)
	}
	s.id = res.Header.Get("Mcp-Session-Id")
	s.post(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return s
}

func (s session) post(t *testing.T, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if s.id != "" {
		req.Header.Set("Mcp-Session-Id", s.id)
		req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolRevision)
	}
	res, err := http.DefaultClient.Do(req) //nolint:gosec // the test's own gateway
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(answer)
}

func callBody(tool, args string) string {
	return `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
}

// The routes, under the rule and without it, each with the tool listed and
// with none.
const (
	openPath, closedPath         = "/open", "/closed"
	noRulePath, noRuleClosedPath = "/no-rule", "/no-rule-closed"
)

// The rendered rule on the pinned gateway's own engine, with no cluster
// (make guard-corpus; needs Docker): the whole table, what goes around it,
// and the canaries.
func TestCoachRouteOnTheGateway(t *testing.T) {
	r := scopeRule(t, tableScope...)
	rule, admitted, closed := routes.CallsExpression(r.CEL()), routes.Expression([]string{collect.QueryTool}), routes.Expression(nil)
	upstream := &metricsServer{}
	tools := []mcptest.ToolSpec{{Name: collect.QueryTool, ReadOnly: true, Handle: upstream.handle}, {Name: rangeTool, ReadOnly: true, Handle: upstream.handle}}
	server, denies := denying(t, mcptest.Start(t, tools...).URL)
	at := startGateway(t, server, map[string][2]string{
		openPath: {rule, admitted}, closedPath: {rule, closed},
		noRulePath: {"", admitted}, noRuleClosedPath: {"", closed},
		// A tool list that would admit every tool: the rule holds alone.
		"/rule-alone": {rule, "true"},
		"/largest":    {routes.CallsExpression(scopeRule(t, largestScope()...).CEL()), admitted},
	})
	open, shut, alone := openSession(t, at+openPath), openSession(t, at+closedPath), openSession(t, at+"/rule-alone")
	good := queryArgs(t, collect.QueryCPU, shop, time.Hour)
	text, err := json.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("table", func(t *testing.T) {
		for _, tc := range readTable(t) {
			body := callBody(collect.QueryTool, tc.Args)
			res, answer := open.post(t, body)
			calls := upstream.take()
			if !tc.Want {
				if res.StatusCode != http.StatusForbidden || len(calls) != 0 {
					t.Errorf("%s: %s, %d calls reached the server, want 403 and none", tc.Name, res.Status, len(calls))
				}
			} else {
				var args map[string]any
				if err := json.Unmarshal([]byte(tc.Args), &args); err != nil {
					t.Fatal(err)
				}
				if res.StatusCode != http.StatusOK || len(calls) != 1 {
					t.Errorf("%s: %s, %d calls reached the server: %s", tc.Name, res.Status, len(calls), answer)
				} else if diff := gocmp.Diff(args, calls[0]); diff != "" {
					t.Errorf("%s: the server got other arguments (-judged +got):\n%s", tc.Name, diff)
				}
			}
			// On the closed route the rule answers first, so the table
			// tells the same there.
			res, answer = shut.post(t, body)
			if n := len(upstream.take()); n != 0 {
				t.Errorf("%s: %d calls went through the closed route", tc.Name, n)
			}
			if passed := res.StatusCode == http.StatusBadRequest && strings.Contains(answer, "-32602"); passed != tc.Want || !passed && res.StatusCode != http.StatusForbidden {
				t.Errorf("%s: %s on the closed route: %s", tc.Name, res.Status, answer)
			}
		}
	})

	t.Run("around", func(t *testing.T) { goAround(t, upstream, open, alone, string(text)) })

	t.Run("the largest scope", func(t *testing.T) {
		s := openSession(t, at+"/largest")
		for ns, want := range map[string]int{largestScope()[63]: http.StatusOK, shop: http.StatusForbidden} {
			args, err := json.Marshal(queryArgs(t, collect.QueryOOMKilled, ns, time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if res, answer := s.post(t, callBody(collect.QueryTool, string(args))); res.StatusCode != want {
				t.Errorf("namespace %s: %s: %.200s", ns, res.Status, answer)
			}
			upstream.take()
		}
	})

	t.Run("client", func(t *testing.T) {
		c := &mcp.Client{HTTP: &http.Client{Timeout: 20 * time.Second}}
		ep := metricsEndpoint(r)
		canary, err := collect.CanaryArgs(shop)
		if err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]mcp.CanaryVerdict{openPath: mcp.CanaryRefused, closedPath: mcp.CanaryRefused, noRulePath: mcp.CanaryLetThrough, noRuleClosedPath: mcp.CanaryClosed} {
			ep.URL = at + path
			if got, status := c.QueryCanaries(t.Context(), ep, canary, nil); got != want {
				t.Errorf("the canaries on %s: %s (%d), want %s", path, got, status, want)
			}
			upstream.take()
		}
		// A server that refuses the calls itself proves nothing of the rule.
		for _, says := range []string{"denied", `{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"denied"}}`} {
			denies.Store(&says)
			for path, want := range map[string]mcp.CanaryVerdict{openPath: mcp.CanaryRefused, closedPath: mcp.CanaryRefused, noRulePath: mcp.CanaryClosed, noRuleClosedPath: mcp.CanaryClosed} {
				ep.URL = at + path
				if got, status := c.QueryCanaries(t.Context(), ep, canary, nil); got != want {
					t.Errorf("the canaries on %s, the server answering 403 %.8q: %s (%d), want %s", path, says, got, status, want)
				}
			}
		}
		denies.Store(nil)
		ep.URL = at + openPath
		res, err := c.Call(t.Context(), ep, collect.QueryTool, good)
		if err != nil || res.Text != "ok" || len(upstream.take()) != 1 {
			t.Errorf("the client's own call: %+v, %v", res, err)
		}
		if tools, err := c.ListTools(t.Context(), ep); err != nil || len(tools) != 1 || tools[0].Name != collect.QueryTool {
			t.Errorf("the open route lists %v, %v", tools, err)
		}
	})
}

// goAround sends what is not one call of the query tool, or not one the
// gateway reads as such, on the open route and on one whose tool list
// admits every tool.
func goAround(t *testing.T, upstream *metricsServer, open, alone session, good string) {
	t.Helper()
	call := callBody(collect.QueryTool, good)
	refused := map[string]string{
		anotherTool:                       callBody(rangeTool, good),
		"another tool's name last":        strings.Replace(call, `"arguments"`, `"name":"`+rangeTool+`","arguments"`, 1),
		"a tool's name in capitals":       callBody("Execute_Query", good),
		"no tool":                         `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"arguments":` + good + `}}`,
		"no params":                       `{"jsonrpc":"2.0","id":2,"method":"tools/call"}`,
		"arguments that are a list":       callBody(collect.QueryTool, "["+good+"]"),
		"arguments that are text":         callBody(collect.QueryTool, `"x"`),
		"no arguments":                    `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"execute_query"}}`,
		"arguments repeated, a bad last":  strings.Replace(call, `"arguments":`, `"arguments":`+good+`,"arguments":{"query":"up"},"x":`, 1),
		"a batch":                         "[" + call + "]",
		"a batch of a good and a bad one": "[" + call + "," + callBody(rangeTool, good) + "]",
		"two messages":                    call + "\n" + callBody(rangeTool, good),
		"not JSON":                        "query=up",
		"resources/list":                  `{"jsonrpc":"2.0","id":2,"method":"resources/list"}`,
		"prompts/list":                    `{"jsonrpc":"2.0","id":2,"method":"prompts/list"}`,
		"a method that is not one":        `{"jsonrpc":"2.0","id":2,"method":"tools/Call","params":{"name":"execute_query","arguments":{"query":"up"}}}`,
	}
	for name, body := range refused {
		for _, s := range []session{open, alone} {
			if res, answer := s.post(t, body); res.StatusCode < 400 || len(upstream.take()) != 0 {
				t.Errorf("%s on %s: %s: %.200s", name, s.url, res.Status, answer)
			} else {
				t.Logf("%s: %d", name, res.StatusCode)
			}
		}
	}
	if res, answer := alone.post(t, call); res.StatusCode != http.StatusOK || len(upstream.take()) != 1 {
		t.Errorf("an admitted call: %s: %s", res.Status, answer)
	}
	// The gateway inspects 2 MiB of a body and refuses a longer one. Both
	// are at the bound: the answer to a body much longer may come, and the
	// connection close, while it is still being sent, and a write that fails
	// then, or on that connection's next call, says nothing of a refusal.
	padded := func(size int) string {
		with := func(x string) string {
			return strings.Replace(call, `"params":{`, `"params":{"_meta":{"x":"`+x+`"},`, 1)
		}
		return with(strings.Repeat("a", size-len(with(""))))
	}
	const inspected = 2 << 20
	if res, answer := alone.post(t, padded(inspected+1)); res.StatusCode != http.StatusForbidden || len(upstream.take()) != 0 {
		t.Errorf("a body past what is inspected: %s: %.200s", res.Status, answer)
	}
	if res, answer := alone.post(t, padded(inspected)); res.StatusCode != http.StatusOK || len(upstream.take()) != 1 {
		t.Errorf("one inspected whole: %s: %.200s", res.Status, answer)
	}
}
