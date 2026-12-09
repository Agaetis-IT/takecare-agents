// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

var (
	traceIDRE = regexp.MustCompile(`^[0-9a-f]{32}$`)
	spanIDRE  = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// Events are the verdict as gen_ai.evaluation.result events (spec 15
// §6.4, semantic conventions v1.38.0), one per criterion, parented to the
// evaluated invoke_agent span, in the OTLP/JSON encoding of a logs
// export: a file a Collector's OTLP JSON receiver reads, or a body for its
// /v1/logs. The quote is the explanation only under content capture.
func Events(traceID, spanID string, g *Grid, v *Verdict, content bool, at time.Time) ([]byte, error) {
	if !traceIDRE.MatchString(traceID) || !spanIDRE.MatchString(spanID) {
		return nil, fmt.Errorf("the evaluated span: a trace id of 32 and a span id of 16 lower-case hex digits")
	}
	type value struct {
		StringValue *string  `json:"stringValue,omitempty"`
		DoubleValue *float64 `json:"doubleValue,omitempty"`
	}
	type kv struct {
		Key   string `json:"key"`
		Value value  `json:"value"`
	}
	type record struct {
		TimeUnixNano string `json:"timeUnixNano"`
		EventName    string `json:"eventName"`
		TraceID      string `json:"traceId"`
		SpanID       string `json:"spanId"`
		Attributes   []kv   `json:"attributes"`
	}
	str := func(s string) value { return value{StringValue: &s} }
	records := make([]record, 0, len(v.Criteria))
	for _, s := range v.Criteria {
		score := float64(s.Score)
		attrs := []kv{
			{Key: semconv.GenAIEvaluationName, Value: str(g.Ref() + "/" + s.ID)},
			{Key: semconv.GenAIEvaluationScoreValue, Value: value{DoubleValue: &score}},
		}
		if content {
			attrs = append(attrs, kv{Key: semconv.GenAIEvaluationExplanation, Value: str(s.Quote)})
		}
		records = append(records, record{TimeUnixNano: strconv.FormatInt(at.UnixNano(), 10), EventName: semconv.EventEvaluationResult,
			TraceID: traceID, SpanID: spanID, Attributes: attrs})
	}
	doc := map[string]any{"resourceLogs": []any{map[string]any{
		"resource": map[string]any{"attributes": []kv{{Key: "service.name", Value: str("takecare-scenario-player")}}},
		"scopeLogs": []any{map[string]any{
			"scope":      map[string]string{"name": "github.com/agaetis-it/takecare-agents/internal/judge"},
			"logRecords": records,
		}},
	}}}
	return json.Marshal(doc)
}
