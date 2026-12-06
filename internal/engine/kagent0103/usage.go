// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"math"
	"slices"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// How kagent 0.10.6 reports a run's usage in its task (kagent-adk,
// converters/event_converter.py, _get_context_metadata): every message an
// ADK event becomes carries the event's usage_metadata under
// kagent_usage_metadata, google-genai's GenerateContentResponseUsageMetadata
// dumped by alias (promptTokenCount, candidatesTokenCount,
// cachedContentTokenCount, thoughtsTokenCount, totalTokenCount), and
// kagent_adk_partial says whether the event was a streaming chunk. One
// model call is one non-partial event with usage; a tool's response is an
// event without any. The task's own metadata holds only the last call's
// usage (_agent_executor.py, last_usage_metadata): not the run's, never
// read. kagent's OpenAI model reports no cache reads (models/_openai.py):
// the input then counts them at the full price.
const (
	metaUsage     = "kagent_usage_metadata"
	metaPartial   = "kagent_adk_partial"
	usageInput    = "promptTokenCount"
	usageOutput   = "candidatesTokenCount"
	usageCached   = "cachedContentTokenCount"
	usageThoughts = "thoughtsTokenCount"

	usageNoneMsg   = "the engine reported no usage"
	usageUnreadMsg = "the run's usage could not be read from the engine's task history"
	usageBadMsg    = "the engine reported a usage that is not token counts"
)

// taskUsage sums the usage of a task's own model calls: the non-partial
// messages of its history (and its status message, which a paused task
// has not moved there yet), each message once by its ID. Nil and why when
// none reports a usage, or when one is not token counts: a usage the
// engine reported wrongly is unknown, never a smaller number.
func taskUsage(t *a2a.Task) (*engine.Usage, string) {
	msgs := t.History
	if t.Status.Message != nil {
		msgs = append(slices.Clip(msgs), t.Status.Message)
	}
	var u engine.Usage
	seen := map[string]bool{}
	for _, m := range msgs {
		if m == nil || (m.TaskID != "" && m.TaskID != t.ID) {
			continue // another task's message: an earlier turn of the context
		}
		raw, ok := m.Metadata[metaUsage]
		if !ok || raw == nil {
			continue
		}
		if partial, _ := m.Metadata[metaPartial].(bool); partial {
			continue // a streaming chunk: its call is counted by its final event
		}
		if m.ID != "" {
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
		}
		fields, ok := raw.(map[string]any)
		if !ok {
			return nil, usageBadMsg
		}
		var c [4]int64
		for i, k := range []string{usageInput, usageOutput, usageCached, usageThoughts} {
			if c[i], ok = count(fields[k]); !ok {
				return nil, usageBadMsg
			}
		}
		if c[2] > c[0] {
			return nil, usageBadMsg
		}
		u.ModelCalls++
		u.InputTokens += c[0]
		u.CachedInputTokens += c[2]
		// Thinking tokens are billed as output (google-genai: not part of
		// candidatesTokenCount).
		u.OutputTokens += c[1] + c[3]
	}
	if u.ModelCalls == 0 {
		return nil, usageNoneMsg
	}
	return &u, ""
}

// count reads a token count: absent is zero (exclude_none drops a None),
// anything but a whole non-negative number is not a count.
func count(v any) (int64, bool) {
	if v == nil {
		return 0, true
	}
	f, ok := v.(float64)
	if !ok || f < 0 || f != math.Trunc(f) || f > 1e15 {
		return 0, false
	}
	return int64(f), true
}
