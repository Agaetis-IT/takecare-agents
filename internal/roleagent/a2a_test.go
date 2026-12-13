// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleagent

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/agaetis-it/takecare-agents/internal/bib"
)

// opToken stands for the operator's token in these tests: the header its
// Authorizer sets.
const opToken = "Bearer operator"

type tokenSource struct{ err error }

func (s tokenSource) Authorize(req *http.Request) (*http.Request, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := req.Clone(req.Context())
	out.Header.Set("Authorization", opToken)
	return out, nil
}

// gateway stands for the gateway on one A2A route: with enforce set, the
// route's Bib refuses a call without the operator's token (401) and any
// other token (403), before any backend; it keeps what it was sent.
type gateway struct {
	mu      sync.Mutex
	enforce atomic.Bool
	seen    []string // "<path> <Authorization> <body>"
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	auth := r.Header.Get("Authorization")
	g.mu.Lock()
	g.seen = append(g.seen, r.URL.Path+" "+auth+" "+string(body))
	g.mu.Unlock()
	enforce := g.enforce.Load()
	switch {
	case r.URL.Path == "/moved":
		http.Redirect(w, r, "/card", http.StatusFound)
	case enforce && auth == "":
		w.WriteHeader(http.StatusUnauthorized)
	case enforce && auth != opToken:
		w.WriteHeader(http.StatusForbidden)
	default:
		_, _ = w.Write([]byte("ok"))
	}
}

func (g *gateway) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.seen...)
}

// a2aFixture is a route, its gateway and the operator's cache of its Bib
// policy.
type a2aFixture struct {
	gw     *gateway
	srv    *httptest.Server
	cache  *store
	client *http.Client
}

func newA2AFixture(t *testing.T, token tokenSource) *a2aFixture {
	t.Helper()
	f := &a2aFixture{gw: &gateway{}, cache: &store{objs: map[string]*unstructured.Unstructured{}}}
	f.srv = httptest.NewServer(f.gw)
	t.Cleanup(f.srv.Close)
	b := &A2ABib{Reader: f.cache, Token: token}
	f.client = &http.Client{Transport: b.Transport(f.srv.Client().Transport, A2ARoute(docRole))}
	return f
}

// policy puts the route's Bib policy in the cache, with the gateway's
// verdict when accepted is set.
func (f *a2aFixture) policy(accepted bool) {
	p := bib.AgentPolicy(docRole.Namespace, A2ARoute(docRole).Name, testKeys, []string{"system:serviceaccount:takecare-system:takecare-operator"})
	p.SetGeneration(1)
	f.cache.objs[p.GetName()] = p
	if accepted {
		f.cache.accept("True", "Accepted")
	}
}

// post sends body to the agent's run endpoint through the transport.
func (f *a2aFixture) post(t *testing.T, body string) (int, error) {
	t.Helper()
	resp, err := f.client.Post(f.srv.URL+"/run", "application/json", strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// The operator's token goes on a role's A2A route only once the route's
// Bib policy is in force (ADR 0030, decision 5): before, kagent would
// forward it to the agent's pod.
func TestA2ATokenOnlyOnceInForce(t *testing.T) {
	f := newA2AFixture(t, tokenSource{})
	if code, err := f.post(t, "send"); err != nil || code != http.StatusOK {
		t.Fatalf("no policy: %d, %v", code, err)
	}
	f.policy(false)
	if code, err := f.post(t, "send"); err != nil || code != http.StatusOK {
		t.Fatalf("policy not accepted yet, not enforced: %d, %v", code, err)
	}
	f.cache.accept("True", "Accepted")
	f.gw.enforce.Store(true)
	if code, err := f.post(t, "send"); err != nil || code != http.StatusOK {
		t.Fatalf("in force: %d, %v", code, err)
	}
	want := []string{"/run  send", "/run  send", "/run " + opToken + " send"}
	if got := f.gw.requests(); !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

// The switch: the gateway enforces the route's new Bib policy before the
// operator's cache sees it accepted. The call sent without the token gets
// 401 and is sent again once, with the token and the same body.
func TestA2AResentOnceAtTheSwitch(t *testing.T) {
	f := newA2AFixture(t, tokenSource{})
	f.policy(false)
	f.gw.enforce.Store(true)
	if code, err := f.post(t, `{"method":"message/send"}`); err != nil || code != http.StatusOK {
		t.Fatalf("at the switch: %d, %v", code, err)
	}
	want := []string{`/run  {"method":"message/send"}`, `/run ` + opToken + ` {"method":"message/send"}`}
	if got := f.gw.requests(); !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

// A 401 is the answer, with no second call, when the route has no Bib
// policy (not the switch), when the token was sent (a real refusal), or
// when the body cannot be read again.
func TestA2ANotResent(t *testing.T) {
	t.Run("no policy", func(t *testing.T) {
		f := newA2AFixture(t, tokenSource{})
		f.gw.enforce.Store(true)
		if code, err := f.post(t, "send"); err != nil || code != http.StatusUnauthorized {
			t.Fatalf("got %d, %v; want 401", code, err)
		}
		if n := len(f.gw.requests()); n != 1 {
			t.Errorf("%d calls, want 1", n)
		}
	})
	t.Run("refused with the token", func(t *testing.T) {
		f := newA2AFixture(t, tokenSource{})
		f.policy(true)
		f.gw.enforce.Store(true)
		b := &A2ABib{Reader: f.cache, Token: authorizerFunc(func(req *http.Request) (*http.Request, error) {
			out := req.Clone(req.Context())
			out.Header.Set("Authorization", "Bearer expired")
			return out, nil
		})}
		f.client.Transport = b.Transport(f.srv.Client().Transport, A2ARoute(docRole))
		if code, err := f.post(t, "send"); err != nil || code != http.StatusForbidden {
			t.Fatalf("got %d, %v; want 403", code, err)
		}
		if n := len(f.gw.requests()); n != 1 {
			t.Errorf("%d calls, want 1", n)
		}
	})
	t.Run("body read once", func(t *testing.T) {
		f := newA2AFixture(t, tokenSource{})
		f.policy(false)
		f.gw.enforce.Store(true)
		req, _ := http.NewRequest(http.MethodPost, f.srv.URL+"/run", io.NopCloser(strings.NewReader("send")))
		resp, err := f.client.Do(req)
		if err != nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("got %v, %v; want 401", resp, err)
		}
		_ = resp.Body.Close()
		if n := len(f.gw.requests()); n != 1 {
			t.Errorf("%d calls, want 1", n)
		}
	})
}

// A token that cannot be read sends nothing on a route whose Bib is in
// force; a redirect never carries the token.
func TestA2ATokenFailuresAndRedirects(t *testing.T) {
	f := newA2AFixture(t, tokenSource{err: errors.New("read the token: no such file")})
	f.policy(true)
	if _, err := f.post(t, "send"); err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("unreadable token: %v, want the read error", err)
	}
	if n := len(f.gw.requests()); n != 0 {
		t.Errorf("%d calls sent without a readable token, want 0", n)
	}

	f = newA2AFixture(t, tokenSource{})
	f.policy(true)
	resp, err := f.client.Get(f.srv.URL + "/moved")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	want := []string{"/moved " + opToken + " ", "/card  "}
	if got := f.gw.requests(); !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q: the token never follows a redirect", got, want)
	}
}

type authorizerFunc func(*http.Request) (*http.Request, error)

func (f authorizerFunc) Authorize(r *http.Request) (*http.Request, error) { return f(r) }
