// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
)

// Test words used more than twice.
const (
	qAnswer         = "answer"
	qSlow           = "slow"
	qRefuse         = "refuse"
	qEnded          = "ended"
	qHostile        = "hostile"
	flagAsk         = "--ask"
	flagCAFile      = "--ca-file"
	keyTurn         = "turn"
	keyConversation = "conversation"
	keyKind         = "kind"
	keyCode         = "code"
	jsonrpcVersion  = "2.0"
	ropeExample     = "https://rope.example/rope/platform/"
	keyJSONRPC      = "jsonrpc"
	methodSend      = "SendMessage"
	keyMessage      = "message"
	keyOutcome      = "outcome"
	keyRef          = "ref"
	flagURL         = "--url"
	cmdGuide        = "guide"
	flagAccessible  = "--accessible"
	keyError        = "error"
)

// The stub Rope: an A2A JSON-RPC server behind TLS that checks the
// person's token on every request and answers by the question's text.
const (
	stubGuide        = "platform"
	stubConversation = "guide-platform-3f9a1c2e7b04d8a1"
	// hostile holds a terminal escape, a bidirectional override and a
	// zero-width space: none may reach the output.
	hostile = "Restart\x1b[2J the\u202e pods\u200b first"
	// hostileBell adds a bell, for the texts the server sends besides the
	// answer: a refusal's phrase, an A2A error, the card's name, the
	// conversation's id.
	hostileBell = hostile + "\x07"
)

type stubRope struct {
	srv   *httptest.Server
	token string
	// valid, when set, decides which tokens pass instead of token alone,
	// given the number of sends already received.
	valid func(token string, sends int) bool
	// cardName is the agent card's name.
	cardName string

	mu     sync.Mutex
	sends  []*a2a.Message
	gets   int
	turns  map[string]int
	bodies []string
	// sent receives each send's question.
	sent chan string
}

func newStubRope(t *testing.T, token string) *stubRope {
	t.Helper()
	s := &stubRope{token: token, cardName: "Sherpa", turns: map[string]int{}, sent: make(chan string, 16)}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

// caFile writes the stub's certificate as a PEM bundle.
func (s *stubRope) caFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.srv.Certificate().Raw})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (s *stubRope) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.bodies = append(s.bodies, r.URL.String()+"\n"+string(body))
	sends := len(s.sends)
	s.mu.Unlock()
	auth := r.Header.Get("Authorization")
	ok := auth == "Bearer "+s.token
	if s.valid != nil {
		tok, bearer := strings.CutPrefix(auth, "Bearer ")
		ok = bearer && s.valid(tok, sends)
	}
	if !ok {
		http.Error(w, "authentication failed", http.StatusUnauthorized)
		return
	}
	base := "/rope/" + stubGuide + "/"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == base+".well-known/agent-card.json":
		writeJSON(w, &a2a.AgentCard{Name: s.cardName, Description: "the platform's Guide", Version: "1"})
	case r.Method == http.MethodPost && r.URL.Path == base:
		s.rpc(w, body)
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *stubRope) rpc(w http.ResponseWriter, body []byte) {
	var req struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		ID     any             `json:"id"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	reply := func(result any) {
		writeJSON(w, map[string]any{keyJSONRPC: jsonrpcVersion, "id": req.ID, "result": result})
	}
	switch req.Method {
	case methodSend:
		var p a2a.SendMessageRequest
		if err := json.Unmarshal(req.Params, &p); err != nil {
			http.Error(w, "bad params", http.StatusBadRequest)
			return
		}
		q := p.Message.Parts[0].Text()
		s.mu.Lock()
		s.sends = append(s.sends, p.Message)
		s.mu.Unlock()
		s.sent <- q
		switch q {
		case "401":
			http.Error(w, "authentication failed", http.StatusUnauthorized)
		case "401-hostile":
			http.Error(w, hostileBell, http.StatusUnauthorized)
		case "busy-hostile":
			writeJSON(w, map[string]any{keyJSONRPC: jsonrpcVersion, "id": req.ID,
				keyError: map[string]any{keyCode: -32602, keyMessage: hostileBell}})
		case "403":
			http.Error(w, "authorization failed", http.StatusForbidden)
		case "429":
			w.Header().Set("Retry-After", "7")
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		case "redirect":
			http.Redirect(w, &http.Request{}, "https://elsewhere.invalid/", http.StatusFound)
		case "busy":
			writeJSON(w, map[string]any{keyJSONRPC: jsonrpcVersion, "id": req.ID,
				keyError: map[string]any{keyCode: -32602, keyMessage: "a turn of this conversation is running"}})
		default:
			reply(a2a.StreamResponse{Event: s.task(p.Message, q)})
		}
	case "GetTask":
		var p a2a.GetTaskRequest
		_ = json.Unmarshal(req.Params, &p)
		s.mu.Lock()
		s.gets++
		gets := s.gets
		s.mu.Unlock()
		q, ctxID, _ := strings.Cut(string(p.ID), "|")
		t := &a2a.Task{ID: p.ID, ContextID: ctxID, Status: a2a.TaskStatus{State: a2a.TaskStateWorking}}
		if q == qSlow && gets >= 2 {
			t = s.answer(t, "answered after a while", 1)
		}
		reply(t)
	default:
		writeJSON(w, map[string]any{keyJSONRPC: jsonrpcVersion, "id": req.ID, keyError: map[string]any{keyCode: -32601, keyMessage: "unsupported"}})
	}
}

// task is the turn's task, by question.
func (s *stubRope) task(m *a2a.Message, q string) *a2a.Task {
	ctxID := cmpOrString(m.ContextID, stubConversation)
	if q == "hostile-context" {
		ctxID = "guide-" + hostileBell
	}
	s.mu.Lock()
	s.turns[ctxID]++
	turn := s.turns[ctxID]
	s.mu.Unlock()
	t := &a2a.Task{ID: a2a.TaskID(q + "|" + ctxID), ContextID: ctxID}
	phrase := func(state a2a.TaskState, text string, data map[string]any) *a2a.Task {
		t.Status = a2a.TaskStatus{State: state, Message: a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart(text))}
		if data != nil {
			t.Artifacts = []*a2a.Artifact{{ID: keyTurn, Parts: a2a.ContentParts{a2a.NewDataPart(data)}}}
		}
		return t
	}
	if cause, ok := strings.CutPrefix(q, "ended "); ok {
		return phrase(a2a.TaskStateRejected, "This conversation has ended: start a new one.", map[string]any{keyOutcome: "Ended", keyConversation: ctxID, "endCause": cause})
	}
	switch q {
	case "ask-back":
		return phrase(a2a.TaskStateInputRequired, "Which namespace do you mean?", nil)
	case qRefuse:
		t.Status.State = a2a.TaskStateCompleted
		t.Artifacts = []*a2a.Artifact{{ID: keyTurn, Parts: a2a.ContentParts{
			a2a.NewTextPart("payments-db is outside my ground: I cannot see it."),
			a2a.NewDataPart(map[string]any{keyConversation: ctxID, keyTurn: turn, keyOutcome: "Refused", "level": "Apprentice"}),
		}}}
		return t
	case "secret":
		return phrase(a2a.TaskStateRejected, "The question holds a secret shape: it is refused and not kept.", nil)
	case "fail":
		return phrase(a2a.TaskStateFailed, "The run failed.", nil)
	case qEnded:
		return phrase(a2a.TaskStateRejected, "This conversation has ended: start a new one.", map[string]any{keyOutcome: "Ended", keyConversation: ctxID})
	case qSlow, "hang":
		t.Status.State = a2a.TaskStateWorking
		return t
	case qHostile:
		t = s.answer(t, hostile, turn)
		t.Artifacts[0].Parts[1] = a2a.NewDataPart(map[string]any{keyConversation: ctxID, keyTurn: turn,
			"sources": []map[string]any{{keyKind: "Runbook", keyRef: "payments/\x1b]0;owned\x07restart"}}})
		return t
	}
	return s.answer(t, "Restart the payments pods in this order: api, then workers.", turn)
}

// answer completes t with the artifact of spec 16 §5.4.
func (s *stubRope) answer(t *a2a.Task, text string, turn int) *a2a.Task {
	t.Status = a2a.TaskStatus{State: a2a.TaskStateCompleted}
	t.Artifacts = []*a2a.Artifact{{ID: keyTurn, Parts: a2a.ContentParts{
		a2a.NewTextPart(text),
		a2a.NewDataPart(map[string]any{
			keyConversation: t.ContextID, keyTurn: turn, "level": "Practitioner", keyOutcome: "Answered",
			"sources":    []map[string]any{{keyKind: "Runbook", keyRef: "payments/restart-order"}, {keyKind: "Kubernetes", keyRef: "shop/Deployment/api"}},
			"runbook":    map[string]any{"name": "payments/restart-order", "step": 2, "of": 5},
			"blindSpots": []map[string]any{{"entity": "Database/payments-db", "reason": "NotCovered", keyMessage: "no connector reads it"}},
		}),
	}}}
	return t
}

func cmpOrString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// The token helper: this test binary, run as the token command.
const (
	helperEnv      = "TAKECARE_TEST_TOKEN_HELPER"
	helperTokenEnv = "TAKECARE_TEST_TOKEN"
	helperDirEnv   = "TAKECARE_TEST_TOKEN_DIR"
	helperExitEnv  = "TAKECARE_TEST_TOKEN_EXIT"
)

// TestGuideTokenHelper is the token command of the tests: it records its
// arguments, its environment's digest (key names and hashes, never a
// value) and each run in helperDirEnv, says something on stderr, prints
// helperTokenEnv and exits with helperExitEnv. helperTokenEnv may list
// tokens separated by commas: the n-th run prints the n-th, the last one
// after.
func TestGuideTokenHelper(t *testing.T) {
	if os.Getenv(helperEnv) != "1" {
		t.Skip("run as the token command of the guide tests only")
	}
	dir := os.Getenv(helperDirEnv)
	args, _ := json.Marshal(os.Args[1:])
	env, _ := json.Marshal(envDigest(os.Environ()))
	before, _ := os.ReadFile(filepath.Join(dir, "runs")) //nolint:gosec // the test's own temporary directory
	tokens := strings.Split(os.Getenv(helperTokenEnv), ",")
	tok := tokens[min(strings.Count(string(before), "run"), len(tokens)-1)]
	_ = os.WriteFile(filepath.Join(dir, "args"), args, 0o600)                                   //nolint:gosec // the test's own temporary directory
	_ = os.WriteFile(filepath.Join(dir, "env"), env, 0o600)                                     //nolint:gosec // the test's own temporary directory
	f, _ := os.OpenFile(filepath.Join(dir, "runs"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the test's own temporary directory
	_, _ = f.WriteString("run\n")
	_ = f.Close()
	_, _ = fmt.Fprintln(os.Stderr, "token helper: signing in")
	_, _ = fmt.Fprintln(os.Stdout, tok)
	code := 0
	if os.Getenv(helperExitEnv) != "" {
		code = 3
	}
	os.Exit(code)
}

// testJWT is a JWT-shaped token expiring at exp, built at run time.
func testJWT(exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc(fmt.Appendf(nil, `{"sub":"alice","exp":%d}`, exp.Unix())) + "." + enc([]byte("not-a-signature"))
}

// guideEnv points the settings and the kubeconfig nowhere, and the token
// command at the helper, with extra words appended. It returns the
// helper's directory.
func guideEnv(t *testing.T, token string, extra ...string) string {
	t.Helper()
	noSettings(t)
	if strings.Contains(os.Args[0], " ") {
		t.Skip("the test binary's path holds a space: it cannot be named in a space-split token command")
	}
	dir := t.TempDir()
	t.Setenv(guideTokenEnv, strings.Join(append([]string{os.Args[0], "-test.run=^TestGuideTokenHelper$"}, extra...), " "))
	t.Setenv(helperEnv, "1")
	t.Setenv(helperTokenEnv, token)
	t.Setenv(helperDirEnv, dir)
	t.Setenv(helperExitEnv, "")
	return dir
}

// syncBuffer is a buffer two goroutines may share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func guideApp(stdin io.Reader, terminal bool) (*app, *syncBuffer, *syncBuffer) {
	out, errOut := &syncBuffer{}, &syncBuffer{}
	return &app{stdin: stdin, stdout: out, stderr: errOut, terminal: terminal, now: time.Now,
		cliVersion: "v0.7.0", guidePoll: 5 * time.Millisecond}, out, errOut
}

func (s *stubRope) args(t *testing.T, extra ...string) []string {
	return append([]string{cmdGuide, stubGuide, flagURL, s.srv.URL, flagCAFile, s.caFile(t)}, extra...)
}

// noToken fails when the token shows anywhere it must not.
func noToken(t *testing.T, token string, outputs ...string) {
	t.Helper()
	for _, o := range outputs {
		if strings.Contains(o, token) {
			t.Fatalf("the token reached an output:\n%s", o)
		}
	}
}

// Every outcome of one question, and every refusal before it: the exit
// code of spec 16 §6.4, the phrase, and never the token.
func TestGuideAskOutcomes(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	cases := []struct {
		question, want string
		code           int
	}{
		{qAnswer, "Restart the payments pods in this order", ExitOK},
		{"ask-back", "Which namespace do you mean?", ExitOK},
		{qRefuse, "Refused: payments-db is outside my ground", ExitFinding},
		{"secret", "Refused: The question holds a secret shape", ExitFinding},
		{"fail", "Failed: The run failed.", ExitFinding},
		{qEnded, "Ended: This conversation has ended", ExitFinding},
		{qSlow, "answered after a while", ExitOK},
		{"401", "the Rope refused the call (HTTP 401): authentication failed", ExitError},
		{"403", "the Rope refused the call (HTTP 403): authorization failed", ExitError},
		{"429", "the Rope refused the call (HTTP 429): rate limit exceeded (retry after 7)", ExitError},
		{"redirect", "the Rope at", ExitError},
		{"busy", "the Rope refused the message: a turn of this conversation is running", ExitError},
	}
	for _, tc := range cases {
		t.Run(tc.question, func(t *testing.T) {
			guideEnv(t, token)
			s := newStubRope(t, token)
			a, out, errOut := guideApp(strings.NewReader(""), false)
			code := a.run(t.Context(), s.args(t, flagAsk, tc.question))
			if code != tc.code {
				t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.code, out, errOut)
			}
			if got := out.String() + errOut.String(); !strings.Contains(got, tc.want) {
				t.Errorf("output lacks %q:\n%s", tc.want, got)
			}
			noToken(t, token, out.String(), errOut.String())
			if len(s.sends) != 1 {
				t.Errorf("a send the Rope answered was sent %d times, want once", len(s.sends))
			}
			if tc.question == qSlow && s.gets < 2 {
				t.Errorf("a turn past waitSeconds was read %d times, want 2 or more", s.gets)
			}
		})
	}
}

// A token that expires during a turn is fetched again before the turn's
// next request: the send passes with the first token, the reads of the
// turn past waitSeconds need the second, and the turn is answered.
func TestGuideTokenRefreshDuringTurn(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	short, long := testJWT(t0.Add(90*time.Second)), testJWT(t0.Add(time.Hour))
	dir := guideEnv(t, short+","+long)
	s := newStubRope(t, short)
	// The first token passes for the send only: the gateway refuses it
	// once it expired, at the turn's reads.
	s.valid = func(tok string, sends int) bool { return tok == long || (tok == short && sends == 0) }
	a, out, errOut := guideApp(strings.NewReader(""), false)
	// Two minutes pass once the send is in: the first token then expires
	// within the refresh window.
	a.now = func() time.Time {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.sends) == 0 {
			return t0
		}
		return t0.Add(2 * time.Minute)
	}
	if code := a.run(t.Context(), s.args(t, flagAsk, qSlow)); code != ExitOK {
		t.Fatalf("exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if !strings.Contains(out.String(), "answered after a while") {
		t.Errorf("no answer:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "runs")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "run"); n != 2 {
		t.Errorf("the token command ran %d times, want 2", n)
	}
	noToken(t, short, out.String(), errOut.String())
	noToken(t, long, out.String(), errOut.String())
}

// Every text the server sends besides the answer goes through the
// printable filter too: the gateway's refusal phrase, the endpoint's A2A
// error, the agent card's name in the byline, and the conversation's id
// in the footer.
func TestGuideHostileServerText(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	cases := []struct {
		name, input string
		args        []string
		code        int
		want        string
	}{
		{"refusal phrase", "", []string{flagAsk, "401-hostile"}, ExitError, "HTTP 401): Restart[2J the pods first"},
		{"a2a error", "", []string{flagAsk, "busy-hostile"}, ExitError, "the Rope refused the message: Restart[2J the pods first"},
		{"conversation id", "", []string{flagAsk, "hostile-context"}, ExitOK, "conversation guide-Restart[2J the pods first, turn 1"},
		{"card name", "/exit\n", []string{flagAccessible}, ExitOK, "Guide/platform"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guideEnv(t, token)
			s := newStubRope(t, token)
			s.cardName = hostileBell
			a, out, errOut := guideApp(strings.NewReader(tc.input), tc.input != "")
			code := a.run(t.Context(), s.args(t, tc.args...))
			got := out.String() + errOut.String()
			if code != tc.code {
				t.Fatalf("exit %d, want %d\n%q", code, tc.code, got)
			}
			if !strings.Contains(got, tc.want) {
				t.Errorf("output lacks %q:\n%q", tc.want, got)
			}
			for _, bad := range []string{"\x1b", "\u202e", "\u200b", "\x07"} {
				if strings.Contains(got, bad) {
					t.Errorf("%q reached the output:\n%q", bad, got)
				}
			}
		})
	}
}

// TLS is verified: a Rope whose certificate no trusted authority signed,
// without --ca-file or with another authority's bundle, stops the command
// with 2 before any request reaches it.
func TestGuideTLSUnknownAuthority(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	other := otherCAFile(t)
	for name, extra := range map[string][]string{"no ca-file": nil, "another authority": {flagCAFile, other}} {
		t.Run(name, func(t *testing.T) {
			guideEnv(t, token)
			s := newStubRope(t, token)
			args := append([]string{cmdGuide, stubGuide, flagURL, s.srv.URL, flagAsk, qAnswer}, extra...)
			a, out, errOut := guideApp(strings.NewReader(""), false)
			if code := a.run(t.Context(), args); code != ExitError {
				t.Fatalf("exit %d, want 2\n%s%s", code, out, errOut)
			}
			// x509's reason: "signed by unknown authority" from Go's
			// verifier, "is not trusted" from macOS's.
			if e := errOut.String(); !strings.Contains(e, "cannot be reached") || !strings.Contains(e, "x509:") {
				t.Errorf("stderr lacks the certificate's reason:\n%s", e)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.bodies) != 0 || len(s.sends) != 0 {
				t.Errorf("%d requests reached the Rope's handler, want none", len(s.bodies))
			}
		})
	}
}

// otherCAFile writes a self-signed authority that did not sign the
// stub's certificate.
func otherCAFile(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "another authority"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "other-ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The first message carries no taskId and no contextId; --continue sends
// the conversation's contextId and still no taskId.
func TestGuideContinue(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	guideEnv(t, token)
	s := newStubRope(t, token)
	for _, args := range [][]string{{flagAsk, qAnswer}, {flagAsk, qAnswer, "--continue", "guide-platform-0011223344556677"}} {
		a, out, errOut := guideApp(strings.NewReader(""), false)
		if code := a.run(t.Context(), s.args(t, args...)); code != ExitOK {
			t.Fatalf("%v: exit %d\n%s%s", args, code, out, errOut)
		}
	}
	if len(s.sends) != 2 {
		t.Fatalf("%d sends, want 2", len(s.sends))
	}
	first, next := s.sends[0], s.sends[1]
	if first.ContextID != "" || first.TaskID != "" {
		t.Errorf("first message: contextId %q, taskId %q, want neither", first.ContextID, first.TaskID)
	}
	if next.ContextID != "guide-platform-0011223344556677" || next.TaskID != "" {
		t.Errorf("--continue: contextId %q, taskId %q, want the conversation and no task", next.ContextID, next.TaskID)
	}
}

// A message into an ended conversation, the first one or --continue's,
// prints why it ended in plain words, the cause the Rope gives (the Ended
// condition's reason), and --output json gives it as endCause; a cause
// the command does not know (a hostile one, the operator's kebab-case log
// form), or none, prints no reason and no endCause (spec 16 §6.3, §6.4).
func TestGuideEndedCause(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	const line = "The conversation ended: "
	for _, tc := range []struct{ cause, want string }{
		{v1alpha1.ReasonEndMaxTurns, line + "it reached the Guide's limit of turns.\n"},
		{v1alpha1.ReasonEndStoredSize, line + "its record reached its size limit.\n"},
		{v1alpha1.ReasonEndIdle, line + "it had no turn for the Guide's idle time.\n"},
		{v1alpha1.ReasonEndGuideGone, line + "its Guide was deleted.\n"},
		{"max-turns", ""},
		{"\x1b]0;owned\x07", ""},
		{"", ""},
	} {
		for _, cont := range []bool{false, true} {
			args := []string{flagAsk, "ended " + tc.cause}
			if cont {
				args = append(args, "--continue", "guide-platform-0011223344556677")
			}
			t.Run(fmt.Sprintf("%q continue=%v", tc.cause, cont), func(t *testing.T) {
				guideEnv(t, token)
				s := newStubRope(t, token)
				a, out, errOut := guideApp(strings.NewReader(""), false)
				if code := a.run(t.Context(), s.args(t, args...)); code != ExitFinding {
					t.Fatalf("exit %d, want %d\n%s%s", code, ExitFinding, out, errOut)
				}
				got := out.String()
				if !strings.HasPrefix(got, "Ended: This conversation has ended") {
					t.Errorf("stdout %q, want the ended phrase first", got)
				}
				switch {
				case tc.want == "" && strings.Contains(got, line):
					t.Errorf("stdout %q prints a cause it does not know", got)
				case tc.want != "" && !strings.Contains(got, tc.want):
					t.Errorf("stdout %q lacks %q", got, tc.want)
				}
				if strings.Contains(got, "\x1b") || strings.Contains(got, "owned") {
					t.Errorf("stdout %q carries the hostile cause", got)
				}
			})
			t.Run(fmt.Sprintf("%q continue=%v json", tc.cause, cont), func(t *testing.T) {
				guideEnv(t, token)
				s := newStubRope(t, token)
				a, out, errOut := guideApp(strings.NewReader(""), false)
				if code := a.run(t.Context(), s.args(t, append(args, outputFlag, outputJSON)...)); code != ExitFinding {
					t.Fatalf("exit %d, want %d\n%s%s", code, ExitFinding, out, errOut)
				}
				var v GuideTurn
				if err := json.Unmarshal([]byte(out.String()), &v); err != nil {
					t.Fatal(err)
				}
				want := ""
				if tc.want != "" {
					want = tc.cause
				}
				if v.Outcome != outcomeEnded || v.EndCause != want {
					t.Errorf("outcome %q, endCause %q, want Ended and %q", v.Outcome, v.EndCause, want)
				}
				if raw := out.String(); want == "" && strings.Contains(raw, "endCause") || strings.Contains(raw, "owned") {
					t.Errorf("the object %s carries an endCause it does not know", raw)
				}
			})
		}
	}
}

// --output json: the shape of spec 16 §6.4, by golden files, every text
// through the printable filter.
func TestGuideAskJSON(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	for q, file := range map[string]string{qAnswer: qAnswer, qRefuse: qRefuse, qHostile: qHostile, qEnded + " " + v1alpha1.ReasonEndMaxTurns: qEnded} {
		t.Run(file, func(t *testing.T) {
			guideEnv(t, token)
			s := newStubRope(t, token)
			a, out, errOut := guideApp(strings.NewReader(""), false)
			code := a.run(t.Context(), s.args(t, flagAsk, q, outputFlag, outputJSON))
			want := ExitOK
			if file == qRefuse || file == qEnded {
				want = ExitFinding
			}
			if code != want {
				t.Fatalf("exit %d\n%s%s", code, out, errOut)
			}
			golden.Assert(t, "guide-"+file+".json", []byte(out.String()))
			var v GuideTurn
			if err := json.Unmarshal([]byte(out.String()), &v); err != nil || v.SchemaVersion != 1 {
				t.Fatalf("not a versioned object: %v", err)
			}
		})
	}
}

// Model text never reaches the terminal raw: escapes, bidirectional
// overrides and zero-width characters are dropped from the answer and
// the sources, in text as in JSON.
func TestGuidePrintableFilter(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	for _, output := range []string{outputText, outputJSON} {
		t.Run(output, func(t *testing.T) {
			guideEnv(t, token)
			s := newStubRope(t, token)
			a, out, errOut := guideApp(strings.NewReader(""), false)
			if code := a.run(t.Context(), s.args(t, flagAsk, qHostile, outputFlag, output)); code != ExitOK {
				t.Fatalf("exit %d\n%s%s", code, out, errOut)
			}
			got := out.String()
			if output == outputJSON {
				var v GuideTurn
				if err := json.Unmarshal([]byte(got), &v); err != nil {
					t.Fatal(err)
				}
				got = v.Answer + v.Sources[0].Ref
			}
			for _, bad := range []string{"\x1b", "\u202e", "\u200b", "\x07"} {
				if strings.Contains(got, bad) {
					t.Errorf("%q reached the output:\n%q", bad, got)
				}
			}
			if !strings.Contains(got, "Restart[2J the pods first") {
				t.Errorf("the answer's printable text is missing:\n%q", got)
			}
		})
	}
}

// A conversation: the byline from the card, a question per line, empty
// lines ignored, the second turn in the first one's context, /exit ends
// it with 0.
func TestGuideInteractive(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	guideEnv(t, token)
	s := newStubRope(t, token)
	a, out, errOut := guideApp(strings.NewReader("answer\n\n  \nrefuse\n/exit\nnever sent\n"), true)
	if code := a.run(t.Context(), s.args(t, flagAccessible)); code != ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if len(s.sends) != 2 {
		t.Fatalf("%d sends, want 2", len(s.sends))
	}
	if s.sends[0].ContextID != "" || s.sends[1].ContextID != stubConversation || s.sends[1].TaskID != "" {
		t.Errorf("contexts %q then %q (task %q), want none then %s and no task", s.sends[0].ContextID, s.sends[1].ContextID, s.sends[1].TaskID, stubConversation)
	}
	for _, want := range []string{"Sherpa · Guide/platform", "waiting for the answer", "Restart the payments pods", "Runbook payments/restart-order: step 2 of 5", "Refused: payments-db"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	noToken(t, token, out.String(), errOut.String())
}

// The end of input ends a conversation with 0; an ended conversation ends
// it with 1; no terminal refuses it with 2.
func TestGuideInteractiveEnds(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	const idle = "The conversation ended: it had no turn for the Guide's idle time."
	cases := []struct {
		name, input string
		terminal    bool
		code        int
		why         string
	}{
		{"end of input", "answer\n", true, ExitOK, ""},
		{"ended conversation", "ended\nanswer\n", true, ExitFinding, ""},
		{"ended conversation, its cause", "ended " + v1alpha1.ReasonEndIdle + "\nanswer\n", true, ExitFinding, idle},
		{noTerminal, "answer\n", false, ExitError, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guideEnv(t, token)
			s := newStubRope(t, token)
			a, out, errOut := guideApp(strings.NewReader(tc.input), tc.terminal)
			if code := a.run(t.Context(), s.args(t, flagAccessible)); code != tc.code {
				t.Fatalf("exit %d, want %d\n%s%s", code, tc.code, out, errOut)
			}
			switch got := out.String(); {
			case tc.why != "" && !strings.Contains(got, tc.why):
				t.Errorf("the session's output lacks %q:\n%s", tc.why, got)
			case tc.why == "" && strings.Contains(got, "The conversation ended:"):
				t.Errorf("the session's output gives a cause the Rope did not:\n%s", got)
			}
		})
	}
}

// Ctrl-C during a turn stops waiting only: the session goes back to the
// prompt; Ctrl-C between turns ends it with 0.
func TestGuideInterrupts(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	guideEnv(t, token)
	s := newStubRope(t, token)
	in, typed := io.Pipe()
	signals := make(chan os.Signal, 1)
	a, out, errOut := guideApp(in, true)
	a.signals = signals
	done := make(chan int, 1)
	go func() { done <- a.run(context.Background(), s.args(t, flagAccessible)) }()
	if _, err := io.WriteString(typed, "hang\n"); err != nil {
		t.Fatal(err)
	}
	if q := <-s.sent; q != "hang" {
		t.Fatalf("sent %q", q)
	}
	signals <- os.Interrupt
	eventually(t, func() bool { return strings.Count(out.String(), "> ") == 2 })
	if !strings.Contains(out.String(), "stopped waiting: the turn goes on in the cluster") {
		t.Fatalf("no notice:\n%s", out)
	}
	signals <- os.Interrupt
	select {
	case code := <-done:
		if code != ExitOK {
			t.Fatalf("exit %d\n%s%s", code, out, errOut)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Ctrl-C between turns did not end the session")
	}
	_ = typed.Close()
}

// eventually waits for cond, at most ten seconds.
func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in 10s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Usage errors stop with 2 before any call.
func TestGuideUsageErrors(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no guide", []string{cmdGuide, flagAsk, "x"}, "name the Guide"},
		{"bad name", []string{cmdGuide, "../admin", flagAsk, "x"}, "is not a Guide's name"},
		{"empty question", []string{cmdGuide, stubGuide, flagAsk, " "}, "--ask needs a question"},
		{"continue alone", []string{cmdGuide, stubGuide, "--continue", "c"}, "--continue needs --ask"},
		{"json conversation", []string{cmdGuide, stubGuide, outputFlag, outputJSON}, "--output json needs --ask"},
		{"http address", []string{cmdGuide, stubGuide, flagAsk, "x", flagURL, "http://rope.example"}, "is not https"},
		// The token command comes from the environment only: no flag
		// gives it or the token itself (spec 13 §3.7, spec 16 §6.1).
		{"token-command flag", []string{cmdGuide, stubGuide, "--token-command", "x", flagAsk, "x"}, "flag provided but not defined: -token-command"},
		{"token flag", []string{cmdGuide, stubGuide, "--token", "x", flagAsk, "x"}, "flag provided but not defined: -token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guideEnv(t, token)
			s := newStubRope(t, token)
			a, out, errOut := guideApp(strings.NewReader(""), true)
			if code := a.run(t.Context(), tc.args); code != ExitError {
				t.Fatalf("exit %d\n%s%s", code, out, errOut)
			}
			if !strings.Contains(errOut.String(), tc.want) {
				t.Errorf("stderr lacks %q:\n%s", tc.want, errOut)
			}
			if len(s.bodies) != 0 {
				t.Errorf("a call reached the Rope: %v", s.bodies)
			}
		})
	}
}

// The token command: split on spaces with no shell, quoting or expansion;
// run with the process environment, unchanged, never a settings file's
// value; its stderr on the terminal; the token in no output and no
// argument.
func TestGuideTokenCommand(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	unsetenv(t, "TAKECARE_MODEL_API_KEY")
	dir := guideEnv(t, token, "print-token", "--audience", `"rope`, `x"`, "$HOME", ";", "`id`", "", "|")
	// A settings file holding the model key, which must not reach the
	// token command's environment.
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if err := os.MkdirAll(filepath.Join(cfg, "takecare"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "takecare", "env"), []byte("TAKECARE_MODEL_API_KEY=from-a-settings-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newStubRope(t, token)
	a, out, errOut := guideApp(strings.NewReader(""), false)
	if code := a.run(t.Context(), s.args(t, flagAsk, qAnswer)); code != ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	var args, env []string
	readJSONFile(t, filepath.Join(dir, "args"), &args)
	readJSONFile(t, filepath.Join(dir, "env"), &env)
	want := []string{"-test.run=^TestGuideTokenHelper$", "print-token", "--audience", `"rope`, `x"`, "$HOME", ";", "`id`", "|"}
	if !slices.Equal(args, want) {
		t.Errorf("arguments %q, want %q", args, want)
	}
	// Compared by key and hash, reported by key only: an environment may
	// hold secrets, and the helper never records a value.
	got, proc := slices.Sorted(slices.Values(env)), slices.Sorted(slices.Values(envDigest(os.Environ())))
	if !slices.Equal(got, proc) {
		t.Errorf("the token command's environment differs from the process's in %q", envDiff(got, proc))
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "TAKECARE_MODEL_API_KEY=") {
			t.Error("a settings file's TAKECARE_MODEL_API_KEY reached the token command")
		}
	}
	if !strings.Contains(errOut.String(), "token helper: signing in") {
		t.Errorf("the token command's stderr did not reach the terminal:\n%s", errOut)
	}
	noToken(t, token, out.String(), errOut.String(), strings.Join(args, " "))
	for _, b := range s.bodies {
		noToken(t, token, b)
	}
}

// envDigest is an environment as key names and hashes: each entry
// becomes KEY=<sha256 of the whole entry>, so that two environments
// compare without either value being written or printed.
func envDigest(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		sum := sha256.Sum256([]byte(kv))
		out = append(out, k+"="+hex.EncodeToString(sum[:]))
	}
	return out
}

// envDiff names the keys whose entries differ between two environments,
// never their values.
func envDiff(a, b []string) []string {
	var keys []string
	for _, kv := range append(slices.Clone(a), b...) {
		if slices.Contains(a, kv) != slices.Contains(b, kv) {
			k, _, _ := strings.Cut(kv, "=")
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// envDiff and envDigest print key names only: a secret-shaped value,
// assembled at run time, reaches neither.
func TestEnvDiffNamesKeysOnly(t *testing.T) {
	secret := strings.Join([]string{"sk", "ant", "api03", strings.Repeat("Qx7", 12)}, "-")
	other := strings.Join([]string{"ghp", strings.Repeat("Z9k", 12)}, "_")
	a := []string{"HOME=/home/a", "TAKECARE_TEST_SECRET=" + secret, "ONLY_A=" + other}
	b := []string{"HOME=/home/a", "TAKECARE_TEST_SECRET=" + other}
	want := []string{"ONLY_A", "TAKECARE_TEST_SECRET"}
	for name, diff := range map[string][]string{"raw": envDiff(a, b), "digest": envDiff(envDigest(a), envDigest(b))} {
		if !slices.Equal(diff, want) {
			t.Errorf("%s: %d keys, want %q", name, len(diff), want)
		}
		for _, k := range diff {
			if strings.Contains(k, secret) || strings.Contains(k, other) || strings.Contains(k, "=") {
				t.Errorf("%s: an entry holds more than a key name", name)
			}
		}
	}
	for _, d := range envDigest(a) {
		if strings.Contains(d, secret) || strings.Contains(d, other) || strings.Contains(d, "/home/a") {
			t.Error("a digest holds a value")
		}
	}
}

// unsetenv removes key from the process environment for the test.
func unsetenv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
}

func readJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

// A token command that is unset, empty, missing, failing or printing
// nothing stops the command with 2, naming the setting, before any call.
func TestGuideTokenFailures(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	cases := []struct {
		name string
		set  func(t *testing.T)
		want string
	}{
		{"unset", func(t *testing.T) { t.Setenv(guideTokenEnv, "") }, "is not set in the environment"},
		{"spaces only", func(t *testing.T) { t.Setenv(guideTokenEnv, "   ") }, "is not set in the environment"},
		{"not found", func(t *testing.T) { t.Setenv(guideTokenEnv, "takecare-no-such-token-helper print") }, "is not found on PATH"},
		{"failing", func(t *testing.T) { t.Setenv(helperExitEnv, "1") }, "failed with exit code 3"},
		{"no token", func(t *testing.T) { t.Setenv(helperTokenEnv, "") }, "printed no token"},
		{"two words", func(t *testing.T) { t.Setenv(helperTokenEnv, "two words") }, "printed more than a token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guideEnv(t, token)
			tc.set(t)
			s := newStubRope(t, token)
			a, out, errOut := guideApp(strings.NewReader(""), false)
			if code := a.run(t.Context(), s.args(t, flagAsk, qAnswer)); code != ExitError {
				t.Fatalf("exit %d\n%s%s", code, out, errOut)
			}
			if !strings.Contains(errOut.String(), guideTokenEnv) || !strings.Contains(errOut.String(), tc.want) {
				t.Errorf("stderr lacks %s and %q:\n%s", guideTokenEnv, tc.want, errOut)
			}
			noToken(t, token, out.String(), errOut.String())
			if len(s.bodies) != 0 {
				t.Errorf("a call reached the Rope without a token")
			}
		})
	}
}

// A token expiring within a minute is fetched again before the next turn;
// one expiring later, or holding no exp, is kept.
func TestGuideTokenRefresh(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		token string
		runs  int
	}{
		{"expires in 30s", testJWT(now.Add(30 * time.Second)), 2},
		{"expires in 1h", testJWT(now.Add(time.Hour)), 1},
		{"no exp", "opaque-test-value", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := guideEnv(t, tc.token)
			ts, err := newTokenSource(os.Getenv, io.Discard, func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				got, err := ts.token(t.Context())
				if err != nil || got != tc.token {
					t.Fatalf("token: %v", err)
				}
			}
			data, err := os.ReadFile(filepath.Join(dir, "runs")) //nolint:gosec // the test's own file
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(data), "run"); n != tc.runs {
				t.Errorf("the token command ran %d times, want %d", n, tc.runs)
			}
		})
	}
}

func TestSplitTokenCommand(t *testing.T) {
	cases := map[string][]string{
		"oidc-login print-token --audience x": {"oidc-login", "print-token", "--audience", "x"},
		"  login-tool   a  ":                  {"login-tool", "a"},
		`get-token "a b" $HOME;id`:            {"get-token", `"a`, `b"`, "$HOME;id"},
		"":                                    nil,
	}
	for in, want := range cases {
		if got := splitTokenCommand(in); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TAKECARE_GUIDE_TOKEN_COMMAND comes from the process environment only:
// a settings file line holding it is ignored with a warning naming the
// file and the line, never the value; config view shows it from the
// environment only; guide reads no settings file.
func TestGuideTokenCommandEnvironmentOnly(t *testing.T) {
	noSettings(t)
	value := "file-helper --print-token-from-file"
	file := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(file, []byte("TAKECARE_ACCESSIBLE=1\nTAKECARE_GUIDE_TOKEN_COMMAND="+value+"\nexport TAKECARE_GUIDE_TOKEN_COMMAND='"+value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(guideTokenEnv, "")
	a, out, errOut := guideApp(strings.NewReader(""), false)
	if code := a.run(t.Context(), []string{"config", cmdView, "--env-file", file, outputFlag, outputJSON}); code != ExitOK {
		t.Fatalf("config view: exit %d\n%s%s", code, out, errOut)
	}
	for _, want := range []string{"settings file " + file + ", line 2: " + guideTokenEnv + " is read from the environment only", ", line 3: "} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	noToken(t, "print-token-from-file", out.String(), errOut.String())
	if strings.Contains(out.String(), guideTokenEnv) {
		t.Errorf("config view shows the setting from a file:\n%s", out)
	}

	t.Setenv(guideTokenEnv, "env-helper --print")
	a, out, errOut = guideApp(strings.NewReader(""), false)
	if code := a.run(t.Context(), []string{"config", cmdView, "--env-file", file, outputFlag, outputJSON}); code != ExitOK {
		t.Fatalf("config view: exit %d\n%s%s", code, out, errOut)
	}
	var v ConfigView
	if err := json.Unmarshal([]byte(out.String()), &v); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(v.Settings, func(s SettingView) bool { return s.Key == guideTokenEnv })
	if i < 0 || v.Settings[i].Source != fromEnvironment || len(v.Settings[i].Overridden) != 0 || v.Settings[i].Value != masked {
		t.Errorf("config view: %+v, want it from the environment only, masked", v.Settings)
	}

	// guide reads no settings file: the file's line does not make it run.
	t.Setenv(guideTokenEnv, "")
	t.Setenv(envFileEnv, file)
	a, out, errOut = guideApp(strings.NewReader(""), false)
	if code := a.run(t.Context(), []string{cmdGuide, stubGuide, flagAsk, "x", flagURL, "https://rope.invalid"}); code != ExitError {
		t.Fatalf("guide: exit %d\n%s%s", code, out, errOut)
	}
	if !strings.Contains(errOut.String(), "is not set in the environment") || strings.Contains(errOut.String(), "file-helper") {
		t.Errorf("stderr:\n%s", errOut)
	}
}

// fakeGuideReader is a get-and-list reader holding one Guide and one
// platform.
type fakeGuideReader struct {
	url          string
	gets, lists  int
	clusterLabel string
}

func (f *fakeGuideReader) Get(_ context.Context, key client.ObjectKey, obj client.Object) error {
	f.gets++
	g, ok := obj.(*v1alpha1.TakeCareGuide)
	if !ok || key != (client.ObjectKey{Namespace: "takecare-system", Name: stubGuide}) {
		return fmt.Errorf("unexpected get %T %v", obj, key)
	}
	if f.url != "" {
		g.Status.Rope = &v1alpha1.GuideRopeStatus{URL: f.url}
	}
	return nil
}

func (f *fakeGuideReader) List(_ context.Context, list client.ObjectList, _ ...client.ListOption) error {
	f.lists++
	ps, ok := list.(*v1alpha1.TakeCarePlatformList)
	if !ok {
		return fmt.Errorf("unexpected list %T", list)
	}
	p := v1alpha1.TakeCarePlatform{}
	p.Name, p.Labels = "platform", map[string]string{versionLabel: f.clusterLabel}
	ps.Items = append(ps.Items, p)
	return nil
}

// Without --url, the address is the Guide's status.rope.url, read through
// the read-only client, with the version skew warning; nothing else
// reaches the cluster.
func TestGuideAddressFromCluster(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	for _, output := range []string{outputText, outputJSON} {
		t.Run(output, func(t *testing.T) {
			guideEnv(t, token)
			s := newStubRope(t, token)
			r := &fakeGuideReader{url: s.srv.URL + "/", clusterLabel: cli05}
			a, out, errOut := guideApp(strings.NewReader(""), false)
			a.newGuideReader = func(string, string) (getLister, error) { return r, nil }
			code := a.run(t.Context(), []string{cmdGuide, stubGuide, flagCAFile, s.caFile(t), flagAsk, qAnswer, outputFlag, output})
			if code != ExitOK {
				t.Fatalf("exit %d\n%s%s", code, out, errOut)
			}
			if r.gets != 1 || r.lists != 1 {
				t.Errorf("%d gets and %d lists, want one each", r.gets, r.lists)
			}
			skewed := strings.Contains(errOut.String(), "more than one minor version apart")
			if output == outputJSON {
				skewed = strings.Contains(out.String(), `"versionSkew": "takecare v0.7.0 and TakeCare v0.5.0 in the cluster are more than one minor version apart`)
			}
			if !skewed {
				t.Errorf("no version skew:\n%s%s", out, errOut)
			}
		})
	}
}

// The command reaches the Rope's host only, and writes no file: a
// temporary home stays empty.
func TestGuideWritesNoFile(t *testing.T) {
	token := testJWT(time.Now().Add(time.Hour))
	guideEnv(t, token)
	// The helper is this test binary, whose imports cache envtest's assets
	// under the home: /bin/echo prints the token instead.
	if _, err := os.Stat("/bin/echo"); err != nil {
		t.Skip("no /bin/echo")
	}
	t.Setenv(guideTokenEnv, "/bin/echo "+token)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	s := newStubRope(t, token)
	ca := s.caFile(t)
	a, out, errOut := guideApp(strings.NewReader("answer\n"), true)
	if code := a.run(t.Context(), []string{cmdGuide, stubGuide, flagURL, s.srv.URL, flagCAFile, ca, flagAccessible}); code != ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	var written []string
	err := filepath.WalkDir(home, func(path string, _ os.DirEntry, err error) error {
		if path != home {
			written = append(written, strings.TrimPrefix(path, home))
		}
		return err
	})
	if err != nil || len(written) != 0 {
		t.Errorf("the home holds %q (%v), want nothing", written, err)
	}
}

// The transport sends the token to the Rope's host only.
func TestRopeTransportPinsTheHost(t *testing.T) {
	sent := 0
	next := roundTripFunc(func(*http.Request) (*http.Response, error) {
		sent++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}, nil
	})
	tr := &ropeTransport{host: "rope.example", token: func(context.Context) (string, error) { return "test-value", nil }, next: next}
	for _, u := range []string{"https://elsewhere.example/rope/platform/", "http://rope.example/rope/platform/", "https://rope.example:8443/"} {
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		if _, err := tr.RoundTrip(req); err == nil {
			t.Errorf("%s: sent", u)
		}
	}
	if sent != 0 {
		t.Fatalf("%d requests left the process", sent)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRopeEndpoint(t *testing.T) {
	cases := map[string]string{
		"https://rope.example":                     ropeExample,
		"https://rope.example/":                    ropeExample,
		"https://rope.example/rope/platform":       ropeExample,
		"https://rope.example/base/rope/platform/": "https://rope.example/base/rope/platform/",
	}
	for in, want := range cases {
		got, err := ropeEndpoint(in, stubGuide)
		if err != nil || got.String() != want {
			t.Errorf("%s: %v %v, want %s", in, got, err, want)
		}
	}
	for _, bad := range []string{"http://rope.example", "rope.example", "https://u:p@rope.example", "https://rope.example/?x=1"} {
		if _, err := ropeEndpoint(bad, stubGuide); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}

// takecare guide reaches the cluster through the read-only client only:
// its files import no write client and call no write verb, and they
// create no file. The write client's own method-set test is untouched
// (internal/kubeact).
func TestGuideUsesTheReadOnlyClientOnly(t *testing.T) {
	checkReadOnlyFiles(t, "guide.go", "guiderope.go", "guidetoken.go")
}
