// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
)

const (
	aliceSubject = "alice-subject"
	methodSend   = "SendMessage"
	methodGet    = "GetTask"
)

// digestOf is spec.callerDigest of a subject of the fixture's issuer,
// written out here as the field's text defines it.
func digestOf(subject string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(issuerURL+"\x00"+subject)))
}

// give gives an entry of the approved list to another subject.
func (f *fixture) give(entry, subject string) {
	f.t.Helper()
	var list v1alpha1.TakeCareApprovedList
	if err := f.c.Get(context.Background(), client.ObjectKey{Name: bib.ListName}, &list); err != nil {
		f.t.Fatal(err)
	}
	for i := range list.Spec.Callers {
		if list.Spec.Callers[i].Name == entry {
			list.Spec.Callers[i].Subject = subject
		}
	}
	if err := f.c.Update(context.Background(), &list); err != nil {
		f.t.Fatal(err)
	}
}

// refusal is what a caller reads of a refused call, whole.
func (f *fixture) refusal(h http.Header, method string, params any) string {
	f.t.Helper()
	resp, r := f.rpc(h, method, params)
	if r.Error == nil {
		f.t.Errorf("%s was served: %s", method, r.Result)
		return ""
	}
	return fmt.Sprintf("%d %d %s", resp.StatusCode, r.Error.Code, r.Error.Message)
}

// An approved list's entry given to someone else gives them none of the
// first holder's conversations (spec 16 §3.2): they read no turn, add
// none and get none by the first holder's message id, and each refusal is
// the one of a conversation that does not exist. The first holder, back
// under the entry, finds their own again.
func TestEntryGivenToSomeoneElse(t *testing.T) {
	f := newFixture(t)
	alice, heir := as(aliceSubject), as("heir-subject")
	_, r := f.rpc(alice, methodSend, send("how do I restart cart?", "m-1"))
	name := r.task(t).ContextID
	f.end(name, v1alpha1.TurnAnswered, "Drain it.")
	if got := f.record(name).Spec.CallerDigest; got != digestOf(aliceSubject) {
		t.Fatalf("the record's callerDigest is %q, want %q", got, digestOf(aliceSubject))
	}

	f.give(personAlice, "heir-subject")
	const nowhere = "guide-platform-ffffffff"
	for what, call := range map[string]struct {
		method         string
		theirs, absent any
	}{
		"read a turn": {methodGet, a2a.GetTaskRequest{ID: a2a.TaskID(TaskID(name, 1))}, a2a.GetTaskRequest{ID: a2a.TaskID(TaskID(nowhere, 1))}},
		"next turn":   {methodSend, sendIn("go on", "m-2", name, ""), sendIn("go on", "m-2", nowhere, "")},
		"its message": {methodSend, sendIn("again", "m-1", name, ""), sendIn("again", "m-1", nowhere, "")},
	} {
		theirs, absent := f.refusal(heir, call.method, call.theirs), f.refusal(heir, call.method, call.absent)
		if theirs != absent {
			t.Errorf("%s: %q for someone else's conversation, %q for none", what, theirs, absent)
		}
	}
	if got := f.refusal(heir, methodSend, send("again", "m-1")); !strings.Contains(got, "already used") {
		t.Errorf("the first holder's opening message, sent by the heir: %q", got)
	}
	if n := len(f.record(name).Status.Turns); n != 1 || len(f.conversations()) != 1 {
		t.Errorf("%d turns in %d records, want 1 in 1", n, len(f.conversations()))
	}

	f.give(personAlice, aliceSubject)
	if _, r := f.rpc(alice, methodGet, a2a.GetTaskRequest{ID: a2a.TaskID(TaskID(name, 1))}); r.task(t).Status.State != a2a.TaskStateCompleted {
		t.Error("the first holder cannot read their own turn")
	}
	for _, l := range f.traced(digestOf(aliceSubject), digestOf("heir-subject"), aliceSubject) {
		t.Error(l)
	}
}

// The same for an assistant's entry: neither the call's task nor its
// message sent again reaches the new holder.
func TestAssistantEntryGivenToSomeoneElse(t *testing.T) {
	f := newFixture(t)
	_, r := f.rpc(as("shop-subject"), methodSend, send("who owns cart?", "m-1"))
	id := r.task(t).ID
	f.end(string(id), v1alpha1.TurnAnswered, "Team shop.")
	f.give(callerShop, "heir-subject")
	heir := as("heir-subject")
	theirs := f.refusal(heir, methodGet, a2a.GetTaskRequest{ID: id})
	if absent := f.refusal(heir, methodGet, a2a.GetTaskRequest{ID: "guide-platform-ffffffff"}); theirs != absent {
		t.Errorf("%q for someone else's call, %q for none", theirs, absent)
	}
	f.refusal(heir, methodSend, send("who owns cart?", "m-1"))
}

// A record written before the field is served to nobody, not even under
// its caller's own entry (spec 16 §6.3).
func TestRecordWithoutTheDigest(t *testing.T) {
	record := func(name string, mode v1alpha1.ConversationMode, caller string) *v1alpha1.TakeCareConversation {
		c := endedRecord()
		c.Name, c.Spec.Mode, c.Spec.Caller, c.Spec.CallerDigest = name, mode, caller, ""
		c.Labels[MessageLabel] = Digest(caller, "m-1")
		c.Status.Phase = v1alpha1.RunCompleted
		return c
	}
	full := record(Name(guideName, personAlice, "m-1"), v1alpha1.ModeFull, personAlice)
	lead := record(Name(guideName, callerShop, "m-1"), v1alpha1.ModeLeadClimber, callerShop)
	f := newFixture(t, full, lead)
	alice, shop := as(aliceSubject), as("shop-subject")
	f.refusal(alice, methodGet, a2a.GetTaskRequest{ID: a2a.TaskID(TaskID(full.Name, 1))})
	f.refusal(alice, methodSend, sendIn("go on", "m-2", full.Name, ""))
	f.refusal(alice, methodSend, send("again", "m-1"))
	f.refusal(shop, methodGet, a2a.GetTaskRequest{ID: a2a.TaskID(lead.Name)})
	f.refusal(shop, methodSend, send("again", "m-1"))
	if n := len(f.record(full.Name).Status.Turns); n != 1 {
		t.Errorf("%d turns, want the 1 it had", n)
	}
}

// again sends a message a second time into a conversation and checks that
// it gets the turn it already has, and that no turn is added.
func (f *fixture) again(name, id string, turn, turns int, state a2a.TaskState) {
	f.t.Helper()
	_, r := f.rpc(as(aliceSubject), methodSend, sendIn("sent again", id, name, ""))
	task := r.task(f.t)
	if string(task.ID) != TaskID(name, turn) || task.Status.State != state {
		f.t.Errorf("%s again: task %s %s, want turn %d %s", id, task.ID, task.Status.State, turn, state)
	}
	if n := len(f.record(name).Status.Turns); n != turns {
		f.t.Errorf("%s again: %d turns, want %d", id, n, turns)
	}
}

// The same message sent again gets its turn's task and adds none, whether
// the turn runs, has ended, was refused, or the conversation has ended;
// it needs no place in the queue (spec 16 §6.3).
func TestSameMessageAgain(t *testing.T) {
	f := newFixture(t)
	alice := as(aliceSubject)
	_, r := f.rpc(alice, methodSend, send("first", "m-1"))
	name := r.task(t).ContextID
	f.again(name, "m-1", 1, 1, a2a.TaskStateSubmitted)
	f.end(name, v1alpha1.TurnAnswered, "one")
	f.again(name, "m-1", 1, 1, a2a.TaskStateCompleted)

	f.rpc(alice, methodSend, sendIn("second", "m-2", name, ""))
	f.again(name, "m-2", 2, 2, a2a.TaskStateSubmitted)
	f.again(name, "m-1", 1, 2, a2a.TaskStateCompleted)
	f.end(name, v1alpha1.TurnAnswered, "two")
	f.again(name, "m-2", 2, 2, a2a.TaskStateCompleted)
	if q := f.record(name).Status.Turns[1].Question; q != "second" {
		t.Errorf("the turn's question became %q", q)
	}

	f.rpc(alice, methodSend, sendIn("is "+secretShape+" valid?", "m-3", name, ""))
	f.again(name, "m-3", 3, 3, a2a.TaskStateRejected)
	if n := refusals(f, RefusedSecretShape); n != 1 || len(f.spans.Ended()) != 1 {
		t.Errorf("one refused turn: %v refusals counted, %d spans", n, len(f.spans.Ended()))
	}

	// The Guide full: another message is refused, not this one.
	for _, id := range []string{"m-p1", "m-p2"} {
		f.rpc(as("pay-subject"), methodSend, send("busy", id))
	}
	if resp, _ := f.rpc(alice, methodSend, sendIn("fourth", "m-4", name, "")); resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("a new message on a full queue: %d, want 429", resp.StatusCode)
	}
	f.again(name, "m-2", 2, 3, a2a.TaskStateCompleted)

	c := f.record(name)
	before := c.DeepCopy()
	c.Status.Phase = v1alpha1.ConversationEnded
	if err := f.c.Status().Patch(context.Background(), &c, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	f.again(name, "m-2", 2, 3, a2a.TaskStateCompleted)
	if _, r := f.rpc(alice, methodSend, sendIn("fifth", "m-5", name, "")); r.task(t).Status.Message.Parts[0].Text() != PhraseEnded {
		t.Error("a new message after the end is not answered as ended")
	}
}

// restarted is another replica of the endpoint, or the same one started
// again: nothing of the first but the cluster. reader injects a late
// cache; writer, which serves the reads outside the cache too, a write
// that fails or a record that changes between a read and its write.
func restarted(f *fixture, reader client.Reader, writer client.Client) (*handler, context.Context) {
	g := guideFixture()
	g.Spec.Rope.WaitSeconds = 0
	caller := bib.Caller{Name: personAlice, Kind: v1alpha1.CallerPerson, Subject: aliceSubject}
	caller.Issuer.Issuer = issuerURL
	return &handler{s: &Server{Reader: reader, APIReader: writer, Writer: writer, Namespace: ns, Metrics: f.metrics}},
		context.WithValue(context.Background(), callKey{}, &call{guide: g, caller: caller})
}

// A message sent again after the endpoint restarted, or to a replica
// whose first or second read of the record is late, gets the turn the
// record holds: only the write under the lock decides.
func TestSameMessageElsewhere(t *testing.T) {
	for what, late := range map[string]struct{ first, underLock bool }{
		"after a restart":          {},
		"a late first read":        {first: true},
		"a late read at the write": {first: true, underLock: true},
	} {
		t.Run(what, func(t *testing.T) {
			f := newFixture(t)
			_, r := f.rpc(as(aliceSubject), methodSend, send("first", "m-1"))
			name := r.task(t).ContextID
			f.end(name, v1alpha1.TurnAnswered, "one")
			stale := f.record(name)
			f.rpc(as(aliceSubject), methodSend, sendIn("second", "m-2", name, ""))
			f.end(name, v1alpha1.TurnAnswered, "two")
			reader, writer := &staleFirst{Client: f.c, name: name, stale: &stale}, &staleFirst{Client: f.c, name: name, stale: &stale}
			reader.done.Store(!late.first)
			writer.done.Store(!late.underLock)
			h, ctx := restarted(f, reader, writer)
			res, err := h.SendMessage(ctx, sendIn("second", "m-2", name, ""))
			if err != nil {
				t.Fatal(err)
			}
			if task := res.(*a2a.Task); string(task.ID) != TaskID(name, 2) || task.Status.State != a2a.TaskStateCompleted {
				t.Errorf("task %s %s, want turn 2 completed", task.ID, task.Status.State)
			}
			if n := len(f.record(name).Status.Turns); n != 2 {
				t.Errorf("%d turns, want 2", n)
			}
		})
	}
}

// Copies of one message sent at once give one turn, and each gets it.
func TestSameMessageAtOnce(t *testing.T) {
	f := newFixture(t)
	_, r := f.rpc(as(aliceSubject), methodSend, send("first", "m-1"))
	name := r.task(t).ContextID
	f.end(name, v1alpha1.TurnAnswered, "one")
	h, ctx := restarted(f, f.c, f.c)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			res, err := h.SendMessage(ctx, sendIn("second", "m-2", name, ""))
			if err != nil {
				t.Errorf("a copy was refused: %v", err)
			} else if id := res.(*a2a.Task).ID; string(id) != TaskID(name, 2) {
				t.Errorf("a copy got %s, want turn 2", id)
			}
		})
	}
	wg.Wait()
	if n := len(f.record(name).Status.Turns); n != 2 {
		t.Errorf("%d turns, want 2", n)
	}
}

// noStatus refuses every write of a status.
type noStatus struct{ client.Client }

type refusedStatus struct{ client.SubResourceWriter }

func (n noStatus) Status() client.SubResourceWriter { return refusedStatus{n.Client.Status()} }

func (refusedStatus) Patch(context.Context, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
	return errors.New("refused for the test")
}

// A refused turn's span ends once its turn is written, and is that
// turn's trace; a refusal that writes no turn has none (spec 16 §12).
func TestRefusedTurnSpan(t *testing.T) {
	question := "is " + secretShape + " valid?"
	t.Run("the conversation ended at the write", func(t *testing.T) {
		conv := endedRecord()
		f := newFixtureReading(t, func(c client.Client) client.Reader { return staleOpen{Reader: c, name: conv.Name} }, conv)
		_, r := f.rpc(as(aliceSubject), methodSend, sendIn(question, "m-s", conv.Name, ""))
		if r.task(t).Status.Message.Parts[0].Text() != PhraseEnded || len(f.spans.Ended()) != 0 {
			t.Errorf("%d spans ended for a turn never written", len(f.spans.Ended()))
		}
	})
	for what, open := range map[string]bool{"the first message's write fails": true, "a next message's write fails": false} {
		t.Run(what, func(t *testing.T) {
			conv := endedRecord()
			conv.Status.Phase = v1alpha1.RunCompleted
			f := newFixture(t, conv)
			h, ctx := restarted(f, f.c, noStatus{f.c})
			spans := tracetest.NewSpanRecorder()
			h.s.Tracer = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test")
			req := sendIn(question, "m-s", conv.Name, "")
			if open {
				req = send(question, "m-s")
			}
			if _, err := h.SendMessage(ctx, req); !errors.Is(err, a2a.ErrInternalError) || len(spans.Started()) != 1 || len(spans.Ended()) != 0 {
				t.Errorf("error %v, %d spans started, %d ended: want internal, 1, 0", err, len(spans.Started()), len(spans.Ended()))
			}
		})
	}
	t.Run("written at the second try", func(t *testing.T) {
		conv := endedRecord()
		conv.Status.Phase = v1alpha1.RunCompleted
		f := newFixture(t, conv)
		stale := f.record(conv.Name)
		moved := stale.DeepCopy()
		moved.Status.LastTurnTime = new(metav1.Now())
		moved.Status.Attempts = 7
		if err := f.c.Status().Patch(context.Background(), moved, client.MergeFrom(&stale)); err != nil {
			t.Fatal(err)
		}
		h, ctx := restarted(f, f.c, &staleFirst{Client: f.c, name: conv.Name, stale: &stale})
		spans := tracetest.NewSpanRecorder()
		h.s.Tracer = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test")
		if _, err := h.SendMessage(ctx, sendIn(question, "m-s", conv.Name, "")); err != nil {
			t.Fatal(err)
		}
		turns := f.record(conv.Name).Status.Turns
		if len(turns) != 2 || len(spans.Started()) != 2 || len(spans.Ended()) != 1 {
			t.Fatalf("%d turns, %d spans started, %d ended: want 2, 2, 1", len(turns), len(spans.Started()), len(spans.Ended()))
		}
		if id := spans.Ended()[0].SpanContext().TraceID().String(); turns[1].TraceID != id {
			t.Errorf("the turn's trace is %s, its span's %s", turns[1].TraceID, id)
		}
	})
}
