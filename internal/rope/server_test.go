// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

const (
	ns         = "takecare-system"
	issuerURL  = "https://idp.example.test"
	guideName  = "platform"
	idpName    = "corp-idp"
	callerShop = "shop"
	callerPay  = "pay"
)

func approvedList() *v1alpha1.TakeCareApprovedList {
	return &v1alpha1.TakeCareApprovedList{Name: bib.ListName, Spec: v1alpha1.TakeCareApprovedListSpec{
		Issuers: []v1alpha1.ApprovedIssuer{{
			Name: idpName, Issuer: issuerURL, JWKSURL: issuerURL + "/certs",
			DiscoveryURL: issuerURL + "/.well-known/openid-configuration", Audience: "takecare-rope",
		}},
		Callers: []v1alpha1.ApprovedCaller{
			{Name: callerShop, Kind: v1alpha1.CallerAssistant, Issuer: idpName, Subject: "shop-subject"},
			{Name: callerPay, Kind: v1alpha1.CallerAssistant, Issuer: idpName, Subject: "pay-subject"},
			{Name: "alice", Kind: v1alpha1.CallerPerson, Issuer: idpName, Subject: "alice-subject"},
			{Name: "unserved", Kind: v1alpha1.CallerAssistant, Issuer: idpName, Subject: "unserved-subject"},
		},
	}}
}

func guideFixture() *v1alpha1.TakeCareGuide {
	g := &v1alpha1.TakeCareGuide{Name: guideName, Namespace: ns, Generation: 3}
	g.Spec.Rope = v1alpha1.GuideRope{Callers: []string{callerShop, callerPay}, People: []string{"alice"}, TimeoutSeconds: 120, WaitSeconds: 5, Concurrency: 1, Queue: new(int32(1))}
	g.Status.Level = v1alpha1.LevelPractitioner
	g.Status.BlindSpots = []v1alpha1.BlindSpot{{Entity: "service/ledger", Reason: "NotOnGround"}}
	return g
}

type fixture struct {
	t       *testing.T
	c       client.Client
	srv     *httptest.Server
	metrics *Metrics
	spans   *tracetest.SpanRecorder
}

func newFixture(t *testing.T, objs ...client.Object) *fixture {
	t.Helper()
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	objs = append(objs, approvedList(), guideFixture())
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).WithStatusSubresource(&v1alpha1.TakeCareConversation{}).Build()
	m, err := NewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	// Each read of the time moves it a second: a wait of five seconds ends
	// after a few polls, with no sleep in the test.
	var tick atomic.Int64
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	spans := tracetest.NewSpanRecorder()
	server := &Server{Reader: c, Writer: c, Namespace: ns, Host: "rope.example.test", Metrics: m, Poll: time.Millisecond,
		Tracer: sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test"),
		Now:    func() time.Time { return start.Add(time.Duration(tick.Add(1)) * time.Second) }}
	f := &fixture{t: t, c: c, srv: httptest.NewServer(server), metrics: m, spans: spans}
	t.Cleanup(f.srv.Close)
	return f
}

// as are the headers the gateway sets for a caller's token.
func as(subject string) http.Header {
	h := http.Header{}
	h.Set(bib.HeaderCallerIssuer, issuerURL)
	h.Set(bib.HeaderCallerSubject, subject)
	return h
}

func (f *fixture) do(method, path string, h http.Header, body []byte) (*http.Response, []byte) {
	f.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, f.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	maps.Copy(req.Header, h)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.srv.Client().Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

// rpc sends one JSON-RPC call to the Guide's endpoint.
func (f *fixture) rpc(h http.Header, method string, params any) (*http.Response, rpcReply) {
	f.t.Helper()
	p, err := json.Marshal(params)
	if err != nil {
		f.t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": json.RawMessage(p)})
	resp, out := f.do(http.MethodPost, Prefix+guideName+"/", h, body)
	var r rpcReply
	if err := json.Unmarshal(out, &r); err != nil {
		f.t.Fatalf("not a JSON-RPC answer (%d): %s", resp.StatusCode, out)
	}
	return resp, r
}

type rpcReply struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (r rpcReply) task(t *testing.T) *a2a.Task {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("error %d: %s", r.Error.Code, r.Error.Message)
	}
	var sr a2a.StreamResponse
	if err := json.Unmarshal(r.Result, &sr); err == nil {
		if task, ok := sr.Event.(*a2a.Task); ok {
			return task
		}
	}
	var task a2a.Task
	if err := json.Unmarshal(r.Result, &task); err != nil {
		t.Fatalf("not a task: %s", r.Result)
	}
	return &task
}

func send(question, id string) *a2a.SendMessageRequest {
	m := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(question))
	m.ID = id
	return &a2a.SendMessageRequest{Message: m}
}

func (f *fixture) conversations() []v1alpha1.TakeCareConversation {
	f.t.Helper()
	var list v1alpha1.TakeCareConversationList
	if err := f.c.List(context.Background(), &list, client.InNamespace(ns)); err != nil {
		f.t.Fatal(err)
	}
	return list.Items
}

// The operator's caller check (spec 16 §5.1, §14): missing, doubled or
// forged headers, a person, an assistant the Guide does not serve and an
// unknown Guide read the same 403; the card is behind the check.
func TestCallerCheck(t *testing.T) {
	f := newFixture(t)
	card := Prefix + guideName + "/" + CardPath
	twice := as("shop-subject")
	twice.Add(bib.HeaderCallerSubject, "pay-subject")
	forged := as("shop-subject")
	forged.Set(bib.HeaderCallerIssuer, "https://forged.example.test")
	for name, h := range map[string]http.Header{
		"no headers":        {},
		"two subjects":      twice,
		"a forged issuer":   forged,
		"an unknown sub":    as("stranger"),
		"a person":          as("alice-subject"),
		"an unserved entry": as("unserved-subject"),
	} {
		resp, body := f.do(http.MethodGet, card, h, nil)
		if resp.StatusCode != http.StatusForbidden || strings.TrimSpace(string(body)) != bodyForbidden {
			t.Errorf("%s: %d %q, want 403 %q", name, resp.StatusCode, body, bodyForbidden)
		}
	}
	if got := testutil.ToFloat64(f.metrics.Refused.WithLabelValues(guideName, RefusedCallerCheck)); got != 6 {
		t.Errorf("caller-check refusals counted %v, want 6", got)
	}
	resp, body := f.do(http.MethodGet, Prefix+"elsewhere/"+CardPath, as("shop-subject"), nil)
	if resp.StatusCode != http.StatusForbidden || strings.TrimSpace(string(body)) != bodyForbidden {
		t.Errorf("an unknown Guide: %d %q, want the same 403", resp.StatusCode, body)
	}
	if n := testutil.CollectAndCount(f.metrics.Refused); n != 1 {
		t.Errorf("%d refusal series: an unknown Guide must not mint a label", n)
	}
	resp, body = f.do(http.MethodGet, card, as("shop-subject"), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a listed caller's card: %d", resp.StatusCode)
	}
	var c a2a.AgentCard
	if err := json.Unmarshal(body, &c); err != nil {
		t.Fatal(err)
	}
	if c.Capabilities.Streaming || len(c.Skills) != 2 || c.Skills[1].ID != "walk-runbook" || len(c.SecuritySchemes) != 1 {
		t.Errorf("card = %+v", c)
	}
	if !strings.Contains(string(body), issuerURL+"/.well-known/openid-configuration") {
		t.Errorf("the card names no discovery URL: %s", body)
	}
	for _, p := range []string{Prefix + guideName, Prefix + guideName + "/other", Prefix + "Bad_Name/", "/elsewhere/"} {
		if resp, _ := f.do(http.MethodPost, p, as("shop-subject"), nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("POST %s: %d, want 404", p, resp.StatusCode)
		}
	}
}

// A send writes the record with the masked question and returns the
// completed task with its one artifact once the runner ends the turn.
func TestSendAnswered(t *testing.T) {
	f := newFixture(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 2000 {
			list := f.conversations()
			if len(list) == 1 && list[0].Status.Phase == v1alpha1.RunQueued {
				c := list[0]
				before := c.DeepCopy()
				now := metav1.Now()
				c.Status.Phase, c.Status.CompletedAt, c.Status.Outcome = v1alpha1.RunCompleted, &now, v1alpha1.TurnAnswered
				c.Status.Degraded = &v1alpha1.Degradation{Reason: EdgeReason}
				c.Status.Turns[0].Answer, c.Status.Turns[0].Outcome = "Restart it.", v1alpha1.TurnAnswered
				c.Status.Turns[0].Sources = []v1alpha1.ConversationSource{{Kind: "Runbook", Ref: "rb-restart"}}
				if err := f.c.Status().Patch(context.Background(), &c, client.MergeFrom(before)); err != nil {
					t.Error(err)
				}
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	_, r := f.rpc(as("shop-subject"), "SendMessage", send("who owns cart? ask oncall.corpus@example.com", "m-1"))
	<-done
	task := r.task(t)
	if task.Status.State != a2a.TaskStateCompleted || len(task.Artifacts) != 1 {
		t.Fatalf("task = %+v", task)
	}
	list := f.conversations()
	c := list[0]
	if string(task.ID) != c.Name || task.ContextID != c.Name || c.Name != Name(guideName, callerShop, "m-1") {
		t.Errorf("task %s / %s, record %s", task.ID, task.ContextID, c.Name)
	}
	if c.Spec.Caller != callerShop || c.Spec.Mode != v1alpha1.ModeLeadClimber || c.Spec.Level != v1alpha1.LevelPractitioner {
		t.Errorf("spec = %+v", c.Spec)
	}
	if q := c.Status.Turns[0].Question; strings.Contains(q, "oncall.corpus") || !strings.Contains(q, "<EMAIL_ADDRESS>") {
		t.Errorf("the record's question is not masked: %q", q)
	}
	parts := task.Artifacts[0].Parts
	if len(parts) != 2 || parts[0].Text() != "Restart it." {
		t.Fatalf("parts = %+v", parts)
	}
	data, _ := json.Marshal(parts[1].Data())
	for _, want := range []string{`"conversation":"` + c.Name + `"`, `"rb-restart"`, `"level":"Practitioner"`, `"service/ledger"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the data part %s lacks %s", data, want)
		}
	}
	// The same message again is the same record and task.
	_, again := f.rpc(as("shop-subject"), "SendMessage", send("who owns cart?", "m-1"))
	if again.task(t).ID != task.ID || len(f.conversations()) != 1 {
		t.Error("a retried send made another record")
	}
	// Another caller cannot read it; its owner can.
	_, other := f.rpc(as("pay-subject"), "GetTask", a2a.GetTaskRequest{ID: task.ID})
	if other.Error == nil || other.Error.Code != -32001 {
		t.Errorf("another caller's get: %+v, want task not found (-32001)", other.Error)
	}
	_, own := f.rpc(as("shop-subject"), "GetTask", a2a.GetTaskRequest{ID: task.ID})
	if own.task(t).Status.State != a2a.TaskStateCompleted {
		t.Error("the owner's get is not the completed task")
	}
}

// What a lead-climber call may not carry is refused, and what the record
// may not keep is not written (spec 16 §5.3, §5.4, §9).
func TestSendRefusals(t *testing.T) {
	secret := "AKIA" + strings.Repeat("Q", 16)
	cases := []struct {
		name, question, reason string
		state                  a2a.TaskState
	}{
		{"empty", "  ", RefusedEmpty, a2a.TaskStateRejected},
		{"too long", strings.Repeat("x", v1alpha1.MaxQuestionBytes+1), RefusedTooLong, a2a.TaskStateRejected},
		{"secret shape", "rotate " + secret + " please", RefusedSecretShape, a2a.TaskStateRejected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			_, r := f.rpc(as("shop-subject"), "SendMessage", send(tc.question, "m-"+tc.reason))
			task := r.task(t)
			if task.Status.State != tc.state || task.Status.Message == nil {
				t.Fatalf("task = %+v", task)
			}
			if msg := task.Status.Message.Parts[0].Text(); strings.Contains(msg, secret) || !strings.HasPrefix(msg, "refused:") {
				t.Errorf("the phrase %q", msg)
			}
			list := f.conversations()
			if len(list) != 1 {
				t.Fatalf("%d records", len(list))
			}
			turn := list[0].Status.Turns[0]
			if turn.Question != "" || turn.Answer != "" || turn.Outcome != v1alpha1.TurnRefused || list[0].Status.Phase != v1alpha1.RunCompleted {
				t.Errorf("record = %+v", list[0].Status)
			}
			if got := testutil.ToFloat64(f.metrics.Refused.WithLabelValues(guideName, tc.reason)); got != 1 {
				t.Errorf("refusals %v", got)
			}
			// One trace for the turn, ended, naming the record and the
			// caller's entry, and holding nothing of the question.
			ended := f.spans.Ended()
			if len(ended) != 1 || ended[0].Name() != "invoke_agent guide" {
				t.Fatalf("%d spans ended, want one invoke_agent guide", len(ended))
			}
			attrs := map[string]string{}
			for _, kv := range ended[0].Attributes() {
				attrs[string(kv.Key)] = kv.Value.String()
				if strings.Contains(kv.Value.String(), "rotate") {
					t.Errorf("attribute %s holds the question", kv.Key)
				}
			}
			for k, want := range map[string]string{semconv.GenAIConversationID: list[0].Name, semconv.Caller: callerShop,
				semconv.GuideMode: "lead-climber", semconv.GuideChannel: "rope", semconv.GuideOutcome: string(v1alpha1.TurnRefused)} {
				if attrs[k] != want {
					t.Errorf("span %s = %q, want %q", k, attrs[k], want)
				}
			}
		})
	}
	f := newFixture(t)
	m := send("hello", "m-ctx")
	m.Message.ContextID = "someone-elses"
	if _, r := f.rpc(as("shop-subject"), "SendMessage", m); r.Error == nil || len(f.conversations()) != 0 {
		t.Errorf("a message with a contextId: %+v, %d records", r.Error, len(f.conversations()))
	}
	m = send("hello", "m-task")
	m.Message.TaskID = "t-1"
	if _, r := f.rpc(as("shop-subject"), "SendMessage", m); r.Error == nil || len(f.conversations()) != 0 {
		t.Errorf("a message with a taskId: %+v", r.Error)
	}
	if got := testutil.ToFloat64(f.metrics.Refused.WithLabelValues(guideName, RefusedContextGiven)); got != 2 {
		t.Errorf("context-given refusals %v", got)
	}
	for _, method := range []string{"CancelTask", "ListTasks", "SendStreamingMessage"} {
		if _, r := f.rpc(as("shop-subject"), method, map[string]any{"id": "x"}); r.Error == nil {
			t.Errorf("%s answered without an error", method)
		}
	}
}

// A Guide holding concurrency + queue turns refuses the next call with
// 429 and Retry-After, and writes no record (spec 16 §5.4).
func TestQueueFull(t *testing.T) {
	busy := make([]client.Object, 0, 2)
	for _, n := range []string{"guide-platform-aaaaaaaa", "guide-platform-bbbbbbbb"} {
		busy = append(busy, &v1alpha1.TakeCareConversation{Name: n, Namespace: ns, Labels: map[string]string{GuideLabel: guideName},
			Spec:   v1alpha1.TakeCareConversationSpec{Guide: guideName, Mode: v1alpha1.ModeLeadClimber, Channel: v1alpha1.ChannelRope, Caller: callerPay},
			Status: v1alpha1.TakeCareConversationStatus{RunStatus: v1alpha1.RunStatus{Phase: v1alpha1.RunQueued}}})
	}
	f := newFixture(t, busy...)
	resp, r := f.rpc(as("shop-subject"), "SendMessage", send("hello", "m-full"))
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" || r.Error == nil {
		t.Errorf("a full queue: %d, Retry-After %q, error %+v", resp.StatusCode, resp.Header.Get("Retry-After"), r.Error)
	}
	if n := len(f.conversations()); n != 2 {
		t.Errorf("%d records, want the 2 that were there", n)
	}
	if got := testutil.ToFloat64(f.metrics.Refused.WithLabelValues(guideName, RefusedQueueFull)); got != 1 {
		t.Errorf("queue-full refusals %v", got)
	}
}

// A send whose turn does not end within waitSeconds returns the task as
// it stands, for the caller to read again.
func TestSendReturnsAtTheWait(t *testing.T) {
	f := newFixture(t)
	_, r := f.rpc(as("shop-subject"), "SendMessage", send("hello", "m-slow"))
	if s := r.task(t).Status.State; s != a2a.TaskStateSubmitted {
		t.Errorf("state %s, want submitted", s)
	}
}

func TestTaskStates(t *testing.T) {
	c := &v1alpha1.TakeCareConversation{Name: "guide-platform-12345678"}
	c.Status.Turns = []v1alpha1.ConversationTurn{{Outcome: v1alpha1.TurnFailed}}
	for phase, want := range map[v1alpha1.RunPhase]a2a.TaskState{
		v1alpha1.RunRunning: a2a.TaskStateWorking,
		v1alpha1.RunFailed:  a2a.TaskStateFailed,
	} {
		c.Status.Phase, c.Status.Reason = phase, PhraseTimedOut
		task := Task(c, guideFixture())
		if task.Status.State != want || len(task.Artifacts) != 0 {
			t.Errorf("%s: %s", phase, task.Status.State)
		}
		if want == a2a.TaskStateFailed && task.Status.Message.Parts[0].Text() != PhraseTimedOut {
			t.Errorf("failed with %q", task.Status.Message.Parts[0].Text())
		}
	}
}
