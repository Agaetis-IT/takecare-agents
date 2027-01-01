// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/callrule"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

// rulesReply is the fake get_rules answer of the canary's tests.
const rulesReply = "rules"

// A gateway in front of the server: it answers a tools/call with the
// test's status, or holds it past the client's timeout, and passes the
// session's other requests through.
func gateway(t *testing.T, server string, call func(w http.ResponseWriter) bool) string {
	t.Helper()
	return gatewayOf(t, server, func(w http.ResponseWriter, _ []byte) bool { return call != nil && call(w) })
}

// gatewayOf is a gateway whose answer may depend on the call's body.
func gatewayOf(t *testing.T, server string, call func(w http.ResponseWriter, body []byte) bool) string {
	t.Helper()
	target, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: target.Scheme, Host: target.Host})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.Contains(body, []byte(`"tools/call"`)) && call(w, body) {
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + target.Path
}

// What the gateway did with the canary, read from the tools/call's status.
func TestCallRuleCanary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		call   func(w http.ResponseWriter) bool
		want   mcp.CanaryVerdict
		status int
	}{
		{"refused by the rule", func(w http.ResponseWriter) bool {
			http.Error(w, "authorization failed", http.StatusForbidden)
			return true
		},
			mcp.CanaryRefused, http.StatusForbidden},
		{"let through to the server", nil, mcp.CanaryLetThrough, http.StatusOK},
		{"a server error", func(w http.ResponseWriter) bool { http.Error(w, "upstream", http.StatusBadGateway); return true },
			mcp.CanaryPending, http.StatusBadGateway},
		{"rate limited", func(w http.ResponseWriter) bool { http.Error(w, "limited", http.StatusTooManyRequests); return true },
			mcp.CanaryPending, http.StatusTooManyRequests},
		{"another refusal", func(w http.ResponseWriter) bool { http.Error(w, "no", http.StatusUnauthorized); return true },
			mcp.CanaryPending, http.StatusUnauthorized},
		{"refused by the route's tool list", func(w http.ResponseWriter) bool {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"unknown resource"}}`))
			return true
		}, mcp.CanaryClosed, http.StatusBadRequest},
		{"a 400 of another kind", func(w http.ResponseWriter) bool { http.Error(w, "bad", http.StatusBadRequest); return true },
			mcp.CanaryPending, http.StatusBadRequest},
		{"no answer before the timeout", func(http.ResponseWriter) bool { time.Sleep(2 * time.Second); return false },
			mcp.CanaryPending, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.RulesTool, ReadOnly: true, Reply: rulesReply})
			c := &mcp.Client{HTTP: &http.Client{Timeout: time.Second}}
			ep := mcp.Endpoint{URL: gateway(t, srv.URL, tc.call), Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics}, Addon: true}
			got, status := c.CallRuleCanary(t.Context(), ep)
			if got != tc.want || status != tc.status {
				t.Errorf("verdict %s (%d), want %s (%d)", got, status, tc.want, tc.status)
			}
		})
	}
}

// Without the rule, a server that answers 403 itself, as text or in the
// protocol, proves nothing: the canary to a tool no route lists is refused
// by the gateway's tool list, which the server never sees.
func TestCanaryServerForbids(t *testing.T) {
	answer := func(w http.ResponseWriter, code int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
	const denied = `{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"denied"}}`
	const unlisted = `{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"unknown resource"}}`
	c := &mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
	for tool, send := range map[string]func(ep mcp.Endpoint) (mcp.CanaryVerdict, int){
		mcp.RulesTool:   func(ep mcp.Endpoint) (mcp.CanaryVerdict, int) { return c.CallRuleCanary(t.Context(), ep) },
		mcp.ProposeTool: func(ep mcp.Endpoint) (mcp.CanaryVerdict, int) { return c.ProposeCanary(t.Context(), ep) },
	} {
		for _, tc := range []struct {
			name, body string
			rule       bool
			want       mcp.CanaryVerdict
			status     int
		}{
			{"no rule, the server's text", "denied", false, mcp.CanaryClosed, http.StatusBadRequest},
			{"no rule, the server's protocol", denied, false, mcp.CanaryClosed, http.StatusBadRequest},
			{"the rule", "authorization failed", true, mcp.CanaryRefused, http.StatusForbidden},
		} {
			t.Run(tool+"/"+tc.name, func(t *testing.T) {
				srv := mcptest.Start(t, mcptest.ToolSpec{Name: tool, ReadOnly: true})
				var called []string
				gate := gatewayOf(t, srv.URL, func(w http.ResponseWriter, body []byte) bool {
					var sent struct {
						Params struct {
							Name string `json:"name"`
						} `json:"params"`
					}
					if err := json.Unmarshal(body, &sent); err != nil {
						t.Error(err)
					}
					called = append(called, sent.Params.Name)
					if sent.Params.Name != tool && !tc.rule {
						answer(w, http.StatusBadRequest, unlisted)
					} else {
						answer(w, http.StatusForbidden, tc.body)
					}
					return true
				})
				if v, status := send(mcp.Endpoint{URL: gate}); v != tc.want || status != tc.status {
					t.Errorf("verdict %s (%d), want %s (%d)", v, status, tc.want, tc.status)
				}
				if want := []string{mcp.CanaryTool, tool}; !slices.Equal(called, want) {
					t.Errorf("the tools called are %v, want %v", called, want)
				}
			})
		}
	}
}

// The canary never reaches a server unseen: through an open route the
// server gets the call, and only the canary's fixed arguments.
func TestCallRuleCanaryArguments(t *testing.T) {
	var got map[string]any
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.RulesTool, ReadOnly: true, Handle: func(args map[string]any) (string, any, bool) {
		got = args
		return "rules", nil, false
	}})
	c := &mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
	if v, _ := c.CallRuleCanary(t.Context(), mcp.Endpoint{URL: srv.URL}); v != mcp.CanaryLetThrough {
		t.Fatalf("verdict %s, want let-through", v)
	}
	if len(got) != 3 || got["type"] != "alert" || got["exclude_alerts"] != true || got["takecare_canary"] != true {
		t.Errorf("arguments %v, want the survey's and takecare_canary", got)
	}
	if (mcp.Endpoint{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics}}).Allowed(mcp.RulesTool, got) {
		t.Error("the operator's client admits the canary's arguments")
	}
}

// The three canaries of a Coach's metrics route: only three refusals prove
// its rule, and the worst answer is the verdict, whichever comes first.
// What the gateway lets through is never a call the client admits.
func TestQueryCanaries(t *testing.T) {
	rule, err := collect.CallRule([]string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	admitted, err := collect.CanaryArgs("shop")
	if err != nil {
		t.Fatal(err)
	}
	refuse := func(w http.ResponseWriter) bool { http.Error(w, "denied", http.StatusForbidden); return true }
	fail := func(w http.ResponseWriter) bool { http.Error(w, "x", http.StatusBadGateway); return true }
	unlisted := func(w http.ResponseWriter) bool {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"unknown resource"}}`))
		return true
	}
	through := func(http.ResponseWriter) bool { return false }
	// A 403 of the server's own, as text (refuse) and in the protocol.
	denied := func(w http.ResponseWriter) bool {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"denied"}}`))
		return true
	}
	for _, tc := range []struct {
		name               string
		tool, query, extra func(http.ResponseWriter) bool
		want               mcp.CanaryVerdict
		status, calls      int
	}{
		{"all refused", refuse, refuse, refuse, mcp.CanaryRefused, http.StatusForbidden, 0},
		{"the query let through", refuse, through, refuse, mcp.CanaryLetThrough, http.StatusOK, 1},
		{"the extra key let through", refuse, refuse, through, mcp.CanaryLetThrough, http.StatusOK, 1},
		{"the query unanswered", refuse, fail, refuse, mcp.CanaryPending, http.StatusBadGateway, 0},
		{"the extra key unanswered", refuse, refuse, fail, mcp.CanaryPending, http.StatusBadGateway, 0},
		{"the tool unanswered", fail, refuse, refuse, mcp.CanaryPending, http.StatusBadGateway, 0},
		{"the query unlisted", refuse, unlisted, refuse, mcp.CanaryClosed, http.StatusBadRequest, 0},
		{"the extra key unlisted, the query unanswered", refuse, fail, unlisted, mcp.CanaryClosed, http.StatusBadRequest, 0},
		{"the query unlisted, the extra key unanswered", refuse, unlisted, fail, mcp.CanaryClosed, http.StatusBadRequest, 0},
		{"one let through, one unlisted", refuse, through, unlisted, mcp.CanaryLetThrough, http.StatusOK, 1},
		{"no rule, and a server that answers 403", unlisted, refuse, refuse, mcp.CanaryClosed, http.StatusBadRequest, 0},
		{"no rule, and a server that answers 403 in the protocol", unlisted, denied, denied, mcp.CanaryClosed, http.StatusBadRequest, 0},
		{"no rule", unlisted, through, through, mcp.CanaryLetThrough, http.StatusOK, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []map[string]any
			srv := mcptest.Start(t, mcptest.ToolSpec{Name: collect.QueryTool, ReadOnly: true, Handle: func(args map[string]any) (string, any, bool) {
				got = append(got, args)
				return "", nil, false
			}})
			var tools []string
			call := func(w http.ResponseWriter, body []byte) bool {
				var sent struct {
					Params struct {
						Name string `json:"name"`
					} `json:"params"`
				}
				if err := json.Unmarshal(body, &sent); err != nil {
					t.Error(err)
				}
				tools = append(tools, sent.Params.Name)
				return []func(http.ResponseWriter) bool{tc.tool, tc.query, tc.extra}[(len(tools)-1)%3](w)
			}
			ep := mcp.Endpoint{
				URL: gatewayOf(t, srv.URL, call), Coach: true, CoachQueries: rule,
				Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics}, StateTools: map[string]bool{collect.QueryTool: true},
			}
			v, status := (&mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}).QueryCanaries(t.Context(), ep, admitted, nil)
			if v != tc.want || status != tc.status || len(tools) != 3 || len(got) != tc.calls {
				t.Errorf("verdict %s (%d) after %d calls, %d let through; want %s (%d)", v, status, len(tools), len(got), tc.want, tc.status)
			}
			// The first one is a call to a tool that does not exist: it alone
			// proves the clause on the tool.
			if want := []string{"takecare_canary", collect.QueryTool, collect.QueryTool}; !slices.Equal(tools, want) {
				t.Errorf("the tools called are %v, want %v", tools, want)
			}
			for _, args := range got {
				if ep.Allowed(collect.QueryTool, args) || args["time"] != "1970-01-01T00:00:00Z" {
					t.Errorf("the canary %v is admitted, or reads a time that has samples", args)
				}
			}
		})
	}
	if v, _ := (&mcp.Client{HTTP: http.DefaultClient}).QueryCanaries(t.Context(), mcp.Endpoint{Coach: true}, admitted, nil); v != mcp.CanaryPending {
		t.Errorf("with no rule: %s", v)
	}
}

// After a scope is narrowed, a gateway still on the rule before it refuses
// the three canaries: only the one on the namespace gone tells.
func TestQueryCanariesAfterANarrowedScope(t *testing.T) {
	scope := func(ns ...string) *callrule.Rule {
		r, err := collect.CallRule(ns)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	now, before := scope("shop"), scope("shop", "payments")
	admitted, err := collect.CanaryArgs("shop")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		inForce *callrule.Rule
		gone    []string
		want    mcp.CanaryVerdict
		calls   int
	}{
		{"the new rule in force", now, []string{"payments"}, mcp.CanaryRefused, 4},
		{"the old rule in force", before, []string{"payments"}, mcp.CanaryLetThrough, 4},
		{"the old rule in force, the namespace not tried", before, nil, mcp.CanaryRefused, 3},
		{"a namespace still in the scope", now, []string{"shop"}, mcp.CanaryPending, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := mcptest.Start(t, mcptest.ToolSpec{Name: collect.QueryTool, ReadOnly: true, Handle: func(map[string]any) (string, any, bool) { return "", nil, false }})
			gate := gatewayOf(t, srv.URL, func(w http.ResponseWriter, body []byte) bool {
				calls++
				var sent struct {
					Params struct {
						Name      string         `json:"name"`
						Arguments map[string]any `json:"arguments"`
					} `json:"params"`
				}
				if err := json.Unmarshal(body, &sent); err != nil {
					t.Error(err)
				}
				if tc.inForce.Admits(sent.Params.Name, sent.Params.Arguments) {
					return false
				}
				http.Error(w, "denied", http.StatusForbidden)
				return true
			})
			ep := mcp.Endpoint{URL: gate, Coach: true, CoachQueries: now}
			v, _ := (&mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}).QueryCanaries(t.Context(), ep, admitted, tc.gone)
			if v != tc.want || calls != tc.calls {
				t.Errorf("verdict %s after %d calls, want %s after %d", v, calls, tc.want, tc.calls)
			}
		})
	}
}

// The propose canary: only a 403 proves the rule; through an open route
// the propose server gets an unlisted repository and a key outside the
// five, and nothing else.
func TestProposeCanary(t *testing.T) {
	var got map[string]any
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.ProposeTool, Handle: func(args map[string]any) (string, any, bool) {
		got = args
		return "RepositoryNotListed", nil, true
	}})
	c := &mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
	for _, tc := range []struct {
		name string
		call func(w http.ResponseWriter) bool
		want mcp.CanaryVerdict
	}{
		{"refused by the rule", func(w http.ResponseWriter) bool { http.Error(w, "denied", http.StatusForbidden); return true }, mcp.CanaryRefused},
		{"let through", nil, mcp.CanaryLetThrough},
		{"a server error", func(w http.ResponseWriter) bool { http.Error(w, "x", http.StatusBadGateway); return true }, mcp.CanaryPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got = nil
			v, _ := c.ProposeCanary(t.Context(), mcp.Endpoint{URL: gateway(t, srv.URL, tc.call)})
			if v != tc.want {
				t.Errorf("verdict %s, want %s", v, tc.want)
			}
			if tc.want == mcp.CanaryLetThrough && (got["repository"] != mcp.ProposeCanaryRepository || got["takecare_canary"] != true || len(got) != 6) {
				t.Errorf("arguments %v, want the unlisted repository and takecare_canary", got)
			}
			if tc.want != mcp.CanaryLetThrough && got != nil {
				t.Errorf("the server got the canary though the gateway answered: %v", got)
			}
		})
	}
}
