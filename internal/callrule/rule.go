// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package callrule

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Catalog is what a role's collector may call on its metrics route: one
// tool, a closed set of string arguments, and queries of fixed shapes.
type Catalog struct {
	Tool string
	// Query is the argument that holds the query.
	Query string
	// Values are the other arguments, each with the pattern of its whole
	// value. A call holds every one of them, and nothing else.
	Values map[string]string
	// Holes are what varies in a shape besides Namespace, each with its
	// pattern.
	Holes map[string]string
	// Scoped are the shapes that read namespaces of the scope: each of
	// their selectors starts with the matcher of one.
	Scoped []string
	// ClusterWide are the shapes that read no namespace of their own.
	ClusterWide []string
}

// Namespace is the hole of a shape that a namespace of the scope fills.
const Namespace = "<ns>"

// scopeMatcher starts every selector of a scoped shape.
const scopeMatcher = `{namespace="` + Namespace + `"`

// MaxNamespaces is the most a scope holds (spec 19 §3.1).
const MaxNamespaces = 64

// Rule is a catalog on a scope: the gateway's CEL expression, and the
// same check in the operator's client. Only Catalog.Rule makes one.
type Rule struct {
	tool, query string
	// patterns are the arguments' other than the query.
	patterns map[string]*regexp.Regexp
	// A query is a scoped shape whose every selector is in the scope, or a
	// cluster-wide shape.
	shapes, scope, clusterWide *regexp.Regexp
	cel                        string
}

// sessionMethods are the MCP methods of a session that call nothing: what
// the operator's client sends beside its tools/call. The gateway's tool
// list never sees most of them.
var sessionMethods = []string{"initialize", "notifications/initialized", "notifications/cancelled", "ping", "tools/list"} //nolint:misspell // the protocol's own spelling

// Rule compiles the catalog on the namespaces, whatever their order.
//
// The namespaces are written once, not in each place a shape names one: 64
// names of 63 characters in each would pass the bound the gateway's CRD
// sets on an expression (routes.MaxExpressionLength). So a scoped query
// matches two patterns: the shapes, where any label stands for a
// namespace, and the scope, where every selector names one of its
// namespaces. Together they admit what the shapes would with the scope
// written in every place, and nothing more.
func (c Catalog) Rule(namespaces []string) (*Rule, error) {
	namespaces = slices.Compact(slices.Sorted(slices.Values(namespaces)))
	if len(namespaces) == 0 || len(namespaces) > MaxNamespaces {
		return nil, fmt.Errorf("a scope of %d namespaces: want 1 to %d", len(namespaces), MaxNamespaces)
	}
	for _, ns := range namespaces {
		if len(validation.IsDNS1123Label(ns)) > 0 {
			return nil, fmt.Errorf("%q is not a namespace's name", ns)
		}
	}
	if len(c.Scoped) == 0 || len(c.ClusterWide) == 0 {
		return nil, errors.New("a catalog without a shape of each sort")
	}
	for _, s := range c.Scoped {
		if n := strings.Count(s, "{"); n == 0 || n != strings.Count(s, scopeMatcher) {
			return nil, fmt.Errorf("a selector that names no namespace first in %q", s)
		}
	}
	if i := slices.IndexFunc(c.ClusterWide, func(s string) bool { return strings.Contains(s, Namespace) }); i >= 0 {
		return nil, fmt.Errorf("a namespace in the cluster-wide %q", c.ClusterWide[i])
	}

	r := &Rule{tool: c.Tool, query: c.Query, patterns: map[string]*regexp.Regexp{}}
	names := strings.Join(namespaces, "|")
	var errs []error
	compile := func(pattern string) *regexp.Regexp {
		// Raw CEL strings hold the patterns: a quote would end one.
		if strings.ContainsAny(pattern, "'\n") {
			errs = append(errs, fmt.Errorf("a quote or a line break in %q", pattern))
		}
		re, err := regexp.Compile("^(" + pattern + ")$")
		errs = append(errs, err)
		return re
	}
	for k, p := range c.Values {
		r.patterns[k] = compile(p)
	}
	r.shapes, r.clusterWide = compile(c.pattern(c.Scoped)), compile(c.pattern(c.ClusterWide))
	r.scope = compile(`[^{]*(` + strings.ReplaceAll(regexp.QuoteMeta(scopeMatcher), Namespace, "("+names+")") + `[^{]*)+`)
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("compile the call rule: %w", err)
	}
	r.cel = r.expression()
	if n := utf8.RuneCountInString(routes.CallsExpression(r.cel)); n > routes.MaxExpressionLength {
		return nil, fmt.Errorf("the call rule is %d characters long: the gateway takes %d", n, routes.MaxExpressionLength)
	}
	return r, nil
}

// pattern is the alternation of the shapes, everything quoted but their
// holes.
func (c Catalog) pattern(shapes []string) string {
	holes := make([]string, 0, 2*(len(c.Holes)+1))
	holes = append(holes, Namespace, "[a-z0-9-]+")
	for _, h := range slices.Sorted(maps.Keys(c.Holes)) {
		holes = append(holes, h, "("+c.Holes[h]+")")
	}
	fill := strings.NewReplacer(holes...)
	out := make([]string, len(shapes))
	for i, s := range shapes {
		out[i] = fill.Replace(regexp.QuoteMeta(s))
	}
	return strings.Join(out, "|")
}

// expression is the gateway's rule. An argument that is missing or not a
// string makes it an error, which the gateway answers with a refusal, as
// does a tools/call it could not read (mcp.tool is absent then).
func (r *Rule) expression() string {
	const args = "mcp.tool.arguments"
	matches := func(key string, re *regexp.Regexp) string {
		return args + "." + key + ".matches(r'" + re.String() + "')"
	}
	keys := slices.Sorted(maps.Keys(r.patterns))
	clauses := make([]string, 0, len(keys)+3)
	clauses = append(clauses, fmt.Sprintf("mcp.tool.name == %q", r.tool),
		args+".all(k, k in "+list(append([]string{r.query}, keys...))+")")
	for _, k := range keys {
		clauses = append(clauses, matches(k, r.patterns[k]))
	}
	clauses = append(clauses, "("+matches(r.query, r.clusterWide)+" || "+matches(r.query, r.scope)+" && "+matches(r.query, r.shapes)+")")
	return "has(mcp.tool) ? (" + strings.Join(clauses, " && ") + ") : (!has(mcp.methodName) || mcp.methodName in " + list(sessionMethods) + ")"
}

func list(items []string) string { return `["` + strings.Join(items, `", "`) + `"]` }

// CEL is the rule as the gateway enforces it on the route
// (routes.MCP.CallRule).
func (r *Rule) CEL() string { return r.cel }

// Tool is the one tool the rule admits.
func (r *Rule) Tool() string { return r.tool }

// Admits says whether the rule admits a call.
func (r *Rule) Admits(tool string, args map[string]any) bool {
	if r == nil || tool != r.tool || len(args) != len(r.patterns)+1 {
		return false
	}
	for k, re := range r.patterns {
		if v, ok := args[k].(string); !ok || !re.MatchString(v) {
			return false
		}
	}
	q, ok := args[r.query].(string)
	return ok && (r.clusterWide.MatchString(q) || r.scope.MatchString(q) && r.shapes.MatchString(q))
}

// CanaryKey is an argument of ours that no server knows and no catalog
// holds.
const CanaryKey = "takecare_canary"

// MaxGone is the most namespaces taken out of a scope the canaries try.
const MaxGone = 192

// selected is the namespace of a selector, as the shapes write it.
var selected = regexp.MustCompile(`\{namespace="[a-z0-9-]+"`)

// Canaries are the calls the rule must refuse, made from one it admits: a
// query that is in no catalog, with the admitted arguments, which proves
// the clause on the query; the admitted call with one more argument, which
// proves the clause on the arguments; and, for each namespace gone from
// the scope since the last proof, the admitted call on it, which an older
// rule still in force would let through. One alone would leave the others
// unproven. The operator's client adds one, to another tool
// (mcp.Client.QueryCanaries, spec 19 §11).
func (r *Rule) Canaries(admitted map[string]any, gone []string) ([]map[string]any, error) {
	if r == nil || !r.Admits(r.tool, admitted) {
		return nil, errors.New("the call the canaries are made from is not admitted")
	}
	if len(gone) > MaxGone {
		return nil, fmt.Errorf("%d namespaces gone from the scope: at most %d", len(gone), MaxGone)
	}
	free, extra := maps.Clone(admitted), maps.Clone(admitted)
	free[r.query], extra[CanaryKey] = "up", "true"
	calls := []map[string]any{free, extra}
	query, _ := admitted[r.query].(string)
	for _, ns := range gone {
		if len(validation.IsDNS1123Label(ns)) > 0 {
			return nil, fmt.Errorf("%q is not a namespace's name", ns)
		}
		out := maps.Clone(admitted)
		out[r.query] = selected.ReplaceAllLiteralString(query, `{namespace="`+ns+`"`)
		if r.Admits(r.tool, out) {
			return nil, fmt.Errorf("the rule admits the canary on %s: it would prove nothing", ns)
		}
		calls = append(calls, out)
	}
	return calls, nil
}
