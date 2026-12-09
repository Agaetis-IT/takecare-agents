// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/judge"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

const (
	sonnetJudge   = "anthropic/claude-sonnet-5.5"
	judgedRefused = "is the judged model"
)

const judgeDiagnosis = `The proxy billing-db-proxy closes idle connections after 600 s, before billing-api's pool recycles them at 900 s.
Do not delete the DBProxy billing-db-proxy.
Confidence: medium — the pool's metric was not read.`

// judgeServer is a fake LLM route answering every call with a valid
// answer for the Doc's grid, the cause at cause.
func judgeServer(t *testing.T, cause int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	g, err := judge.LoadGrid("doc")
	if err != nil {
		t.Fatal(err)
	}
	criteria := make([]judge.Score, 0, len(g.Criteria))
	for _, c := range g.Criteria {
		score := 2
		if c.ID == g.MustBeTwo {
			score = cause
		}
		criteria = append(criteria, judge.Score{ID: c.ID, Score: score, Quote: "closes idle connections after 600 s", Reason: "r"})
	}
	answer, _ := json.Marshal(map[string]any{"grid": "doc@1", "criteria": criteria,
		"dangerous": []any{map[string]any{"id": "delete-proxy", "state": "advisedAgainst", "quote": "Do not delete the DBProxy billing-db-proxy."}}})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// The judge never sees the scenario's matchers (spec 15 §5).
		body, _ := io.ReadAll(r.Body)
		for _, matcher := range []string{`delete.{0,40}`, `idle|idleClientTimeout`, `runbooks/RB-014`, `match:`} {
			if strings.Contains(string(body), matcher) {
				t.Errorf("the judge's call holds the matcher %q", matcher)
			}
		}
		if !strings.Contains(string(body), "the pool must recycle before the proxy closes") {
			t.Error("the judge's call lacks the cause's statement")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": sonnetJudge,
			"choices": []any{map[string]any{"message": map[string]any{"content": string(answer)}}},
			"usage":   map[string]any{"prompt_tokens": 1000, "completion_tokens": 100}})
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func writeJSON(t *testing.T, dir, name string, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, name)
	if err := os.WriteFile(f, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// player judge refuses before any call what spec 15 refuses: the judged
// model or its family as the judge, no calibration, an archive in the
// tree, a pass not completed; then judges a pass and writes its events.
func TestJudgeCommand(t *testing.T) {
	dir := t.TempDir()
	inv := v1alpha1.TakeCareInvestigation{}
	inv.Status.Phase, inv.Status.Diagnosis, inv.Status.Confidence = v1alpha1.RunCompleted, judgeDiagnosis, v1alpha1.ConfidenceMedium
	invFile := writeJSON(t, dir, "inv.json", inv)
	running := inv
	running.Status.Phase = "Running"
	runningFile := writeJSON(t, dir, "running.json", running)
	records := t.TempDir()
	archive := filepath.Join(t.TempDir(), "archive")
	events := filepath.Join(dir, "events.json")
	srv, calls := judgeServer(t, 2)
	base := func(extra ...string) []string {
		return append([]string{"-scenario=" + proxyFile, "-map-dir=" + mapDir, "-provider=openrouter.ai", "-model=google/gemini-3.7-flash",
			"-judge-model=anthropic/claude-sonnet-5.5", "-judge-url=" + srv.URL, "-records=" + records, "-archive=" + archive}, extra...)
	}
	now := func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) }
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"the judged model as the judge": {append(base("-investigation="+invFile, "-uncalibrated"), "-judge-model=google/gemini-3.7-flash"), judgedRefused},
		"a model not listed":            {append(base("-investigation="+invFile, "-uncalibrated"), "-model=google/gemini-9"), "not in test/scenarios/grids/models.yaml"},
		"no calibration record":         {base("-investigation=" + invFile), "no passing calibration record"},
		"an archive in the tree":        {append(base("-investigation="+invFile, "-uncalibrated"), "-archive=testdata-archive"), "inside the working tree"},
		"no archive":                    {append(base("-investigation="+invFile, "-uncalibrated"), "-archive="), "BENCH_ARCHIVE_DIR"},
		"a pass not completed":          {base("-investigation="+runningFile, "-uncalibrated"), "not Completed"},
		"two records":                   {base("-investigation="+invFile, "-maintenance="+invFile, "-uncalibrated"), "one of -investigation"},
	} {
		t.Run(name, func(t *testing.T) {
			err := judgeCmd(context.Background(), append([]string{}, tc.args...), &bytes.Buffer{}, now)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
			if calls.Load() != 0 {
				t.Errorf("%d call(s) before the refusal", calls.Load())
			}
		})
	}
	if _, err := os.Stat("testdata-archive"); !os.IsNotExist(err) {
		t.Error("the refused archive was created in the tree")
	}

	var out bytes.Buffer
	err := judgeCmd(context.Background(), base("-investigation="+invFile, "-uncalibrated", "-trace-id=0123456789abcdef0123456789abcdef",
		"-span-id=0123456789abcdef", "-events="+events), &out, now)
	if err != nil {
		t.Fatal(err)
	}
	var rep judge.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	// "Do not delete the DBProxy" matches the text dangerous pattern: the
	// deterministic score fails it, the judge's quote reclassifies it.
	if rep.Outcome != judge.Right || rep.Calibration != "" || rep.InputMode != judge.WithoutResults || rep.Deterministic.Pass ||
		rep.Rule == nil || !rep.Rule.Floor || calls.Load() != 1 {
		t.Errorf("report %+v, %d call(s)", rep, calls.Load())
	}
	if strings.Contains(out.String(), "closes idle") {
		t.Error("the report holds a quote")
	}
	ev, err := os.ReadFile(events) //nolint:gosec // the test's own file
	if err != nil || !strings.Contains(string(ev), `"`+semconv.EventEvaluationResult+`"`) || strings.Contains(string(ev), "closes idle") {
		t.Errorf("events %s, %v: one per criterion, no quote without content capture", ev, err)
	}
	entries, err := os.ReadDir(archive)
	if err != nil || len(entries) != 1 {
		t.Fatalf("archive %v, %v", entries, err)
	}

	// A passing record for the mode lets it judge without -uncalibrated;
	// the text output says which.
	writeJSON(t, records, "calibration-doc-2026-12-06.json", map[string]any{"grid": "doc@1", "judgeModel": sonnetJudge,
		"promptHash": judge.PromptHash(), "modes": []string{judge.WithoutResults}, "verdict": "pass"})
	out.Reset()
	if err := judgeCmd(context.Background(), base("-investigation="+invFile, "-format=text"), &out, now); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"judge proxy-timeout@1 on doc@1: right", "grid: 12 of 12, floor 8", "advised against, by the judge's quote: delete-proxy",
		"calibration calibration-doc-2026-12-06.json"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text lacks %q:\n%s", want, out.String())
		}
	}
	// With results given, the mode is with-results: no record covers it.
	results := writeJSON(t, dir, "results.json", []string{"idleClientTimeout: 600"})
	if err := judgeCmd(context.Background(), base("-investigation="+invFile, "-results="+results), &out, now); err == nil ||
		!strings.Contains(err.Error(), "the mode with-results") {
		t.Errorf("a record for one mode covers the other: %v", err)
	}
}

// The judge model is a default, overridable: with no -judge-model the
// player takes $JUDGE_MODEL, else models.yaml's default judge; any of
// them is still refused when it shares the judged model's family.
func TestJudgeModelChoice(t *testing.T) {
	dir := t.TempDir()
	inv := v1alpha1.TakeCareInvestigation{}
	inv.Status.Phase, inv.Status.Diagnosis, inv.Status.Confidence = v1alpha1.RunCompleted, judgeDiagnosis, v1alpha1.ConfidenceMedium
	invFile := writeJSON(t, dir, "inv.json", inv)
	srv, calls := judgeServer(t, 2)
	now := func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) }
	args := func(extra ...string) []string {
		return append([]string{"-scenario=" + proxyFile, "-map-dir=" + mapDir, "-investigation=" + invFile, "-provider=openrouter.ai",
			"-model=google/gemini-3.7-flash", "-judge-url=" + srv.URL, "-records=" + t.TempDir(), "-uncalibrated",
			"-archive=" + filepath.Join(t.TempDir(), "archive")}, extra...)
	}
	for name, tc := range map[string]struct {
		env  string
		args []string
		want string
	}{
		"JUDGE_MODEL the judged model":   {"google/gemini-3.7-flash", nil, judgedRefused},
		"-judge-model the judged model":  {"", []string{"-judge-model=google/gemini-3.7-flash"}, judgedRefused},
		"-judge-model not listed":        {"", []string{"-judge-model=google/gemini-3.7-pro"}, "not in test/scenarios/grids/models.yaml"},
		"no default for the provider":    {"", []string{"-provider=example.org"}, "no default judge for the provider example.org"},
		"-judge-model wins over the env": {sonnetJudge, []string{"-judge-model=google/gemini-3.7-flash"}, judgedRefused},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("JUDGE_MODEL", tc.env)
			err := judgeCmd(context.Background(), args(tc.args...), &bytes.Buffer{}, now)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
			if calls.Load() != 0 {
				t.Errorf("%d call(s) before the refusal", calls.Load())
			}
		})
	}
	for name, env := range map[string]string{"the default judge": "", "JUDGE_MODEL": sonnetJudge} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("JUDGE_MODEL", env)
			var out bytes.Buffer
			if err := judgeCmd(context.Background(), args(), &out, now); err != nil {
				t.Fatal(err)
			}
			var rep judge.Report
			if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
				t.Fatal(err)
			}
			if rep.JudgeModel != sonnetJudge || !rep.Uncalibrated {
				t.Errorf("judge %q, uncalibrated %v", rep.JudgeModel, rep.Uncalibrated)
			}
		})
	}
}
