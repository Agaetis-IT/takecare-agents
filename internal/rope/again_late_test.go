// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// cutAtCreate is an API server whose caller's connection drops once a
// record is created: like a real client, it then refuses every call made
// with the request's own context. drop stores the record without its
// caller's digest, as an older CRD does.
type cutAtCreate struct {
	client.Client
	cut  context.CancelFunc
	drop bool
}

func (c *cutAtCreate) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if c.drop {
		obj.(*v1alpha1.TakeCareConversation).Spec.CallerDigest = ""
	}
	defer c.cut()
	return c.Client.Create(ctx, obj, opts...)
}

func (c *cutAtCreate) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func (c *cutAtCreate) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if o := (&client.DeleteOptions{}).ApplyOptions(opts); o.Preconditions == nil || o.Preconditions.UID == nil {
		return errors.New("a delete by name alone")
	}
	return c.Client.Delete(ctx, obj)
}

func (c *cutAtCreate) Status() client.SubResourceWriter { return cutStatus{c.Client.Status()} }

type cutStatus struct{ client.SubResourceWriter }

func (s cutStatus) Patch(ctx context.Context, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.SubResourceWriter.Patch(ctx, obj, p, opts...)
}

// A connection that drops between a record's create and its first turn
// stops neither write, nor the delete of a record an older CRD stored
// without its caller (spec 16 §6.3).
func TestDroppedAtTheCreate(t *testing.T) {
	for what, older := range map[string]bool{"the turn is written": false, "an older CRD: the record is deleted": true} {
		t.Run(what, func(t *testing.T) {
			f := newFixture(t)
			w := &cutAtCreate{Client: f.c, drop: older}
			h, ctx := restarted(f, f.c, w)
			ctx, w.cut = context.WithCancel(ctx)
			_, _ = h.SendMessage(ctx, send("first", "m-1"))
			if ctx.Err() == nil {
				t.Fatal("the connection did not drop")
			}
			got := f.conversations()
			if older {
				if len(got) != 0 {
					t.Errorf("%d records left, want none", len(got))
				}
				return
			}
			if len(got) != 1 || len(got[0].Status.Turns) != 1 || got[0].Status.Turns[0].Question != "first" {
				t.Errorf("records %+v, want one with its turn", got)
			}
		})
	}
}

// unwritten opens a record whose first turn could not be written.
func unwritten(f *fixture) string {
	f.t.Helper()
	h, ctx := restarted(f, f.c, noStatus{f.c})
	if _, err := h.SendMessage(ctx, send("first", "m-1")); !errors.Is(err, a2a.ErrInternalError) {
		f.t.Fatalf("the turn's write did not fail: %v", err)
	}
	got := f.conversations()
	if len(got) != 1 || len(got[0].Status.Turns) != 0 {
		f.t.Fatalf("records %+v, want one with no turn", got)
	}
	return got[0].Name
}

// The message whose record has no turn yet, sent again, writes that turn,
// in the place its record already has in the queue. Once the operator
// ended the record, the message gets a failed task that says why, and so
// does a read of it; a next message that took the first turn is never
// given as the opening one's (spec 16 §6.3).
func TestFirstTurnNeverWritten(t *testing.T) {
	read := func(f *fixture, name string) *a2a.Task {
		_, r := f.rpc(as(aliceSubject), methodGet, a2a.GetTaskRequest{ID: a2a.TaskID(TaskID(name, 1))})
		return r.task(f.t)
	}
	t.Run("sent again", func(t *testing.T) {
		f := newFixture(t)
		name := unwritten(f)
		if s := read(f, name).Status.State; s != a2a.TaskStateSubmitted {
			t.Errorf("read before the turn: %s", s)
		}
		f.rpc(as("pay-subject"), methodSend, send("busy", "m-p1")) // the queue is now full
		_, r := f.rpc(as(aliceSubject), methodSend, send("first", "m-1"))
		if task := r.task(t); string(task.ID) != TaskID(name, 1) || task.Status.State != a2a.TaskStateSubmitted {
			t.Errorf("task %s %s, want turn 1 submitted", task.ID, task.Status.State)
		}
		if turns := f.record(name).Status.Turns; len(turns) != 1 || turns[0].Question != "first" || turns[0].MessageDigest != Digest(personAlice, "m-1") {
			t.Errorf("turns %+v", turns)
		}
	})
	t.Run("ended by the operator", func(t *testing.T) {
		const reason = "the endpoint did not record the question"
		f := newFixture(t)
		name := unwritten(f)
		c := f.record(name)
		before := c.DeepCopy()
		c.Status.Phase, c.Status.Reason, c.Status.CompletedAt = v1alpha1.RunFailed, reason, new(metav1.Now())
		if err := f.c.Status().Patch(context.Background(), &c, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
		if ended := f.record(name); !turnEnded(&ended, 1) {
			t.Error("a send would wait for a turn that never comes")
		}
		_, r := f.rpc(as(aliceSubject), methodSend, send("first", "m-1"))
		for what, task := range map[string]*a2a.Task{"sent again": r.task(t), "read": read(f, name)} {
			if task.Status.State != a2a.TaskStateFailed || task.Status.Message == nil || task.Status.Message.Parts[0].Text() != reason {
				t.Errorf("%s: %+v, want failed with the record's reason", what, task.Status)
			}
		}
		if n := len(f.record(name).Status.Turns); n != 0 {
			t.Errorf("%d turns, want none", n)
		}
		f.rpc(as(aliceSubject), methodSend, sendIn("another", "m-2", name, ""))
		f.end(name, v1alpha1.TurnAnswered, "the other answer")
		if got := f.refusal(as(aliceSubject), methodSend, send("first", "m-1")); !strings.Contains(got, "already used") {
			t.Errorf("the opening message, its turn taken by another: %q", got)
		}
	})
}

// The opening message sent again on a cache that still shows its record
// with no turn, once a next message took the first one: it is refused as
// used, adds no turn and is not given the other's, the conversation ended
// or not. A record that is not its own any more is answered as ended.
func TestFirstTurnTakenOnALateCache(t *testing.T) {
	for what, tc := range map[string]struct {
		phase     v1alpha1.RunPhase
		unlabeled bool
	}{
		"the other's turn ended": {phase: v1alpha1.RunCompleted},
		"it runs":                {phase: v1alpha1.RunRunning},
		"the conversation ended": {phase: v1alpha1.ConversationEnded},
		"ended, without a label": {phase: v1alpha1.ConversationEnded, unlabeled: true},
	} {
		t.Run(what, func(t *testing.T) {
			f := newFixture(t)
			name := unwritten(f)
			was := f.record(name)
			c := was.DeepCopy()
			if tc.unlabeled {
				delete(c.Labels, MessageLabel)
				if err := f.c.Update(t.Context(), c); err != nil {
					t.Fatal(err)
				}
			}
			c.Status.Phase, c.Status.LastTurnTime = tc.phase, new(metav1.Now())
			c.Status.Turns = []v1alpha1.ConversationTurn{{Time: metav1.Now(), Author: personAlice, MessageDigest: Digest(personAlice, "m-2"), Question: "another", Answer: "the other answer", Outcome: v1alpha1.TurnAnswered}}
			if err := f.c.Status().Update(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			h, ctx := restarted(f, lateCache{Reader: f.c, name: name, was: &was}, f.c)
			res, err := h.SendMessage(ctx, send("first", "m-1"))
			if tc.unlabeled {
				if err != nil {
					t.Fatalf("%v, want the ended answer", err)
				}
				checkEndedAnswer(t, res.(*a2a.Task), "")
				if n := refusals(f, RefusedEnded); n != 1 {
					t.Errorf("%v ended refusals, want 1", n)
				}
			} else if !errors.Is(err, errReused) {
				t.Errorf("%+v, %v, want the message refused as already used", res, err)
			}
			if n := len(f.record(name).Status.Turns); n != 1 {
				t.Errorf("%d turns, want the other's one", n)
			}
		})
	}
}

// The opening message whose turn the record holds behind another's gets its
// own turn's task, not the first, on a cache that shows no turn yet.
func TestOpeningMessageGetsItsOwnTurnOnALateCache(t *testing.T) {
	f := newFixture(t)
	name := unwritten(f)
	was := f.record(name)
	c := was.DeepCopy()
	c.Status.Phase, c.Status.LastTurnTime = v1alpha1.RunCompleted, new(metav1.Now())
	for _, id := range []string{"m-2", "m-1"} {
		c.Status.Turns = append(c.Status.Turns, v1alpha1.ConversationTurn{Time: metav1.Now(), Author: personAlice, MessageDigest: Digest(personAlice, id), Question: id, Answer: "to " + id, Outcome: v1alpha1.TurnAnswered})
	}
	if err := f.c.Status().Update(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	h, ctx := restarted(f, lateCache{Reader: f.c, name: name, was: &was}, f.c)
	res, err := h.SendMessage(ctx, send("first", "m-1"))
	if err != nil {
		t.Fatal(err)
	}
	if task := res.(*a2a.Task); string(task.ID) != TaskID(name, 2) {
		t.Errorf("task %s, want its own turn's, %s", task.ID, TaskID(name, 2))
	}
}

// liveReads counts the reads of a conversation outside the cache.
type liveReads struct {
	client.Client
	n int
}

func (l *liveReads) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*v1alpha1.TakeCareConversation); ok {
		l.n++
	}
	return l.Client.Get(ctx, key, obj, opts...)
}

// A conversation, or a turn, that the cache does not show yet is found:
// the API server is asked once before "not found", for someone else's
// record as for an unknown one, never for a name the Guide gives no record.
func TestLateCacheFindsTheConversation(t *testing.T) {
	conv := endedRecord()
	conv.Status.Phase, conv.Status.LastTurnTime = v1alpha1.RunCompleted, new(metav1.Now())
	conv.Status.Turns = append(conv.Status.Turns, v1alpha1.ConversationTurn{Author: personAlice, Question: "q2", Answer: "a2", Outcome: v1alpha1.TurnAnswered})
	one := conv.DeepCopy()
	one.Status.Turns = one.Status.Turns[:1]
	theirs := endedRecord()
	theirs.Name, theirs.Spec.CallerDigest = "guide-platform-66666666", digestOf("someone-else")
	get := func(id string) func(*handler, context.Context) error {
		return func(h *handler, ctx context.Context) error {
			task, err := h.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(id)})
			if err == nil && (string(task.ID) != id || task.Status.State != a2a.TaskStateCompleted) {
				t.Errorf("task %s %s, want %s completed", task.ID, task.Status.State, id)
			}
			return err
		}
	}
	next := func(contextID string) func(*handler, context.Context) error {
		return func(h *handler, ctx context.Context) error {
			_, err := h.SendMessage(ctx, sendIn("go on", "m-3", contextID, ""))
			return err
		}
	}
	for what, tc := range map[string]struct {
		was   *v1alpha1.TakeCareConversation
		call  func(*handler, context.Context) error
		found bool
		reads int
	}{
		"a read, no record yet":         {call: get(TaskID(conv.Name, 2)), found: true, reads: 1},
		"a read, no turn yet":           {was: one, call: get(TaskID(conv.Name, 2)), found: true, reads: 1},
		"a read, all there":             {was: conv, call: get(TaskID(conv.Name, 2)), found: true},
		"a next message, no record yet": {call: next(conv.Name), found: true, reads: 2}, // and the write's own
		"a turn there is not":           {was: conv, call: get(TaskID(conv.Name, 3)), reads: 1},
		"an unknown conversation":       {call: next("guide-platform-77777777"), reads: 1},
		"someone else's":                {call: next(theirs.Name), reads: 1},
		"another Guide's name":          {call: next("guide-other-55555555")},
		"a name of no record":           {call: next("guide-platform-x")},
		"no name at all":                {call: get("../secrets")},
	} {
		t.Run(what, func(t *testing.T) {
			f := newFixture(t, conv.DeepCopy(), theirs.DeepCopy())
			live := &liveReads{Client: f.c}
			h, ctx := restarted(f, lateCache{Reader: f.c, name: conv.Name, was: tc.was}, live)
			err := tc.call(h, ctx)
			if tc.found && err != nil || !tc.found && !errors.Is(err, a2a.ErrTaskNotFound) {
				t.Errorf("%v, want found %t", err, tc.found)
			}
			if live.n != tc.reads {
				t.Errorf("%d reads outside the cache, want %d", live.n, tc.reads)
			}
		})
	}
}

// lateCache serves one conversation as it was, for as long as it is read,
// or as not there when it was not.
type lateCache struct {
	client.Reader
	name string
	was  *v1alpha1.TakeCareConversation
}

func (l lateCache) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	c, ok := obj.(*v1alpha1.TakeCareConversation)
	switch {
	case !ok || key.Name != l.name:
		return l.Reader.Get(ctx, key, obj, opts...)
	case l.was == nil:
		return apierrors.NewNotFound(v1alpha1.GroupVersion.WithResource("takecareconversations").GroupResource(), key.Name)
	}
	l.was.DeepCopyInto(c)
	return nil
}

// Copies of a first message sent at once, on a cache that never shows the
// record: one record, one turn, and each copy gets it, one whose own text
// would be refused included.
func TestFirstMessageAtOnce(t *testing.T) {
	f := newFixture(t)
	name := Name(guideName, personAlice, "m-1")
	h, ctx := restarted(f, lateCache{Reader: f.c, name: name}, f.c)
	copies := func(question string) {
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				res, err := h.SendMessage(ctx, send(question, "m-1"))
				if err != nil {
					t.Errorf("a copy was refused: %v", err)
				} else if task := res.(*a2a.Task); string(task.ID) != TaskID(name, 1) || task.Status.State != a2a.TaskStateSubmitted {
					t.Errorf("a copy got %s %s, want turn 1 submitted", task.ID, task.Status.State)
				}
			})
		}
		wg.Wait()
	}
	copies("first")
	copies(" ")
	// The queue full: the message's record is looked for before a refusal.
	f.rpc(as("pay-subject"), methodSend, send("busy", "m-p1"))
	copies("first")
	if got := f.conversations(); len(got) != 2 || len(f.record(name).Status.Turns) != 1 {
		t.Errorf("%d records, %d turns, want 2 and 1", len(got), len(f.record(name).Status.Turns))
	}
	if n := refusals(f, RefusedQueueFull) + refusals(f, RefusedEmpty); n != 0 {
		t.Errorf("%v refusals counted, want none", n)
	}
}

// A next message sent again on a cache that stays late gets its turn,
// whatever the late record would have it refused for: a turn running, an
// idle end, a full queue; nor does the wait take the late record for the
// turn's end (spec 16 §6.3).
func TestLateCacheRefusesNoTurn(t *testing.T) {
	for what, tc := range map[string]struct {
		late func(*v1alpha1.TakeCareConversation)
		busy bool
	}{
		"nothing to refuse": {late: func(*v1alpha1.TakeCareConversation) {}},
		"a turn running":    {late: func(c *v1alpha1.TakeCareConversation) { c.Status.Phase = v1alpha1.RunRunning }},
		"the idle end": {late: func(c *v1alpha1.TakeCareConversation) {
			c.Status.LastTurnTime = new(metav1.NewTime(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
		}},
		"a full queue": {late: func(*v1alpha1.TakeCareConversation) {}, busy: true},
	} {
		t.Run(what, func(t *testing.T) {
			f := newFixture(t)
			_, r := f.rpc(as(aliceSubject), methodSend, send("first", "m-1"))
			name := r.task(t).ContextID
			f.end(name, v1alpha1.TurnAnswered, "one")
			was := f.record(name)
			tc.late(&was)
			f.rpc(as(aliceSubject), methodSend, sendIn("second", "m-2", name, ""))
			if tc.busy {
				f.rpc(as("pay-subject"), methodSend, send("busy", "m-p1"))
			}
			h, ctx := restarted(f, lateCache{Reader: f.c, name: name, was: &was}, f.c)
			waiting(ctx, h, time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
			res, err := h.SendMessage(ctx, sendIn("second", "m-2", name, ""))
			if err != nil {
				t.Fatal(err)
			}
			if task := res.(*a2a.Task); string(task.ID) != TaskID(name, 2) || task.Status.State != a2a.TaskStateSubmitted {
				t.Errorf("task %s %s, want turn 2 submitted", task.ID, task.Status.State)
			}
			if n := len(f.record(name).Status.Turns); n != 2 {
				t.Errorf("%d turns, want 2", n)
			}
			if n := refusals(f, RefusedEnded) + refusals(f, RefusedTurnRunning) + refusals(f, RefusedQueueFull); n != 0 || callOf(ctx).tooMany {
				t.Errorf("%v refusals counted, want none", n)
			}
		})
	}
}

// A record met at the create, not found before it, is checked like any
// other: the entry's new holder, or anyone when it keeps no digest, gets
// none of its turn.
func TestOwnerCheckedAtTheCreate(t *testing.T) {
	name := Name(guideName, personAlice, "m-1")
	for what, tc := range map[string]struct{ subject, digest string }{
		"the entry given to someone else": {"heir-subject", digestOf(aliceSubject)},
		"a record without the digest":     {aliceSubject, ""},
	} {
		t.Run(what, func(t *testing.T) {
			theirs := endedRecord()
			theirs.Name, theirs.Spec.CallerDigest = name, tc.digest
			theirs.Labels[MessageLabel] = Digest(personAlice, "m-1")
			f := newFixtureReading(t, func(c client.Client) client.Reader { return &missFirst{Reader: c, name: name} }, theirs)
			f.give(personAlice, tc.subject)
			if got := f.refusal(as(tc.subject), methodSend, send("first", "m-1")); !strings.Contains(got, "already used") {
				t.Errorf("the message of someone else's record: %q", got)
			}
		})
	}
}

// replaced serves a conversation as another record of the same name, from
// its read number from on.
type replaced struct {
	client.Client
	name  string
	from  int64
	reads atomic.Int64
}

func (r *replaced) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := r.Client.Get(ctx, key, obj, opts...); err != nil || key.Name != r.name {
		return err
	}
	if r.reads.Add(1) >= r.from {
		obj.SetUID("another")
	}
	return nil
}

// A record replaced by another of its name during a call is not found:
// no read after the first takes the name for the record.
func TestRecordReplacedDuringACall(t *testing.T) {
	for what, tc := range map[string]struct {
		cache, live int64 // the read from which each serves another record
		phase       v1alpha1.RunPhase
		id          string
	}{
		"while it waits":       {cache: 2, live: 9, phase: v1alpha1.RunQueued, id: "m-1"},
		"at the write":         {cache: 9, live: 1, phase: v1alpha1.RunCompleted, id: "m-2"},
		"read before refusing": {cache: 9, live: 1, phase: v1alpha1.RunQueued, id: "m-2"},
	} {
		t.Run(what, func(t *testing.T) {
			conv := endedRecord()
			conv.UID, conv.Status.Phase, conv.Status.Turns[0].MessageDigest = types.UID("this one"), tc.phase, Digest(personAlice, "m-1")
			conv.Status.Turns[0].Time = *conv.Status.LastTurnTime
			f := newFixture(t, conv)
			h, ctx := restarted(f, &replaced{Client: f.c, name: conv.Name, from: tc.cache}, &replaced{Client: f.c, name: conv.Name, from: tc.live})
			waiting(ctx, h, conv.Status.LastTurnTime.Time)
			res, err := h.SendMessage(ctx, sendIn("go on", tc.id, conv.Name, ""))
			if !errors.Is(err, a2a.ErrTaskNotFound) {
				t.Errorf("%+v, %v, want not found", res, err)
			}
			if n := len(f.record(conv.Name).Status.Turns); n != 1 {
				t.Errorf("%d turns, want the 1 it had", n)
			}
		})
	}
}

// waiting has a handler wait five seconds for a turn, on a clock that
// moves one second at each read from start, with no sleep in the test.
func waiting(ctx context.Context, h *handler, start time.Time) {
	callOf(ctx).guide.Spec.Rope.WaitSeconds = 5
	var tick atomic.Int64
	h.s.Poll = time.Millisecond
	h.s.Now = func() time.Time { return start.Add(time.Duration(tick.Add(1)) * time.Second) }
}

// overtaken writes the same message's turn just before the first status
// write it is asked for.
type overtaken struct {
	client.Client
	first func()
	once  sync.Once
}

func (o *overtaken) Status() client.SubResourceWriter {
	o.once.Do(o.first)
	return o.Client.Status()
}

// A copy refused for its text, which finds at its second try the turn
// another copy wrote, gets that turn: nothing is counted as refused, and
// no span ends for a turn it did not write.
func TestRefusedCopyFindsTheTurn(t *testing.T) {
	conv := endedRecord()
	conv.Status.Phase = v1alpha1.RunCompleted
	f := newFixture(t, conv)
	other, octx := restarted(f, f.c, f.c)
	h, ctx := restarted(f, f.c, &overtaken{Client: f.c, first: func() {
		if _, err := other.SendMessage(octx, sendIn("go on", "m-2", conv.Name, "")); err != nil {
			t.Error(err)
		}
	}})
	spans := tracetest.NewSpanRecorder()
	h.s.Tracer = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test")
	res, err := h.SendMessage(ctx, sendIn("is "+secretShape+" valid?", "m-2", conv.Name, ""))
	if err != nil {
		t.Fatal(err)
	}
	if task := res.(*a2a.Task); string(task.ID) != TaskID(conv.Name, 2) || task.Status.State != a2a.TaskStateSubmitted {
		t.Errorf("task %s %s, want turn 2 submitted", task.ID, task.Status.State)
	}
	if n := refusals(f, RefusedSecretShape); n != 0 || len(spans.Started()) != 1 || len(spans.Ended()) != 0 {
		t.Errorf("%v refusals counted, %d spans started, %d ended: want 0, 1, 0", n, len(spans.Started()), len(spans.Ended()))
	}
}
