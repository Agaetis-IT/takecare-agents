// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// personAlice is the person the fixture's Guide serves; recordFixture a
// record's name.
const (
	personAlice   = "alice"
	recordFixture = "guide-platform-12345678"
)

// secretShape is a shipped secret shape, assembled at run time.
var secretShape = "AKIA" + strings.Repeat("Q", 16)

// JSON-RPC codes of the A2A errors a caller reads (a2a-go v2.9.0).
const (
	codeTaskNotFound   = -32001
	codeInvalidParams  = -32602
	codeInvalidRequest = -32600
)

// sendIn is a message into a conversation (contextId), or carrying a
// taskId.
func sendIn(question, id, contextID, taskID string) *a2a.SendMessageRequest {
	r := send(question, id)
	r.Message.ContextID, r.Message.TaskID = contextID, a2a.TaskID(taskID)
	return r
}

// end plays the runner: the record's last turn ends with an outcome and
// a text.
func (f *fixture) end(name string, outcome v1alpha1.TurnOutcome, text string) {
	f.t.Helper()
	var c v1alpha1.TakeCareConversation
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &c); err != nil {
		f.t.Fatal(err)
	}
	before := c.DeepCopy()
	now := metav1.Now()
	c.Status.Phase, c.Status.CompletedAt, c.Status.LastTurnTime, c.Status.Outcome = v1alpha1.RunCompleted, &now, &now, outcome
	last := &c.Status.Turns[len(c.Status.Turns)-1]
	last.Answer, last.Outcome = text, outcome
	if err := f.c.Status().Patch(context.Background(), &c, client.MergeFrom(before)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) record(name string) v1alpha1.TakeCareConversation {
	f.t.Helper()
	var c v1alpha1.TakeCareConversation
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &c); err != nil {
		f.t.Fatal(err)
	}
	return c
}

func refusals(f *fixture, reason string) float64 {
	return testutil.ToFloat64(f.metrics.Refused.WithLabelValues(guideName, reason))
}

// A person's conversation (spec 16 §6.2, §6.3): the first message opens
// it and gets its contextId, each next message carries it and no taskId,
// one turn at a time; each turn is a task of its own, its question kept
// masked; the Guide's question back is input-required; another person's
// context is not found, an assistant cannot hold one, and the conversation
// ends at its Guide's maxTurns.
func TestFullConversation(t *testing.T) {
	f := newFixture(t)
	var g v1alpha1.TakeCareGuide
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: guideName}, &g); err != nil {
		t.Fatal(err)
	}
	g.Spec.Rope.Conversation.MaxTurns = 3
	if err := f.c.Update(context.Background(), &g); err != nil {
		t.Fatal(err)
	}
	name := fullFirstTurn(t, f)
	fullSecondTurn(t, f, name)
	fullTurnTasks(t, f, name)
	fullOthers(t, f, name)
	fullThirdAndEnd(t, f, name)
	fullNothingLeaked(t, f, name)
}

// fullFirstTurn opens the conversation; a message while its turn runs is
// refused.
func fullFirstTurn(t *testing.T, f *fixture) string {
	t.Helper()
	alice := as("alice-subject")

	// The first turn opens the conversation.
	_, r := f.rpc(alice, "SendMessage", send("how do I restart cart? mail oncall.corpus@example.com", "m-1"))
	first := r.task(t)
	name := Name(guideName, personAlice, "m-1")
	if first.ContextID != name || string(first.ID) != TaskID(name, 1) || first.Status.State != a2a.TaskStateSubmitted {
		t.Fatalf("first task %s in %s (%s), want %s in %s", first.ID, first.ContextID, first.Status.State, TaskID(name, 1), name)
	}
	c := f.record(name)
	if c.Spec.Mode != v1alpha1.ModeFull || c.Spec.Channel != v1alpha1.ChannelCLI || c.Spec.Caller != personAlice || c.Status.TurnCount != 1 {
		t.Errorf("record = %+v / %d turns", c.Spec, c.Status.TurnCount)
	}
	if q := c.Status.Turns[0].Question; strings.Contains(q, "oncall.corpus") || !strings.Contains(q, "<EMAIL_ADDRESS>") {
		t.Errorf("the first question is not masked: %q", q)
	}
	// While it runs, a next message is refused, and writes no turn.
	if _, r := f.rpc(alice, "SendMessage", sendIn("and then?", "m-early", name, "")); r.Error == nil || r.Error.Code != codeInvalidRequest {
		t.Errorf("a message while a turn runs: %+v, want invalid request", r.Error)
	}
	if n := len(f.record(name).Status.Turns); n != 1 || refusals(f, RefusedTurnRunning) != 1 {
		t.Errorf("%d turns, %v turn-running refusals: want 1, 1", n, refusals(f, RefusedTurnRunning))
	}
	f.end(name, v1alpha1.TurnAnswered, "Step 1 of 3: drain it.")
	return name
}

// fullSecondTurn is the next message, in the same context.
func fullSecondTurn(t *testing.T, f *fixture, name string) {
	t.Helper()
	alice := as("alice-subject")
	_, r := f.rpc(alice, "SendMessage", sendIn("done, next? my phone is +33 6 12 34 56 78", "m-2", name, ""))
	second := r.task(t)
	if second.ContextID != name || string(second.ID) != TaskID(name, 2) {
		t.Fatalf("second task %s in %s", second.ID, second.ContextID)
	}
	c := f.record(name)
	if c.Status.TurnCount != 2 || c.Status.Phase != v1alpha1.RunQueued || c.Status.Outcome != "" || c.Status.Turns[0].Answer != "Step 1 of 3: drain it." {
		t.Errorf("after the second message: %+v", c.Status)
	}
	if q := c.Status.Turns[1].Question; strings.Contains(q, "12 34 56 78") {
		t.Errorf("the second question is not masked: %q", q)
	}
	f.end(name, v1alpha1.TurnAsked, "Which namespace, shop or payments?")
}

// fullTurnTasks reads each turn as its own task.
func fullTurnTasks(t *testing.T, f *fixture, name string) {
	t.Helper()
	alice := as("alice-subject")
	// The question back is input-required.
	_, r := f.rpc(alice, "GetTask", a2a.GetTaskRequest{ID: a2a.TaskID(TaskID(name, 1))})
	one := r.task(t)
	if one.Status.State != a2a.TaskStateCompleted || len(one.Artifacts) != 1 || one.Artifacts[0].Parts[0].Text() != "Step 1 of 3: drain it." {
		t.Errorf("turn 1's task = %+v", one)
	}
	data, _ := json.Marshal(one.Artifacts[0].Parts[1].Data())
	if !strings.Contains(string(data), `"turn":1`) || !strings.Contains(string(data), `"conversation":"`+name+`"`) {
		t.Errorf("turn 1's data part = %s", data)
	}
	_, r = f.rpc(alice, "GetTask", a2a.GetTaskRequest{ID: a2a.TaskID(TaskID(name, 2))})
	two := r.task(t)
	if two.Status.State != a2a.TaskStateInputRequired || two.Status.Message == nil || two.Status.Message.Parts[0].Text() != "Which namespace, shop or payments?" {
		t.Errorf("turn 2's task = %+v", two.Status)
	}
}

// fullOthers: nobody else reads or continues the conversation, and a
// message never carries a taskId.
func fullOthers(t *testing.T, f *fixture, name string) {
	t.Helper()
	alice, carol, shop := as("alice-subject"), as("carol-subject"), as("shop-subject")
	for who, h := range map[string]http.Header{"another person": carol, "an assistant": shop} {
		if _, r := f.rpc(h, "GetTask", a2a.GetTaskRequest{ID: a2a.TaskID(TaskID(name, 1))}); r.Error == nil || r.Error.Code != codeTaskNotFound {
			t.Errorf("%s reads alice's turn: %+v", who, r.Error)
		}
	}
	if _, r := f.rpc(carol, "SendMessage", sendIn("hijack", "m-c", name, "")); r.Error == nil || r.Error.Code != codeTaskNotFound {
		t.Errorf("another person's message in alice's context: %+v, want not found", r.Error)
	}
	if _, r := f.rpc(alice, "SendMessage", sendIn("elsewhere", "m-x", "guide-platform-ffffffff", "")); r.Error == nil || r.Error.Code != codeTaskNotFound {
		t.Errorf("an unknown context: %+v, want not found", r.Error)
	}
	if refusals(f, RefusedContextUnknown) != 2 {
		t.Errorf("context-unknown refusals %v, want 2", refusals(f, RefusedContextUnknown))
	}
	if _, r := f.rpc(shop, "SendMessage", sendIn("join", "m-s", name, "")); r.Error == nil || r.Error.Code != codeInvalidParams {
		t.Errorf("an assistant's message with a context: %+v, want invalid params", r.Error)
	}
	if _, r := f.rpc(alice, "SendMessage", sendIn("go on", "m-t", name, TaskID(name, 2))); r.Error == nil || r.Error.Code != codeInvalidParams {
		t.Errorf("a person's message with a taskId: %+v, want invalid params", r.Error)
	}
	if refusals(f, RefusedContextGiven) != 2 {
		t.Errorf("context-given refusals %v, want 2", refusals(f, RefusedContextGiven))
	}
}

// fullThirdAndEnd refuses a secret-shaped third turn, then answers a
// message after maxTurns as ended.
func fullThirdAndEnd(t *testing.T, f *fixture, name string) {
	t.Helper()
	alice := as("alice-subject")
	// A third turn carrying a secret shape: refused, no text kept.
	_, r := f.rpc(alice, "SendMessage", sendIn("shop. And is "+secretShape+" valid?", "m-3", name, ""))
	third := r.task(t)
	c := f.record(name)
	if third.Status.State != a2a.TaskStateRejected || string(third.ID) != TaskID(name, 3) || c.Status.Turns[2].Question != "" || c.Status.Turns[2].Outcome != v1alpha1.TurnRefused {
		t.Errorf("the refused third turn: %s, %+v", third.Status.State, c.Status.Turns[2])
	}

	// maxTurns reached: a later message gets the ended phrase, no turn.
	_, r = f.rpc(alice, "SendMessage", sendIn("one more", "m-4", name, ""))
	ended := r.task(t)
	if ended.Status.State != a2a.TaskStateRejected || ended.Status.Message.Parts[0].Text() != PhraseEnded || len(ended.Artifacts) != 1 {
		t.Fatalf("after maxTurns: %+v", ended)
	}
	data, _ := json.Marshal(ended.Artifacts[0].Parts[0].Data())
	if !strings.Contains(string(data), `"outcome":"Ended"`) || !strings.Contains(string(data), `"endCause":"MaxTurns"`) || len(f.record(name).Status.Turns) != 3 || refusals(f, RefusedEnded) != 1 {
		t.Errorf("the ended answer %s, %d turns", data, len(f.record(name).Status.Turns))
	}
	if n := len(f.conversations()); n != 1 {
		t.Errorf("%d records, want the one conversation", n)
	}
}

// fullNothingLeaked: the spans are the conversation's, naming the person,
// and nothing of a question or the token is traced, logged or kept.
func fullNothingLeaked(t *testing.T, f *fixture, name string) {
	t.Helper()
	for _, s := range f.spans.Ended() {
		attrs := map[string]string{}
		for _, kv := range s.Attributes() {
			attrs[string(kv.Key)] = kv.Value.String()
		}
		if attrs[semconv.GenAIConversationID] != name || attrs[semconv.Caller] != personAlice || attrs[semconv.GuideMode] != "full" || attrs[semconv.GuideChannel] != "cli" {
			t.Errorf("span %s: %v", s.Name(), attrs)
		}
	}
	for _, l := range append(f.leaks(token, secretShape, "oncall.corpus", "12 34 56 78"), f.traced("how do I restart cart", "Which namespace", "drain it")...) {
		t.Error(l)
	}
}

// A conversation with no turn for idleHours has ended, even before the
// queuer writes it; a lead-climber record is never a context.
func TestFullIdleAndLeadContext(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	idle := &v1alpha1.TakeCareConversation{Name: "guide-platform-11111111", Namespace: ns, Labels: map[string]string{GuideLabel: guideName},
		Spec: v1alpha1.TakeCareConversationSpec{Guide: guideName, Mode: v1alpha1.ModeFull, Channel: v1alpha1.ChannelCLI, Caller: personAlice, CallerDigest: digestOf(aliceSubject)}}
	idle.Status.Phase, idle.Status.LastTurnTime = v1alpha1.RunCompleted, &metav1.Time{Time: now.Add(-25 * time.Hour)}
	idle.Status.Turns = []v1alpha1.ConversationTurn{{Author: personAlice, Question: "q", Answer: "a", Outcome: v1alpha1.TurnAnswered}}
	lead := &v1alpha1.TakeCareConversation{Name: "guide-platform-22222222", Namespace: ns, Labels: map[string]string{GuideLabel: guideName},
		Spec: v1alpha1.TakeCareConversationSpec{Guide: guideName, Mode: v1alpha1.ModeLeadClimber, Channel: v1alpha1.ChannelRope, Caller: personAlice, CallerDigest: digestOf(aliceSubject)}}
	lead.Status.Phase = v1alpha1.RunCompleted
	f := newFixture(t, idle, lead)
	_, r := f.rpc(as("alice-subject"), "SendMessage", sendIn("still there?", "m-i", idle.Name, ""))
	task := r.task(t)
	if task.Status.State != a2a.TaskStateRejected || task.Status.Message.Parts[0].Text() != PhraseEnded || len(task.Artifacts) != 1 {
		t.Fatalf("an idle conversation: %+v", task.Status)
	}
	if data, _ := json.Marshal(task.Artifacts[0].Parts[0].Data()); !strings.Contains(string(data), `"endCause":"Idle"`) {
		t.Errorf("an idle conversation's ended answer %s, want its cause", data)
	}
	if _, r := f.rpc(as("alice-subject"), "SendMessage", sendIn("hi", "m-l", lead.Name, "")); r.Error == nil || r.Error.Code != codeTaskNotFound {
		t.Errorf("a lead-climber record as a context: %+v, want not found", r.Error)
	}
	if _, r := f.rpc(as("alice-subject"), "GetTask", a2a.GetTaskRequest{ID: a2a.TaskID(lead.Name)}); r.Error == nil || r.Error.Code != codeTaskNotFound {
		t.Errorf("a person reads a lead-climber record as a task: %+v", r.Error)
	}
}

// staleFirst serves the first read of a record as it was before: a
// concurrent message's turn written between this one's check and its
// write.
type staleFirst struct {
	client.Client
	name  string
	stale *v1alpha1.TakeCareConversation
	done  atomic.Bool
}

func (s *staleFirst) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if key.Name == s.name && s.done.CompareAndSwap(false, true) {
		s.stale.DeepCopyInto(obj.(*v1alpha1.TakeCareConversation))
		return nil
	}
	return s.Client.Get(ctx, key, obj, opts...)
}

// Of two messages sent at once into a conversation, one adds its turn
// and the other finds it running: the append is checked against the
// record as written (spec 16 §6.3, one turn at a time).
func TestFullConcurrentTurns(t *testing.T) {
	conv := &v1alpha1.TakeCareConversation{Name: "guide-platform-33333333", Namespace: ns, Labels: map[string]string{GuideLabel: guideName},
		Spec: v1alpha1.TakeCareConversationSpec{Guide: guideName, Mode: v1alpha1.ModeFull, Channel: v1alpha1.ChannelCLI, Caller: personAlice, CallerDigest: digestOf(aliceSubject)}}
	conv.Status.Phase = v1alpha1.RunCompleted
	conv.Status.Turns = []v1alpha1.ConversationTurn{{Time: metav1.Now(), Author: personAlice, Question: "q", Answer: "a", Outcome: v1alpha1.TurnAnswered}}
	f := newFixture(t, conv)
	var stored v1alpha1.TakeCareConversation
	if err := f.c.Get(context.Background(), client.ObjectKeyFromObject(conv), &stored); err != nil {
		t.Fatal(err)
	}
	// The other message's turn, written after this one read the record.
	before := stored.DeepCopy()
	stored.Status.Phase = v1alpha1.RunQueued
	stored.Status.Turns = append(stored.Status.Turns, v1alpha1.ConversationTurn{Time: metav1.Now(), Author: personAlice, Question: "the other"})
	if err := f.c.Status().Patch(context.Background(), &stored, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	h := &handler{s: &Server{Reader: f.c, APIReader: &staleFirst{Client: f.c, name: conv.Name, stale: before}, Writer: f.c, Namespace: ns}}
	ctx := context.WithValue(context.Background(), callKey{}, &call{guide: guideFixture(), caller: bib.Caller{Name: personAlice, Kind: v1alpha1.CallerPerson}})
	_, _, err := h.next(ctx, before, Digest(personAlice, "m-this"), "this one", "", "")
	if err == nil || !strings.Contains(err.Error(), "running") {
		t.Errorf("the second append: %v, want the turn running", err)
	}
	if got := f.record(conv.Name); len(got.Status.Turns) != 2 || got.Status.Turns[1].Question != "the other" {
		t.Errorf("turns = %+v, want the other message's only", got.Status.Turns)
	}
}

// Task ids: a lead-climber record's name, or a conversation's and a
// turn's number; nothing else is read.
func TestParseTaskID(t *testing.T) {
	rec := recordFixture
	for id, want := range map[string]struct {
		name string
		turn int
		ok   bool
	}{
		rec:                                {rec, 0, true},
		rec + ".3":                         {rec, 3, true},
		rec + ".0":                         {"", 0, false},
		rec + ".03":                        {"", 0, false},
		rec + ".51":                        {"", 0, false},
		rec + ".x":                         {"", 0, false},
		"other-12345678":                   {"", 0, false},
		"guide-Platform-1":                 {"", 0, false},
		"guide-a/b":                        {"", 0, false},
		"guide-" + strings.Repeat("a", 60): {"", 0, false},
	} {
		name, turn, ok := ParseTaskID(id)
		if name != want.name || turn != want.turn || ok != want.ok {
			t.Errorf("%q: %q %d %v, want %+v", id, name, turn, ok, want)
		}
	}
}

// bigTurns is n answered turns each as large as the CRD allows: a 4 KiB
// question, a 16 KiB answer and 32 sources of 512 bytes, about 37 KB
// once stored.
func bigTurns(n int) []v1alpha1.ConversationTurn {
	sources := make([]v1alpha1.ConversationSource, v1alpha1.MaxSources)
	for i := range sources {
		sources[i] = v1alpha1.ConversationSource{Kind: "Runbook", Ref: fmt.Sprintf("%03d", i) + strings.Repeat("r", 509)}
	}
	turns := make([]v1alpha1.ConversationTurn, n)
	for i := range turns {
		turns[i] = v1alpha1.ConversationTurn{Author: personAlice, Question: strings.Repeat("q", 4096), Answer: strings.Repeat("a", 16384), Sources: sources, Outcome: v1alpha1.TurnAnswered}
	}
	return turns
}

// A conversation ends once its stored turns reach MaxStoredBytes, well
// under maxTurns, so that its record stays under the cluster store's
// object limit; below it, it goes on (spec 16 §6.3).
func TestEndedAtStoredSize(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	g := &v1alpha1.TakeCareGuide{}
	g.Spec.Rope.Conversation.MaxTurns = v1alpha1.MaxTurns
	for _, tc := range []struct {
		turns int
		want  string
	}{
		{turns: 1, want: ""},
		{turns: 27, want: ""},
		{turns: 29, want: EndStoredSize},
	} {
		c := &v1alpha1.TakeCareConversation{}
		c.Status.Phase, c.Status.LastTurnTime, c.Status.Turns = v1alpha1.RunCompleted, &metav1.Time{Time: now.Add(-time.Minute)}, bigTurns(tc.turns)
		size := StoredBytes(c)
		if got := EndCause(c, g, now); got != tc.want || Ended(c, g, now) != (tc.want != "") {
			t.Errorf("%d turns (%d bytes): cause %q, want %q", tc.turns, size, got, tc.want)
		}
		if tc.want == "" && size >= MaxStoredBytes || tc.want != "" && size < MaxStoredBytes {
			t.Errorf("%d turns: %d bytes, on the wrong side of %d", tc.turns, size, MaxStoredBytes)
		}
		// A turn running never ends it.
		c.Status.Phase = v1alpha1.RunRunning
		if EndCause(c, g, now) != "" {
			t.Errorf("%d turns: a running turn ended", tc.turns)
		}
	}
}

// A message into a conversation whose stored turns reached the bound is
// answered as ended, with no turn recorded, as after maxTurns.
func TestFullEndsAtStoredSize(t *testing.T) {
	conv := &v1alpha1.TakeCareConversation{Name: "guide-platform-44444444", Namespace: ns, Labels: map[string]string{GuideLabel: guideName},
		Spec: v1alpha1.TakeCareConversationSpec{Guide: guideName, Mode: v1alpha1.ModeFull, Channel: v1alpha1.ChannelCLI, Caller: personAlice, CallerDigest: digestOf(aliceSubject)}}
	conv.Status.Phase, conv.Status.LastTurnTime, conv.Status.Turns = v1alpha1.RunCompleted, new(metav1.Now()), bigTurns(30)
	f := newFixture(t, conv)
	var g v1alpha1.TakeCareGuide
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: guideName}, &g); err != nil {
		t.Fatal(err)
	}
	g.Spec.Rope.Conversation.MaxTurns = v1alpha1.MaxTurns
	if err := f.c.Update(context.Background(), &g); err != nil {
		t.Fatal(err)
	}
	_, r := f.rpc(as("alice-subject"), "SendMessage", sendIn("one more", "m-big", conv.Name, ""))
	ended := r.task(t)
	if ended.Status.State != a2a.TaskStateRejected || ended.Status.Message.Parts[0].Text() != PhraseEnded || len(ended.Artifacts) != 1 {
		t.Fatalf("a conversation past its stored size: %+v", ended.Status)
	}
	data, _ := json.Marshal(ended.Artifacts[0].Parts[0].Data())
	if !strings.Contains(string(data), `"outcome":"Ended"`) || !strings.Contains(string(data), `"turn":30`) || !strings.Contains(string(data), `"endCause":"StoredSize"`) || len(f.record(conv.Name).Status.Turns) != 30 || refusals(f, RefusedEnded) != 1 {
		t.Errorf("the ended answer %s, %d turns", data, len(f.record(conv.Name).Status.Turns))
	}
}

// lateReader serves a conversation as a cache running late does: with its
// first turns only.
type lateReader struct {
	client.Reader
	turns int
}

func (r lateReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := r.Reader.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	if c, ok := obj.(*v1alpha1.TakeCareConversation); ok {
		c.Status.Turns = c.Status.Turns[:min(r.turns, len(c.Status.Turns))]
	}
	return nil
}

// The stored size is checked again on the fresh read under the append's
// lock: a message the first check let through, on a record read late and
// still under the bound, adds no turn to one that reached it meanwhile.
func TestFullChecksStoredSizeUnderTheLock(t *testing.T) {
	conv := &v1alpha1.TakeCareConversation{Name: "guide-platform-55555555", Namespace: ns, Labels: map[string]string{GuideLabel: guideName},
		Spec: v1alpha1.TakeCareConversationSpec{Guide: guideName, Mode: v1alpha1.ModeFull, Channel: v1alpha1.ChannelCLI, Caller: personAlice, CallerDigest: digestOf(aliceSubject)}}
	conv.Status.Phase, conv.Status.LastTurnTime, conv.Status.Turns = v1alpha1.RunCompleted, new(metav1.Now()), bigTurns(30)
	late := conv.DeepCopy()
	late.Status.Turns = late.Status.Turns[:27]
	if StoredBytes(late) >= MaxStoredBytes || StoredBytes(conv) < MaxStoredBytes {
		t.Fatalf("%d bytes read late, %d stored: the bound %d is not between them", StoredBytes(late), StoredBytes(conv), MaxStoredBytes)
	}
	f := newFixtureReading(t, func(c client.Client) client.Reader { return lateReader{Reader: c, turns: 27} }, conv)
	var g v1alpha1.TakeCareGuide
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: guideName}, &g); err != nil {
		t.Fatal(err)
	}
	g.Spec.Rope.Conversation.MaxTurns = v1alpha1.MaxTurns
	if err := f.c.Update(context.Background(), &g); err != nil {
		t.Fatal(err)
	}
	_, r := f.rpc(as("alice-subject"), "SendMessage", sendIn("one more", "m-late", conv.Name, ""))
	ended := r.task(t)
	if ended.Status.State != a2a.TaskStateRejected || ended.Status.Message.Parts[0].Text() != PhraseEnded || len(ended.Artifacts) != 1 {
		t.Fatalf("a conversation past its stored size under the lock: %+v", ended.Status)
	}
	data, _ := json.Marshal(ended.Artifacts[0].Parts[0].Data())
	if n := len(f.record(conv.Name).Status.Turns); n != 30 || !strings.Contains(string(data), `"endCause":"StoredSize"`) || refusals(f, RefusedEnded) != 1 {
		t.Errorf("the ended answer %s, %d turns", data, n)
	}
}

// A message into a conversation the operator ended is answered with the
// cause its record keeps, the Ended condition's reason; a record that
// keeps none (ended before it was kept) is answered with no cause.
func TestFullEndedKeepsItsCause(t *testing.T) {
	for _, tc := range []struct{ cause, reason string }{
		{EndMaxTurns, v1alpha1.ReasonEndMaxTurns},
		{EndStoredSize, v1alpha1.ReasonEndStoredSize},
		{EndIdle, v1alpha1.ReasonEndIdle},
		{EndGuideGone, v1alpha1.ReasonEndGuideGone},
		{"", ""},
	} {
		t.Run(cmp.Or(tc.reason, "none"), func(t *testing.T) {
			conv := endedRecord()
			if cond, ok := EndCondition(tc.cause, 1); ok {
				conv.Status.Conditions = []metav1.Condition{cond}
			} else if tc.cause != "" {
				t.Fatalf("no condition for %s", tc.cause)
			}
			if got := RecordedEndReason(conv); got != tc.reason {
				t.Errorf("the record keeps %q, want %q", got, tc.reason)
			}
			f := newFixture(t, conv)
			_, r := f.rpc(as("alice-subject"), "SendMessage", sendIn("still there?", "m-e", conv.Name, ""))
			checkEndedAnswer(t, r.task(t), tc.reason)
		})
	}
	if _, ok := EndCondition(EndPhase, 1); ok {
		t.Error("the phase is not a cause the record keeps")
	}
}

// endedRecord is a full-mode conversation the operator ended, with one
// recent turn: the rule alone would not end it.
func endedRecord() *v1alpha1.TakeCareConversation {
	conv := &v1alpha1.TakeCareConversation{Name: "guide-platform-55555555", Namespace: ns, Labels: map[string]string{GuideLabel: guideName},
		Spec: v1alpha1.TakeCareConversationSpec{Guide: guideName, Mode: v1alpha1.ModeFull, Channel: v1alpha1.ChannelCLI, Caller: personAlice, CallerDigest: digestOf(aliceSubject)}}
	conv.Status.Phase, conv.Status.LastTurnTime = v1alpha1.ConversationEnded, new(metav1.Now())
	conv.Status.Turns = []v1alpha1.ConversationTurn{{Author: personAlice, Question: "q", Answer: "a", Outcome: v1alpha1.TurnAnswered}}
	return conv
}

// checkEndedAnswer checks the endpoint's answer to a message into an
// ended conversation: rejected, the ended phrase, and endCause the
// reason, or no endCause when reason is "".
func checkEndedAnswer(t *testing.T, ended *a2a.Task, reason string) {
	t.Helper()
	if ended.Status.State != a2a.TaskStateRejected || ended.Status.Message.Parts[0].Text() != PhraseEnded || len(ended.Artifacts) != 1 {
		t.Fatalf("an ended conversation: %+v", ended.Status)
	}
	data, _ := json.Marshal(ended.Artifacts[0].Parts[0].Data())
	has := strings.Contains(string(data), `"endCause"`)
	if reason == "" && has || reason != "" && !strings.Contains(string(data), `"endCause":"`+reason+`"`) {
		t.Errorf("the ended answer %s, want the cause %q", data, reason)
	}
}

// The record keeps a cause only in an Ended condition that is True with
// one of the four reasons; any other gives none, and the endpoint's
// answer carries no endCause.
func TestRecordedEndReasonRefuses(t *testing.T) {
	for name, cond := range map[string]metav1.Condition{
		"status False":   {Type: v1alpha1.ConditionEnded, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonEndIdle},
		"status Unknown": {Type: v1alpha1.ConditionEnded, Status: metav1.ConditionUnknown, Reason: v1alpha1.ReasonEndMaxTurns},
		"unknown reason": {Type: v1alpha1.ConditionEnded, Status: metav1.ConditionTrue, Reason: "Owned"},
		"log form":       {Type: v1alpha1.ConditionEnded, Status: metav1.ConditionTrue, Reason: EndMaxTurns},
		"another type":   {Type: "Ready", Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonEndIdle},
	} {
		t.Run(name, func(t *testing.T) {
			conv := endedRecord()
			conv.Status.Conditions = []metav1.Condition{cond}
			if got := RecordedEndReason(conv); got != "" {
				t.Errorf("the record keeps %q, want none", got)
			}
			f := newFixture(t, conv)
			_, r := f.rpc(as("alice-subject"), "SendMessage", sendIn("still there?", "m-e", conv.Name, ""))
			checkEndedAnswer(t, r.task(t), "")
		})
	}
}

// Ended does not change what a turn's task says: the last turn's task
// still reads the record's reason, its last turn's, never the end's.
func TestTurnTaskAfterEnded(t *testing.T) {
	conv := endedRecord()
	conv.Status.Turns[0].Outcome = v1alpha1.TurnFailed
	conv.Status.Reason = "the engine did not answer in time"
	cond, _ := EndCondition(EndMaxTurns, 1)
	conv.Status.Conditions = []metav1.Condition{cond}
	task := TurnTask(conv, guideFixture(), 1)
	if task.Status.State != a2a.TaskStateFailed || task.Status.Message == nil || task.Status.Message.Parts[0].Text() != conv.Status.Reason {
		t.Errorf("the last turn's task after Ended: %+v, want failed with %q", task.Status, conv.Status.Reason)
	}
}

// staleOpen serves the conversation as still open, as a cache that has
// not seen the operator's Ended yet: the endpoint passes its first check
// and meets the end at its write (errEnded).
type staleOpen struct {
	client.Reader
	name string
}

func (s staleOpen) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := s.Reader.Get(ctx, key, obj, opts...); err != nil || key.Name != s.name {
		return err
	}
	if c, ok := obj.(*v1alpha1.TakeCareConversation); ok {
		c.Status.Phase, c.Status.Conditions = v1alpha1.RunCompleted, nil
	}
	return nil
}

// A conversation the operator ends between the endpoint's read and its
// write is answered as ended, with the cause the record keeps at the
// write, and records no turn.
func TestFullEndedAtTheWrite(t *testing.T) {
	conv := endedRecord()
	cond, _ := EndCondition(EndGuideGone, 1)
	conv.Status.Conditions = []metav1.Condition{cond}
	f := newFixtureReading(t, func(c client.Client) client.Reader { return staleOpen{Reader: c, name: conv.Name} }, conv)
	_, r := f.rpc(as("alice-subject"), "SendMessage", sendIn("still there?", "m-e", conv.Name, ""))
	checkEndedAnswer(t, r.task(t), v1alpha1.ReasonEndGuideGone)
	if n := len(f.record(conv.Name).Status.Turns); n != 1 || refusals(f, RefusedEnded) != 1 {
		t.Errorf("%d turns and %v ended refusals, want 1 and 1", n, refusals(f, RefusedEnded))
	}
}
