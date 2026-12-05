// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// usageHistory is a task history as kagent-adk 0.10.6 writes it on a
// streaming run of two model calls: the first call's chunk, partial, then
// its final event; the tool's response; another task's message of the same
// context; the answer, with cache reads and thinking tokens, sent twice.
func usageHistory() []any {
	meta := func(partial bool, usage any) map[string]any {
		m := map[string]any{metaPartial: partial, "kagent_author": "takecare_guide"}
		if usage != nil {
			m[metaUsage] = usage
		}
		return m
	}
	msg := func(id, task string, metadata map[string]any) map[string]any {
		m := map[string]any{kMessageID: id, kRole: roleAgent, kParts: []any{map[string]any{partText: "x"}}, "metadata": metadata}
		if task != "" {
			m["taskId"] = task
		}
		return m
	}
	answer := map[string]any{usageInput: 2600, usageOutput: 180, usageCached: 600, usageThoughts: 10, "totalTokenCount": 3390}
	return []any{
		map[string]any{kMessageID: "u-1", kRole: roleUser, kParts: []any{map[string]any{partText: "q"}}},
		msg("m-1-chunk", taskID, meta(true, map[string]any{usageInput: 2100, usageOutput: 5})),
		msg("m-1", taskID, meta(false, map[string]any{usageInput: 2100, usageOutput: 40, "totalTokenCount": 2140})),
		msg("m-2", taskID, meta(false, nil)),
		msg("m-0", "an-earlier-turn", meta(false, map[string]any{usageInput: 900, usageOutput: 90})),
		msg("m-3", "", meta(false, answer)),
		msg("m-3", taskID, meta(false, answer)),
	}
}

// usageTask answers GetTask with a completed task, its usage history on a
// full read; the unread ending fails the full read.
func (f *fakeA2A) usageTask(params json.RawMessage, reply func(any), fail func(int, string)) {
	var p struct {
		HistoryLength *int `json:"historyLength"`
	}
	_ = json.Unmarshal(params, &p)
	if p.HistoryLength == nil && f.ending == endingUsageUnread {
		fail(-32603, "boom")
		return
	}
	t := task("TASK_STATE_COMPLETED", []string{"Answered."}, "")
	if p.HistoryLength == nil {
		t["history"] = usageHistory()
	}
	reply(t)
}

// The usage of the turn the fake serves: two calls, the partial chunk, the
// other task's message and the answer's copy left out.
var wantUsage = engine.Usage{ModelCalls: 2, InputTokens: 4700, CachedInputTokens: 600, OutputTokens: 230}

// A run with ReadUsage reads the task's whole history once it is over,
// though it names no tool, and sums its own non-partial calls.
func TestPollReadsTheRunsUsage(t *testing.T) {
	f := &fakeA2A{ending: endingUsage}
	srv, g := startFake(t, f)
	r := run(srv.URL)
	r.ReadUsage = true
	res, err := pollUntilDone(t, g, r)
	if err != nil || res.Outcome != engine.OutcomeCompleted || res.UsageUnread != "" || res.Usage == nil {
		t.Fatalf("result %+v, error %v", res, err)
	}
	if diff := cmp.Diff(wantUsage, *res.Usage); diff != "" {
		t.Errorf("usage (-want +got):\n%s", diff)
	}
	if res.Calls != nil || res.CallsUnread != "" {
		t.Errorf("a run naming no tool returned calls %v (%q)", res.Calls, res.CallsUnread)
	}
}

// A run without ReadUsage reads no history and gets no usage; an unread
// history is a usage unknown, never zero.
func TestPollUsageOnlyWhenAskedAndRead(t *testing.T) {
	f := &fakeA2A{ending: endingUsage}
	srv, g := startFake(t, f)
	res, err := pollUntilDone(t, g, run(srv.URL))
	if err != nil || res.Usage != nil || res.UsageUnread != "" {
		t.Fatalf("result %+v, error %v", res, err)
	}
	if n := f.reads.Load(); n != 2 {
		t.Errorf("the task was read %d times; want 2, no history read", n)
	}

	f = &fakeA2A{ending: endingUsageUnread}
	srv, g = startFake(t, f)
	r := run(srv.URL)
	r.ReadUsage = true
	res, err = pollUntilDone(t, g, r)
	if err != nil || res.Outcome != engine.OutcomeCompleted || res.Usage != nil || res.UsageUnread != usageUnreadMsg {
		t.Fatalf("result %+v, error %v", res, err)
	}
}

func TestTaskUsage(t *testing.T) {
	call := func(id string, usage any) *a2a.Message {
		return &a2a.Message{ID: id, TaskID: taskID, Metadata: map[string]any{metaPartial: false, metaUsage: usage}}
	}
	counts := func(in, out float64) map[string]any { return map[string]any{usageInput: in, usageOutput: out} }
	tests := []struct {
		name    string
		history []*a2a.Message
		status  *a2a.Message
		want    *engine.Usage
		why     string
	}{
		{name: "no message reports a usage", history: []*a2a.Message{{ID: "u"}, {ID: "a", Metadata: map[string]any{metaPartial: false}}}, why: usageNoneMsg},
		{name: "only partial chunks", history: []*a2a.Message{{ID: "a", Metadata: map[string]any{metaPartial: true, metaUsage: counts(10, 1)}}}, why: usageNoneMsg},
		{name: "one call", history: []*a2a.Message{call("a", counts(10, 1))}, want: &engine.Usage{ModelCalls: 1, InputTokens: 10, OutputTokens: 1}},
		{name: "a missing count is zero", history: []*a2a.Message{call("a", map[string]any{usageInput: 10.0})}, want: &engine.Usage{ModelCalls: 1, InputTokens: 10}},
		{
			name: "the paused task's question, in its status and its history, counted once", history: []*a2a.Message{call("a", counts(10, 1)), call("q", counts(20, 2))},
			status: call("q", counts(20, 2)), want: &engine.Usage{ModelCalls: 2, InputTokens: 30, OutputTokens: 3},
		},
		{name: "the question in the status only", history: []*a2a.Message{call("a", counts(10, 1))}, status: call("q", counts(20, 2)), want: &engine.Usage{ModelCalls: 2, InputTokens: 30, OutputTokens: 3}},
		{name: "a usage that is text", history: []*a2a.Message{call("a", counts(10, 1)), call("b", "GenerateContentResponseUsageMetadata(...)")}, why: usageBadMsg},
		{name: "a negative count", history: []*a2a.Message{call("a", counts(-1, 1))}, why: usageBadMsg},
		{name: "a fractional count", history: []*a2a.Message{call("a", counts(1.5, 1))}, why: usageBadMsg},
		{name: "a count that is text", history: []*a2a.Message{call("a", map[string]any{usageInput: "10"})}, why: usageBadMsg},
		{name: "more cache reads than input", history: []*a2a.Message{call("a", map[string]any{usageInput: 10.0, usageCached: 11.0})}, why: usageBadMsg},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := &a2a.Task{ID: taskID, History: slices.Clone(tt.history), Status: a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: tt.status}}
			n := len(task.History)
			got, why := taskUsage(task)
			if diff := cmp.Diff(tt.want, got); diff != "" || why != tt.why {
				t.Errorf("usage (-want +got):\n%s\nwhy %q, want %q", diff, why, tt.why)
			}
			if len(task.History) != n {
				t.Error("the task's history was changed")
			}
		})
	}
}
