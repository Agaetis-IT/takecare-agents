// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/util/uuid"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// TaskFinder looks up the task a send opened, by its context (and its
// message id, when set), after a send whose answer was lost: the task's
// ID, "" when the engine holds none, an error when it cannot tell
// (kagent0103.Runs.FindTask).
type TaskFinder interface {
	FindTask(ctx context.Context, r engine.Run) (string, error)
}

// FindTask is f's lookup, its error named by its class: an error of the
// engine may quote what its server answered, and this one goes to a log or
// a record.
func FindTask(ctx context.Context, f TaskFinder, r engine.Run) (string, error) {
	taskID, err := f.FindTask(ctx, r)
	if err == nil {
		return taskID, nil
	}
	out := &engine.ReadError{Class: engine.ReadOther, Err: err}
	if re, ok := errors.AsType[*engine.ReadError](err); ok {
		out.Status, out.Class = re.Status, re.Class
	} else if errors.Is(err, context.DeadlineExceeded) {
		out.Class = "timeout"
	}
	return "", out
}

// sendError names an engine's failed send by its class, whatever the
// engine's own error says: it goes to the roles' logs and records.
func sendError(err error) error {
	out := &engine.SendError{Class: engine.SendOther, Err: err}
	if se, ok := errors.AsType[*engine.SendError](err); ok {
		out.Status, out.Class = se.Status, se.Class
		return out
	}
	switch {
	case errors.Is(err, engine.ErrNotSent):
		out.Class = engine.SendRefused
	case errors.Is(err, context.DeadlineExceeded):
		out.Class = engine.SendTimeout
	}
	return out
}

// DefaultSendRetryWait is the wait before a send that got no answer is
// looked up, and before the one new send of a run the engine took no task
// for: the old pod of a rollout still terminating can be routed to after
// the rollout is reported done.
const DefaultSendRetryWait = 30 * time.Second

// MaxSends bounds the sends of one run that got no answer: the first and
// one more, never a third.
const MaxSends = 2

// Why a send got no task.
var (
	// ErrNoTask: every send got no answer and the engine holds no task
	// for any of them.
	ErrNoTask = errors.New("the engine took no task")
	// ErrSendUnknown: a send got no answer and the engine could not say
	// whether it took the task; it is not sent again.
	ErrSendUnknown = errors.New("the send got no answer and the engine could not say whether it took the task")
)

// Sender sends a run and follows its task. A send that got no answer may
// still have opened a task (a timeout after the engine took it, for one):
// after a bounded wait, the task is looked up by the send's context and
// followed when the engine holds it. Only when the engine says it holds
// none is the run sent once more, within the deadline; when it cannot
// tell, the run ends (ErrSendUnknown) rather than risk a second run of the
// agent. With ResendNotSent, a send that never reached the agent
// (engine.ErrNotSent) is sent once more after the wait without a lookup.
type Sender struct {
	Executor *Executor
	// RetryWait is the wait after a send that got no answer
	// (DefaultSendRetryWait when zero).
	RetryWait time.Duration
	// ResendNotSent sends once more, without a lookup, a send the engine
	// says never reached the agent (engine.ErrNotSent). Off, that send is
	// looked up like any other without an answer. The Mécano leaves it
	// off: its maintenance is never sent twice when the engine cannot
	// tell, a send that reached no agent included (spec 12 §9).
	ResendNotSent bool
	// Record, when set, is called with each send's context before the
	// send, so that a restart before its answer looks its task up rather
	// than send again.
	Record func(ctx context.Context, contextID string) error
}

// Send runs the sends. Its error names a failed call of the engine by its
// class, never by the engine's own text. A run without a context gets one
// of its own per send; a run with one (the Guide's conversation) keeps it,
// its message id telling its task apart.
func (s Sender) Send(ctx context.Context, run engine.Run, deadline time.Time, record Recorder) (Outcome, error) {
	logger := log.FromContext(ctx)
	clock := s.Executor.clock()
	finder, _ := s.Executor.Engine.(TaskFinder)
	wait := s.RetryWait
	if wait <= 0 {
		wait = DefaultSendRetryWait
	}
	ownContext := run.ContextID == ""
	for sent := 1; ; sent++ {
		if ownContext {
			run.ContextID = string(uuid.NewUUID())
		}
		if s.Record != nil {
			if err := s.Record(ctx, run.ContextID); err != nil {
				return Outcome{}, err
			}
		}
		out, err := s.Executor.Execute(ctx, run, deadline, record)
		if err == nil || out.TaskID != "" || ctx.Err() != nil {
			return out, err
		}
		// No answer: the engine may hold a task all the same. Its record
		// is read after the wait, which lets a slow engine store it.
		if d := min(wait, deadline.Sub(clock.Now())); d > 0 {
			select {
			case <-ctx.Done():
				return out, err
			case <-clock.After(d):
			}
		} else if ctx.Err() != nil {
			return out, err
		}
		// A send that never reached the agent (engine.ErrNotSent: refused at
		// connect, the agent's Service with no serving pod yet right after
		// a rollout) opened no task: it is not looked up, the lookup going
		// through the same refused path, and is sent once more, when the
		// caller opted in.
		notSent := s.ResendNotSent && errors.Is(err, engine.ErrNotSent)
		if finder == nil && !notSent {
			return out, fmt.Errorf("%w: the engine cannot look a task up: %w", ErrSendUnknown, err)
		}
		var taskID string
		var ferr error
		if !notSent {
			taskID, ferr = FindTask(ctx, finder, run)
		}
		switch {
		case ctx.Err() != nil:
			return out, err
		case ferr != nil:
			return out, fmt.Errorf("%w: the lookup failed (%w) after the send failed: %w", ErrSendUnknown, ferr, err)
		case taskID != "":
			logger.Info("the send got no answer but the engine took its task: followed, not sent again", "task", taskID)
			if rerr := record(ctx, taskID); rerr != nil {
				return Outcome{TaskID: taskID}, fmt.Errorf("record task %s: %w", taskID, rerr)
			}
			return s.Executor.Follow(ctx, run, taskID, deadline)
		case sent >= MaxSends:
			return out, fmt.Errorf("%w, %d times: %w", ErrNoTask, sent, err)
		case !clock.Now().Before(deadline):
			return out, fmt.Errorf("%w, and the deadline passed: %w", ErrNoTask, err)
		}
		// No task: the send reached no agent, an old pod on its way out
		// for one.
		logger.Info("the engine took no task for the run: sent once more", "class", sendClass(err))
	}
}

// sendClass names a failed send in the log without its text, which may
// quote what the engine's server answered: a closed set.
func sendClass(err error) string {
	switch {
	case errors.Is(err, engine.ErrNotSent):
		return "NotSent"
	case errors.Is(err, context.DeadlineExceeded):
		return "Timeout"
	}
	return "Other"
}
