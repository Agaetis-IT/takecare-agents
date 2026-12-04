// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// writeImports are the packages through which a command could write to a
// cluster: the action commands' write client, the training ground, and
// client-go's writing clients.
var writeImports = []string{
	"github.com/agaetis-it/takecare-agents/internal/kubeact",
	"github.com/agaetis-it/takecare-agents/internal/training",
	"k8s.io/client-go/kubernetes",
	"k8s.io/client-go/dynamic",
	"k8s.io/client-go/rest",
}

// forbiddenCalls are the methods and functions guide must not call: a
// cluster's write verbs, a file's, and the settings files' readers (its
// token command comes from the process environment only).
var forbiddenCalls = []string{
	"Create", "Update", "Patch", "Delete", "DeleteAllOf", "Apply", "Status", "SubResource",
	"WriteFile", "OpenFile", "Mkdir", "MkdirAll", "MkdirTemp", "CreateTemp", "Rename", "Remove", "RemoveAll", "Symlink", "Link", "Chmod",
	"readSettings", "setting",
}

// checkReadOnlyFiles fails when one of files imports a write client,
// calls a write verb, a file write among them, or reads a settings file;
// the cluster is reached through kubeview only.
func checkReadOnlyFiles(t *testing.T, files ...string) {
	t.Helper()
	fset := token.NewFileSet()
	viaKubeview := false
	for _, name := range files {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if slices.Contains(writeImports, p) {
				t.Errorf("%s imports %s", name, p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if slices.Contains(forbiddenCalls, sel.Sel.Name) {
				t.Errorf("%s: %s calls %s", fset.Position(call.Pos()), name, sel.Sel.Name)
			}
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "kubeview" && sel.Sel.Name == "New" {
				viaKubeview = true
			}
			return true
		})
	}
	if !viaKubeview {
		t.Errorf("%s: no kubeview.New: the cluster must be read through the read-only client", strings.Join(files, ", "))
	}
}
