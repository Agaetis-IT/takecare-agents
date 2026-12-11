// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package httpserve

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// exempt are the trees whose servers are not shipped in production: the
// demo's scenery and the test doubles. httpserve itself builds the one
// allowed literal.
var exempt = []string{
	"cmd/demo-app",
	"cmd/fake-llm",
	"cmd/fake-slack",
	"internal/httpserve",
}

// TestEveryShippedServerHasLimits fails when a shipped server is built
// without New: a bare net/http.Server literal (or new(http.Server)) in
// cmd/ or internal/, outside the exempt trees, would leave a timeout at
// its unbounded default.
func TestEveryShippedServerHasLimits(t *testing.T) {
	root := filepath.Join("..", "..")
	var files int
	found := map[string][]string{}
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			files++
			at, err := serverLiterals(path)
			if err != nil {
				return err
			}
			for _, a := range at {
				found[treeOf(rel)] = append(found[treeOf(rel)], rel+":"+strconv.Itoa(a))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// The scan must bite: it read the sources and saw New's own literal.
	if files < 50 {
		t.Fatalf("scanned %d Go files, want the repository's", files)
	}
	if len(found["internal/httpserve"]) != 1 {
		t.Fatalf("httpserve's own literal seen %d times, want 1: the scan does not see literals", len(found["internal/httpserve"]))
	}
	for tree, at := range found {
		if tree == "" {
			t.Errorf("a shipped server is built without httpserve.New: %s", strings.Join(at, ", "))
		}
	}
}

// treeOf is the exempt tree holding rel, or "" for a shipped file.
func treeOf(rel string) string {
	for _, e := range exempt {
		if rel == e || strings.HasPrefix(rel, e+"/") {
			return e
		}
	}
	return ""
}

// serverLiterals returns the lines of path that build a net/http.Server
// value: a composite literal or new(http.Server).
func serverLiterals(path string) ([]int, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	name := ""
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == "net/http" {
			name = "http"
			if imp.Name != nil {
				name = imp.Name.Name
			}
		}
	}
	if name == "" || name == "_" {
		return nil, nil
	}
	isServer := func(e ast.Expr) bool {
		s, ok := e.(*ast.SelectorExpr)
		if !ok || s.Sel.Name != "Server" {
			return false
		}
		x, ok := s.X.(*ast.Ident)
		return ok && x.Name == name
	}
	var lines []int
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			if isServer(n.Type) {
				lines = append(lines, fset.Position(n.Pos()).Line)
			}
		case *ast.CallExpr:
			if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "new" && len(n.Args) == 1 && isServer(n.Args[0]) {
				lines = append(lines, fset.Position(n.Pos()).Line)
			}
		}
		return true
	})
	return lines, nil
}
