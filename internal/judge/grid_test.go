// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"strings"
	"testing"
)

// The grids of the 1.0 gate load, with their floor and the criterion
// that must be 2 (spec 15 §4, §8).
func TestGridsOfTheGate(t *testing.T) {
	for role, want := range map[string]struct {
		criteria, max, floor int
		mustBeTwo            string
	}{
		"doc":    {6, 12, 8, "cause"},
		"kine":   {5, 10, 7, "recurrences"},
		"mecano": {5, 10, 7, "findings"},
	} {
		t.Run(role, func(t *testing.T) {
			g, err := LoadGrid(role)
			if err != nil {
				t.Fatal(err)
			}
			if len(g.Criteria) != want.criteria || g.Max() != want.max || g.Floor != want.floor || g.MustBeTwo != want.mustBeTwo || g.Ref() != role+"@1" {
				t.Errorf("%s: %d criteria, max %d, floor %d, mustBeTwo %s", g.Ref(), len(g.Criteria), g.Max(), g.Floor, g.MustBeTwo)
			}
		})
	}
	if _, err := LoadGrid("intendant"); err == nil {
		t.Error("the Intendant has no grid for 1.0 (spec 15 §4)")
	}
	if _, err := LoadGrid("../doc"); err == nil {
		t.Error("a path is not a role")
	}
}

func TestGridRefused(t *testing.T) {
	const head = "apiVersion: takecare.agaetis.fr/grid/v1alpha1\nkind: Grid\nrole: x\nversion: 1\nanswer: a\n"
	const crit = "criteria:\n  - id: cause\n    name: Cause\n    scores: {\"0\": a, \"1\": b, \"2\": c}\n"
	for name, tc := range map[string]struct{ doc, want string }{
		"valid":              {head + "floor: 2\nmustBeTwo: cause\n" + crit, ""},
		"floor past the max": {head + "floor: 3\nmustBeTwo: cause\n" + crit, "floor 3"},
		"unknown mustBeTwo":  {head + "floor: 1\nmustBeTwo: limits\n" + crit, "mustBeTwo"},
		"a score missing": {head + "floor: 1\nmustBeTwo: cause\ncriteria:\n  - id: cause\n    name: Cause\n    scores: {\"0\": a, \"2\": c}\n",
			"what score 1 means"},
		"a score too many": {head + "floor: 1\nmustBeTwo: cause\ncriteria:\n  - id: cause\n    name: Cause\n    scores: {\"0\": a, \"1\": b, \"2\": c, \"3\": d}\n",
			"scores 0, 1 and 2 only"},
		"twice the same id": {head + "floor: 1\nmustBeTwo: cause\n" + crit + "  - id: cause\n    name: Cause\n    scores: {\"0\": a, \"1\": b, \"2\": c}\n",
			"a unique id"},
		"an unknown field": {head + "floor: 1\nmustBeTwo: cause\nweights: [1]\n" + crit, "unknown field"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseGrid([]byte(tc.doc))
			if tc.want == "" && err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
}

// The judge is never the judged model nor of its family, and a model
// missing from models.yaml is refused, never guessed (spec 15 §6.1).
func TestPair(t *testing.T) {
	m := &Models{Models: []Model{
		{Provider: "p", Model: flash, Family: gemini},
		{Provider: "p", Model: pro, Family: gemini, Judge: &Call{Pricing: Pricing{InputPerMTok: "1", OutputPerMTok: "2", Currency: usd}}},
		{Provider: "p", Model: sonnet, Family: claude, Judge: &Call{Pricing: Pricing{InputPerMTok: "2", OutputPerMTok: "10", Currency: usd}}},
		{Provider: "p", Model: "o/terra", Family: "gpt"},
		{Provider: "p", Model: "m/large", Family: "mistral", Judge: &Call{Pricing: Pricing{InputPerMTok: "x", OutputPerMTok: "1", Currency: usd}}},
	}}
	for name, tc := range map[string]struct {
		provider, judged, judge, want string
	}{
		"another family":          {"p", flash, sonnet, ""},
		"the judged model":        {"p", sonnet, sonnet, "is the judged model"},
		"the same family":         {"p", flash, pro, "of the judged model's family"},
		"judged model not listed": {"p", "g/nano", sonnet, "the judged model p/g/nano is not in"},
		"judge model not listed":  {"p", flash, "a/haiku", "the judge model p/a/haiku is not in"},
		"another provider":        {"q", flash, sonnet, "is not in"},
		"no judge entry":          {"p", flash, "o/terra", "no judge entry"},
		"a pricing not a number":  {"p", flash, "m/large", "pricing"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := m.Pair(tc.provider, tc.judged, tc.judge)
			if tc.want == "" && err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
}

// The shipped list holds the demo's model and a judge of another family.
func TestShippedModels(t *testing.T) {
	m, err := LoadModels()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Pair("openrouter.ai", "google/gemini-3.7-flash", shippedJudge); err != nil {
		t.Error(err)
	}
	if d, err := m.DefaultJudge("openrouter.ai"); err != nil || d != shippedJudge {
		t.Errorf("default judge %q, %v", d, err)
	}
}

// The default judge is the one judge entry marked default for the
// provider; none or several is refused, never picked.
func TestDefaultJudge(t *testing.T) {
	judge := func(def bool) *Call {
		return &Call{Default: def, Pricing: Pricing{InputPerMTok: "1", OutputPerMTok: "2", Currency: usd}}
	}
	m := &Models{Models: []Model{
		{Provider: "p", Model: flash, Family: gemini},
		{Provider: "p", Model: pro, Family: gemini, Judge: judge(false)},
		{Provider: "p", Model: sonnet, Family: claude, Judge: judge(true)},
		{Provider: "q", Model: sonnet, Family: claude, Judge: judge(false)},
		{Provider: "r", Model: sonnet, Family: claude, Judge: judge(true)},
		{Provider: "r", Model: pro, Family: gemini, Judge: judge(true)},
	}}
	for provider, want := range map[string]string{"p": sonnet, "q": "no default judge", "r": "several default judges", "s": "no default judge"} {
		t.Run(provider, func(t *testing.T) {
			got, err := m.DefaultJudge(provider)
			if want == sonnet {
				if err != nil || got != sonnet {
					t.Errorf("default %q, %v", got, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("default %q, error %v, want %q", got, err, want)
			}
		})
	}
	// Another judge than the default is named and checked the same way.
	if _, err := m.Pair("p", sonnet, pro); err != nil {
		t.Errorf("an override of another family refused: %v", err)
	}
	if _, err := m.Pair("p", flash, pro); err == nil || !strings.Contains(err.Error(), "of the judged model's family") {
		t.Errorf("an override of the judged model's family: %v", err)
	}
}
