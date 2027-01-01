// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Command player reads the scenario files of spec 14 for the demo and the
// benches: it checks them, says what a scenario needs, decides whether a
// pass can be played, and scores a pass. It prints ids, states and fixed
// phrases, never a diagnosis, but for words, which prints an agent's own
// (the demo's scenery only). A test tool, run from the repository's root,
// never released.
//
// Usage:
//
//	go run ./test/scenarios/player check [-reserved] [-map-dir DIR] [DIR]
//	go run ./test/scenarios/player info -scenario FILE
//	go run ./test/scenarios/player signal -scenario FILE -injected TIME -active FILE [-now TIME] [-grace 1m]
//	go run ./test/scenarios/player score -scenario FILE -investigation FILE [-tools FILE] [-results FILE] [-format json|text]
//	go run ./test/scenarios/player score -scenario FILE -maintenance FILE [-format json|text]
//	go run ./test/scenarios/player score -scenario FILE -peakreview FILE [-format json|text]
//	go run ./test/scenarios/player words -peakreview FILE
//	go run ./test/scenarios/player judge -scenario FILE -investigation FILE|-maintenance FILE|-review FILE \
//	    -provider HOST -model MODEL -judge-model MODEL -judge-url URL [-role FILE] [-tools FILE] [-results FILE]
//	    [-without-results] [-gaps FILE] [-archive DIR] [-uncalibrated] [-trace-id ID -span-id ID -events FILE] [-format json|text]
//
// words prints the lines score reads in a peak review that are the agent's
// words (summary, reading, reason): the Coach's bench keeps those of a pass
// that is not ok.
//
// judge is the Psy's bench-side judge (spec 15, ADR 0024): it scores the
// pass on its role's grid through the judge's gateway route, after the
// deterministic score it never lifts; see docs/how-to/player-judge.md.
//
// The investigation is a TakeCareInvestigation as kubectl get -o json
// prints it, the maintenance a TakeCareMaintenance (the Mécano's, spec 12
// §16): its findings, plan and blind spots are the pass's text, and the peak
// review a TakeCarePeakReview (the Coach's, spec 19 §13), read the same way; the tools file a JSON list of {name, arguments, class}; the
// results file, with content capture only, a JSON list of strings; the
// active file the alerts firing, as Alertmanager's /api/v2/alerts lists them.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/player"
)

// Output formats of score and judge.
const formatJSON, formatText = "json", "text"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "player:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("a command: check, info, signal, score, words or judge")
	}
	cmd, args := args[0], args[1:]
	if cmd == "judge" {
		return judgeCmd(context.Background(), args, out, time.Now)
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	switch cmd {
	case "check":
		mapDir := fs.String("map-dir", "", "the demo Map's directory (default "+player.DemoMap+")")
		reserved := fs.Bool("reserved", false, "a reserved set, played from SCENARIOS_DIR: reserved: true allowed")
		if err := fs.Parse(args); err != nil {
			return err
		}
		dir := fs.Arg(0)
		if dir == "" {
			dir = "test/scenarios"
		}
		n, err := player.CheckDir(dir, *mapDir, *reserved)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%d scenario(s) checked in %s\n", n, dir)
		return err
	case "info":
		file := fs.String("scenario", "", "the scenario file")
		if err := fs.Parse(args); err != nil {
			return err
		}
		s, err := player.Load(*file)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(info(s))
	case "signal":
		file := fs.String("scenario", "", "the scenario file")
		injected := fs.String("injected", "", "when the fault was injected (RFC 3339)")
		now := fs.String("now", "", "now (RFC 3339; default the clock)")
		active := fs.String("active", "", "the alerts firing on the ground, Alertmanager's API v2 JSON list")
		grace := fs.Duration("grace", time.Minute, "the alert's way from the rule to Alertmanager")
		if err := fs.Parse(args); err != nil {
			return err
		}
		s, err := player.Load(*file)
		if err != nil {
			return err
		}
		at, err := time.Parse(time.RFC3339, *injected)
		if err != nil {
			return fmt.Errorf("-injected: %w", err)
		}
		t := time.Now()
		if *now != "" {
			if t, err = time.Parse(time.RFC3339, *now); err != nil {
				return fmt.Errorf("-now: %w", err)
			}
		}
		var firing []player.Firing
		if err := readJSON(*active, &firing); err != nil {
			return err
		}
		st, err := player.Signal(s, at, t, firing, *grace)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(st)
	case "score":
		file := fs.String("scenario", "", "the scenario file")
		inv := fs.String("investigation", "", "the TakeCareInvestigation, as JSON")
		mt := fs.String("maintenance", "", "the TakeCareMaintenance, as JSON (instead of -investigation)")
		pr := fs.String("peakreview", "", "the TakeCarePeakReview, as JSON (instead of -investigation)")
		tools := fs.String("tools", "", "the trace's tool calls, a JSON list")
		results := fs.String("results", "", "the tool results, a JSON list of strings (content capture only)")
		mapDir := fs.String("map-dir", "", "the demo Map's directory (default "+player.DemoMap+")")
		format := fs.String("format", "json", "json (one line) or text (the verdict lines)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if *format != formatJSON && *format != formatText {
			return fmt.Errorf("-format %s: json or text", *format)
		}
		if len(slices.DeleteFunc([]string{*inv, *mt, *pr}, func(f string) bool { return f == "" })) != 1 {
			return errors.New("score: one of -investigation, -maintenance and -peakreview")
		}
		r, err := score(*file, *inv, *mt, *pr, *tools, *results, *mapDir)
		if err != nil {
			return err
		}
		if *format == formatText {
			_, err = io.WriteString(out, player.Text(r))
			return err
		}
		return json.NewEncoder(out).Encode(r)
	case "words":
		pr := fs.String("peakreview", "", "the TakeCarePeakReview, as JSON")
		if err := fs.Parse(args); err != nil {
			return err
		}
		var rv v1alpha1.TakeCarePeakReview
		if err := readJSON(*pr, &rv); err != nil {
			return err
		}
		_, err := io.WriteString(out, player.PeakReviewWords(&rv))
		return err
	}
	return fmt.Errorf("unknown command %s: check, info, signal, score, words or judge", cmd)
}

// Info is what a player needs to know before it plays a scenario.
type Info struct {
	Ref             string   `json:"ref"`
	ID              string   `json:"id"`
	Version         int      `json:"version"`
	Driver          string   `json:"driver"`
	Trigger         string   `json:"trigger"`
	Alerts          []string `json:"alerts"`
	Connectors      []string `json:"connectors"`
	Passes          int      `json:"passes"`
	Reserved        bool     `json:"reserved"`
	NeedsTrace      bool     `json:"needsTrace"`
	RequiresContent bool     `json:"requiresContent"`
}

func info(s *player.Scenario) Info {
	trace, content := s.Needs()
	return Info{Ref: s.Ref(), ID: s.ID, Version: s.Version, Driver: s.Fault.Injection.Driver, Trigger: s.Fault.Signals.Trigger, Alerts: s.Fault.Signals.Alerts,
		Connectors: s.Ground.Connectors, Passes: s.Passes, Reserved: s.Reserved, NeedsTrace: trace, RequiresContent: content}
}

func score(file, invFile, mtFile, prFile, toolsFile, resultsFile, mapDir string) (*player.Result, error) {
	s, err := player.Load(file)
	if err != nil {
		return nil, err
	}
	w, err := player.LoadWorld(s, mapDir)
	if err != nil {
		return nil, err
	}
	// A scenario is checked before it is played; reserved ones come from
	// a directory of their own, so they are allowed here.
	if errs := player.Check(s, file, w, true); len(errs) > 0 {
		return nil, fmt.Errorf("%s: %w", file, errors.Join(errs...))
	}
	var p player.Pass
	switch {
	case mtFile != "":
		var mt v1alpha1.TakeCareMaintenance
		if err := readJSON(mtFile, &mt); err != nil {
			return nil, err
		}
		p.Diagnosis = player.MaintenanceText(&mt)
	case prFile != "":
		var rv v1alpha1.TakeCarePeakReview
		if err := readJSON(prFile, &rv); err != nil {
			return nil, err
		}
		p.Diagnosis = player.PeakReviewText(&rv)
	default:
		var inv v1alpha1.TakeCareInvestigation
		if err := readJSON(invFile, &inv); err != nil {
			return nil, err
		}
		p.Diagnosis = inv.Status.Diagnosis
	}
	if toolsFile != "" {
		if err := readJSON(toolsFile, &p.Tools); err != nil {
			return nil, err
		}
		p.ToolsRead = true
	}
	if resultsFile != "" {
		if err := readJSON(resultsFile, &p.Results); err != nil {
			return nil, err
		}
		p.Content = true
	}
	return player.Score(s, w, p)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path) //nolint:gosec // a path the bench script gives
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}
