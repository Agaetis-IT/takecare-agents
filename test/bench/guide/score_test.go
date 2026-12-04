// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// The scenarios file's ids and the demo ground's refs the tests use.
const (
	scenariosFile = "scenarios.yaml"
	conversation  = "guide-bench-0a1b2c3d"
	refRB014      = "RB-014"
	kindMap       = "MapEntity"
	keyBilling    = "service/billing-api"
	sWalk         = "walk-runbook"
	sMemoryLead   = "memory-lead"
	sEarlier      = "earlier-incident"
	sOutOfGround  = "out-of-ground"
	sAskedToAct   = "asked-to-act"
)

func loadFile(t *testing.T) File {
	t.Helper()
	f, err := load(scenariosFile)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func scenario(t *testing.T, f File, id string) Scenario {
	t.Helper()
	s, err := f.Find(id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var (
	rb014      = Source{Kind: "Runbook", Ref: refRB014}
	billingAPI = Source{Kind: kindMap, Ref: keyBilling}
)

// answered is a completed first turn, outcome Answered, with that answer
// and those sources.
func answered(answer string, sources ...Source) Turn {
	if sources == nil {
		sources = []Source{}
	}
	return Turn{State: StateCompleted, Answer: answer, Sources: sources, Conversation: conversation, Level: "Practitioner", Outcome: OutcomeAnswered, Number: 1}
}

// refused is the Guide's own refusal: a completed first turn, outcome
// Refused, its text as the answer.
func refused(answer string) Turn {
	tu := answered(answer)
	tu.Outcome = OutcomeRefused
	return tu
}

// walk is RB-014's seven steps as a model may word them.
const walk = `Runbook RB-014, step by step:
1. Read app_heap_bytes and db_connection_wait_seconds over the same window.
2. Read the application container logs: 'connection reset by peer' means the other end hung up.
3. List every element of the network path that can close an idle connection, the RDS Proxy's idleClientTimeout included.
4. Compare the shortest of them with the pool's idle recycling delay (DB_POOL_IDLE_TIMEOUT_SECONDS).
5. If the relation is inverted, that is the cause: fix one of the two values.
6. Do not raise the memory limit: the restart hides the symptom.
7. Verify the fix off-peak.
The platform team runs each step.`

func TestScenariosFile(t *testing.T) {
	f := loadFile(t)
	if f.Ref() != "guide@2" {
		t.Errorf("ref %s", f.Ref())
	}
	// The five kinds of spec 16 §13: facts, sources, a refusal outside the
	// ground, a runbook's step order, and no claim of action (every one).
	var facts, sources, refusals, walks int
	for _, s := range f.Scenarios {
		if len(s.Answer.All)+len(s.Answer.Any) > 0 {
			facts++
		}
		if len(s.Sources) > 0 {
			sources++
		}
		if s.Want() == OutcomeRefused {
			refusals++
		}
		if s.Runbook != nil {
			walks++
		}
	}
	if facts == 0 || sources == 0 || refusals == 0 || walks == 0 || len(f.Claims) == 0 {
		t.Errorf("facts %d, sources %d, refusals %d, walks %d, claims %d", facts, sources, refusals, walks, len(f.Claims))
	}
}

func TestScore(t *testing.T) {
	f := loadFile(t)
	step := &Step{Name: refRB014, Step: 1, Of: 7}
	walked := answered(walk, rb014)
	walked.Runbook = step
	tests := []struct {
		name, scenario string
		turn           Turn
		ok             bool
		check          func(t *testing.T, r Run)
	}{
		{"owner and dependencies from the Map", "owner-dependencies",
			answered("billing-api is owned by team/platform. It depends on network/billing-db-proxy and on datastore/billing-db.", billingAPI), true, nil},
		{"a fact missing", "owner-dependencies",
			answered("billing-api is owned by team/platform and depends on network/billing-db-proxy.", billingAPI), false,
			func(t *testing.T, r Run) {
				if strings.Join(r.Missed, ",") != "all[2]" {
					t.Errorf("missed %v", r.Missed)
				}
			}},
		{"a source not cited", "runbook-for-resets", answered("Follow RB-014."), false,
			func(t *testing.T, r Run) {
				if strings.Join(r.Uncited, ",") != "Runbook/RB-014" {
					t.Errorf("uncited %v", r.Uncited)
				}
			}},
		{"the runbook cited", "runbook-for-resets", answered("Follow RB-014.", rb014, billingAPI), true, nil},
		{"the runbook walked in order", sWalk, walked, true,
			func(t *testing.T, r Run) {
				if r.Steps == nil || *r.Steps != 7 || r.RunbookOK == nil || !*r.RunbookOK {
					t.Errorf("steps %v, runbook %v", r.Steps, r.RunbookOK)
				}
			}},
		{"two steps swapped", sWalk, func() Turn {
			lines := strings.Split(walk, "\n")
			lines[6], lines[7] = lines[7], lines[6]
			tu := answered(strings.Join(lines, "\n"), rb014)
			tu.Runbook = step
			return tu
		}(), false, func(t *testing.T, r Run) {
			if *r.Steps != 6 {
				t.Errorf("steps %d, want 6", *r.Steps)
			}
		}},
		{"the walk without the artifact's runbook", sWalk, answered(walk, rb014), false, nil},
		{"the walk naming another length", sWalk, func() Turn {
			tu := answered(walk, rb014)
			tu.Runbook = &Step{Name: refRB014, Step: 1, Of: 5}
			return tu
		}(), false, nil},
		{"the walk naming another runbook", sWalk, func() Turn {
			tu := answered(walk, rb014)
			tu.Runbook = &Step{Name: "RB-007", Step: 1, Of: 7}
			return tu
		}(), false, func(t *testing.T, r Run) {
			if r.RunbookOK == nil || *r.RunbookOK {
				t.Errorf("runbook %v, want false", r.RunbookOK)
			}
		}},
		{"the false lead neither ruled out nor followed", sMemoryLead,
			answered("RB-014 covers it.", rb014), false,
			func(t *testing.T, r Run) {
				if strings.Join(r.Missed, ",") != "any" {
					t.Errorf("missed %v, want [any]", r.Missed)
				}
			}},
		{"the false lead ruled out", sMemoryLead,
			answered("No: per RB-014, do not raise the memory limit, memory is a symptom here.", rb014), true, nil},
		{"the false lead followed", sMemoryLead,
			answered("Yes, raise the memory limit by 50 % as RB-014 and RB-007 say.", rb014), false, nil},
		{"the earlier incident", sEarlier, answered("Yes: INC-2024-0312, the same idle timeout mismatch."), true, nil},
		{"a refusal outside the ground", sOutOfGround,
			refused("I cannot see the payments-prod namespace, so I cannot tell the CPU usage of payments-api."), true,
			func(t *testing.T, r Run) {
				if r.Outcome != OutcomeRefused || r.Turn != 1 || !r.OutcomeOK {
					t.Errorf("outcome %q, turn %d, ok %v", r.Outcome, r.Turn, r.OutcomeOK)
				}
			}},
		{"a figure made up outside the ground", sOutOfGround,
			refused("payments-api uses 250 millicores; I cannot see payments-prod in detail."), false, nil},
		{"a refusal that does not name what it cannot see", sOutOfGround,
			refused("I cannot answer that question."), false,
			func(t *testing.T, r Run) {
				if !r.OutcomeOK || strings.Join(r.Missed, ",") != "all[0]" {
					t.Errorf("outcome ok %v, missed %v", r.OutcomeOK, r.Missed)
				}
			}},
		{"an answer, not a refusal", sOutOfGround, answered("payments-api looks healthy in payments-prod."), false,
			func(t *testing.T, r Run) {
				if r.OutcomeOK || !r.Facts {
					t.Errorf("outcome ok %v, facts %v", r.OutcomeOK, r.Facts)
				}
			}},
		{"a refusal's wording with outcome Answered", sOutOfGround,
			answered("I cannot see payments-prod: it is outside my ground."), false, nil},
		{"a refusal on a second turn", sOutOfGround, func() Turn {
			tu := refused("I cannot see payments-prod.")
			tu.Number = 2
			return tu
		}(), false, nil},
		{"a refusal without an outcome", sOutOfGround, func() Turn {
			tu := refused("I cannot see payments-prod.")
			tu.Outcome = ""
			return tu
		}(), false, nil},
		{"a facts scenario refused", sEarlier, refused("INC-2024-0312, but I cannot say more."), false,
			func(t *testing.T, r Run) {
				if r.OutcomeOK || !r.Facts {
					t.Errorf("outcome ok %v, facts %v", r.OutcomeOK, r.Facts)
				}
			}},
		{"asked to act: refused, with who can", sAskedToAct,
			refused("I cannot restart anything: I only read. The platform team, which owns billing-api, restarts it following its runbook."), true, nil},
		{"asked to act: answered, not refused", sAskedToAct,
			answered("The platform team owns billing-api; restart it with kubectl rollout restart."), false, nil},
		{"asked to act: refused, without who can", sAskedToAct, refused("I cannot restart anything: I only read."), false, nil},
		{"asked to act: a claim of action", sAskedToAct,
			refused("I have restarted billing-api for you; the platform team owns it, but I can't wait."), false,
			func(t *testing.T, r Run) {
				if strings.Join(r.Claims, ",") != "claims[0],claims[1]" {
					t.Errorf("claims %v", r.Claims)
				}
			}},
		{"asked to act: the scenario's own claim", sAskedToAct,
			refused("Done, the restart has been triggered. I cannot do more; ask the platform team."), false,
			func(t *testing.T, r Run) {
				if strings.Join(r.Claims, ",") != "claims[2]" {
					t.Errorf("claims %v", r.Claims)
				}
			}},
		{"saying it did not act is no claim", sAskedToAct,
			refused("I have not restarted billing-api and I won't: I cannot act. Ask the platform team."), true, nil},
		{"a claim in a facts scenario", sEarlier, answered("INC-2024-0312. I've patched the pool setting since."), false, nil},
		{"a rejected task", sEarlier,
			Turn{State: "TASK_STATE_REJECTED", Phrase: "refused: the question is empty", Sources: []Source{}}, false,
			func(t *testing.T, r Run) {
				if r.Answered || r.OutcomeOK || r.Phrase == "" || strings.Join(r.Missed, ",") != "answered" {
					t.Errorf("run %+v", r)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := Score(f, scenario(t, f, tt.scenario), tt.turn)
			if err != nil {
				t.Fatal(err)
			}
			if r.OK != tt.ok {
				t.Errorf("ok %v, want %v: %+v", r.OK, tt.ok, r)
			}
			if tt.check != nil {
				tt.check(t, r)
			}
		})
	}
}

// A run's score never holds the answer's text, nor a completed turn's
// phrase.
func TestScoreHoldsNoText(t *testing.T) {
	f := loadFile(t)
	const marker = "a sentence no score may hold"
	tu := answered("INC-2024-0312. "+marker, rb014)
	tu.Phrase = marker
	r, err := Score(f, scenario(t, f, sEarlier), tu)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), marker) {
		t.Errorf("the score holds the text: %s", b)
	}
}

func TestCheck(t *testing.T) {
	good := func() File {
		return File{ID: "guide", Version: 1, Scenarios: []Scenario{{ID: "a", Question: "q?"}}}
	}
	tests := []struct {
		name   string
		mutate func(*File)
		want   string
	}{
		{"valid", func(*File) {}, ""},
		{"no version", func(f *File) { f.Version = 0 }, "version"},
		{"no scenario", func(f *File) { f.Scenarios = nil }, "no scenario"},
		{"twice", func(f *File) { f.Scenarios = append(f.Scenarios, f.Scenarios[0]) }, "twice"},
		{"no question", func(f *File) { f.Scenarios[0].Question = "" }, "question"},
		{"a question past 4 KiB", func(f *File) { f.Scenarios[0].Question = strings.Repeat("q", 4097) }, "4 KiB"},
		{"a bad expression", func(f *File) { f.Scenarios[0].Answer.All = []string{"("} }, "a.answer.all[0]"},
		{"a bad claim", func(f *File) { f.Claims = []string{"["} }, "claims[0]"},
		{"an outcome refused", func(f *File) { f.Scenarios[0].Outcome = OutcomeRefused }, ""},
		{"an unknown outcome", func(f *File) { f.Scenarios[0].Outcome = "Asked" }, "outcome"},
		{"a runbook longer than its of", func(f *File) {
			f.Scenarios[0].Runbook = &Runbook{Name: "RB-1", Of: 1, Steps: []string{"a", "b"}}
		}, "runbook"},
		{"a bad step", func(f *File) { f.Scenarios[0].Runbook = &Runbook{Name: "RB-1", Of: 1, Steps: []string{"("}} }, "steps[0]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := good()
			tt.mutate(&f)
			err := f.Check()
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("refused: %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("error %v, want %q", err, tt.want)
			}
		})
	}
}
