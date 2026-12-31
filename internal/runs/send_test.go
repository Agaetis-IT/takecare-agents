// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// sendEngine fails its first failures sends with no task, then takes them;
// its tasks end at once. find is what FindTask answers.
type sendEngine struct {
	mu       sync.Mutex
	failures int
	notSent  bool  // its failed sends never reached the agent
	refuse   error // what its failed sends answer, "connection refused" when nil
	contexts []string
	find     func(engine.Run) (string, error)
}

func (e *sendEngine) Start(_ context.Context, r engine.Run) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.contexts = append(e.contexts, r.ContextID)
	if len(e.contexts) <= e.failures {
		if e.notSent {
			return "", fmt.Errorf("%w: connect: connection refused", engine.ErrNotSent)
		}
		if e.refuse != nil {
			return "", e.refuse
		}
		return "", errors.New("connection refused")
	}
	return testTask, nil
}

func (e *sendEngine) Poll(context.Context, engine.Run, string) (engine.Result, bool, error) {
	return engine.Result{Outcome: engine.OutcomeCompleted}, true, nil
}

func (e *sendEngine) Cancel(context.Context, engine.Run, string) (engine.CancelResult, error) {
	return engine.CancelUnsupported, nil
}

// finderEngine is a sendEngine that looks its tasks up.
type finderEngine struct{ *sendEngine }

func (e finderEngine) FindTask(_ context.Context, r engine.Run) (string, error) { return e.find(r) }

// A send that gets no answer is looked up after the wait: a task the
// engine took is followed, never sent again; none is sent once more, in a
// context of its own, and never a third time; an engine that cannot tell,
// or cannot look up, ends the run without a second send.
func TestSender(t *testing.T) {
	none := func(engine.Run) (string, error) { return "", nil }
	for _, tc := range []struct {
		name     string
		failures int
		notSent  bool
		resend   bool // the Sender's ResendNotSent
		find     func(engine.Run) (string, error)
		context  string
		err      error
		starts   int
	}{
		{name: "taken at once", find: none, starts: 1},
		{name: "no task, sent once more", failures: 1, find: none, starts: 2},
		{name: "no task twice", failures: 5, find: none, err: ErrNoTask, starts: 2},
		{name: "the engine took it", failures: 1, find: func(engine.Run) (string, error) { return testTask, nil }, starts: 1},
		{name: "the lookup fails", failures: 1, find: func(engine.Run) (string, error) { return "", errors.New("-32603") }, err: ErrSendUnknown, starts: 1},
		{name: "no lookup", failures: 1, err: ErrSendUnknown, starts: 1},
		{name: "a conversation keeps its context", failures: 1, find: none, context: "conversation", starts: 2},
		// The e2e's Kiné review: the engine's proxy refused at connect, the
		// agent's Service with no serving pod yet, and the lookup through
		// the same proxy failed too. Nothing reached the agent: sent once
		// more, never looked up, never a third time.
		{name: "refused before the agent, the lookup failing", failures: 1, notSent: true, resend: true, find: func(engine.Run) (string, error) { return "", errors.New("refused") }, starts: 2},
		{name: "refused before the agent, no lookup", failures: 1, notSent: true, resend: true, starts: 2},
		{name: "refused before the agent twice", failures: 5, notSent: true, resend: true, err: ErrNoTask, starts: 2},
		// The Mécano does not opt in (spec 12 §9): a send that reached no
		// agent is looked up like any other, and a lookup that cannot tell
		// ends the run, never a second send.
		{name: "refused before the agent, not opted in, the lookup failing", failures: 1, notSent: true, find: func(engine.Run) (string, error) { return "", errors.New("refused") }, err: ErrSendUnknown, starts: 1},
		{name: "refused before the agent, not opted in, no lookup", failures: 1, notSent: true, err: ErrSendUnknown, starts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			se := &sendEngine{failures: tc.failures, notSent: tc.notSent, find: tc.find}
			var eng engine.Runs = se
			if tc.find != nil {
				eng = finderEngine{se}
			}
			clock := &stepClock{now: time.Now()}
			var recorded []string
			s := Sender{
				Executor:      &Executor{Engine: eng, Role: "doc", Interval: time.Millisecond, Clock: clock},
				RetryWait:     time.Second,
				ResendNotSent: tc.resend,
				Record: func(_ context.Context, c string) error {
					recorded = append(recorded, c)
					return nil
				},
			}
			out, err := s.Send(context.Background(), engine.Run{ContextID: tc.context}, clock.Now().Add(time.Minute), func(context.Context, string) error { return nil })
			switch {
			case tc.err == nil && (err != nil || out.Outcome != engine.OutcomeCompleted || out.TaskID != testTask):
				t.Fatalf("outcome %+v, error %v", out, err)
			case tc.err != nil && !errors.Is(err, tc.err):
				t.Fatalf("error %v, want %v", err, tc.err)
			}
			if len(se.contexts) != tc.starts || len(recorded) != tc.starts {
				t.Fatalf("%d sends, %d recorded, want %d", len(se.contexts), len(recorded), tc.starts)
			}
			for i, c := range se.contexts {
				switch {
				case c == "" || c != recorded[i]:
					t.Errorf("send %d in context %q, recorded %q", i+1, c, recorded[i])
				case tc.context != "" && c != tc.context:
					t.Errorf("send %d in context %q, want the conversation's", i+1, c)
				case tc.context == "" && i > 0 && c == se.contexts[i-1]:
					t.Errorf("send %d reused the context of the one before", i+1)
				}
			}
		})
	}
}

// A send sent once more is told with the class of its error, never with
// what the engine's server answered, which may quote the run.
func TestTheRetryLogsNoServerText(t *testing.T) {
	const canary = "PROMPT-CANARY from the server"
	for class, refuse := range map[string]error{
		"Other":   errors.New(canary),
		"NotSent": fmt.Errorf("%w: %s", engine.ErrNotSent, canary),
		"Timeout": fmt.Errorf("%s: %w", canary, context.DeadlineExceeded),
	} {
		t.Run(class, func(t *testing.T) {
			var logs []string
			ctx := log.IntoContext(context.Background(), funcr.New(func(prefix, args string) { logs = append(logs, prefix+args) }, funcr.Options{}))
			se := &sendEngine{failures: 1, refuse: refuse, find: func(engine.Run) (string, error) { return "", nil }}
			clock := &stepClock{now: time.Now()}
			s := Sender{Executor: &Executor{Engine: finderEngine{se}, Interval: time.Millisecond, Clock: clock}, RetryWait: time.Second}
			if _, err := s.Send(ctx, engine.Run{}, clock.Now().Add(time.Minute), func(context.Context, string) error { return nil }); err != nil {
				t.Fatal(err)
			}
			got := strings.Join(logs, "\n")
			if strings.Contains(got, "CANARY") || !strings.Contains(got, "sent once more") || !strings.Contains(got, `"class"="`+class+`"`) {
				t.Errorf("logs:\n%s", got)
			}
		})
	}
}

// The error of a task found but not recorded does not repeat its ID.
func TestAFoundTaskNotRecorded(t *testing.T) {
	se := &sendEngine{failures: 1, find: func(engine.Run) (string, error) { return testTask, nil }}
	clock := &stepClock{now: time.Now()}
	s := Sender{Executor: &Executor{Engine: finderEngine{se}, Interval: time.Millisecond, Clock: clock}, RetryWait: time.Second}
	out, err := s.Send(t.Context(), engine.Run{}, clock.Now().Add(time.Minute), func(context.Context, string) error { return errors.New("conflict") })
	if err == nil || err.Error() != "record the task: conflict" || out.TaskID != testTask {
		t.Errorf("outcome %+v, error %v", out, err)
	}
}
