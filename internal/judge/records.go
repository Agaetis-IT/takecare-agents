// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// Input modes (spec 15 §6.2, §7): the judge read the tool results, or
// judged without them.
const (
	WithResults    = "with-results"
	WithoutResults = "without-results"
)

// Verdict of a record that passed its bar.
const recordPass = "pass"

// calibration is the part of a calibration record (spec 15 §7,
// test/bench/calibration-<role>-<date>.json, written by lot P3's player
// calibrate) that says what it covers.
type calibration struct {
	Grid       string   `json:"grid"`
	JudgeModel string   `json:"judgeModel"`
	PromptHash string   `json:"promptHash"`
	Modes      []string `json:"modes"`
	Verdict    string   `json:"verdict"`
}

// Calibrated returns the passing calibration record of dir that covers the
// grid's version, the judge model, the prompt and the input mode; "" when
// none does (spec 15 §7). The newest wins when several do.
func Calibrated(dir string, g *Grid, judgeModel, mode string) (string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "calibration-"+g.Role+"-*.json"))
	if err != nil {
		return "", fmt.Errorf("list the calibration records: %w", err)
	}
	slices.Sort(files)
	slices.Reverse(files)
	for _, f := range files {
		var c calibration
		if err := readRecord(f, &c); err != nil {
			return "", err
		}
		if c.Verdict == recordPass && c.Grid == g.Ref() && c.JudgeModel == judgeModel && c.PromptHash == PromptHash() && slices.Contains(c.Modes, mode) {
			return filepath.Base(f), nil
		}
	}
	return "", nil
}

// inconclusiveCheck is the part of a check of the inconclusive rule
// (spec 15 §7.1, test/bench/inconclusive-check-<date>.json) the gate reads.
type inconclusiveCheck struct {
	SourcesVersion int    `json:"sourcesVersion"`
	Verdict        string `json:"verdict"`
}

// GateOpen says a passing check of the inconclusive rule covers the
// rule's version (spec 14 §8.4, spec 15 §7.1): until then an inconclusive
// pass counts as wrong and is judged as one.
func GateOpen(dir string, sourcesVersion int) (bool, error) {
	files, err := filepath.Glob(filepath.Join(dir, "inconclusive-check-*.json"))
	if err != nil {
		return false, fmt.Errorf("list the inconclusive checks: %w", err)
	}
	for _, f := range files {
		var c inconclusiveCheck
		if err := readRecord(f, &c); err != nil {
			return false, err
		}
		if c.Verdict == recordPass && c.SourcesVersion == sourcesVersion {
			return true, nil
		}
	}
	return false, nil
}

func readRecord(path string, v any) error {
	raw, err := os.ReadFile(path) //nolint:gosec // a record of the repository's test/bench
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}
