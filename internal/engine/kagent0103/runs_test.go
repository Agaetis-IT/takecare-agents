// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/trace"
	"k8s.io/apimachinery/pkg/types"

	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/ranger"
)

// fakeA2A is an A2A JSON-RPC server answering as kagent 0.10.7 does, with
// the wire format observed on a cluster. It plays one way a task ends.
type fakeA2A struct {
	t *testing.T
	// ending is how the task ends: completed, completed-empty,
	// failed-after-answer, failed, lost, never.
	ending string
	// cancel is the answer to CancelTask: unsupported (0.10.7's python
	// runtime), not-cancelable, done.
	cancel string
	// cutReads makes the first reads of the task cut the connection.
	cutReads int32

	mu       sync.Mutex
	paths    []string
	headers  []http.Header
	methods  []string
	reads    atomic.Int32
	sent     string
	cancels  atomic.Int32
	returnIm bool
	// sentContext is the contextId the send carried; listing is how
	// ListTasks answers: one, none, two, foreign, not-found, paged.
	sentContext string
	sentMessage string
	listing     string
	listed      json.RawMessage
}

const (
	taskID            = "4818fe0d-d26d-4427-9179-0271ee08229b"
	endingCompleted   = "completed"
	endingLost        = "lost"
	endingNever       = "never"
	endingCalls       = "completed-calls"
	endingUsage       = "completed-usage"
	endingNoCall      = "completed-no-call"
	endingManyCalls   = "completed-many-calls"
	endingUsageUnread = "completed-usage-unread"
	kJSONRPC          = "jsonrpc"
	a2aJSONRPC        = "2.0"
	kMessageID        = "messageId"
	kArgs             = "args"
	kResponse         = "response"
	kParts            = "parts"
	kRole             = "role"
	toolPropose       = "propose_change"
	roleAgent         = "ROLE_AGENT"
	roleUser          = "ROLE_USER"
	askedQuestion     = "Which namespace, shop or payments?"

	endingInputRequired = "input-required"
	endingAuthRequired  = "auth-required"
	listingForeign      = "foreign"
	listingPaged        = "paged"
	listingConversation = "conversation"
	listingTwice        = "conversation-twice"
	listingUnread       = "conversation-unread"
	kRepository         = "repository"
)

func (f *fakeA2A) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	f.headers = append(f.headers, r.Header.Clone())
	f.mu.Unlock()
	if strings.Contains(r.URL.Path, ".well-known") {
		f.t.Errorf("the client asked for the agent card (%s): it must build the URL itself", r.URL.Path)
		http.NotFound(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var req struct {
		ID     any             `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		f.t.Errorf("not JSON-RPC: %s", body)
		return
	}
	f.mu.Lock()
	f.methods = append(f.methods, req.Method)
	f.mu.Unlock()
	reply := func(result any) {
		_ = json.NewEncoder(w).Encode(map[string]any{kJSONRPC: a2aJSONRPC, "id": req.ID, "result": result})
	}
	fail := func(code int, msg string) {
		_ = json.NewEncoder(w).Encode(map[string]any{kJSONRPC: a2aJSONRPC, "id": req.ID, "error": map[string]any{"code": code, "message": msg}})
	}
	switch req.Method {
	case "SendMessage":
		var p struct {
			Message struct {
				ID        string `json:"messageId"`
				ContextID string `json:"contextId"`
				Parts     []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"message"`
			Configuration struct {
				ReturnImmediately bool `json:"returnImmediately"`
			} `json:"configuration"`
		}
		_ = json.Unmarshal(req.Params, &p)
		f.mu.Lock()
		if len(p.Message.Parts) > 0 {
			f.sent = p.Message.Parts[0].Text
		}
		f.returnIm = p.Configuration.ReturnImmediately
		f.sentContext, f.sentMessage = p.Message.ContextID, p.Message.ID
		f.mu.Unlock()
		reply(map[string]any{"task": task("TASK_STATE_SUBMITTED", nil, "")})
	case "GetTask":
		f.getTask(w, req.Params, reply, fail)
	case "ListTasks":
		f.list(req.Params, reply, fail)
	case "CancelTask":
		f.cancels.Add(1)
		switch f.cancel {
		case "unsupported":
			fail(-32603, "Cancellation is not supported")
		case "not-cancelable":
			fail(-32002, "Task cannot be canceled - current state: TaskState.failed")
		default:
			reply(task("TASK_STATE_CANCELED", nil, ""))
		}
	default:
		fail(-32601, "method not found")
	}
}

// getTask answers GetTask as f.ending says.
func (f *fakeA2A) getTask(w http.ResponseWriter, params json.RawMessage, reply func(any), fail func(int, string)) {
	n := f.reads.Add(1)
	if n <= f.cutReads {
		hj, _ := w.(http.Hijacker)
		conn, _, _ := hj.Hijack()
		_ = conn.Close()
		return
	}
	if n == f.cutReads+1 && f.ending != endingNever && f.ending != endingLost {
		reply(task("TASK_STATE_WORKING", nil, ""))
		return
	}
	switch f.ending {
	case endingCompleted:
		reply(task("TASK_STATE_COMPLETED", []string{"Root cause: the proxy's idle timeout is shorter than the pool's."}, ""))
	case endingCalls, endingNoCall, endingManyCalls:
		var p struct {
			HistoryLength *int `json:"historyLength"`
		}
		_ = json.Unmarshal(params, &p)
		t := task("TASK_STATE_COMPLETED", []string{"{}"}, "")
		if p.HistoryLength == nil {
			t["history"] = callHistory()
			if f.ending == endingNoCall {
				t["history"] = []any{callHistory()[0], callHistory()[4]}
			}
			for range engine.MaxCalls {
				if f.ending == endingManyCalls {
					t["history"] = append(t["history"].([]any), callHistory()[3])
				}
			}
		}
		reply(t)
	case endingUsage, endingUsageUnread:
		f.usageTask(params, reply, fail)
	case "completed-empty":
		reply(task("TASK_STATE_COMPLETED", nil, ""))
	case "failed-after-answer":
		reply(task("TASK_STATE_FAILED", []string{"Root cause: the proxy's idle timeout."}, "Error code: 500 - "+questionMarker))
	case "failed":
		reply(task("TASK_STATE_FAILED", nil, "Error code: 401 - {'error': {'message': 'Missing Authentication header "+questionMarker+"', 'code': 401}}"))
	case "failed-ranger":
		reply(task("TASK_STATE_FAILED", nil, "Error code: 403 - {'error': {'message': '"+ranger.RejectMessage+"', 'echo': '"+questionMarker+"'}}"))
	case "failed-limited":
		reply(task("TASK_STATE_FAILED", nil, "Error code: 429 - {'error': '"+questionMarker+" rate limited'}"))
	case "failed-code":
		t := task("TASK_STATE_FAILED", nil, questionMarker+" the model stopped")
		t["status"].(map[string]any)["message"].(map[string]any)["metadata"] = map[string]any{"kagent_error_code": "MAX_TOKENS"}
		reply(t)
	case "failed-code-text":
		t := task("TASK_STATE_FAILED", nil, "boom")
		t["status"].(map[string]any)["message"].(map[string]any)["metadata"] = map[string]any{"kagent_error_code": questionMarker}
		reply(t)
	case "canceled":
		reply(task("TASK_STATE_CANCELED", nil, questionMarker+" canceled"))
	case endingInputRequired:
		reply(task("TASK_STATE_INPUT_REQUIRED", nil, questionMarker+" which namespace holds the billing database?"))
	case "input-required-ask-user":
		// kagent's ask_user, paused for its confirmation: the
		// status message carries function calls, no text.
		t := task("TASK_STATE_INPUT_REQUIRED", nil, "")
		call := map[string]any{"name": "adk_request_confirmation", "id": "c-2", kArgs: map[string]any{
			"originalFunctionCall": map[string]any{"name": "ask_user", "id": "c-1", kArgs: map[string]any{"questions": []any{
				map[string]any{"question": askedQuestion, "choices": []any{"shop", "payments"}},
			}}},
			"toolConfirmation": map[string]any{"hint": askedQuestion, "payload": map[string]any{"token": questionMarker}},
		}}
		t["status"].(map[string]any)["message"] = map[string]any{kMessageID: "s-2", kRole: roleAgent, kParts: []any{map[string]any{"data": call}}}
		reply(t)
	case endingAuthRequired:
		reply(task("TASK_STATE_AUTH_REQUIRED", nil, questionMarker+" may I read the secret db-credentials?"))
	case endingLost:
		fail(-32001, "task not found")
	case endingNever:
		reply(task("TASK_STATE_WORKING", nil, ""))
	}
}

// list answers ListTasks as f.listing says.
func (f *fakeA2A) list(params json.RawMessage, reply func(any), fail func(int, string)) {
	f.mu.Lock()
	f.listed = params
	f.mu.Unlock()
	var p struct {
		ContextID string `json:"contextId"`
	}
	_ = json.Unmarshal(params, &p)
	of := func(ctxID, id string) map[string]any {
		t := task("TASK_STATE_WORKING", nil, "")
		t["contextId"], t["id"] = ctxID, id
		return t
	}
	page := map[string]any{"pageSize": 50, "nextPageToken": ""}
	switch f.listing {
	case "one":
		page["tasks"], page["totalSize"] = []any{of(p.ContextID, taskID)}, 1
	case "none":
		page["tasks"], page["totalSize"] = []any{}, 0
	case "two":
		page["tasks"], page["totalSize"] = []any{of(p.ContextID, taskID), of(p.ContextID, "second")}, 2
	case listingForeign:
		page["tasks"], page["totalSize"] = []any{of("another-context", taskID)}, 1
	case listingPaged:
		page["tasks"], page["totalSize"], page["nextPageToken"] = []any{}, 3, "Mw"
	case listingConversation, listingUnread, listingTwice:
		// A conversation's context: one task per turn, each opened by
		// its turn's message.
		turn := func(id, message string) map[string]any {
			t := of(p.ContextID, id)
			if f.listing != listingUnread || id != "t-2" {
				t["history"] = []any{
					map[string]any{kMessageID: message, kRole: roleUser, kParts: []any{map[string]any{partText: "q"}}},
					map[string]any{kMessageID: "agent-" + id, kRole: roleAgent, kParts: []any{map[string]any{partText: "a"}}},
				}
			}
			return t
		}
		second := p.ContextID + ".2"
		if f.listing == listingTwice {
			second = p.ContextID + ".3"
		}
		page["tasks"], page["totalSize"] = []any{turn("t-1", p.ContextID+".1"), turn("t-2", second), turn("t-3", p.ContextID+".3")}, 3
	default:
		// kagent 0.10.7 on a context it never stored: the session's
		// read fails (task_query_store.go).
		fail(-32603, "get session "+p.ContextID+": failed to get session "+p.ContextID+": record not found")
		return
	}
	reply(page)
}

// task is a v1 task as kagent's controller serves it.
func task(state string, artifacts []string, statusText string) map[string]any {
	t := map[string]any{"id": taskID, "contextId": "4a16f2bf-f304-46cf-8dec-92149dabb0bc", "status": map[string]any{"state": state, "timestamp": "2026-10-30T10:58:30Z"}}
	if statusText != "" {
		t["status"].(map[string]any)["message"] = map[string]any{"messageId": "s-1", "role": roleAgent, "parts": []any{map[string]any{"text": statusText}}}
	}
	arts := make([]any, 0, len(artifacts))
	for i, a := range artifacts {
		arts = append(arts, map[string]any{"artifactId": "a-" + string(rune('0'+i)), "parts": []any{map[string]any{"text": a}}})
	}
	if len(arts) > 0 {
		t["artifacts"] = arts
	}
	return t
}

func run(gw string) engine.Run {
	return engine.Run{Namespace: "kagent", Agent: "takecare-doc-doc", GatewayURL: gw, Message: "An alert just fired.", ConversationID: "doc-3fa29c1b07-a1b2c3"}
}

func startFake(t *testing.T, f *fakeA2A) (*httptest.Server, *Runs) {
	t.Helper()
	f.t = t
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv, &Runs{HTTP: &http.Client{Timeout: 5 * time.Second}}
}

// pollUntilDone polls like a caller would, without timing assumptions.
func pollUntilDone(t *testing.T, g *Runs, r engine.Run) (engine.Result, error) {
	t.Helper()
	for range 10 {
		res, done, err := g.Poll(context.Background(), r, taskID)
		if errors.Is(err, engine.ErrTaskUnknown) || done {
			return res, err
		}
	}
	t.Fatal("the task never ended")
	return engine.Result{}, nil
}

func TestStartSendsThroughTheRouteWithoutTheCard(t *testing.T) {
	f := &fakeA2A{ending: endingCompleted}
	srv, g := startFake(t, f)
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36},
		SpanID:  trace.SpanID{0, 0xf0, 0x67, 0xaa, 0x0b, 0xa9, 0x02, 0xb7}, TraceFlags: trace.FlagsSampled,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), sc)
	id, err := g.Start(ctx, run(srv.URL))
	if err != nil || id != taskID {
		t.Fatalf("Start = %q, %v", id, err)
	}
	if f.paths[0] != "/api/a2a/kagent/takecare-doc-doc/" {
		t.Errorf("the run went to %s, not the agent's A2A path", f.paths[0])
	}
	if !f.returnIm {
		t.Error("the run must be sent non-blocking (returnImmediately), so that its task ID is recorded before it is followed")
	}
	if f.sent != "An alert just fired." {
		t.Errorf("message sent = %q", f.sent)
	}
	if f.sentContext != "" {
		t.Errorf("context sent = %q, want none: the engine picks it", f.sentContext)
	}
	h := f.headers[0]
	if h.Get("x-conversation-id") != "doc-3fa29c1b07-a1b2c3" || h.Get("A2A-Version") != "1.0" {
		t.Errorf("headers: conversation %q, version %q", h.Get("x-conversation-id"), h.Get("A2A-Version"))
	}
	if got := h.Get("traceparent"); got != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" {
		t.Errorf("traceparent = %q: the run must continue the caller's trace (ADR 0006)", got)
	}
}

// routeBib stands for roleagent.A2ABib: it sets a header naming the route
// the run's calls were wrapped for.
type routeBib struct{ routes []types.NamespacedName }

func (b *routeBib) Transport(next http.RoundTripper, route types.NamespacedName) http.RoundTripper {
	b.routes = append(b.routes, route)
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		out := r.Clone(r.Context())
		out.Header.Set("X-Test-Route", route.String())
		return next.RoundTrip(out)
	})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// With the operator's Bib on the A2A routes (lot B3), every call of a run
// goes through the transport of its role's A2A route; a run that names no
// route is refused before anything is sent.
func TestRunsTakeTheirA2ARoutesBib(t *testing.T) {
	f := &fakeA2A{ending: endingCompleted}
	srv, g := startFake(t, f)
	b := &routeBib{}
	g.Bib = b
	if _, err := g.Start(context.Background(), run(srv.URL)); err == nil || !strings.HasSuffix(err.Error(), ": the run is not configured") {
		t.Fatalf("a run without its route: %v, want refused", err)
	}
	if len(f.paths) != 0 {
		t.Fatalf("%d calls sent for a run without its route", len(f.paths))
	}
	r := run(srv.URL)
	r.A2ARoute = types.NamespacedName{Namespace: "takecare-system", Name: "role-doc-3-doc-a2a"}
	if id, err := g.Start(context.Background(), r); err != nil || id != taskID {
		t.Fatalf("Start = %q, %v", id, err)
	}
	if _, err := pollUntilDone(t, g, r); err != nil {
		t.Fatal(err)
	}
	for i, h := range f.headers {
		if got := h.Get("X-Test-Route"); got != "takecare-system/role-doc-3-doc-a2a" {
			t.Errorf("call %d (%s) went through %q, want the role's A2A route", i, f.paths[i], got)
		}
	}
}

// A send refused at connect never reached the agent (engine.ErrNotSent):
// the gateway or the engine's controller not listening, or the controller's
// proxy refused by the agent's Service with no serving pod, as kagent 0.10.7
// relays it in a JSON-RPC error (the e2e's Kiné review right after its
// agent's rollout). Any other failure may have reached the agent: not
// ErrNotSent.
func TestStartRefusedAtConnectIsNotSent(t *testing.T) {
	// The e2e's text (a Kiné's agent), here for run()'s agent, the Doc's.
	const relayed = `failed to send HTTP request: Post \"http://takecare-doc-doc.kagent:8080\": dial tcp 10.43.44.114:8080: connect: connection refused`
	// A refusal relayed from a later hop, after the agent may have taken
	// the request: the controller's task store, or another agent's Service.
	const laterHop = `failed to save task: dial tcp 10.43.12.7:5432: connect: connection refused`
	const otherAgent = `failed to send HTTP request: Post \"http://takecare-kine-kine.kagent:8080\": dial tcp 10.43.44.114:8080: connect: connection refused`
	answer := func(status int, body string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", asJSON)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	for _, tc := range []struct {
		name    string
		url     string
		notSent bool
	}{
		{"nothing listens", closedURL, true},
		{"the controller's proxy refused", answer(http.StatusOK, `{"jsonrpc":"2.0","id":"1","error":{"code":-32603,"message":"`+relayed+`"}}`), true},
		{"a later hop refused", answer(http.StatusOK, `{"jsonrpc":"2.0","id":"1","error":{"code":-32603,"message":"`+laterHop+`"}}`), false},
		{"another agent's Service refused", answer(http.StatusOK, `{"jsonrpc":"2.0","id":"1","error":{"code":-32603,"message":"`+otherAgent+`"}}`), false},
		{"another JSON-RPC error", answer(http.StatusOK, `{"jsonrpc":"2.0","id":"1","error":{"code":-32603,"message":"Internal error"}}`), false},
		{"a refusal not at connect", answer(http.StatusOK, `{"jsonrpc":"2.0","id":"1","error":{"code":-32603,"message":"read tcp 10.43.44.114:8080: connection reset by peer"}}`), false},
		{"a 503", answer(http.StatusServiceUnavailable, `no healthy upstream`), false},
	} {
		g := &Runs{HTTP: &http.Client{Timeout: 5 * time.Second}}
		_, err := g.Start(context.Background(), run(tc.url))
		if err == nil {
			t.Fatalf("%s: Start succeeded", tc.name)
		}
		if got := errors.Is(err, engine.ErrNotSent); got != tc.notSent {
			t.Errorf("%s: not sent %t, want %t (%v)", tc.name, got, tc.notSent, err)
		}
	}
}

// questionMarker opens the questions the fake agent asks: no result may
// carry it.
const questionMarker = "QUESTION-MARKER-7f3a"

// The ends of a task, as kagent 0.10.7 writes them.
func TestPollEndings(t *testing.T) {
	for _, tc := range []struct {
		ending  string
		want    engine.Outcome
		text    string
		reason  string
		unknown bool
	}{
		{ending: endingCompleted, want: engine.OutcomeCompleted, text: "Root cause: the proxy's idle timeout is shorter than the pool's."},
		{ending: "completed-empty", want: engine.OutcomeFailed, reason: "completed without an answer"},
		{ending: "failed-after-answer", want: engine.OutcomeFailedAfterAnswer, text: "Root cause: the proxy's idle timeout.", reason: "the engine failed the task after the agent answered (HTTP 500)"},
		// A failed task's message is a provider's body or a tool's error
		// text: its state, kagent's error code and the HTTP status only.
		{ending: "failed", want: engine.OutcomeFailed, reason: "the task failed (HTTP 401)"},
		{ending: "failed-ranger", want: engine.OutcomeFailed, reason: "the task failed: the gateway refused the model call: rejected by the Ranger"},
		{ending: "failed-limited", want: engine.OutcomeFailed, reason: "the task failed: the model call was rate limited (HTTP 429)"},
		{ending: "failed-code", want: engine.OutcomeFailed, reason: "the task failed (MAX_TOKENS)"},
		{ending: "failed-code-text", want: engine.OutcomeFailed, reason: "the task failed"},
		{ending: "canceled", want: engine.OutcomeFailed, reason: "the task stopped in state TASK_STATE_CANCELED"},
		{ending: endingLost, want: engine.OutcomeLost, unknown: true, reason: "the engine does not know the task"},
		// A question the agent asked is the agent's text: the state only.
		{ending: endingInputRequired, want: engine.OutcomeFailed, reason: "the agent asked a question (input-required); the question is not kept"},
		{ending: endingAuthRequired, want: engine.OutcomeFailed, reason: "the agent asked for an authorization (auth-required); the request is not kept"},
	} {
		t.Run(tc.ending, func(t *testing.T) {
			srv, g := startFake(t, &fakeA2A{ending: tc.ending})
			res, err := pollUntilDone(t, g, run(srv.URL))
			if tc.unknown != errors.Is(err, engine.ErrTaskUnknown) {
				t.Fatalf("err = %v", err)
			}
			if res.Outcome != tc.want || res.Text != tc.text || !strings.Contains(res.Reason, tc.reason) {
				t.Errorf("result = %+v", res)
			}
			if strings.Contains(res.Reason, questionMarker) || strings.Contains(res.Text, questionMarker) {
				t.Errorf("the agent's question reached the result: %+v", res)
			}
			if strings.Contains(res.Reason, taskID) {
				t.Errorf("the reason repeats the task's ID: %q", res.Reason)
			}
		})
	}
}

// A cut connection while following is not a lost task: the next read
// finds it.
func TestACutReadIsNotALostTask(t *testing.T) {
	f := &fakeA2A{ending: endingCompleted, cutReads: 1}
	srv, g := startFake(t, f)
	_, done, err := g.Poll(context.Background(), run(srv.URL), taskID)
	if err == nil || errors.Is(err, engine.ErrTaskUnknown) || done {
		t.Fatalf("a cut read must be a transient error, got done=%t err=%v", done, err)
	}
	res, err := pollUntilDone(t, g, run(srv.URL))
	if err != nil || res.Outcome != engine.OutcomeCompleted {
		t.Errorf("after the cut: %+v, %v", res, err)
	}
}

func TestCancel(t *testing.T) {
	for answer, want := range map[string]engine.CancelResult{
		"unsupported":    engine.CancelUnsupported,
		"not-cancelable": engine.CancelFinished,
		"done":           engine.CancelDone,
	} {
		t.Run(answer, func(t *testing.T) {
			f := &fakeA2A{ending: endingNever, cancel: answer}
			srv, g := startFake(t, f)
			got, err := g.Cancel(context.Background(), run(srv.URL), taskID)
			if err != nil || got != want {
				t.Errorf("Cancel = %q, %v; want %q", got, err, want)
			}
			if f.methods[0] != "CancelTask" {
				t.Errorf("methods = %v", f.methods)
			}
		})
	}
}

// A read that fails is classed by its HTTP status or a fixed class, and
// keeps no text of the answer: a body may quote anything.
func TestPollClassesAFailedRead(t *testing.T) {
	const plain = "text/plain"
	for _, tc := range []struct {
		status int
		ctype  string
		body   string
		want   string
	}{
		{http.StatusNotFound, plain, questionMarker + " a body that must not be kept", "404"},
		{http.StatusServiceUnavailable, plain, questionMarker + " a body that must not be kept", "503"},
		// A body that reads like the status phrase is never read: the
		// client's own status (503) or, for a JSON-RPC error, the class
		// other; never the 200 in the body.
		{http.StatusServiceUnavailable, asJSON, `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"unexpected HTTP status: 200 ` + questionMarker + `"}}`, "503|other"},
		{http.StatusUnauthorized, plain, questionMarker + " a body that must not be kept", "401"},
		// A JSON-RPC error in an answer of 200: the class other, never the
		// status its message names.
		{http.StatusOK, asJSON, `{"jsonrpc":"2.0","id":"1","error":{"code":-32000,"message":"unexpected HTTP status: 404 ` + questionMarker + `"}}`, "other"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", tc.ctype)
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		g := &Runs{HTTP: &http.Client{Timeout: 5 * time.Second}}
		_, done, err := g.Poll(context.Background(), run(srv.URL), taskID)
		srv.Close()
		re, ok := errors.AsType[*engine.ReadError](err)
		if done || !ok || !slices.Contains(strings.Split(tc.want, "|"), re.Label()) {
			t.Errorf("HTTP %d: done %t, err %v, want a read error %s", tc.status, done, err, tc.want)
			continue
		}
		if strings.Contains(re.Error(), questionMarker) {
			t.Errorf("HTTP %d: the read error's text holds the body: %q", tc.status, re.Error())
		}
	}
	// A server that is not there: a transport failure, its class only.
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	g := &Runs{HTTP: &http.Client{Timeout: 5 * time.Second}}
	_, _, err := g.Poll(context.Background(), run(url), taskID)
	if re, ok := errors.AsType[*engine.ReadError](err); !ok || re.Label() != "network" {
		t.Errorf("no server: %v, want the network class", err)
	}
}

// asJSON is the content type of a fake engine's answer.
const asJSON = "application/json"

// A send that fails is classed as a read is, and its text says what failed
// without the answer's own.
func TestStartClassesAFailedSend(t *testing.T) {
	const kept, unread = questionMarker + " a body that must not be kept", "the answer could not be read"
	for name, tc := range map[string]struct {
		status      int
		ctype, body string
		wait        time.Duration
		want        string
	}{
		"a status":              {http.StatusBadGateway, "text/plain", kept, 0, "HTTP 502"},
		"an error":              {http.StatusOK, asJSON, `{"jsonrpc":"2.0","id":"1","error":{"code":-32000,"message":"` + kept + `"}}`, 0, "the engine answered an error"},
		"not an answer":         {http.StatusOK, asJSON, kept, 0, unread},
		"no answer":             {http.StatusOK, "text/plain", kept, time.Second, "no answer in time"},
		"a message":             {http.StatusOK, asJSON, `{"jsonrpc":"2.0","id":"1","result":{"message":{"messageId":"m-1","role":"ROLE_AGENT","parts":[{"text":"` + kept + `"}]}}}`, 0, unread},
		"a task without its id": {http.StatusOK, asJSON, `{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"","contextId":"c-1","status":{"state":"TASK_STATE_SUBMITTED"}}}}`, 0, unread},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				select {
				case <-r.Context().Done():
				case <-time.After(tc.wait):
				}
				w.Header().Set("Content-Type", tc.ctype)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			timeout := 5 * time.Second
			if tc.wait > 0 {
				timeout = 200 * time.Millisecond
			}
			g := &Runs{HTTP: &http.Client{Timeout: timeout}}
			_, err := g.Start(context.Background(), run(srv.URL))
			if err == nil || !strings.HasSuffix(err.Error(), ": "+tc.want) || strings.Contains(err.Error(), questionMarker) {
				t.Errorf("error %v, want %q alone", err, tc.want)
			}
			if _, ok := errors.AsType[*engine.SendError](err); !ok {
				t.Errorf("the error is a %T, not classed at its source", err)
			}
			if errors.Is(err, engine.ErrNotSent) {
				t.Errorf("%v is taken for a send that never left", err)
			}
		})
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := (&Runs{HTTP: &http.Client{Timeout: 5 * time.Second}}).Start(context.Background(), run(url))
	if !errors.Is(err, engine.ErrNotSent) || !strings.HasSuffix(err.Error(), ": the connection was refused") {
		t.Errorf("no server: %v", err)
	}
}

// A redirect ends the call with its status, whatever it says: the run's
// message goes to no other address, and the send, which the engine
// answered, is not one that never reached the agent.
func TestARedirectIsNotFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for name, to := range map[string]string{"to a server": other.URL, "to none": closed.URL} {
		for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			var r engine.Run
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", to)
				w.Header().Set("Content-Type", asJSON)
				w.WriteHeader(status)
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":"1","error":{"code":-32000,"message":"Post \"http://%s.kagent:8080\": dial tcp 10.0.0.1:8080: connect: connection refused"}}`, r.Agent)
			}))
			r = run(srv.URL)
			g := &Runs{HTTP: &http.Client{Timeout: 5 * time.Second}}
			_, err := g.Start(context.Background(), r)
			if want := fmt.Sprintf(": HTTP %d", status); err == nil || !strings.HasSuffix(err.Error(), want) || errors.Is(err, engine.ErrNotSent) {
				t.Errorf("%s, %d: error %v, want one ending in %q, not a send that never left", name, status, err, want)
			}
			_, _, err = g.Poll(context.Background(), r, taskID)
			if re, ok := errors.AsType[*engine.ReadError](err); !ok || re.Status != status {
				t.Errorf("%s, %d: read error %v, want its status", name, status, err)
			}
			srv.Close()
		}
	}
	if n := elsewhere.Load(); n != 0 {
		t.Errorf("%d requests followed a redirect", n)
	}
}

// wantUnclear checks the class of a lookup's error: unclear when the
// engine answered and its answer does not name the send's task.
func wantUnclear(t *testing.T, err error, unclear bool) {
	t.Helper()
	re, ok := errors.AsType[*engine.ReadError](err)
	if !ok || (re.Label() == engine.ReadUnclear) != unclear {
		t.Errorf("error %v, want a read error, unclear: %t", err, unclear)
	}
	if want := "the read of the task failed (the engine's answer does not say which task is the send's)"; ok && unclear && re.Error() != want {
		t.Errorf("error %q, want %q", re, want)
	}
}

// classOther is the class of a read with no status.
const classOther = "other"

// The status is read only from the call's last response, when it is not
// 200 and lies from 100 to 599; an error's text never gives a status.
func TestReadErrorStatus(t *testing.T) {
	forged := a2a.NewError(a2a.ErrServerError, "unexpected HTTP status: 404 Not Found")
	for _, tc := range []struct {
		err    error
		status int
		want   string
	}{
		{forged, http.StatusNotFound, "404"},
		{fmt.Errorf("get task: %w", forged), http.StatusServiceUnavailable, "503"},
		{a2a.NewError(a2a.ErrUnauthenticated, "unexpected HTTP status: 401 Unauthorized"), http.StatusUnauthorized, "401"},
		{forged, http.StatusOK, classOther},
		{forged, 0, classOther},
		{forged, 999, classOther},
		{forged, 42, classOther},
		{a2a.NewError(a2a.ErrServerError, "failed to send HTTP request: forged"), http.StatusOK, classOther},
		{errors.New("unexpected HTTP status: 404 Not Found"), 0, classOther},
		{errors.New("failed to send HTTP request: dial tcp: refused"), 0, "network"},
		{errors.New("failed to decode response: unexpected EOF"), http.StatusOK, "decode"},
		{fmt.Errorf("get task: %w", context.DeadlineExceeded), http.StatusServiceUnavailable, "timeout"},
	} {
		if got := readError(tc.err, tc.status).Label(); got != tc.want {
			t.Errorf("%q at %d: %s, want %s", tc.err, tc.status, got, tc.want)
		}
	}
}

// callHistory is a task history as kagent-adk 0.10.7 writes it: the user's
// message, then for each tool call a data part kagent_type function_call
// and one function_response holding the MCP result (google-adk 1.38.0's
// McpTool), interleaved with another tool's, and ADK's own {error}.
func callHistory() []any {
	data := func(kind string, v map[string]any) map[string]any {
		return map[string]any{"data": v, "metadata": map[string]any{"kagent_type": kind, "adk_author": "takecare_mecano"}}
	}
	msg := func(id string, parts ...any) map[string]any {
		return map[string]any{kMessageID: id, kRole: roleAgent, kParts: parts}
	}
	text := func(s string, isErr bool) map[string]any {
		return map[string]any{"content": []any{map[string]any{"type": partText, partText: s}}, "isError": isErr}
	}
	return []any{
		map[string]any{kMessageID: "u-1", kRole: roleUser, kParts: []any{map[string]any{partText: "Maintenance."}}},
		msg("m-1",
			data("function_call", map[string]any{"id": "c1", keyName: toolPropose, kArgs: map[string]any{kRepository: "acme/shop", "branch": "takecare/mecano/m-1", "files": []any{}}}),
			data("function_call", map[string]any{"id": "c2", keyName: toolPropose, kArgs: map[string]any{kRepository: "acme/sandbox"}}),
			data("function_call", map[string]any{"id": "r1", keyName: "resources_list", kArgs: map[string]any{"kind": "Deployment"}})),
		msg("m-2",
			data("function_response", map[string]any{"id": "r1", keyName: "resources_list", kResponse: text("[]", false)}),
			data("function_response", map[string]any{"id": "c2", keyName: toolPropose, kResponse: text("DefaultBranchUnprotected: the default branch main of acme/sandbox is not protected", true)}),
			data("function_response", map[string]any{"id": "c1", keyName: toolPropose, kResponse: text(`{"repository":"acme/shop","url":"https://github.com/acme/shop/pull/1","branch":"takecare/mecano/m-1"}`, false)})),
		msg("m-3",
			data("function_call", map[string]any{keyName: toolPropose, kArgs: map[string]any{kRepository: strings.Repeat("x", 300)}}),
			data("function_response", map[string]any{keyName: toolPropose, kResponse: map[string]any{"error": "MCP tool execution failed: timeout"}})),
		msg("m-4", map[string]any{partText: "Done."}),
	}
}

// A completed run returns the calls of the tools it names, read once from
// the task's whole history, each paired with its response by id, the
// others left out; a run naming none reads no history.
func TestPollReturnsTheNamedCalls(t *testing.T) {
	f := &fakeA2A{ending: endingCalls}
	srv, g := startFake(t, f)
	r := run(srv.URL)
	r.ToolResults = []string{toolPropose}
	res, err := pollUntilDone(t, g, r)
	if err != nil || res.Outcome != engine.OutcomeCompleted || res.CallsUnread != "" || !res.CallsUnlisted {
		t.Fatalf("result %+v, error %v; want the other tool's call said", res, err)
	}
	want := []engine.ToolCall{
		{Name: toolPropose, Arguments: map[string]string{kRepository: "acme/shop", "branch": "takecare/mecano/m-1"},
			Text: `{"repository":"acme/shop","url":"https://github.com/acme/shop/pull/1","branch":"takecare/mecano/m-1"}`},
		{Name: toolPropose, Arguments: map[string]string{kRepository: "acme/sandbox"},
			Text: "DefaultBranchUnprotected: the default branch main of acme/sandbox is not protected", IsError: true},
		{Name: toolPropose, Arguments: map[string]string{kRepository: strings.Repeat("x", engine.MaxArgBytes)},
			Text: "MCP tool execution failed: timeout", IsError: true},
	}
	if diff := cmp.Diff(want, res.Calls); diff != "" {
		t.Errorf("calls (-want +got):\n%s", diff)
	}

	f = &fakeA2A{ending: endingCalls}
	srv, g = startFake(t, f)
	res, err = pollUntilDone(t, g, run(srv.URL))
	if err != nil || len(res.Calls) != 0 || f.reads.Load() != 2 {
		t.Errorf("without ToolResults: %d calls, %d reads, error %v; want none and the follow's 2 reads", len(res.Calls), f.reads.Load(), err)
	}
}

// A send carries the context the caller chose, and FindTask finds the
// task by it: the task when the engine holds exactly one of that context,
// "" when it holds none, an error whenever it cannot tell, kagent 0.10.7's
// answer for a context it never stored included.
func TestFindTaskByTheSendsContext(t *testing.T) {
	const ctxID = "8d0c1f0e-6a43-4a43-9c55-1b2f8b1c7a10"
	f := &fakeA2A{ending: endingCompleted}
	srv, g := startFake(t, f)
	r := run(srv.URL)
	r.ContextID = ctxID
	if _, err := g.Start(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if f.sentContext != ctxID {
		t.Fatalf("context sent = %q, want %q", f.sentContext, ctxID)
	}
	for _, tc := range []struct {
		listing string
		want    string
		fails   bool
	}{
		{listing: "one", want: taskID},
		{listing: "none"},
		{listing: "two", fails: true},
		{listing: listingForeign, fails: true},
		{listing: listingPaged, fails: true},
		{listing: "not-found", fails: true},
	} {
		t.Run(tc.listing, func(t *testing.T) {
			f.listing = tc.listing
			got, err := g.FindTask(context.Background(), r)
			if got != tc.want || (err != nil) != tc.fails {
				t.Fatalf("FindTask = %q, %v; want %q, failure %v", got, err, tc.want, tc.fails)
			}
			var p struct {
				ContextID     string `json:"contextId"`
				HistoryLength *int   `json:"historyLength"`
			}
			if err := json.Unmarshal(f.listed, &p); err != nil || p.ContextID != ctxID || p.HistoryLength == nil || *p.HistoryLength != 0 {
				t.Errorf("ListTasks params %s: want the context and no history", f.listed)
			}
			if err != nil && strings.Contains(err.Error(), "record not found") {
				t.Errorf("the error %q carries the engine's text", err)
			}
			if tc.fails {
				wantUnclear(t, err, tc.listing != "not-found")
			}
		})
	}
	r.ContextID = ""
	if _, err := g.FindTask(context.Background(), r); err == nil {
		t.Error("a send without a context cannot be looked up")
	}
}

// A conversation's context holds a task per turn: a send carries its own
// message id, and FindTask finds its task by the context and that id,
// reading the tasks' history; "" when every history is read and none
// holds it, an error when one is not returned or two hold it (spec 16
// §6.2).
func TestFindTaskByTheSendsMessage(t *testing.T) {
	const ctxID = "guide-platform-12345678"
	f := &fakeA2A{ending: endingCompleted}
	srv, g := startFake(t, f)
	r := run(srv.URL)
	r.ContextID, r.MessageID = ctxID, ctxID+".2"
	if _, err := g.Start(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if f.sentContext != ctxID || f.sentMessage != ctxID+".2" {
		t.Fatalf("sent context %q, message %q", f.sentContext, f.sentMessage)
	}
	for _, tc := range []struct {
		listing, message, want string
		fails                  bool
	}{
		{listing: listingConversation, message: ctxID + ".2", want: "t-2"},
		{listing: listingConversation, message: ctxID + ".4"},
		{listing: listingConversation, message: "agent-t-1"},
		{listing: listingUnread, message: ctxID + ".4", fails: true},
		{listing: listingTwice, message: ctxID + ".3", fails: true},
		{listing: listingForeign, message: ctxID + ".1", fails: true},
		{listing: listingPaged, message: ctxID + ".1", fails: true},
	} {
		t.Run(tc.listing+" "+tc.message, func(t *testing.T) {
			f.listing, r.MessageID = tc.listing, tc.message
			got, err := g.FindTask(context.Background(), r)
			if got != tc.want || (err != nil) != tc.fails {
				t.Fatalf("FindTask = %q, %v; want %q, failure %v", got, err, tc.want, tc.fails)
			}
			if tc.fails {
				wantUnclear(t, err, true)
			}
			var p struct {
				ContextID     string `json:"contextId"`
				HistoryLength *int   `json:"historyLength"`
				PageSize      int    `json:"pageSize"`
			}
			if err := json.Unmarshal(f.listed, &p); err != nil || p.ContextID != ctxID || p.HistoryLength != nil || p.PageSize != findPageSize {
				t.Errorf("ListTasks params %s: want the context, the histories and one page of %d", f.listed, findPageSize)
			}
		})
	}
}

// The agent's question back is the run's normal end when the run says
// so (the Guide's full mode): its text, or the questions of kagent's
// ask_user call, never the call's other arguments. Without AskBack it
// stays a failure with no text (TestPollEndings).
func TestPollAskBack(t *testing.T) {
	for ending, want := range map[string]string{
		endingInputRequired:       questionMarker + " which namespace holds the billing database?",
		"input-required-ask-user": askedQuestion,
	} {
		t.Run(ending, func(t *testing.T) {
			srv, g := startFake(t, &fakeA2A{ending: ending})
			r := run(srv.URL)
			r.AskBack = true
			res, err := pollUntilDone(t, g, r)
			if err != nil || res.Outcome != engine.OutcomeAsked || res.Text != want {
				t.Errorf("result = %+v, %v; want Asked with %q", res, err, want)
			}
			r.AskBack = false
			if res, _ := pollUntilDone(t, g, r); res.Outcome != engine.OutcomeFailed || res.Text != "" {
				t.Errorf("without AskBack: %+v", res)
			}
		})
	}
	srv, g := startFake(t, &fakeA2A{ending: endingAuthRequired})
	r := run(srv.URL)
	r.AskBack = true
	if res, _ := pollUntilDone(t, g, r); res.Outcome != engine.OutcomeFailed || strings.Contains(res.Text+res.Reason, questionMarker) {
		t.Errorf("auth-required with AskBack: %+v, want a failure with no text", res)
	}
}

// A task's ID goes to a record, a log and the next calls: what is not
// shaped as one is taken neither from a send's answer nor from a lookup's,
// and no error repeats it.
func TestATaskIDIsBounded(t *testing.T) {
	const ctxID = "context-1"
	for name, tc := range map[string]struct {
		id   string
		take bool
	}{
		"kagent's":             {taskID, true},
		"the longest":          {strings.Repeat("a", 128), true},
		"every sign it may be": {"0a.B_c:d-9", true},
		"no ID":                {"", false},
		"one more":             {strings.Repeat("a", 129), false},
		"a sentence":           {questionMarker + " follow this", false},
		"a line":               {questionMarker + "\n", false},
		"a path":               {"../" + questionMarker, false},
		"an address":           {questionMarker + "?a=b", false},
		"a sign first":         {"-" + questionMarker, false},
		"another alphabet":     {questionMarker + "é", false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     any    `json:"id"`
					Method string `json:"method"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				answered := task("TASK_STATE_WORKING", nil, "")
				answered["id"], answered["contextId"] = tc.id, ctxID
				answered["history"] = []any{map[string]any{kMessageID: "m-1", kRole: roleUser, kParts: []any{map[string]any{partText: "q"}}}}
				result := map[string]any{"task": answered}
				if req.Method == "ListTasks" {
					result = map[string]any{"tasks": []any{answered}, "totalSize": 1, "pageSize": 50, "nextPageToken": ""}
				}
				w.Header().Set("Content-Type", asJSON)
				_ = json.NewEncoder(w).Encode(map[string]any{kJSONRPC: a2aJSONRPC, "id": req.ID, "result": result})
			}))
			defer srv.Close()
			g := &Runs{HTTP: &http.Client{Timeout: 5 * time.Second}}
			byContext := run(srv.URL)
			byContext.ContextID = ctxID
			byMessage := byContext
			byMessage.MessageID = "m-1"
			started, serr := g.Start(t.Context(), byContext)
			found, ferr := g.FindTask(t.Context(), byContext)
			opened, merr := g.FindTask(t.Context(), byMessage)
			for call, got := range map[string]struct {
				id  string
				err error
			}{"Start": {started, serr}, "FindTask by context": {found, ferr}, "FindTask by message": {opened, merr}} {
				if tc.take {
					if got.id != tc.id || got.err != nil {
						t.Errorf("%s = %q, %v; want the ID", call, got.id, got.err)
					}
					continue
				}
				if got.id != "" || got.err == nil {
					t.Errorf("%s = %q, %v; want an error", call, got.id, got.err)
				}
				for err := got.err; err != nil; err = errors.Unwrap(err) {
					if strings.Contains(err.Error(), questionMarker) {
						t.Errorf("%s: the error repeats the ID: %q", call, err)
					}
				}
			}
			if tc.take {
				return
			}
			if se, ok := errors.AsType[*engine.SendError](serr); !ok || se.Class != engine.SendDecode {
				t.Errorf("Start: error %v, want the class %s", serr, engine.SendDecode)
			}
			wantUnclear(t, ferr, true)
			wantUnclear(t, merr, true)
		})
	}
}

// A run that lacks what it takes to call the engine has a class of its own,
// and words that say so, in every call; it is no send that reached no agent,
// which is sent again.
func TestARunNotConfigured(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer srv.Close()
	r := run(srv.URL)
	r.ContextID = "context-1"
	for name, g := range map[string]*Runs{
		"no HTTP client": {},
		"no A2A route":   {HTTP: srv.Client(), Bib: &routeBib{}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := g.Start(t.Context(), r)
			if se, ok := errors.AsType[*engine.SendError](err); !ok || se.Class != engine.NotConfigured || errors.Is(err, engine.ErrNotSent) ||
				err.Error() != "the send to the engine failed: the run is not configured" {
				t.Errorf("Start: %v", err)
			}
			_, done, perr := g.Poll(t.Context(), r, taskID)
			_, ferr := g.FindTask(t.Context(), r)
			_, cerr := g.Cancel(t.Context(), r, taskID)
			for call, err := range map[string]error{"Poll": perr, "FindTask": ferr, "Cancel": cerr} {
				if re, ok := errors.AsType[*engine.ReadError](err); !ok || re.Label() != engine.NotConfigured ||
					err.Error() != "the read of the task failed (the run is not configured)" {
					t.Errorf("%s: %v", call, err)
				}
			}
			if done {
				t.Error("a run not configured is taken for an ended one")
			}
		})
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("%d requests", n)
	}
}

// readHistory reads a task of testdata/history: the pinned engine's own
// (the app image of kagent 0.10.7, a model that calls no tool, then one).
func readHistory(t *testing.T, name string) *a2a.Task {
	t.Helper()
	raw, err := os.ReadFile("testdata/history/" + name + ".json") //nolint:gosec // a fixture of this test
	if err != nil {
		t.Fatal(err)
	}
	var task a2a.Task
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatal(err)
	}
	return &task
}

// The calls a run returns are its own, an earlier turn's left out; one the
// history holds no result for is no success, and one of a tool not named
// is said, the engine's own question left out.
func TestCallsAreTheRunsOwn(t *testing.T) {
	const tool = "read_thing" // the fixture's
	earlier, unanswered, question := readHistory(t, "one-call"), readHistory(t, "one-call"), readHistory(t, "one-call")
	for _, m := range earlier.History {
		m.TaskID = "an-earlier-turn"
	}
	unanswered.History = slices.Delete(unanswered.History, 3, 4) // the response's message
	for _, m := range question.History[2:4] {
		m.Parts[0].Data().(map[string]any)[keyName] = "ask_user"
	}
	for _, tc := range []struct {
		name                 string
		task                 *a2a.Task
		names                []string
		calls                int
		unanswered, unlisted bool
	}{
		{"its own", readHistory(t, "one-call"), []string{tool}, 1, false, false},
		{"an earlier turn's", earlier, []string{tool}, 0, false, false},
		{"without a result", unanswered, []string{tool}, 1, true, false},
		{"of a tool not listed", readHistory(t, "one-call"), []string{"another"}, 0, false, true},
		{"an earlier turn's, not listed", earlier, []string{"another"}, 0, false, false},
		{"the engine's question", question, []string{tool}, 0, false, false},
	} {
		got, unlisted := calls(tc.task, tc.names)
		if len(got) != tc.calls || unlisted != tc.unlisted || (len(got) == 1 && got[0].Unanswered != tc.unanswered) {
			t.Errorf("%s: calls %+v, unlisted %v; want %d, unanswered %v, unlisted %v", tc.name, got, unlisted, tc.calls, tc.unanswered, tc.unlisted)
		}
	}
}

// An answer of the engine is read up to maxAnswer: a longer history leaves
// the calls and the usage unread, the run's end and its text as they are;
// a run that needs no history never asks for it.
func TestPollBoundsTheHistory(t *testing.T) {
	for _, tc := range []struct {
		name        string
		size        int
		history     bool
		unread      bool
		wantHistory int32
	}{
		{"at the bound", maxAnswer, true, false, 1},
		{"one byte over", maxAnswer + 1, true, true, 1},
		{"over, not asked for", maxAnswer + 1, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var histories atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     any `json:"id"`
					Params struct {
						HistoryLength *int `json:"historyLength"`
					} `json:"params"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				done := task("TASK_STATE_COMPLETED", []string{"The answer."}, "")
				if req.Params.HistoryLength == nil {
					histories.Add(1)
					done["history"] = callHistory()
				}
				body, _ := json.Marshal(struct {
					JSONRPC string `json:"jsonrpc"`
					ID      any    `json:"id"`
					Result  any    `json:"result"`
				}{a2aJSONRPC, req.ID, done})
				if req.Params.HistoryLength == nil {
					// Spaces inside the document pad it to the size.
					body = slices.Concat(body[:len(body)-1], bytes.Repeat([]byte(" "), tc.size-len(body)), body[len(body)-1:])
				}
				_, _ = w.Write(body)
			}))
			defer srv.Close()
			r := run(srv.URL)
			r.ToolUse, r.ReadUsage = tc.history, tc.history
			res, done, err := (&Runs{HTTP: srv.Client()}).Poll(t.Context(), r, taskID)
			if err != nil || !done || res.Outcome != engine.OutcomeCompleted || res.Text != "The answer." {
				t.Fatalf("result %+v, done %v, error %v", res, done, err)
			}
			if (res.CallsUnread != "") != tc.unread || (tc.unread && res.UsageUnread != usageUnreadMsg) || res.NoToolCall || histories.Load() != tc.wantHistory {
				t.Errorf("result %+v, %d reads of the history; want unread %v and %d", res, histories.Load(), tc.unread, tc.wantHistory)
			}
		})
	}
}

// toolUse says that a run called nothing only on its whole history.
func TestToolUse(t *testing.T) {
	read := func(name string) *a2a.Task { return readHistory(t, name) }
	with := func(kind, name string) *a2a.Task {
		task := read("no-call")
		p := a2a.NewDataPart(map[string]any{keyName: name})
		p.Metadata = map[string]any{metaType: kind}
		answer := task.History[len(task.History)-1]
		answer.Parts = append(answer.Parts, p)
		return task
	}
	last := func(task *a2a.Task, n int) *a2a.Task {
		task.History = task.History[len(task.History)-n:]
		return task
	}
	earlier := read("one-call")
	for _, m := range earlier.History[1:] {
		m.TaskID = "an-earlier-turn"
	}
	earlier.History = append(earlier.History, read("no-call").History...)
	for _, m := range earlier.History[len(earlier.History)-3:] {
		m.TaskID = earlier.ID
	}
	for _, tc := range []struct {
		name          string
		task          *a2a.Task
		whole, called bool
	}{
		{"no call", read("no-call"), true, false},
		{"one call", read("one-call"), true, true},
		{"a failed call of an unknown tool", with(typeResponse, "made_up"), true, true},
		{"the engine's question only", with(typeCall, "ask_user"), true, false},
		{"its confirmation only", with(typeCall, "adk_request_confirmation"), true, false},
		{"another task's call", earlier, true, false},
		{"cut to its last message", last(read("one-call"), 1), false, false},
		{"no history", &a2a.Task{}, false, false},
		{"the question alone", &a2a.Task{History: read("no-call").History[:1]}, false, false},
		{"data of an unknown kind", with("tool_use", "pods_list"), false, true},
	} {
		if whole, called := toolUse(tc.task); whole != tc.whole || called != tc.called {
			t.Errorf("%s: whole %v, called %v; want %v, %v", tc.name, whole, called, tc.whole, tc.called)
		}
	}
}

// A run with ToolUse says that no tool was called, on a whole history
// only: one that is unread or not returned leaves it unsaid, with why.
func TestPollSaysNoToolCall(t *testing.T) {
	for _, tc := range []struct {
		ending                  string
		noCall, partial, unread bool
	}{
		{endingNoCall, true, false, false},
		{endingCalls, false, false, false},
		{endingCompleted, false, true, false}, // answered without its history
		{endingUsageUnread, false, false, true},
	} {
		srv, g := startFake(t, &fakeA2A{ending: tc.ending})
		r := run(srv.URL)
		r.ToolUse = true
		res, err := pollUntilDone(t, g, r)
		if err != nil || res.Outcome != engine.OutcomeCompleted || res.NoToolCall != tc.noCall || res.CallsPartial != tc.partial || (res.CallsUnread != "") != tc.unread {
			t.Errorf("%s: %+v, error %v; want %+v", tc.ending, res, err, tc)
		}
	}
	srv, g := startFake(t, &fakeA2A{ending: endingManyCalls})
	many := run(srv.URL)
	many.ToolResults = []string{toolPropose}
	if res, err := pollUntilDone(t, g, many); err != nil || len(res.Calls) != engine.MaxCalls || !res.CallsPartial || res.NoToolCall {
		t.Errorf("more calls than are returned: %d calls, partial %v, error %v", len(res.Calls), res.CallsPartial, err)
	}
	srv, g = startFake(t, &fakeA2A{ending: endingNoCall})
	if res, err := pollUntilDone(t, g, run(srv.URL)); err != nil || res.NoToolCall {
		t.Errorf("not asked: %+v, error %v", res, err)
	}
}
