// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/player"
)

// Retention is how long an archive entry is kept (spec 15 §7.2).
const Retention = 90 * 24 * time.Hour

// Archive is the private archive of the passes (spec 15 §7.2): the
// answers the reports never hold, for calibration. Outside the
// repository's working tree, never committed nor uploaded.
type Archive struct {
	dir string
}

// Entry is one pass as calibration reads it again.
type Entry struct {
	Key         string            `json:"key"`
	At          time.Time         `json:"at"`
	Scenario    string            `json:"scenario"`
	Grid        string            `json:"grid"`
	JudgedModel string            `json:"judgedModel"`
	JudgeModel  string            `json:"judgeModel"`
	PromptHash  string            `json:"promptHash"`
	InputMode   string            `json:"inputMode"`
	Answer      string            `json:"answer"`
	Tools       []player.ToolCall `json:"tools"`
	// Results are kept whenever the run captured them, even when this
	// judgement withheld them: calibration judges both modes from one entry.
	Results       []string       `json:"results,omitempty"`
	BlindSpots    []string       `json:"blindSpots"`
	Confidence    string         `json:"confidence"`
	Gaps          *Gaps          `json:"gaps,omitempty"`
	Deterministic *player.Result `json:"deterministic"`
	Verdict       *Verdict       `json:"verdict,omitempty"`
	Refusals      []string       `json:"refusals,omitempty"`
	Rule          *Rule          `json:"rule,omitempty"`
}

// OpenArchive checks the archive's directory, creates it private when it
// is missing, and deletes the entries older than the retention. It
// refuses no directory and one inside the working tree at root.
func OpenArchive(dir, root string, now time.Time) (*Archive, error) {
	if dir == "" {
		return nil, errors.New("BENCH_ARCHIVE_DIR is not set: the judge writes every pass to a private archive outside the repository (spec 15 §7.2)")
	}
	tree, err := resolve(root)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("the archive: %w", err)
	}
	// Checked before it is created, and again once links are resolved.
	if inside(tree, abs) {
		return nil, fmt.Errorf("the archive %s is inside the working tree %s: refused, nothing in it may be committed", dir, root)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("the archive: %w", err)
	}
	path, err := resolve(abs)
	if err != nil {
		return nil, err
	}
	if inside(tree, path) {
		return nil, fmt.Errorf("the archive %s is inside the working tree %s: refused, nothing in it may be committed", dir, root)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("the archive: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, fmt.Errorf("the archive: %w", err)
		}
		if now.Sub(info.ModTime()) > Retention {
			if err := os.Remove(filepath.Join(path, e.Name())); err != nil {
				return nil, fmt.Errorf("the archive's retention: %w", err)
			}
		}
	}
	return &Archive{dir: path}, nil
}

func inside(tree, p string) bool {
	rel, err := filepath.Rel(tree, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func resolve(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", p, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", p, err)
	}
	return resolved, nil
}

// Write stores one entry, readable by its owner only, and returns its
// key: what reports and calibration records name the pass by.
func (a *Archive) Write(e *Entry) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("the archive's key: %w", err)
	}
	e.Key = e.At.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b[:])
	raw, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode the archive entry: %w", err)
	}
	if err := os.WriteFile(filepath.Join(a.dir, e.Key+".json"), raw, 0o600); err != nil {
		return "", fmt.Errorf("write the archive entry: %w", err)
	}
	return e.Key, nil
}

// Root is the working tree that holds dir: the nearest parent with a .git
// entry (a directory, or a worktree's file).
func Root(dir string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("the working tree: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", errors.New("the player runs from the repository's working tree")
		}
		d = parent
	}
}
