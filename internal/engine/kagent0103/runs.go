// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"go.opentelemetry.io/otel/propagation"
	"k8s.io/apimachinery/pkg/types"

	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/ranger"
)

// conversationHeader carries the run's conversation ID to the engine and
// the gateway (ADR 0006); kagent's agents forward it to their tools.
const conversationHeader = "x-conversation-id"

// maxAnswer bounds one answer of the engine, decompressed; a longer one
// fails its call as an unreadable one. Only a whole history can come near
// it: what a run read must fit its model's context, some 4 MiB of text for
// a million tokens, and kagent 0.10.7 keeps a tool's text twice (content
// and structuredContent), which JSON's escapes and the messages' metadata
// can double again. Decoding takes about five times the body, measured at
// 32 MiB, of the operator's 512 MiB.
const maxAnswer = 16 << 20

// cancelUnsupported is how kagent 0.10.7's python runtime answers a
// cancellation (JSON-RPC -32603): python/packages/kagent-adk/src/kagent/adk/
// _agent_executor.py, A2aAgentExecutor.cancel raises
// NotImplementedError("Cancellation is not supported"). Checked on a
// cluster: the task goes on to its end after the refusal.
//
// a2a-go maps -32603 to a2a.ErrInternalError, not to
// a2a.ErrUnsupportedOperation (-32004; internal/jsonrpc/jsonrpc.go in
// v2.6.0): on 0.10.7 only this string match recognizes the refusal. Cancel
// keeps both: the sentinel for an engine that answers per the A2A
// specification, the string for kagent 0.10.7. Do not drop the string
// match as redundant.
const cancelUnsupported = "Cancellation is not supported"

// Runs drives runs over A2A (ADR 0009), through the gateway.
//
// The URL is built from the gateway's base URL and Agents.Endpoint, never
// from the agent card: through the gateway, the card's top-level URL may
// point past the gateway (spike 001 report §5.2), and the card serves only
// EngineReady. The client is created from that URL (NewFromEndpoints) and
// never fetches a card.
//
// Runs are sent non-blocking (returnImmediately): kagent 0.10.7 passes the
// request through to the agent, which answers at once with the task
// SUBMITTED and its ID (checked on a cluster at 0.10.3; the code path is
// unchanged in 0.10.7), so that the caller records
// the ID before following the task with GetTask.
type Runs struct {
	// HTTP is the shared client for A2A calls; its timeout bounds one call.
	HTTP *http.Client
	// Bib wraps the transport of a run's calls on its role's A2A route
	// (engine.Run.A2ARoute) with the operator's own token, once the
	// route's Bib policy is in force (roleagent.A2ABib). Set, a run that
	// names no route is refused before anything is sent.
	Bib RouteTransport
}

// RouteTransport wraps the transport of the calls on one A2A route.
type RouteTransport interface {
	Transport(next http.RoundTripper, route types.NamespacedName) http.RoundTripper
}

var _ engine.Runs = (*Runs)(nil)

// headers adds the conversation ID and the caller's trace context to every
// A2A request of a run, bounds the answer (maxAnswer), and keeps the HTTP
// status of the last response: readError classes a failed call by it.
type headers struct {
	next           http.RoundTripper
	conversationID string
	status         *atomic.Int32
}

func (h headers) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	out := req.Clone(ctx)
	out.Header.Set(conversationHeader, h.conversationID)
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(out.Header))
	resp, err := h.next.RoundTrip(out)
	if resp != nil {
		h.status.Store(int32(resp.StatusCode)) //nolint:gosec // an HTTP status fits
		resp.Body = http.MaxBytesReader(nil, resp.Body, maxAnswer)
	}
	return resp, err
}

// URL is the run's A2A endpoint: the gateway's base URL and the agent's
// path, with the trailing slash kagent serves.
func URL(r engine.Run) string {
	return strings.TrimSuffix(r.GatewayURL, "/") + (&Agents{}).Endpoint(r.Namespace, r.Agent).Path + "/"
}

// client builds a client for one call of a run, with the HTTP status of
// that call's last response.
func (g *Runs) client(ctx context.Context, r engine.Run) (*a2aclient.Client, *atomic.Int32, error) {
	base := g.HTTP
	if base == nil {
		return nil, nil, errors.New("no HTTP client for A2A")
	}
	next := base.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	if g.Bib != nil {
		if r.A2ARoute.Name == "" || r.A2ARoute.Namespace == "" {
			return nil, nil, fmt.Errorf("the run of %s names no A2A route", r.Agent)
		}
		next = g.Bib.Transport(next, r.A2ARoute)
	}
	// The shared client's timeout (30 s, cmd/operator/main.go) bounds one
	// read of the task: a read that hangs fails with class timeout, so the
	// follow never takes it for a pause (internal/runs).
	status := new(atomic.Int32)
	// No redirect is followed, as in internal/mcp: it would take the run's
	// message to another address. It fails the call with its status.
	hc := &http.Client{Transport: headers{next: next, conversationID: r.ConversationID, status: status}, Timeout: base.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	c, err := a2aclient.NewFromEndpoints(ctx,
		[]*a2a.AgentInterface{{URL: URL(r), ProtocolBinding: a2a.TransportProtocolJSONRPC, ProtocolVersion: a2a.Version}},
		a2aclient.WithJSONRPCTransport(hc))
	if err != nil {
		return nil, nil, fmt.Errorf("A2A client for %s: %w", URL(r), err)
	}
	return c, status, nil
}

// Start implements engine.Runs.
func (g *Runs) Start(ctx context.Context, r engine.Run) (string, error) {
	c, status, err := g.client(ctx, r)
	if err != nil {
		return "", &engine.SendError{Class: engine.NotConfigured, Err: err}
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(r.Message))
	msg.ContextID = r.ContextID
	if r.MessageID != "" {
		msg.ID = r.MessageID
	}
	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		return "", sendError(err, int(status.Load()), r.Agent)
	}
	task, ok := res.(*a2a.Task)
	if !ok || !taskIDShape.MatchString(string(task.ID)) {
		return "", &engine.SendError{Class: engine.SendDecode, Err: fmt.Errorf("the engine answered %T, not a task with an ID", res)}
	}
	return string(task.ID), nil
}

// taskIDShape is what is taken for a task's ID, which goes to a record, a log
// and the next calls: kagent 0.10.7's are UUIDs.
var taskIDShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// sendError classes a failed send, as readError a failed read. A redirect
// is an answer, whatever its text.
func sendError(err error, status int, agent string) *engine.SendError {
	if status/100 != 3 && refusedAtConnect(err, agent) {
		return &engine.SendError{Class: engine.SendRefused, Err: fmt.Errorf("%w: %w", engine.ErrNotSent, err)}
	}
	re := readError(err, status)
	se := &engine.SendError{Status: re.Status, Class: re.Class, Err: err}
	if _, ok := errors.AsType[*a2a.Error](err); ok && re.Status == 0 && re.Class == engine.SendOther {
		se.Class = engine.SendAnswered
	}
	return se
}

// refusedConnect is the end of Go's error for a TCP connection refused at
// its opening (net.OpError "dial tcp …: connect: connection refused").
const refusedConnect = "connect: connection refused"

// refusedAtConnect says whether a send failed before any byte of it was
// sent: the connection to the gateway refused, or kagent 0.10.7's
// controller refused when it opens its own connection to the agent's
// Service, which kube-proxy rejects while no pod of the agent serves
// (right after a rollout the engine already calls Ready). The controller
// relays its Go dial error as the JSON-RPC error's message (seen in the
// e2e), so only that shape is matched: its post to the agent's own Service
// (`Post "http://<agent>.<namespace>:8080"`), "dial tcp" and the connect
// refusal. A dial error relayed from a later hop (the controller's task
// store, for one) names another host: the agent may have taken the
// request, so it is not taken for a send that never reached it. A reset, a
// timeout or any other answer may come after the agent took the request.
// The text is kagent 0.10.7's: recheck it at each kagent bump.
func refusedAtConnect(err error, agent string) bool {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, `Post "http://`+agent+`.`) && strings.Contains(msg, "dial tcp ") && strings.Contains(msg, refusedConnect)
}

// FindTask reads the tasks of the send's context (r.ContextID), after a
// send whose answer was lost: the task's ID when the engine holds exactly
// one, "" when it answers none. Any other answer is an error, the caller
// cannot tell whether the send took. With r.MessageID, the context may
// hold the tasks of earlier sends (the Guide's conversation, spec 16
// §6.2): the send's own task is the one whose history holds that message
// (a2a-go's task store keeps the message that opened a task in its
// history), "" when every task's history is read and none holds it.
//
// kagent 0.10.7 answers ListTasks from its task store, filtered by
// contextId (go/core/internal/a2a/task_query_store.go), and its python
// runtime keeps the context the message carries as the session's ID
// (kagent-adk converters/request_converter.py). A context it never saw is
// an error there (the session's read fails, JSON-RPC -32603), not an empty
// list: it is not taken for "no task", since the same answer comes when
// the session is stored under another user.
func (g *Runs) FindTask(ctx context.Context, r engine.Run) (string, error) {
	if r.ContextID == "" {
		return "", errors.New("the send carried no context ID")
	}
	c, status, err := g.client(ctx, r)
	if err != nil {
		return "", &engine.ReadError{Class: engine.NotConfigured, Err: err}
	}
	none := 0
	req := &a2a.ListTasksRequest{ContextID: r.ContextID, HistoryLength: &none}
	if r.MessageID != "" {
		req.HistoryLength, req.PageSize = nil, findPageSize
	}
	res, err := c.ListTasks(ctx, req)
	if err != nil {
		return "", readError(err, int(status.Load()))
	}
	if r.MessageID != "" {
		return byMessage(res, r)
	}
	var ids []string
	for _, t := range res.Tasks {
		if t != nil && t.ContextID == r.ContextID && taskIDShape.MatchString(string(t.ID)) {
			ids = append(ids, string(t.ID))
		}
	}
	switch {
	case len(ids) != len(res.Tasks) || res.NextPageToken != "":
		return "", unclear("the engine's list for context %s is not that context's tasks on one page", r.ContextID)
	case len(ids) > 1:
		return "", unclear("the engine holds %d tasks for context %s", len(ids), r.ContextID)
	case len(ids) == 1:
		return ids[0], nil
	}
	return "", nil
}

// unclear is a lookup that was answered and does not name the send's task.
func unclear(format string, args ...any) *engine.ReadError {
	return &engine.ReadError{Class: engine.ReadUnclear, Err: fmt.Errorf(format, args...)}
}

// findPageSize is the page FindTask asks for: kagent 0.10.7 serves at most
// 100 tasks a page (go/core/internal/a2a/task_query_store.go), more than a
// conversation's 50 turns.
const findPageSize = 100

// byMessage finds, among a context's tasks, the one a message opened.
func byMessage(res *a2a.ListTasksResponse, r engine.Run) (string, error) {
	if res.NextPageToken != "" {
		return "", unclear("the engine's list for context %s is not on one page", r.ContextID)
	}
	var ids []string
	for _, t := range res.Tasks {
		if t == nil || t.ContextID != r.ContextID || !taskIDShape.MatchString(string(t.ID)) {
			return "", unclear("the engine's list for context %s holds something other than its tasks", r.ContextID)
		}
		if len(t.History) == 0 {
			// A task whose history is not returned could be the send's.
			return "", unclear("the engine returned a task of context %s without its history", r.ContextID)
		}
		if slices.ContainsFunc(t.History, func(m *a2a.Message) bool {
			return m != nil && m.ID == r.MessageID && m.Role == a2a.MessageRoleUser
		}) {
			ids = append(ids, string(t.ID))
		}
	}
	switch len(ids) {
	case 0:
		return "", nil
	case 1:
		return ids[0], nil
	}
	return "", unclear("the engine holds %d tasks for message %s", len(ids), r.MessageID)
}

// Poll implements engine.Runs.
func (g *Runs) Poll(ctx context.Context, r engine.Run, taskID string) (engine.Result, bool, error) {
	c, status, err := g.client(ctx, r)
	if err != nil {
		return engine.Result{}, false, &engine.ReadError{Class: engine.NotConfigured, Err: err}
	}
	none := 0
	task, err := c.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(taskID), HistoryLength: &none})
	switch {
	case errors.Is(err, a2a.ErrTaskNotFound):
		return engine.Result{Outcome: engine.OutcomeLost, Reason: engine.ErrTaskUnknown.Error()}, true, engine.ErrTaskUnknown
	case err != nil:
		return engine.Result{}, false, readError(err, int(status.Load()))
	}
	if !task.Status.State.Terminal() && task.Status.State != a2a.TaskStateInputRequired && task.Status.State != a2a.TaskStateAuthRequired {
		return engine.Result{}, false, nil
	}
	res := outcome(task)
	if r.AskBack && task.Status.State == a2a.TaskStateInputRequired {
		res = asked(task)
	}
	wantCalls := res.Outcome == engine.OutcomeCompleted && (len(r.ToolResults) > 0 || r.ToolUse)
	if !wantCalls && !r.ReadUsage {
		return res, true, nil
	}
	// The calls and the usage come from the whole history, read once the
	// task is over: the follow above reads none of it.
	full, err := c.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(taskID)})
	if err != nil || full == nil {
		if wantCalls {
			res.CallsUnread = historyUnreadMsg
		}
		if r.ReadUsage {
			res.UsageUnread = usageUnreadMsg
		}
		return res, true, nil
	}
	if wantCalls {
		res.Calls, res.CallsUnlisted = calls(full, r.ToolResults)
		whole, called := toolUse(full)
		res.CallsPartial = !whole || len(res.Calls) >= engine.MaxCalls
		res.NoToolCall = whole && !called
	}
	if r.ReadUsage {
		res.Usage, res.UsageUnread = taskUsage(full)
	}
	return res, true, nil
}

// readError classes a failed call to the engine, keeping no text of it:
// the HTTP status (100 to 599) of the call's last response when it was not
// 200, or a fixed class. The status comes from the transport, never from an
// error's text: since a2a-go v2.9.0 an HTTP failure is an *a2a.Error
// (ErrServerError, or ErrUnauthenticated / ErrUnauthorized for 401 / 403)
// whose message holds the status line, the same type and sentinel as a
// JSON-RPC error whose message is the server's own and may be anything;
// its ServiceParams hold the response headers, not the status
// (internal/jsonrpc FromHTTPError, a2a/errors.go). A transport failure
// opens with "failed to send HTTP request", an unreadable answer with
// "failed to decode response" (a2aclient/jsonrpc.go). TestPollClassesAFailedRead,
// through the real client, is the tripwire for that wording at a bump.
func readError(err error, status int) *engine.ReadError {
	re := &engine.ReadError{Err: err, Class: "other"}
	var ne net.Error
	var ae *a2a.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		re.Class = "timeout"
		return re
	case status != http.StatusOK && status >= 100 && status <= 599:
		re.Status, re.Class = status, ""
		return re
	case errors.As(err, &ae):
		// A JSON-RPC error: its message is the server's, never read.
		return re
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		switch msg := e.Error(); {
		case strings.HasPrefix(msg, "failed to send HTTP request"):
			re.Class = "network"
			return re
		case strings.HasPrefix(msg, "failed to decode response"):
			re.Class = "decode"
			return re
		}
	}
	return re
}

// outcome maps a task that stopped to a result. A failure after an answer
// is told apart: kagent once failed a task that had produced a correct
// diagnosis (spike 001), which is a bug of the engine, not of the run.
func outcome(t *a2a.Task) engine.Result {
	answer := artifactsText(t)
	switch t.Status.State {
	case a2a.TaskStateCompleted:
		// kagent puts the answer in the artifacts; a completed status
		// carries no message (kagent-adk 0.10.7, _agent_executor.py).
		if strings.TrimSpace(answer) == "" && t.Status.Message != nil {
			answer = partsText(t.Status.Message.Parts)
		}
		if strings.TrimSpace(answer) == "" {
			return engine.Result{Outcome: engine.OutcomeFailed, Reason: "the task completed without an answer"}
		}
		return engine.Result{Outcome: engine.OutcomeCompleted, Text: answer}
	case a2a.TaskStateFailed:
		if strings.TrimSpace(answer) != "" {
			return engine.Result{Outcome: engine.OutcomeFailedAfterAnswer, Text: answer, Reason: "the engine failed the task after the agent answered" + errorDetail(t.Status.Message)}
		}
		return engine.Result{Outcome: engine.OutcomeFailed, Reason: "the task failed" + errorDetail(t.Status.Message)}
	case a2a.TaskStateInputRequired:
		// The status message is the agent's question and its tool call's
		// arguments: its text, never written in a record (ADR 0006).
		return engine.Result{Outcome: engine.OutcomeFailed, Reason: engine.ReasonQuestionAsked}
	case a2a.TaskStateAuthRequired:
		return engine.Result{Outcome: engine.OutcomeFailed, Reason: "the agent asked for an authorization (auth-required); the request is not kept"}
	default:
		return engine.Result{Outcome: engine.OutcomeFailed, Text: answer, Reason: fmt.Sprintf("the task stopped in state %s", t.Status.State)}
	}
}

// asked reads the agent's question back on a run with AskBack (the
// Guide's full mode, spec 16 §6.2): the status message's text, else the
// questions of kagent's ask_user call it carries, as a function call or
// inside the confirmation kagent asks for it (kagent-adk 0.10.7,
// tools/ask_user_tool.py: args.questions[].question). Nothing else of the
// message is read: no tool argument, no payload.
func asked(t *a2a.Task) engine.Result {
	var lines []string
	if m := t.Status.Message; m != nil {
		if text := strings.TrimSpace(partsText(m.Parts)); text != "" {
			lines = append(lines, text)
		}
		for _, p := range m.Parts {
			if len(lines) > 0 || p == nil {
				break
			}
			if d, ok := p.Content.(a2a.Data); ok {
				m, _ := d.Value.(map[string]any)
				lines = append(lines, askUserQuestions(m)...)
			}
		}
	}
	if len(lines) == 0 {
		return engine.Result{Outcome: engine.OutcomeFailed, Reason: "the agent asked a question back without its text"}
	}
	return engine.Result{Outcome: engine.OutcomeAsked, Text: strings.Join(slices.Compact(lines), "\n")}
}

// askUserQuestions are the questions of an ask_user call in a function
// call's data: {"name": "ask_user", "args": {"questions": [...]}}, or the
// confirmation's {"name": "adk_request_confirmation", "args":
// {"originalFunctionCall": {that call}}}.
func askUserQuestions(data map[string]any) []string {
	if data == nil {
		return nil
	}
	args, _ := data["args"].(map[string]any)
	switch data["name"] {
	case "adk_request_confirmation":
		orig, _ := args["originalFunctionCall"].(map[string]any)
		return askUserQuestions(orig)
	case "ask_user":
		qs, _ := args["questions"].([]any)
		var out []string
		for _, q := range qs {
			if m, ok := q.(map[string]any); ok {
				if s, ok := m["question"].(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
		}
		return out
	}
	return nil
}

// A failed task's status message is kagent's str(exception) or an ADK
// error message: a model provider's error carries its whole response body
// ("Error code: 401 - {…}"), which can quote the conversation, and a tool
// server's error its own text (kagent-adk 0.10.7, _agent_executor.py,
// converters/event_converter.py). None of it is kept: only kagent's error
// code, when it is one (kagent_error_code: API_ERROR, SAFETY, MAX_TOKENS…),
// and the HTTP status a provider error opens with.
var (
	errorCodeShape = regexp.MustCompile(`^[A-Z][A-Z_]{0,39}$`)
	httpStatusOpen = regexp.MustCompile(`^Error code: ([1-5][0-9]{2})\b`)
)

// A failed task's message is never passed through. The Ranger's refusal
// is recognized by its exact sentence; a 429 is reported as a status,
// whoever sent it (the gateway's cap or the provider's own limit: the
// Ranger's RequestsRateLimited event and counter say when it was ours).
const (
	refusedByRanger = "the gateway refused the model call: rejected by the Ranger"
	rateLimited     = "the model call was rate limited (HTTP 429)"
)

// errorDetail is the part of a failed task's reason taken from its status
// message: ": rejected by the Ranger…", " (API_ERROR, HTTP 401)", or nothing.
func errorDetail(m *a2a.Message) string {
	if m == nil {
		return ""
	}
	text := strings.TrimSpace(partsText(m.Parts))
	if strings.Contains(text, ranger.RejectMessage) {
		return ": " + refusedByRanger
	}
	var parts []string
	if code, ok := m.Metadata["kagent_error_code"].(string); ok && errorCodeShape.MatchString(code) {
		parts = append(parts, code)
	}
	if s := httpStatusOpen.FindStringSubmatch(text); s != nil {
		if s[1] == "429" {
			return ": " + rateLimited
		}
		parts = append(parts, "HTTP "+s[1])
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func artifactsText(t *a2a.Task) string {
	var b strings.Builder
	for _, art := range t.Artifacts {
		if art != nil {
			b.WriteString(partsText(art.Parts))
		}
	}
	return b.String()
}

func partsText(parts []*a2a.Part) string {
	var b strings.Builder
	for _, p := range parts {
		if p != nil {
			b.WriteString(p.Text())
		}
	}
	return b.String()
}

// Cancel implements engine.Runs.
func (g *Runs) Cancel(ctx context.Context, r engine.Run, taskID string) (engine.CancelResult, error) {
	c, status, err := g.client(ctx, r)
	if err != nil {
		return "", &engine.ReadError{Class: engine.NotConfigured, Err: err}
	}
	_, err = c.CancelTask(ctx, &a2a.CancelTaskRequest{ID: a2a.TaskID(taskID)})
	switch {
	case err == nil:
		return engine.CancelDone, nil
	case errors.Is(err, a2a.ErrTaskNotCancelable), errors.Is(err, a2a.ErrTaskNotFound):
		return engine.CancelFinished, nil
	case errors.Is(err, a2a.ErrUnsupportedOperation), strings.Contains(err.Error(), cancelUnsupported):
		return engine.CancelUnsupported, nil
	default:
		return "", readError(err, int(status.Load()))
	}
}
