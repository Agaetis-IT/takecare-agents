// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collecttest

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// The answers made from rows are, letter for letter, those the pinned add-on
// gave: a case written in rows checks the parser too.
func TestVectorAsRecorded(t *testing.T) {
	raw, err := os.ReadFile("../testdata/mcp-prometheus-0.17.0/answers.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]string
	if err := yaml.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	compared := 0
	for name, want := range recorded {
		ns, id, _ := strings.Cut(name, " ")
		labels, known := rowLabels[collect.QueryID(id)]
		if !known {
			continue
		}
		compared++
		var rows []string
		if body := strings.TrimPrefix(want, AnswerHead); body != "" {
			for line := range strings.Lines(body) {
				head, value, _ := strings.Cut(strings.TrimSpace(line), " => ")
				value, _, _ = strings.Cut(value, " @[")
				values := make([]string, 0, len(labels))
				for _, l := range labels {
					_, rest, _ := strings.Cut(head, l+`="`)
					v, _, _ := strings.Cut(rest, `"`)
					values = append(values, v)
				}
				rows = append(rows, strings.TrimSpace(strings.Join(values, "/")+" "+value))
			}
		}
		if got, err := Vector(collect.QueryID(id), ns, at, rows); err != nil || got != want {
			t.Errorf("%s = %q, %v, want %q", name, got, err, want)
		}
	}
	// Twelve queries on each of six namespaces.
	if compared != 6*12 {
		t.Errorf("%d answers compared, want %d", compared, 6*12)
	}
}

// What a case says of the series is taken as written, or refused.
func TestSeriesRefused(t *testing.T) {
	raw, err := os.ReadFile(example + "/" + caseFile)
	if err != nil {
		t.Fatal(err)
	}
	proven := string(raw) + "\nmetrics: {}\n"
	const cpu = "- {query: Q-CPU, namespace: shop, "
	for _, tc := range []struct{ name, review, series, want string }{
		{"no metrics in case.yaml", string(raw), cpu + "rows: []}", "no metrics in case.yaml"},
		{"an unknown key", proven, cpu + "row: []}", `unknown field "row"`},
		{"two outcomes", proven, cpu + "fail: timeout, error: x}", "at most one of"},
		{"an unknown failure", proven, cpu + "fail: slow}", `not "slow"`},
		{"too few labels", proven, cpu + `rows: ["api 1"]}`, "has 1 labels"},
		{"a query it does not ask", proven, "- {query: Q-NONE, namespace: shop}", "does not ask"},
		{"a namespace on the cluster's", proven, "- {query: Q-NREQ, namespace: shop}", "on the cluster"},
		{"a node without its resource", proven, `- {query: Q-NREQ, rows: ["node-a 1"]}`, "has 1 labels"},
		{"no namespace", proven, "- {query: Q-CPU}", "name its namespace"},
		{"half a window", proven, cpu + `from: "2026-12-01T00:00:00Z"}`, "both from and to"},
	} {
		if _, err := load(caseWith(t, map[string]string{caseFile: tc.review, "series.yaml": tc.series + "\n"})); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: load = %v, want an error with %q", tc.name, err, tc.want)
		}
	}
}

const store = "store"

// A query is answered by the first series that fits it. One no series fits,
// or that the catalog did not render, is an error, never an empty answer.
func TestSeriesReplay(t *testing.T) {
	ep, err := MetricsEndpoint([]string{store})
	if err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	r, err := (&Replay{}).With([]Series{
		{Query: collect.QueryCPU, Namespace: store, From: end.Add(-time.Hour), To: end, Rows: []string{"Deployment/api 1"}},
		{Query: collect.QueryCPU, Namespace: store, Rows: []string{"Deployment/api 2"}},
		{Query: collect.QueryReplicas, Namespace: store, Fail: failTimeout},
		{Query: collect.QueryPending, Namespace: store},
	})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(id collect.QueryID, ns string, window time.Duration) (mcp.Result, error) {
		args, err := collect.QueryArgs(id, ns, window, end)
		if err != nil {
			t.Fatal(err)
		}
		return r.Call(t.Context(), ep, collect.QueryTool, args)
	}
	for window, want := range map[time.Duration]string{time.Hour: "=> 1 @", time.Hour + time.Minute: "=> 2 @"} {
		if res, err := ask(collect.QueryCPU, store, window); err != nil || !strings.Contains(res.Text, want) {
			t.Errorf("over %s: %q, %v", window, res.Text, err)
		}
	}
	if _, err := ask(collect.QueryReplicas, store, time.Hour); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a timeout gives %v", err)
	}
	if _, err := ask(collect.QueryMemory, store, time.Hour); err == nil || !strings.Contains(err.Error(), "no series") {
		t.Errorf("a query without a series gives %v", err)
	}
	if _, err := ask(collect.QueryCPU, "other", time.Hour); !errors.Is(err, mcp.ErrCallForbidden) {
		t.Errorf("a namespace out of the scope gives %v", err)
	}
	args, err := collect.QueryArgs(collect.QueryCPU, store, time.Hour, end)
	if err != nil {
		t.Fatal(err)
	}
	args["query"] = args["query"].(string) + " or vector(0)"
	if _, err := r.Call(t.Context(), ep, collect.QueryTool, args); err == nil || !strings.Contains(err.Error(), "not a query of the catalog") {
		t.Errorf("another query gives %v", err)
	}
	if left := r.Unused(); !slices.Equal(left, []string{"Q-PEND store, series 3"}) {
		t.Errorf("unused = %v", left)
	}
}
