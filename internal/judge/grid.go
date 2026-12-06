// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package judge is the Psy's bench-side judge (spec 15, ADR 0024): it
// scores one pass of a role on the role's grid through a model reached by
// the gateway, checks every quote against the answer, and applies the
// deterministic floor and the pass rule, which the judge never lifts. The
// scenario player's judge command runs it. Reports hold scores and ids;
// answers and quotes go to the private archive only.
package judge

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/test/scenarios/grids"
)

// Grid is one role's grid (spec 15 §4).
type Grid struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Role       string `json:"role"`
	Version    int    `json:"version"`
	// Answer says what the judged answer is, for the prompt.
	Answer string `json:"answer"`
	// Floor is the grid total a right pass reaches (spec 15 §8).
	Floor int `json:"floor"`
	// MustBeTwo is the criterion a right pass scores 2 on (spec 15 §8).
	MustBeTwo string      `json:"mustBeTwo"`
	Criteria  []Criterion `json:"criteria"`
	// Readings are how the grid reads particular cases (gaps, a false
	// alarm, a level below Practitioner).
	Readings []string `json:"readings,omitempty"`
}

// Criterion is scored 0, 1 or 2; Scores says what each score means.
type Criterion struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Scores map[string]string `json:"scores"`
}

// Ref names the grid in reports and events: <role>@<version>.
func (g *Grid) Ref() string { return fmt.Sprintf("%s@%d", g.Role, g.Version) }

// Max is the grid's highest total.
func (g *Grid) Max() int { return 2 * len(g.Criteria) }

const gridAPIVersion = "takecare.agaetis.fr/grid/v1alpha1"

var idRE = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// LoadGrid reads the embedded grid of a role (doc, kine, mecano).
func LoadGrid(role string) (*Grid, error) {
	if !idRE.MatchString(role) {
		return nil, fmt.Errorf("grid %q: a role name", role)
	}
	raw, err := fs.ReadFile(grids.Files, role+".yaml")
	if err != nil {
		return nil, fmt.Errorf("no grid for the role %s", role)
	}
	return parseGrid(raw)
}

func parseGrid(raw []byte) (*Grid, error) {
	var g Grid
	if err := yaml.Unmarshal(raw, &g, yaml.DisallowUnknownFields); err != nil {
		return nil, fmt.Errorf("grid: %w", err)
	}
	var errs []error
	if g.APIVersion != gridAPIVersion || g.Kind != "Grid" {
		errs = append(errs, fmt.Errorf("apiVersion %s and kind Grid", gridAPIVersion))
	}
	if !idRE.MatchString(g.Role) || g.Version < 1 || g.Answer == "" {
		errs = append(errs, errors.New("role, version (from 1) and answer are required"))
	}
	seen := map[string]bool{}
	for _, c := range g.Criteria {
		if !idRE.MatchString(c.ID) || seen[c.ID] || c.Name == "" {
			errs = append(errs, fmt.Errorf("criterion %q: a unique id and a name", c.ID))
		}
		seen[c.ID] = true
		for s := range 3 {
			if c.Scores[strconv.Itoa(s)] == "" {
				errs = append(errs, fmt.Errorf("criterion %s: what score %d means", c.ID, s))
			}
		}
		if len(c.Scores) != 3 {
			errs = append(errs, fmt.Errorf("criterion %s: scores 0, 1 and 2 only", c.ID))
		}
	}
	if len(g.Criteria) == 0 || g.Floor < 1 || g.Floor > g.Max() {
		errs = append(errs, fmt.Errorf("floor %d: between 1 and the grid's total, %d", g.Floor, g.Max()))
	}
	if !seen[g.MustBeTwo] {
		errs = append(errs, fmt.Errorf("mustBeTwo %q: one of the criteria", g.MustBeTwo))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("grid %s: %w", g.Ref(), err)
	}
	return &g, nil
}

// Models is models.yaml: every model a bench may judge or judge with,
// and its family (spec 15 §6.1).
type Models struct {
	APIVersion string  `json:"apiVersion"`
	Kind       string  `json:"kind"`
	Models     []Model `json:"models"`
}

// Model is one model, as the gateway resolves it: its provider (the host
// of the platform model's baseURL) and its name.
type Model struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Family   string `json:"family"`
	Judge    *Call  `json:"judge,omitempty"`
}

// Call is how the player calls a judge model.
type Call struct {
	// Default marks the provider's default judge, used when no judge
	// model is named: one per provider at most.
	Default bool `json:"default,omitempty"`
	// Temperature is sent when set: the lowest the provider takes.
	Temperature *float64 `json:"temperature,omitempty"`
	Pricing     Pricing  `json:"pricing"`
}

// Pricing is per million tokens, decimal strings as the platform's.
type Pricing struct {
	InputPerMTok  string `json:"inputPerMTok"`
	OutputPerMTok string `json:"outputPerMTok"`
	Currency      string `json:"currency"`
}

// LoadModels reads the embedded models.yaml.
func LoadModels() (*Models, error) {
	raw, err := fs.ReadFile(grids.Files, "models.yaml")
	if err != nil {
		return nil, fmt.Errorf("models.yaml: %w", err)
	}
	var m Models
	if err := yaml.Unmarshal(raw, &m, yaml.DisallowUnknownFields); err != nil {
		return nil, fmt.Errorf("models.yaml: %w", err)
	}
	if m.APIVersion != gridAPIVersion || m.Kind != "Models" {
		return nil, fmt.Errorf("models.yaml: apiVersion %s and kind Models", gridAPIVersion)
	}
	return &m, nil
}

func (m *Models) find(provider, model string) *Model {
	for i := range m.Models {
		if m.Models[i].Provider == provider && m.Models[i].Model == model {
			return &m.Models[i]
		}
	}
	return nil
}

// Pair checks the judge against the judged model before any call (spec
// 15 §6.1): both listed, the same provider, never the same model nor the
// same family, and a judge entry for the judge. It returns the judge's.
func (m *Models) Pair(provider, judged, judge string) (*Model, error) {
	a, b := m.find(provider, judged), m.find(provider, judge)
	switch {
	case a == nil:
		return nil, fmt.Errorf("the judged model %s/%s is not in test/scenarios/grids/models.yaml: its family is declared, never guessed", provider, judged)
	case b == nil:
		return nil, fmt.Errorf("the judge model %s/%s is not in test/scenarios/grids/models.yaml: its family is declared, never guessed", provider, judge)
	case judged == judge:
		return nil, fmt.Errorf("the judge model is the judged model, %s: refused", judge)
	case a.Family == b.Family:
		return nil, fmt.Errorf("the judge model %s is of the judged model's family, %s: refused", judge, a.Family)
	case b.Judge == nil:
		return nil, fmt.Errorf("the model %s has no judge entry in models.yaml (its pricing)", judge)
	}
	p := b.Judge.Pricing
	for _, v := range []string{p.InputPerMTok, p.OutputPerMTok} {
		if f, err := strconv.ParseFloat(v, 64); err != nil || f < 0 || p.Currency == "" {
			return nil, fmt.Errorf("the judge model %s: its pricing in models.yaml is not a price per million tokens with a currency", judge)
		}
	}
	return b, nil
}

// DefaultJudge is the provider's judge model when none is named: the one
// judge entry marked default. Another judge is named with -judge-model
// or JUDGE_MODEL, and Pair checks it the same way.
func (m *Models) DefaultJudge(provider string) (string, error) {
	var found []string
	for _, e := range m.Models {
		if e.Provider == provider && e.Judge != nil && e.Judge.Default {
			found = append(found, e.Model)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no default judge for the provider %s in test/scenarios/grids/models.yaml: name one with -judge-model", provider)
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("models.yaml: several default judges for the provider %s: %s", provider, strings.Join(found, ", "))
	}
}

// family is the family of a model the provider answered with, "" when
// the list does not hold it.
func (m *Models) family(provider, model string) string {
	if e := m.find(provider, model); e != nil {
		return e.Family
	}
	return ""
}
