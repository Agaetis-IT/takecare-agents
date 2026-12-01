// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package player

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/test/scenarios"
)

// Builtin reads the scenario id from the files the binary embeds, at its
// version, and the world it is scored in: the demo corpus's records, not
// the Map's entries, which live in the chart's files and are not in the
// binary. A scenario whose score reads the Map (an entity matcher, a
// blind spot) is refused rather than scored differently from make
// demo-verdict.
func Builtin(id string) (*Scenario, *World, error) {
	return builtin(scenarios.Files, id)
}

// builtin is Builtin on the scenario files of fsys.
func builtin(fsys fs.FS, id string) (*Scenario, *World, error) {
	file := id + ".yaml"
	raw, err := fs.ReadFile(fsys, file)
	if errors.Is(err, fs.ErrNotExist) || !fs.ValidPath(file) || path.Base(file) != file {
		return nil, nil, fmt.Errorf("no scenario %q in this binary: %s", id, strings.Join(BuiltinIDs(), ", "))
	}
	if err != nil {
		return nil, nil, err
	}
	s, err := parse(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	if errs := Check(s, file, nil, false); len(errs) > 0 {
		return nil, nil, fmt.Errorf("%s: %w", file, errors.Join(errs...))
	}
	if s.readsMap() {
		return nil, nil, fmt.Errorf("the scenario %s is scored on the Map's entries, which this binary does not carry: score it with make demo-verdict", s.Ref())
	}
	w := &World{}
	if err := w.addCorpus(s); err != nil {
		return nil, nil, err
	}
	return s, w, nil
}

// BuiltinIDs are the ids of the embedded scenarios, sorted.
func BuiltinIDs() []string {
	files, _ := fs.Glob(scenarios.Files, "*.yaml")
	ids := make([]string, 0, len(files))
	for _, f := range files {
		ids = append(ids, strings.TrimSuffix(f, ".yaml"))
	}
	slices.Sort(ids)
	return ids
}

// readsMap says scoring the scenario reads the Map's entries: an entity
// matcher or a blind spot is matched by an entry's sources too.
func (s *Scenario) readsMap() bool {
	found := len(s.BlindSpots) > 0
	s.eachMatcher(func(_ string, m *Matcher) {
		m.walk(func(m *Matcher) { found = found || m.Entity != "" })
	})
	return found
}
