// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// How kagent records a tool call in a task's history (kagent-adk 0.10.7,
// converters/part_converter.py, convert_genai_part_to_a2a_part; the keys
// in kagent-core's a2a/_consts.py): a data part whose metadata
// kagent_type is function_call, its data ADK's FunctionCall {id, name,
// args}, then one whose kagent_type is function_response, its data ADK's
// FunctionResponse {id, name, response}. An MCP tool's response is the
// MCP CallToolResult as google-adk 1.38.0's McpTool returns it
// (mcp_tool.py, response.model_dump): {content: [{type: text, text}],
// isError}; ADK's own failures are {error: <text>}.
const (
	metaType         = "kagent_type"
	typeCall         = "function_call"
	typeResponse     = "function_response"
	historyUnreadMsg = "the run's tool calls could not be read from the engine's task history"
	// partText is an MCP text content's type and field.
	partText = "text"
)

// calls reads the calls of the named tools from a task's history, pairing
// each response with its call by id (by order when an id is missing).
// Nothing in the history is followed: names, arguments and texts are
// copied, bounded, as data. unlisted: it holds a call of another tool,
// kagent's own left out.
func calls(t *a2a.Task, names []string) (out []engine.ToolCall, unlisted bool) {
	open := map[string]int{} // call id → index in out
	var pending []int        // calls without a response yet, in order
	for _, m := range t.History {
		if !ofTask(t, m) {
			continue
		}
		for _, p := range m.Parts {
			if p == nil {
				continue
			}
			kind, _ := p.Metadata[metaType].(string)
			data, _ := p.Data().(map[string]any)
			name, _ := data["name"].(string)
			if data == nil {
				continue
			}
			if !slices.Contains(names, name) {
				unlisted = unlisted || !slices.Contains(ownCalls, name)
				continue
			}
			id, _ := data["id"].(string)
			switch kind {
			case typeCall:
				if len(out) >= engine.MaxCalls {
					continue
				}
				out = append(out, engine.ToolCall{Name: name, Arguments: stringArgs(data["args"]), Unanswered: true})
				if id != "" {
					open[id] = len(out) - 1
				}
				pending = append(pending, len(out)-1)
			case typeResponse:
				i, ok := open[id]
				if !ok || id == "" {
					if len(pending) == 0 {
						continue
					}
					i = pending[0]
				}
				pending = slices.DeleteFunc(pending, func(j int) bool { return j == i })
				delete(open, id)
				out[i].Text, out[i].IsError = responseText(data["response"])
				out[i].Unanswered = false
			}
		}
	}
	return out, unlisted
}

// ofTask says whether a message of t's history is t's own: one of another
// task is an earlier turn of the context.
func ofTask(t *a2a.Task, m *a2a.Message) bool {
	return m != nil && (m.TaskID == "" || m.TaskID == t.ID)
}

// ownCalls are kagent's own calls, which read nothing: ask_user, and the
// confirmation it opens (kagent-adk 0.10.7, tools/ask_user_tool.py).
var ownCalls = []string{"ask_user", "adk_request_confirmation"}

// toolUse reads whether the run called a tool, kagent's own left out, and
// whether the history is whole: it opens with the user's message (kagent
// 0.10.7 cuts a history from its start, go/core/internal/a2a/
// task_query_store.go, truncateHistory), holds one of the agent's, and no
// data of a kind not known here, which could be a call.
func toolUse(t *a2a.Task) (whole, called bool) {
	opened, answered, known := false, false, true
	for _, m := range t.History {
		if !ofTask(t, m) {
			continue
		}
		opened = opened || (!answered && m.Role == a2a.MessageRoleUser)
		answered = answered || m.Role == a2a.MessageRoleAgent
		for _, p := range m.Parts {
			if p == nil || p.Data() == nil {
				continue
			}
			kind, _ := p.Metadata[metaType].(string)
			data, _ := p.Data().(map[string]any)
			name, _ := data["name"].(string)
			known = known && (kind == typeCall || kind == typeResponse) && name != ""
			called = called || !slices.Contains(ownCalls, name)
		}
	}
	return opened && answered && known, called
}

// stringArgs keeps a call's string arguments, each bounded.
func stringArgs(v any) map[string]string {
	args, _ := v.(map[string]any)
	out := map[string]string{}
	for k, a := range args {
		if s, ok := a.(string); ok && len(k) <= engine.MaxArgBytes {
			out[k] = cutBytes(s, engine.MaxArgBytes)
		}
	}
	return out
}

// responseText is a response's text and whether it is an error: an MCP
// result's text parts and isError, or ADK's {error}.
func responseText(v any) (string, bool) {
	r, _ := v.(map[string]any)
	if e, ok := r["error"].(string); ok {
		return cutBytes(e, engine.MaxCallBytes), true
	}
	var b strings.Builder
	content, _ := r["content"].([]any)
	for _, c := range content {
		if m, ok := c.(map[string]any); ok && m["type"] == partText {
			s, _ := m[partText].(string)
			b.WriteString(s)
		}
	}
	isErr, _ := r["isError"].(bool)
	return cutBytes(b.String(), engine.MaxCallBytes), isErr
}

// cutBytes cuts s to n bytes, on a rune boundary.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
