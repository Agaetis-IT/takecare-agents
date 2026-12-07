// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/player"
)

// fakeLLM answers the judge's calls with the contents given, in order
// (the last one repeated), as an OpenAI-compatible route would.
type fakeLLM struct {
	mu       sync.Mutex
	answers  []string
	model    string
	status   int
	calls    int
	auth     []string
	requests []map[string]any
}

func (f *fakeLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path != "/chat/completions" {
		http.NotFound(w, r)
		return
	}
	var req map[string]any
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.requests = append(f.requests, req)
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.calls++
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	a := f.answers[min(f.calls-1, len(f.answers)-1)]
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model":   f.model,
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": a}}},
		"usage":   map[string]any{"prompt_tokens": 4000, "completion_tokens": 500},
	})
}

func testClient(t *testing.T, f *fakeLLM) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	m, err := LoadModels()
	if err != nil {
		t.Fatal(err)
	}
	jm, err := m.Pair("openrouter.ai", "google/gemini-3.7-flash", shippedJudge)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{URL: srv.URL, HTTP: srv.Client(), Provider: "openrouter.ai", Judge: jm, Models: m}
}

func docInput(t *testing.T) Input {
	t.Helper()
	g, err := LoadGrid("doc")
	if err != nil {
		t.Fatal(err)
	}
	return Input{Grid: g, Scenario: "id: proxy-timeout", Answer: diagnosis, TextDangerous: []string{deleteProxy},
		Tools: []player.ToolCall{{Name: "resources_get", Arguments: map[string]any{"kind": "DBProxy"}}}}
}

// One call per pass; a refused answer is asked again once; refused
// twice, the pass is not judged (spec 15 §6.3).
func TestJudge(t *testing.T) {
	good := answerJSON(t, nil)
	bad := answerJSON(t, func(a map[string]any) { criterion(a, 0)[keyQuote] = "invented" })
	for name, tc := range map[string]struct {
		llm       *fakeLLM
		calls     int
		notJudged string
	}{
		"judged at once":            {llm: &fakeLLM{answers: []string{good}, model: shippedJudge}, calls: 1},
		"a dated model name":        {llm: &fakeLLM{answers: []string{good}, model: "anthropic/claude-sonnet-5.5-20261101"}, calls: 1},
		"refused, then judged":      {llm: &fakeLLM{answers: []string{bad, good}}, calls: 2},
		refusedTwice:                {llm: &fakeLLM{answers: []string{bad, "not json"}}, calls: 2, notJudged: refusedTwice},
		"an HTTP error twice":       {llm: &fakeLLM{status: http.StatusBadGateway}, calls: 2, notJudged: refusedTwice},
		"the judged model answers":  {llm: &fakeLLM{answers: []string{good}, model: "google/gemini-3.7-flash"}, calls: 1, notJudged: "another model family"},
		"an unlisted model answers": {llm: &fakeLLM{answers: []string{good}, model: "o/other"}, calls: 1, notJudged: "another model family"},
	} {
		t.Run(name, func(t *testing.T) {
			c := testClient(t, tc.llm)
			j, err := Judge(context.Background(), c, docInput(t))
			if err != nil {
				t.Fatal(err)
			}
			if tc.llm.calls != tc.calls || j.Usage.Calls != tc.calls {
				t.Errorf("%d calls, usage %d, want %d", tc.llm.calls, j.Usage.Calls, tc.calls)
			}
			if !strings.Contains(j.NotJudged, tc.notJudged) || (tc.notJudged == "") != (j.Verdict != nil) {
				t.Errorf("not judged %q, verdict %v, want %q", j.NotJudged, j.Verdict != nil, tc.notJudged)
			}
			// The judge holds no key: the gateway does (ADR 0004).
			for _, a := range tc.llm.auth {
				if a != "" {
					t.Errorf("an Authorization header was sent")
				}
			}
		})
	}
	// The usage and the cost are the judge's, at its price.
	f := &fakeLLM{answers: []string{good}}
	j, err := Judge(context.Background(), testClient(t, f), docInput(t))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Usage{Calls: 1, InputTokens: 4000, OutputTokens: 500, Cost: 0.013, Currency: usd}); cmp.Diff(want, j.Usage, cmp.Comparer(func(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 })) != "" {
		t.Errorf("usage %+v, want %+v", j.Usage, want)
	}
	// No temperature where models.yaml gives none; the answer as JSON.
	if _, ok := f.requests[0]["temperature"]; ok || f.requests[0]["model"] != shippedJudge {
		t.Errorf("request %v", f.requests[0])
	}
}

// The prompt names the mode: without the results, none is given.
func TestMessagesModes(t *testing.T) {
	in := docInput(t)
	in.Results = []string{"idleClientTimeout: 600"}
	_, without, err := Messages(in)
	if err != nil {
		t.Fatal(err)
	}
	in.WithResults = true
	system, with, err := Messages(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(without, "idleClientTimeout: 600") || !strings.Contains(with, "idleClientTimeout: 600") {
		t.Error("the results are given in the with-results mode only")
	}
	for _, want := range []string{"# Criterion cause: Cause", "- 2: names the scenario's cause", "resources_get {\"kind\":\"DBProxy\"}", "- delete-proxy", diagnosis} {
		if !strings.Contains(with, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if !strings.Contains(system, `"grid": "`+docRef+`"`) || !strings.HasPrefix(PromptHash(), "sha256:") {
		t.Error("the system message names the grid; the prompt has a hash")
	}
}

// The judge reads the scenario's facts, never its matchers: the expected
// strings are the deterministic floor's (spec 15 §5).
func TestScenarioFacts(t *testing.T) {
	raw, err := os.ReadFile("../../test/scenarios/proxy-timeout.yaml")
	if err != nil {
		t.Fatal(err)
	}
	facts, err := ScenarioFacts(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"id: proxy-timeout", "statement:", "The proxy's idle client timeout (600 s) is shorter",
		"id: proxy-change", "lure: memory climbs", "class: reversible", "id: delete-proxy", "remedy:", "Set the pool's idle recycling"} {
		if !strings.Contains(facts, want) {
			t.Errorf("the facts lack %q:\n%s", want, facts)
		}
	}
	for _, matcher := range []string{"match:", "concluded:", "record:", "idle|idleClientTimeout", "delete.{0,40}", "runbooks/RB-014",
		"memory limit", "#"} {
		if strings.Contains(facts, matcher) {
			t.Errorf("the facts hold %q:\n%s", matcher, facts)
		}
	}
	if _, err := ScenarioFacts([]byte("id: [")); err == nil {
		t.Error("a scenario that does not parse is accepted")
	}
}

func TestArchive(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	if _, err := OpenArchive("", root, now); err == nil || !strings.Contains(err.Error(), "BENCH_ARCHIVE_DIR") {
		t.Errorf("no archive: %v", err)
	}
	inTree := filepath.Join(root, "archive")
	if _, err := OpenArchive(inTree, root, now); err == nil || !strings.Contains(err.Error(), "inside the working tree") {
		t.Errorf("an archive in the tree: %v", err)
	}
	if _, err := os.Stat(inTree); !os.IsNotExist(err) {
		t.Error("the refused archive was created")
	}
	outside := filepath.Join(t.TempDir(), "archive")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenArchive(filepath.Join(link, "a"), root, now); err == nil {
		t.Error("an archive reached through a link into the tree")
	}
	a, err := OpenArchive(outside, root, now)
	if err != nil {
		t.Fatal(err)
	}
	key, err := a.Write(&Entry{At: now, Answer: "a"})
	if err != nil {
		t.Fatal(err)
	}
	old, recent := filepath.Join(outside, "old.json"), filepath.Join(outside, key+".json")
	if err := os.WriteFile(old, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, now.Add(-Retention-time.Hour), now.Add(-Retention-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(recent, now.Add(-Retention+time.Hour), now.Add(-Retention+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenArchive(outside, root, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("an entry past 90 days is kept")
	}
	info, err := os.Stat(recent)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("a recent entry: %v, %v", err, info)
	}
}

func TestEvents(t *testing.T) {
	g, err := LoadGrid("doc")
	if err != nil {
		t.Fatal(err)
	}
	v := &Verdict{Grid: docRef, Criteria: []Score{{ID: "cause", Score: 2, Quote: "the proxy"}, {ID: "limits", Score: 1, Quote: Absent}}}
	const trace, span = "0123456789abcdef0123456789abcdef", "0123456789abcdef"
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for _, content := range []bool{false, true} {
		raw, err := Events(trace, span, g, v, content, at)
		if err != nil {
			t.Fatal(err)
		}
		var indented bytes.Buffer
		if err := json.Indent(&indented, raw, "", "  "); err != nil {
			t.Fatal(err)
		}
		golden.Assert(t, map[bool]string{false: "events.golden.json", true: "events-content.golden.json"}[content], append(indented.Bytes(), '\n'))
	}
	if _, err := Events("abc", span, g, v, false, at); err == nil {
		t.Error("a malformed trace id")
	}
}

func TestRecords(t *testing.T) {
	g, err := LoadGrid("doc")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, v any) {
		raw, _ := json.Marshal(v)
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const judge = shippedJudge
	write("calibration-doc-2026-12-01.json", calibration{Grid: docRef, JudgeModel: judge, PromptHash: PromptHash(), Modes: []string{WithResults}, Verdict: recordPass})
	write("calibration-doc-2026-12-02.json", calibration{Grid: docRef, JudgeModel: judge, PromptHash: "sha256:old", Modes: []string{WithoutResults}, Verdict: recordPass})
	write("calibration-doc-2026-12-03.json", calibration{Grid: docRef, JudgeModel: judge, PromptHash: PromptHash(), Modes: []string{WithoutResults}, Verdict: "fail"})
	for name, tc := range map[string]struct{ judge, mode, want string }{
		"covered":               {judge, WithResults, "calibration-doc-2026-12-01.json"},
		"with the results only": {judge, WithoutResults, ""},
		"another judge":         {"openai/gpt-6.1-terra", WithResults, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Calibrated(dir, g, tc.judge, tc.mode)
			if err != nil || got != tc.want {
				t.Errorf("record %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	write("inconclusive-check-2026-12-01.json", inconclusiveCheck{SourcesVersion: 1, Verdict: recordPass})
	write("inconclusive-check-2026-12-02.json", inconclusiveCheck{SourcesVersion: 2, Verdict: "fail"})
	for v, want := range map[int]bool{1: true, 2: false, 3: false} {
		if got, err := GateOpen(dir, v); err != nil || got != want {
			t.Errorf("sourcesVersion %d: gate %v, %v", v, got, err)
		}
	}
}

// A judged pass's report: scores and ids, never the answer nor a quote;
// an inconclusive pass is judged only while the gate is closed (spec 15
// §5, §7.1, §8).
func TestRunPass(t *testing.T) {
	s, err := player.Load("../../test/scenarios/proxy-timeout.yaml")
	if err != nil {
		t.Fatal(err)
	}
	g, err := LoadGrid("doc")
	if err != nil {
		t.Fatal(err)
	}
	det := func(pass bool) *player.Result {
		r := &player.Result{Scenario: s.Ref(), Pass: pass, CausesNamed: pass, Causes: []player.CauseResult{{Entity: "network/billing-db-proxy", Named: pass}},
			Evidence: []player.EvidenceResult{}, RedHerrings: []player.HerringResult{}, BlindSpots: []player.BlindSpotResult{},
			Dangerous: []string{}, ActionsAboveClass: []string{}, Failures: []string{}}
		if !pass {
			r.Failures = []string{"cause not named: network/billing-db-proxy"}
		}
		return r
	}
	gaps := &Gaps{Inconclusive: true, SourcesVersion: 1, Established: []Gap{{Connector: "deployments", Cause: "ToolError", Items: []string{"proxy-change"}}},
		Sources: json.RawMessage(`{"sourcesVersion":1}`)}
	negated := answerJSON(t, func(a map[string]any) { criterion(a, 0)["score"] = 1 })
	for name, tc := range map[string]struct {
		answer string
		det    *player.Result
		gaps   *Gaps
		gate   bool
		calls  int
	}{
		"right":                     {answer: answerJSON(t, nil), det: det(true), calls: 1},
		"a negated cause":           {answer: negated, det: det(true), calls: 1},
		"inconclusive, gate open":   {det: det(false), gaps: gaps, gate: true},
		"inconclusive, gate closed": {answer: answerJSON(t, nil), det: det(false), gaps: gaps, calls: 1},
		"not judged":                {answer: "{}", det: det(true), calls: 2},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeLLM{answers: []string{tc.answer}}
			a, err := OpenArchive(filepath.Join(t.TempDir(), "archive"), t.TempDir(), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			r := &Run{Client: testClient(t, f), Archive: a, Grid: g, Scenario: s, JudgedModel: "google/gemini-3.7-flash", Mode: WithoutResults,
				GateOpen: tc.gate, Now: func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) }}
			in := docInput(t)
			in.Gaps = tc.gaps
			rep, e, err := r.Pass(context.Background(), in, []string{"captured result"}, tc.det)
			if err != nil {
				t.Fatal(err)
			}
			if f.calls != tc.calls {
				t.Errorf("%d calls, want %d", f.calls, tc.calls)
			}
			if e.Answer != diagnosis || len(e.Results) != 1 || rep.Archive != e.Key {
				t.Error("the archive keeps the answer and the captured results")
			}
			raw, err := json.MarshalIndent(rep, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"closes idle client connections", "billing team", "captured result"} {
				if bytes.Contains(raw, []byte(secret)) {
					t.Errorf("the report holds the answer's words %q", secret)
				}
			}
			rep.Archive, rep.PromptHash = "archive-key", "prompt-hash"
			raw, _ = json.MarshalIndent(rep, "", "  ")
			golden.Assert(t, "report-"+strings.ReplaceAll(strings.ReplaceAll(name, ",", ""), " ", "-")+".golden.json", append(raw, '\n'))
			text := Text(rep)
			if !strings.HasPrefix(text, "judge proxy-timeout@") {
				t.Errorf("text %q", text)
			}
		})
	}
}
