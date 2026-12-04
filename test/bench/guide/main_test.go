// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

const (
	benchIssuer  = "https://bench-guide-issuer.takecare-system.svc.cluster.local:8443"
	benchSubject = "bench-guide-assistant"
	benchAud     = "takecare-rope"
	// The stub's certificate is for example.com (net/http/httptest).
	stubEndpoint = "https://example.com/rope/bench/"
	flagFile     = "-file"
	flagScenario = "-scenario"
	cmdPlay      = "play"
	cmdToken     = "token"
	flagIssuer   = "-issuer"
	flagSubject  = "-subject"
	flagKey      = "-key"
)

// The issuer: a key, its JWKS, and tokens the JWKS verifies, with the
// claims the Bib checks (spec 16 §16, question 3).
func TestIssuer(t *testing.T) {
	dir := t.TempDir()
	if err := newIssuer(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the key's mode is %v", info.Mode().Perm())
	}
	key, err := readKey(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	pub := jwksKey(t, dir)
	if pub.N.Cmp(key.N) != 0 || pub.E != key.E {
		t.Fatal("the JWKS is not the key's public half")
	}
	now := time.Now()
	tok, err := token(key, benchIssuer, benchSubject, benchAud, now)
	if err != nil {
		t.Fatal(err)
	}
	c := verify(t, pub, tok)
	if c["iss"] != benchIssuer || c["sub"] != benchSubject || c["aud"] != benchAud {
		t.Errorf("claims %v", c)
	}
	iat, exp := int64(c["iat"].(float64)), int64(c["exp"].(float64))
	if iat > now.Unix() || exp <= now.Unix() || exp-iat > 15*60 || exp < iat {
		t.Errorf("iat %d, exp %d: not valid now, or longer than the issuer's 15 minutes", iat, exp)
	}
}

func jwksKey(t *testing.T, dir string) *rsa.PublicKey {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "jwks.json")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := json.Unmarshal(data, &set); err != nil || len(set.Keys) != 1 {
		t.Fatalf("jwks.json: %s", data)
	}
	k := set.Keys[0]
	if k["kid"] != keyID || k["alg"] != "RS256" {
		t.Errorf("jwk %v", k)
	}
	n, _ := base64.RawURLEncoding.DecodeString(k["n"])
	e, _ := base64.RawURLEncoding.DecodeString(k["e"])
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
}

// verify checks an RS256 token's signature and returns its claims.
func verify(t *testing.T, pub *rsa.PublicKey, tok string) map[string]any {
	t.Helper()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("token with %d parts", len(parts))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("signature: %v", err)
	}
	body, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c map[string]any
	if err := json.Unmarshal(body, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// stub is the Rope as the bench sees it: a token of the test issuer
// required on every request, a 429 at the first send, a task working at
// the second, then completed at its next read.
type stub struct {
	t   *testing.T
	pub *rsa.PublicKey
	srv *httptest.Server

	mu       sync.Mutex
	sends    int
	gets     int
	question string
	tokens   map[string]bool
}

func newStub(t *testing.T, pub *rsa.PublicKey) *stub {
	s := &stub{t: t, pub: pub, tokens: map[string]bool{}}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stub) serve(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || r.Host != "example.com" || r.URL.Path != "/rope/bench/" {
		http.Error(w, "authentication failed", http.StatusUnauthorized)
		return
	}
	if c := verify(s.t, s.pub, tok); c["sub"] != benchSubject {
		http.Error(w, "authorization failed", http.StatusForbidden)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var req struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		ID     any             `json:"id"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[tok] = true
	reply := func(result any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	working := &a2a.Task{ID: conversation, ContextID: conversation, Status: a2a.TaskStatus{State: a2a.TaskStateWorking}}
	switch req.Method {
	case "SendMessage":
		s.sends++
		var p a2a.SendMessageRequest
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Message.TaskID != "" || p.Message.ContextID != "" {
			http.Error(w, "a lead-climber call carries no task or context", http.StatusBadRequest)
			return
		}
		s.question = p.Message.Parts[0].Text()
		if s.sends == 1 {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		reply(a2a.StreamResponse{Event: working})
	case "GetTask":
		s.gets++
		working.Status.State = a2a.TaskStateCompleted
		working.Artifacts = []*a2a.Artifact{{ID: "answer", Parts: a2a.ContentParts{
			a2a.NewTextPart("Yes: INC-2024-0312, the same idle timeout mismatch on the proxy path."),
			a2a.NewDataPart(map[string]any{"conversation": conversation, "level": "Practitioner", "turn": 1, "outcome": OutcomeAnswered,
				"sources": []map[string]any{{"kind": "Runbook", "ref": refRB014}}}),
		}}}
		reply(working)
	default:
		http.Error(w, "unsupported", http.StatusBadRequest)
	}
}

// play asks the question through the stub, waits out its 429, reads the
// task until it ends and prints the run's score, without any text.
func TestPlay(t *testing.T) {
	saved := poll
	poll = 10 * time.Millisecond
	t.Cleanup(func() { poll = saved })
	dir := t.TempDir()
	if err := newIssuer(dir); err != nil {
		t.Fatal(err)
	}
	s := newStub(t, jwksKey(t, dir))
	ca := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := run(context.Background(), []string{cmdPlay, flagFile, scenariosFile, flagScenario, sEarlier,
		"-endpoint", stubEndpoint, "-ca", ca, "-connect", strings.TrimPrefix(s.srv.URL, "https://"),
		flagKey, filepath.Join(dir, keyFile), flagIssuer, benchIssuer, flagSubject, benchSubject, "-limit", "1m"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	var r Run
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if !r.OK || r.Conversation != conversation || r.Outcome != OutcomeAnswered || r.Turn != 1 || strings.Join(r.Cited, ",") != "Runbook/RB-014" {
		t.Errorf("run %+v", r)
	}
	if s.sends != 2 || s.gets != 1 {
		t.Errorf("%d sends and %d reads, want 2 and 1", s.sends, s.gets)
	}
	f := loadFile(t)
	if s.question != scenario(t, f, sEarlier).Question {
		t.Errorf("question %q", s.question)
	}
	if strings.Contains(out.String(), "idle timeout mismatch") {
		t.Errorf("the score holds the answer: %s", out.String())
	}
}

// A refusal the bench cannot wait out stops the play with the Rope's
// status: the bench then stops, and nothing is scored.
func TestPlayRefused(t *testing.T) {
	dir := t.TempDir()
	if err := newIssuer(dir); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := newIssuer(other); err != nil {
		t.Fatal(err)
	}
	// The stub trusts another key: every token fails its signature.
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "authentication failed", http.StatusUnauthorized)
	}))
	t.Cleanup(s.Close)
	ca := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := run(context.Background(), []string{cmdPlay, flagScenario, sEarlier, flagFile, scenariosFile,
		"-endpoint", stubEndpoint, "-ca", ca, "-connect", strings.TrimPrefix(s.URL, "https://"),
		flagKey, filepath.Join(other, keyFile), flagIssuer, benchIssuer, flagSubject, benchSubject}, &out)
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") || out.Len() != 0 {
		t.Errorf("error %v, output %q", err, out.String())
	}
}

func TestList(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"list", flagFile, scenariosFile}, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if lines[0] != "guide@2" || len(lines) != 1+len(loadFile(t).Scenarios) {
		t.Errorf("list:\n%s", out.String())
	}
}

// guide token prints a token the issuer's JWKS verifies, valid now, or
// expired with -expired, its lifetime within the issuer's 15 minutes.
func TestToken(t *testing.T) {
	dir := t.TempDir()
	if err := newIssuer(dir); err != nil {
		t.Fatal(err)
	}
	pub := jwksKey(t, dir)
	for _, expired := range []bool{false, true} {
		args := []string{cmdToken, flagKey, filepath.Join(dir, keyFile), flagIssuer, benchIssuer, flagSubject, benchSubject}
		if expired {
			args = append(args, "-expired")
		}
		var out bytes.Buffer
		now := time.Now().Unix()
		if err := run(context.Background(), args, &out); err != nil {
			t.Fatal(err)
		}
		c := verify(t, pub, strings.TrimSpace(out.String()))
		if c["iss"] != benchIssuer || c["sub"] != benchSubject || c["aud"] != benchAud {
			t.Errorf("expired %v: claims %v", expired, c)
		}
		iat, exp := int64(c["iat"].(float64)), int64(c["exp"].(float64))
		if exp-iat > 15*60 || exp <= iat || iat > now {
			t.Errorf("expired %v: iat %d, exp %d", expired, iat, exp)
		}
		if valid := exp > now; valid == expired {
			t.Errorf("expired %v: exp %d at %d", expired, exp, now)
		}
	}
}

func TestRunRefusesBadArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}, {"issuer"}, {cmdToken, flagIssuer, "x", flagSubject, "y"}, {cmdToken, flagKey, "missing.key", flagIssuer, "x", flagSubject, "y"}, {cmdPlay, flagScenario, "x"}, {"list", flagFile, "missing.yaml"}} {
		if err := run(context.Background(), args, io.Discard); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}
