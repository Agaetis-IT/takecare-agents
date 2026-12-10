// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// fakeAPI serves the two discovery documents, or fails one of them.
type fakeAPI struct {
	mu     sync.Mutex
	issuer string
	jwks   string
	fail   string
}

func (f *fakeAPI) set(issuer, jwks, fail string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issuer, f.jwks, f.fail = issuer, jwks, fail
}

func (f *fakeAPI) fetch(_ context.Context, path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if path == f.fail {
		return nil, errors.New("HTTP 403")
	}
	switch path {
	case DiscoveryPath:
		return []byte(`{"issuer":"` + f.issuer + `","jwks_uri":"https://x/openid/v1/jwks"}`), nil
	case JWKSPath:
		return []byte(f.jwks), nil
	}
	return nil, errors.New("HTTP 404")
}

// ADR 0030, decision 4 and acceptance 4: the keys are read whole, kept
// across a failed read, and every subscriber is woken when they or the
// outcome change, never on a read that changes nothing.
func TestReaderKeepsTheLastKeys(t *testing.T) {
	api := &fakeAPI{}
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	r := &Reader{Fetch: api.fetch, Now: func() time.Time { return now }}
	sub := r.Subscribe()
	wake := make(chan struct{}, 8)
	go func() {
		for range sub {
			wake <- struct{}{}
		}
	}()
	waitWake := func(want bool) {
		t.Helper()
		select {
		case <-wake:
			if !want {
				t.Fatal("woken on a read that changed nothing")
			}
		case <-time.After(200 * time.Millisecond):
			if want {
				t.Fatal("not woken on a change")
			}
		}
	}
	ctx := context.Background()

	if ok, reason, _ := r.State().Condition(); ok || reason != v1alpha1.ReasonIssuerUnknown {
		t.Fatalf("before any read: %t %s, want IssuerUnknown", ok, reason)
	}
	api.set(testIssuer, `{ "keys": [ {"kty":"RSA","n":"a","e":"AQAB"} ] }`, JWKSPath)
	r.Read(ctx)
	waitWake(true)
	if ok, reason, msg := r.State().Condition(); ok || reason != v1alpha1.ReasonIssuerUnknown || !strings.Contains(msg, JWKSPath) {
		t.Fatalf("first read failed: %t %s %q, want IssuerUnknown naming the JWKS", ok, reason, msg)
	}

	api.set(testIssuer, `{ "keys": [ {"kty":"RSA","n":"a","e":"AQAB"} ] }`, "")
	r.Read(ctx)
	waitWake(true)
	want := Keys{Issuer: testIssuer, JWKS: `{"keys":[{"kty":"RSA","n":"a","e":"AQAB"}]}`}
	if got := r.Keys(); got != want {
		t.Fatalf("Keys = %+v, want %+v (compact)", got, want)
	}
	if ok, reason, _ := r.State().Condition(); !ok || reason != v1alpha1.ReasonBibReady {
		t.Fatalf("after a good read: %t %s, want Ready", ok, reason)
	}
	r.Read(ctx)
	waitWake(false)

	// A failed read keeps the keys and says since when.
	api.set(testIssuer, "", DiscoveryPath)
	r.Read(ctx)
	waitWake(true)
	if r.Keys() != want {
		t.Fatalf("a failed read dropped the keys: %+v", r.Keys())
	}
	if ok, reason, msg := r.State().Condition(); ok || reason != v1alpha1.ReasonDiscoveryUnreadable || !strings.Contains(msg, "2026-12-09T10:00:00Z are kept") {
		t.Fatalf("after a failed read: %t %s %q, want DiscoveryUnreadable with the kept keys' time", ok, reason, msg)
	}

	// A rotated key is rendered at the next read.
	api.set(testIssuer, `{"keys":[{"kty":"RSA","n":"b","e":"AQAB"}]}`, "")
	r.Read(ctx)
	waitWake(true)
	if r.Keys().JWKS != `{"keys":[{"kty":"RSA","n":"b","e":"AQAB"}]}` {
		t.Fatalf("the rotated key was not taken: %s", r.Keys().JWKS)
	}
}

func TestReaderRefusesBadDocuments(t *testing.T) {
	for name, tt := range map[string]struct{ issuer, jwks, doc string }{
		"http issuer": {"http://kubernetes", testJWKS, DiscoveryPath},
		"no issuer":   {"", testJWKS, DiscoveryPath},
		"empty set":   {testIssuer, `{"keys":[]}`, JWKSPath},
		"key, no kty": {testIssuer, `{"keys":[{"n":"a"}]}`, JWKSPath},
		"not JSON":    {testIssuer, `keys`, JWKSPath},
		"too large":   {testIssuer, `{"keys":[{"kty":"RSA","n":"` + strings.Repeat("a", MaxInlineJWKS) + `"}]}`, JWKSPath},
	} {
		api := &fakeAPI{}
		api.set(tt.issuer, tt.jwks, "")
		r := &Reader{Fetch: api.fetch}
		r.Read(context.Background())
		s := r.State()
		if s.Err == nil || s.Document != tt.doc || s.Keys.Known() {
			t.Errorf("%s: state = %+v, want a failure on %s and no keys", name, s, tt.doc)
		}
	}
}

// HTTPFetcher sends the operator's own client's request and names a
// refusal by its status, never by its body.
func TestHTTPFetcher(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == JWKSPath {
			http.Error(w, "forbidden: secret-looking body", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"issuer":"` + testIssuer + `"}`))
	}))
	defer srv.Close()
	fetch := HTTPFetcher(srv.Client(), srv.URL)
	if body, err := fetch(context.Background(), DiscoveryPath); err != nil || !strings.Contains(string(body), testIssuer) {
		t.Fatalf("discovery = %q, %v", body, err)
	}
	_, err := fetch(context.Background(), JWKSPath)
	if err == nil || err.Error() != "HTTP 403" {
		t.Fatalf("JWKS error = %v, want HTTP 403 alone", err)
	}
}

func TestReaderStartsReadingAtOnce(t *testing.T) {
	api := &fakeAPI{}
	api.set(testIssuer, testJWKS, "")
	r := &Reader{Fetch: api.fetch, Interval: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Start(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for !r.Keys().Known() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil || !r.Keys().Known() {
		t.Fatalf("Start = %v, keys %+v: want the keys read at start", err, r.Keys())
	}
}
