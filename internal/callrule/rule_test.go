// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package callrule

import (
	"slices"
	"strings"
	"testing"
)

func catalogue() Catalogue {
	return Catalogue{
		Tool: "ask", Query: "q", Values: map[string]string{"n": "[1-9]"}, Holes: map[string]string{"<w>": "[1-9]m"},
		Scoped: []string{`a{namespace="<ns>", x!=""}[<w>] / b{namespace="<ns>"}`}, ClusterWide: []string{`c{x="y"}`},
	}
}

func TestRuleAdmits(t *testing.T) {
	r, err := catalogue().Rule([]string{"shop", "pay", "shop"})
	if err != nil {
		t.Fatal(err)
	}
	args := func(q any) map[string]any { return map[string]any{"q": q, "n": "2"} }
	const good = `a{namespace="shop", x!=""}[5m] / b{namespace="pay"}`
	for q, want := range map[string]bool{
		good: true, `c{x="y"}`: true,
		strings.Replace(good, "shop", "web", 1): false, strings.Replace(good, "pay", "web", 1): false,
		strings.Replace(good, "5m", "0m", 1): false, good + " ": false, `c{x="yy"}`: false,
		// Everything in a shape but its holes is literal.
		strings.Replace(good, "/", "|", 1): false, `c{xx"y"}`: false,
	} {
		if got := r.Admits("ask", args(q)); got != want {
			t.Errorf("Admits(%s) = %t", q, got)
		}
	}
	if r.Admits("other", args(good)) || (*Rule)(nil).Admits("ask", args(good)) || r.Admits("ask", args(1)) || r.Admits("ask", nil) {
		t.Error("another tool, no rule, a number or no argument is admitted")
	}
	other, err := catalogue().Rule([]string{"pay", "shop"})
	if err != nil || other.CEL() != r.CEL() {
		t.Errorf("the order of the scope changes the rule: %v", err)
	}
}

func TestCanaries(t *testing.T) {
	r, err := catalogue().Rule([]string{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	from := map[string]any{"q": `c{x="y"}`, "n": "2"}
	calls, err := r.Canaries(from)
	if err != nil || len(calls) != 2 || calls[0]["q"] != "up" || calls[0]["n"] != "2" || len(calls[0]) != 2 ||
		calls[1]["q"] != from["q"] || calls[1][CanaryKey] == nil || len(calls[1]) != 3 || len(from) != 2 {
		t.Errorf("Canaries = %v, %v", calls, err)
	}
	if slices.ContainsFunc(calls, func(c map[string]any) bool { return r.Admits("ask", c) }) {
		t.Error("a canary is admitted")
	}
	if _, err := r.Canaries(map[string]any{"q": "up", "n": "2"}); err == nil {
		t.Error("canaries made from a refused call: a refusal would prove nothing")
	}
	if _, err := (*Rule)(nil).Canaries(from); err == nil {
		t.Error("canaries of no rule")
	}
}

// A catalogue or a scope that would make a rule wider than it says makes
// none.
func TestRuleRefused(t *testing.T) {
	with := func(change func(*Catalogue)) Catalogue { c := catalogue(); change(&c); return c }
	long := make([]string, MaxNamespaces+1)
	for i := range long {
		long[i] = "n" + strings.Repeat("a", i)[:min(i, 60)] + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	for name, tc := range map[string]struct {
		c     Catalogue
		scope []string
	}{
		"no namespace":                      {catalogue(), nil},
		"too many":                          {catalogue(), long},
		"a pattern for a namespace":         {catalogue(), []string{".*"}},
		"an alternation":                    {catalogue(), []string{"a|b"}},
		"an empty name":                     {catalogue(), []string{""}},
		"a selector without a namespace":    {with(func(c *Catalogue) { c.Scoped[0] += ` or c{x="y"}` }), []string{"shop"}},
		"a namespace that is not the first": {with(func(c *Catalogue) { c.Scoped[0] = `a{x="y", namespace="<ns>"}` }), []string{"shop"}},
		"a scoped shape with no selector":   {with(func(c *Catalogue) { c.Scoped = append(c.Scoped, "up") }), []string{"shop"}},
		"a namespace cluster-wide":          {with(func(c *Catalogue) { c.ClusterWide[0] = `c{namespace="<ns>"}` }), []string{"shop"}},
		"no shape":                          {with(func(c *Catalogue) { c.Scoped = nil }), []string{"shop"}},
		"a quote that ends the CEL string":  {with(func(c *Catalogue) { c.ClusterWide[0] = `c{x='y'}` }), []string{"shop"}},
		"a pattern that does not compile":   {with(func(c *Catalogue) { c.Values["n"] = "(" }), []string{"shop"}},
		"a rule past the gateway's bound":   {with(func(c *Catalogue) { c.ClusterWide[0] = strings.Repeat("x", 17000) }), []string{"shop"}},
	} {
		if r, err := tc.c.Rule(tc.scope); err == nil {
			t.Errorf("%s: %.200s", name, r.CEL())
		}
	}
}
