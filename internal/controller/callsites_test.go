// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package controller_test holds the test of the operator's own Bib call
// sites across the controllers (ADR 0030, decision 5).
package controller_test

import (
	"go/ast"
	"go/parser"
	"go/token"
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
// the call rule's canary, all through bind) and the Mécano's maintenance
// collector and propose canary. Each takes its Bib flag from bibOn: the
// route's Bib policy applied and accepted. A new site fails this test
// until it is listed, and reviewed.
var bibSites = []string{
	"intendant/runner.go:bind",
	"mecano/maintain.go:canary",
	"mecano/maintain.go:input",
}

// canarySites are the canaries' calls, each sending an endpoint of a Bib
// site.
var canarySites = []string{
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
						case "CallRuleCanary", "ProposeCanary":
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
// Endpoint of the Intendant's and the Mécano's routes sets Bib from
// bibOn, at the listed sites only; no other endpoint sets it.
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
		case onRoute && (strings.HasPrefix(s.where, "intendant/") || strings.HasPrefix(s.where, "mecano/")):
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
// given only to the clients of the Intendant's and the Mécano's runners:
// their Caller and Canary.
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
	want := []string{"intendant.Caller", "intendant.Canary", "mecano.Caller", "mecano.Canary"}
	if sources != 1 || all != len(want) || !slices.Equal(given, want) {
		t.Errorf("token sources %d, MCP clients with the token %d %v; want 1 and %v", sources, all, given, want)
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
