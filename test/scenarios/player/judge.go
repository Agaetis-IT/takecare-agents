// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/judge"
	"github.com/agaetis-it/takecare-agents/internal/player"
)

// judgeFlags are the judge command's inputs (spec 15 §6).
type judgeFlags struct {
	scenario, investigation, maintenance, review, role string
	tools, results, gaps, mapDir                       string
	withoutResults, uncalibrated, content              bool
	provider, model, judgeModel, judgeURL              string
	timeout                                            time.Duration
	archive, records, traceID, spanID, events, format  string
}

func judgeCmd(ctx context.Context, args []string, out io.Writer, now func() time.Time) error {
	var f judgeFlags
	fs := flag.NewFlagSet("judge", flag.ContinueOnError)
	fs.StringVar(&f.scenario, "scenario", "", "the scenario file")
	fs.StringVar(&f.investigation, "investigation", "", "the Doc's TakeCareInvestigation, as JSON")
	fs.StringVar(&f.maintenance, "maintenance", "", "the Mécano's TakeCareMaintenance, as JSON")
	fs.StringVar(&f.review, "review", "", "the Kiné's TakeCareReview, as JSON")
	fs.StringVar(&f.role, "role", "", "the role's record, as JSON: its status.blindSpots are the declared blind spots")
	fs.StringVar(&f.tools, "tools", "", "the trace's tool calls, a JSON list of {name, arguments, class}")
	fs.StringVar(&f.results, "results", "", "the tool results, a JSON list of strings (content capture only)")
	fs.BoolVar(&f.withoutResults, "without-results", false, "judge without the tool results, even when given (they are archived)")
	fs.StringVar(&f.gaps, "gaps", "", "the gaps the player established for the pass, as JSON (spec 14 §8)")
	fs.StringVar(&f.mapDir, "map-dir", "", "the demo Map's directory (default "+player.DemoMap+")")
	fs.StringVar(&f.provider, "provider", "", "the provider both models are served by, the host of the platform model's baseURL")
	fs.StringVar(&f.model, "model", "", "the judged model, as the provider names it")
	fs.StringVar(&f.judgeModel, "judge-model", os.Getenv("JUDGE_MODEL"),
		"the judge's model, as the provider names it (default $JUDGE_MODEL, else the provider's default judge in models.yaml)")
	fs.StringVar(&f.judgeURL, "judge-url", "", "the judge model's route on the gateway (its OpenAI-compatible base)")
	fs.DurationVar(&f.timeout, "timeout", 2*time.Minute, "one call's timeout")
	fs.StringVar(&f.archive, "archive", os.Getenv("BENCH_ARCHIVE_DIR"), "the private archive, outside the working tree (default $BENCH_ARCHIVE_DIR)")
	fs.StringVar(&f.records, "records", "test/bench", "the directory of the calibration and inconclusive-check records")
	fs.BoolVar(&f.uncalibrated, "uncalibrated", false, "judge without a passing calibration record: for a calibration only")
	fs.StringVar(&f.traceID, "trace-id", "", "the run's trace, to write the evaluation events")
	fs.StringVar(&f.spanID, "span-id", "", "the evaluated invoke_agent span")
	fs.StringVar(&f.events, "events", "", "write the evaluation events there, OTLP/JSON logs (with -trace-id and -span-id)")
	fs.BoolVar(&f.content, "capture-content", false, "the run captured content: the events carry the quotes")
	fs.StringVar(&f.format, "format", "json", "json (one line) or text (the verdict lines)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rep, err := judgePass(ctx, &f, now)
	if err != nil {
		return err
	}
	if f.format == formatText {
		_, err = io.WriteString(out, judge.Text(rep))
		return err
	}
	return json.NewEncoder(out).Encode(rep)
}

// judgePass checks everything that can be refused before any call: the
// flags, the model pair, the calibration, the archive, the pass.
func judgePass(ctx context.Context, f *judgeFlags, now func() time.Time) (*judge.Report, error) {
	if f.format != formatJSON && f.format != formatText {
		return nil, fmt.Errorf("-format %s: json or text", f.format)
	}
	records := 0
	for _, r := range []string{f.investigation, f.maintenance, f.review} {
		if r != "" {
			records++
		}
	}
	if records != 1 {
		return nil, errors.New("judge: one of -investigation, -maintenance and -review")
	}
	if f.provider == "" || f.model == "" || f.judgeURL == "" {
		return nil, errors.New("judge: -provider, -model and -judge-url are required")
	}
	if (f.events != "") != (f.traceID != "" && f.spanID != "") {
		return nil, errors.New("judge: -events goes with -trace-id and -span-id")
	}
	in, captured, role, err := readPass(f)
	if err != nil {
		return nil, err
	}
	g, err := judge.LoadGrid(role)
	if err != nil {
		return nil, err
	}
	in.Grid = g
	models, jm, err := pickJudge(f)
	if err != nil {
		return nil, err
	}
	mode := judge.WithoutResults
	if in.WithResults {
		mode = judge.WithResults
	}
	record, err := judge.Calibrated(f.records, g, f.judgeModel, mode)
	if err != nil {
		return nil, err
	}
	if record == "" && !f.uncalibrated {
		return nil, fmt.Errorf("no passing calibration record in %s covers %s, the judge %s, its prompt and the mode %s: refused (spec 15 §7; -uncalibrated for a calibration only)",
			f.records, g.Ref(), f.judgeModel, mode)
	}
	root, err := judge.Root(".")
	if err != nil {
		return nil, err
	}
	archive, err := judge.OpenArchive(f.archive, root, now())
	if err != nil {
		return nil, err
	}
	s, det, err := scoreForJudge(f, &in, captured)
	if err != nil {
		return nil, err
	}
	gate := false
	if in.Gaps != nil {
		if gate, err = judge.GateOpen(f.records, in.Gaps.SourcesVersion); err != nil {
			return nil, err
		}
	}
	run := &judge.Run{Grid: g, Scenario: s, JudgedModel: f.model, Mode: mode, Calibration: record, GateOpen: gate, Now: now, Archive: archive,
		Client: &judge.Client{URL: f.judgeURL, HTTP: &http.Client{Timeout: f.timeout}, Provider: f.provider, Judge: jm, Models: models}}
	rep, entry, err := run.Pass(ctx, in, captured, det)
	if err != nil {
		return nil, err
	}
	if f.events != "" && entry.Verdict != nil {
		doc, err := judge.Events(f.traceID, f.spanID, g, entry.Verdict, f.content, now())
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(f.events, doc, 0o600); err != nil {
			return nil, fmt.Errorf("write the events: %w", err)
		}
	}
	return rep, nil
}

// pickJudge names the judge model, the provider's default judge unless
// -judge-model or JUDGE_MODEL names another, and checks it against the
// judged model before any call (spec 15 §6.1).
func pickJudge(f *judgeFlags) (*judge.Models, *judge.Model, error) {
	models, err := judge.LoadModels()
	if err != nil {
		return nil, nil, err
	}
	if f.judgeModel == "" {
		if f.judgeModel, err = models.DefaultJudge(f.provider); err != nil {
			return nil, nil, err
		}
	}
	jm, err := models.Pair(f.provider, f.model, f.judgeModel)
	if err != nil {
		return nil, nil, err
	}
	return models, jm, nil
}

// readPass reads the role's answer, its blind spots and confidence, the
// tool calls, the results and the gaps; role names the grid.
func readPass(f *judgeFlags) (in judge.Input, captured []string, role string, err error) {
	switch {
	case f.investigation != "":
		var inv v1alpha1.TakeCareInvestigation
		if err := readJSON(f.investigation, &inv); err != nil {
			return in, nil, "", err
		}
		if inv.Status.Phase != v1alpha1.RunCompleted || inv.Status.Diagnosis == "" {
			return in, nil, "", errors.New("the investigation is not Completed with a diagnosis: a pass not played is never judged")
		}
		in.Answer, in.Confidence, role = inv.Status.Diagnosis, string(inv.Status.Confidence), "doc"
	case f.maintenance != "":
		var mt v1alpha1.TakeCareMaintenance
		if err := readJSON(f.maintenance, &mt); err != nil {
			return in, nil, "", err
		}
		if mt.Status.Phase != v1alpha1.RunCompleted {
			return in, nil, "", errors.New("the maintenance is not Completed: a pass not played is never judged")
		}
		in.Answer, role = player.MaintenanceText(&mt), "mecano"
	default:
		var rv v1alpha1.TakeCareReview
		if err := readJSON(f.review, &rv); err != nil {
			return in, nil, "", err
		}
		if rv.Status.Phase != v1alpha1.RunCompleted {
			return in, nil, "", errors.New("the review is not Completed: a pass not played is never judged")
		}
		in.Answer, role = player.ReviewText(&rv), "kine"
	}
	if f.role != "" {
		var r struct {
			Status struct {
				BlindSpots []v1alpha1.BlindSpot `json:"blindSpots"`
			} `json:"status"`
		}
		if err := readJSON(f.role, &r); err != nil {
			return in, nil, "", err
		}
		for _, b := range r.Status.BlindSpots {
			in.BlindSpots = append(in.BlindSpots, fmt.Sprintf("%s: %s", b.Entity, b.Reason))
		}
	}
	if f.tools != "" {
		if err := readJSON(f.tools, &in.Tools); err != nil {
			return in, nil, "", err
		}
	}
	if f.results != "" {
		if err := readJSON(f.results, &captured); err != nil {
			return in, nil, "", err
		}
		if !f.withoutResults {
			in.Results, in.WithResults = captured, true
		}
	}
	if f.gaps != "" {
		in.Gaps = &judge.Gaps{}
		if err := readJSON(f.gaps, in.Gaps); err != nil {
			return in, nil, "", err
		}
	}
	return in, captured, role, nil
}

// scoreForJudge runs the deterministic score the judge never lifts, on
// the same text the judge reads and every result the run captured, and
// gives the judge the scenario's facts without its matchers.
func scoreForJudge(f *judgeFlags, in *judge.Input, captured []string) (*player.Scenario, *player.Result, error) {
	s, err := player.Load(f.scenario)
	if err != nil {
		return nil, nil, err
	}
	raw, err := os.ReadFile(f.scenario)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", f.scenario, err)
	}
	if in.Scenario, err = judge.ScenarioFacts(raw); err != nil {
		return nil, nil, err
	}
	w, err := player.LoadWorld(s, f.mapDir)
	if err != nil {
		return nil, nil, err
	}
	if errs := player.Check(s, f.scenario, w, true); len(errs) > 0 {
		return nil, nil, fmt.Errorf("%s: %w", f.scenario, errors.Join(errs...))
	}
	p := player.Pass{Diagnosis: in.Answer, Tools: in.Tools, ToolsRead: f.tools != "", Results: captured, Content: f.results != ""}
	det, err := player.Score(s, w, p)
	if err != nil {
		return nil, nil, err
	}
	return s, det, nil
}
