// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package controller_test holds the test of the operator's own Bib call
// sites across the controllers (ADR 0030, decision 5).
package controller_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// bibSites are the only places the operator presents its own token on a
// route of the gateway, as file:function (spec 16 §17.1, lot B2): the
// Intendant's survey runner (the Map read, the import, the inventory and
// the call rule's canary, all through bind), the Mécano's maintenance
// collector and propose canary, and the Coach's collector and its metrics
// route's canaries. Each takes its Bib flag from bibOn: the route's Bib
// policy applied and accepted. A new site fails this test until it is
// listed, and reviewed.
var bibSites = []string{
	"coach/proof.go:metricsPath",
	"coach/review.go:clusters",
	"intendant/runner.go:bind",
	"mecano/maintain.go:canary",
	"mecano/maintain.go:input",
}

// canarySites are the canaries' calls, each sending an endpoint of a Bib
// site.
var canarySites = []string{
	"coach/proof.go:prove",
	"intendant/callrule.go:checkCallRule",
	"mecano/maintain.go:canary",
}

type site struct {
	where string
	bib   ast.Expr
	url   ast.Expr
}

// endpoints walks the controllers' code for mcp.Endpoint literals and the
// canaries' calls.
func endpoints(t *testing.T) (lits []site, canaries []string, bibOn map[string]bool) {
	t.Helper()
	bibOn = map[string]bool{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			where := filepath.ToSlash(path) + ":" + fn.Name.Name
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit:
					if sel, ok := n.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Endpoint" && isIdent(sel.X, "mcp") {
						s := site{where: where}
						for _, e := range n.Elts {
							if kv, ok := e.(*ast.KeyValueExpr); ok {
								switch {
								case isIdent(kv.Key, "Bib"):
									s.bib = kv.Value
								case isIdent(kv.Key, "URL"):
									s.url = kv.Value
								}
							}
						}
						lits = append(lits, s)
					}
				case *ast.CallExpr:
					if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
						switch sel.Sel.Name {
						case "CallRuleCanary", "ProposeCanary", "QueryCanaries":
							canaries = append(canaries, where)
						case "bibOn":
							bibOn[where] = true
						}
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return lits, canaries, bibOn
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

// The operator's token goes only where a Bib admits the operator: every
// Endpoint of the Coach's, the Intendant's and the Mécano's routes sets
// Bib from bibOn, at the listed sites only; no other endpoint sets it.
func TestOperatorBibCallSites(t *testing.T) {
	lits, canaries, bibOn := endpoints(t)
	var got []string
	for _, s := range lits {
		onRoute := s.url != nil && (isCall(s.url, "route") || isIdent(s.url, "url"))
		switch {
		case s.bib != nil:
			got = append(got, s.where)
			if !isIdent(s.bib, "onBib") || !bibOn[s.where] {
				t.Errorf("%s: Bib must be bibOn's verdict on the route", s.where)
			}
		case onRoute && (strings.HasPrefix(s.where, "coach/") || strings.HasPrefix(s.where, "intendant/") || strings.HasPrefix(s.where, "mecano/")):
			t.Errorf("%s: an endpoint on a role's route without Bib: list it in bibSites once it takes bibOn's verdict", s.where)
		}
	}
	slices.Sort(got)
	if diff := cmp.Diff(bibSites, slices.Compact(got)); diff != "" {
		t.Errorf("Bib sites (-want +got):\n%s", diff)
	}
	slices.Sort(canaries)
	if diff := cmp.Diff(canarySites, slices.Compact(canaries)); diff != "" {
		t.Errorf("canary sites (-want +got):\n%s", diff)
	}
}

func isCall(e ast.Expr, name string) bool {
	c, ok := e.(*ast.CallExpr)
	return ok && isIdent(c.Fun, name)
}

// The operator's token source is built once, in the operator's main, and
// given only to the clients of the Coach's, the Intendant's and the
// Mécano's runners: their Caller and Canary.
func TestOperatorTokenSourceOnlyInTheRunners(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join("..", "..", "cmd", "operator", "main.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	sources := 0
	var given []string
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		sel, _ := lit.Type.(*ast.SelectorExpr)
		if sel == nil {
			return true
		}
		switch {
		case sel.Sel.Name == "TokenSource" && isIdent(sel.X, "bib"):
			sources++
		case sel.Sel.Name == "Runner":
			for _, e := range lit.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if hasBib(kv.Value) {
					given = append(given, sel.X.(*ast.Ident).Name+"."+kv.Key.(*ast.Ident).Name)
				}
			}
		}
		return true
	})
	all := 0
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok && hasBibKey(lit) {
			all++
		}
		return true
	})
	slices.Sort(given)
	want := []string{"coach.Caller", "coach.Canary", "intendant.Caller", "intendant.Canary", "mecano.Caller", "mecano.Canary"}
	if sources != 1 || all != len(want) || !slices.Equal(given, want) {
		t.Errorf("token sources %d, MCP clients with the token %d %v; want 1 and %v", sources, all, given, want)
	}
}

// The operator's token reaches the roles' A2A routes through one A2ABib
// in main (lot B3): built once with the token source, given to the one A2A
// run client every role shares and to the Doc's agent-card probe, and to
// nothing else.
func TestOperatorTokenOnTheA2ARoutes(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join("..", "..", "cmd", "operator", "main.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var a2aBibs, runs, probes []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			sel, _ := n.Type.(*ast.SelectorExpr)
			switch {
			case sel == nil:
			case sel.Sel.Name == "A2ABib" && isIdent(sel.X, "roleagent"):
				a2aBibs = append(a2aBibs, keyed(n, "Token"))
			case sel.Sel.Name == "Runs" && isIdent(sel.X, "kagent0103"):
				runs = append(runs, keyed(n, "Bib"))
			}
		case *ast.CallExpr:
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "HTTPCardProbe" && len(n.Args) == 2 {
				if id, ok := n.Args[1].(*ast.Ident); ok {
					probes = append(probes, id.Name)
				}
			}
		}
		return true
	})
	if !slices.Equal(a2aBibs, []string{"operatorBib"}) || !slices.Equal(runs, []string{"a2aBib"}) || !slices.Equal(probes, []string{"a2aBib"}) {
		t.Errorf("A2ABib tokens %v, A2A run clients' Bib %v, card probe's %v; want [operatorBib], [a2aBib], [a2aBib]", a2aBibs, runs, probes)
	}
}

// The investigation worker and the Guide's runner list the records to
// resume from the API server, where the operator may list them in its own
// namespace only: main names it.
func TestTheWorkersAreGivenTheirNamespace(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", "cmd", "operator", "main.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	given := map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if sel, ok := lit.Type.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Worker" && isIdent(sel.X, "investigation") || sel.Sel.Name == "Runner" && isIdent(sel.X, "guide")) {
			for _, e := range lit.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok && isIdent(kv.Key, "Namespace") {
					given[types.ExprString(sel)] = types.ExprString(kv.Value)
				}
			}
		}
		return true
	})
	for _, worker := range []string{"investigation.Worker", "guide.Runner"} {
		if given[worker] != "cfg.operatorNamespace" {
			t.Errorf("%s's Namespace is %q, want cfg.operatorNamespace", worker, given[worker])
		}
	}
}

// keyed is the identifier a composite literal gives the key, empty when
// it sets none.
func keyed(lit *ast.CompositeLit, key string) string {
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok && isIdent(kv.Key, key) {
			if id, ok := kv.Value.(*ast.Ident); ok {
				return id.Name
			}
			return "?"
		}
	}
	return ""
}

// Every run names its role's A2A route, by which the A2A client decides
// the token: a run built without it is refused before anything is sent
// (kagent0103.Runs), so a new builder that forgets it fails here first.
func TestRunsNameTheirA2ARoute(t *testing.T) {
	fset := token.NewFileSet()
	var builders, missing []string
	for _, root := range []string{".", filepath.Join("..", "doc")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				if sel, ok := lit.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Run" && isIdent(sel.X, "engine") && len(lit.Elts) > 0 {
					builders = append(builders, filepath.ToSlash(path))
					if keyed(lit, "A2ARoute") == "" {
						missing = append(missing, filepath.ToSlash(path))
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(builders)
	want := []string{"../doc/run.go", "coach/review.go", "coach/stray.go", "guide/runner.go", "intendant/pass.go", "kine/runner.go", "mecano/maintain.go"}
	if !slices.Equal(builders, want) || len(missing) > 0 {
		t.Errorf("run builders %v, want %v; without A2ARoute: %v", builders, want, missing)
	}
}

// hasBib says whether e is &mcp.Client{..., Bib: ...}.
func hasBib(e ast.Expr) bool {
	u, ok := e.(*ast.UnaryExpr)
	if !ok {
		return false
	}
	lit, ok := u.X.(*ast.CompositeLit)
	return ok && hasBibKey(lit)
}

func hasBibKey(lit *ast.CompositeLit) bool {
	sel, ok := lit.Type.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Client" || !isIdent(sel.X, "mcp") {
		return false
	}
	return slices.ContainsFunc(lit.Elts, func(e ast.Expr) bool {
		kv, ok := e.(*ast.KeyValueExpr)
		return ok && isIdent(kv.Key, "Bib")
	})
}
