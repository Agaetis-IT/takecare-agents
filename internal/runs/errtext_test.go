// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// A failed call of the engine is named by its class in every error a
// Sender returns, never by the engine's own text; the cause stays
// reachable for errors.Is.
func TestASendersErrorHoldsNoEngineText(t *testing.T) {
	const canary = "ENGINE-CANARY"
	said := errors.New(canary)
	none := func(engine.Run) (string, error) { return "", nil }
	for name, tc := range map[string]struct {
		send error
		find func(engine.Run) (string, error)
		is   error
		want string
	}{
		"a status":          {&engine.SendError{Status: 502, Err: said}, none, ErrNoTask, "HTTP 502"},
		"unreachable":       {&engine.SendError{Class: engine.SendNetwork, Err: said}, none, ErrNoTask, "the engine could not be reached"},
		"a wrapped class":   {fmt.Errorf("%s: %w", canary, &engine.SendError{Class: engine.SendDecode, Err: said}), none, ErrNoTask, "the answer could not be read"},
		"answered an error": {&engine.SendError{Class: engine.SendAnswered, Err: said}, none, ErrNoTask, "the engine answered an error"},
		"refused":           {fmt.Errorf("%w: %s", engine.ErrNotSent, canary), none, engine.ErrNotSent, "the connection was refused"},
		"timed out":         {fmt.Errorf("%s: %w", canary, context.DeadlineExceeded), none, context.DeadlineExceeded, "no answer in time"},
		"another kind":      {said, none, said, "an error of another kind"},
		"no lookup":         {said, nil, ErrSendUnknown, "the engine cannot look a task up"},
		"the lookup fails":  {said, func(engine.Run) (string, error) { return "", said }, ErrSendUnknown, "the lookup failed (the read of the task failed (other))"},
		"the lookup's status": {said, func(engine.Run) (string, error) {
			return "", fmt.Errorf("%s: %w", canary, &engine.ReadError{Status: 503, Err: said})
		}, ErrSendUnknown, "the read of the task failed (503)"},
		"the lookup times out": {said, func(engine.Run) (string, error) {
			return "", fmt.Errorf("%s: %w", canary, context.DeadlineExceeded)
		}, ErrSendUnknown, "the read of the task failed (timeout)"},
	} {
		t.Run(name, func(t *testing.T) {
			se := &sendEngine{failures: MaxSends, refuse: tc.send, find: tc.find}
			var eng engine.Runs = se
			if tc.find != nil {
				eng = finderEngine{se}
			}
			clock := &stepClock{now: time.Now()}
			s := Sender{Executor: &Executor{Engine: eng, Interval: time.Millisecond, Clock: clock}, RetryWait: time.Second}
			_, err := s.Send(t.Context(), engine.Run{}, clock.Now().Add(time.Minute), func(context.Context, string) error { return nil })
			if !errors.Is(err, tc.is) {
				t.Fatalf("error %v, want %v", err, tc.is)
			}
			if strings.Contains(err.Error(), canary) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q, want %q and none of the engine's text", err, tc.want)
			}
		})
	}
}
