// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// adviceOf is a training command in a text, its flags included.
var adviceOf = regexp.MustCompile(`takecare training (up|incident|follow|verdict|maintenance|survey|ranger|pisteur|reset|down|guide)((?: --?[a-z]+(?: lab)?)*)`)

// On a ground of another name, every command a message tells to run names
// it: without --name, it would act on the default ground.
func TestAdviceNamesItsGround(t *testing.T) {
	var said strings.Builder
	say := func(r *rig, err error) {
		said.WriteString(r.out.String())
		if err != nil {
			said.WriteString(err.Error() + "\n")
		}
	}
	named := func(r *rig) *rig { r.tr.Name = "lab"; r.install(); return r }
	failed := func(r *rig, err error) {
		t.Helper()
		if err == nil {
			t.Error("no error: its advice was not read")
		}
		say(r, err)
	}
	done := func(r *rig, err error) {
		t.Helper()
		if err != nil {
			t.Error(err)
		}
		say(r, err)
	}

	r := named(newRig(t))
	done(r, r.up())
	for _, status := range []string{"pending-install", "pending-upgrade"} {
		writeFile(t, filepath.Join(r.fake, "release-takecare"), status+"\n")
		failed(r, r.up())
	}
	done(r, r.tr.Down(t.Context(), agreed))

	r = named(playRig(t))
	done(r, r.tr.Incident(t.Context(), ""))
	failed(r, r.tr.Incident(t.Context(), "")) // in progress
	r.ground.demo.Status.Phase = v1alpha1.DemoDegraded
	failed(r, r.tr.Incident(t.Context(), ""))
	_, _, err := r.tr.Survey(t.Context(), false, agreed)
	failed(r, err)
	r.view.demo.Status.IncidentStartedAt = nil
	failed(r, r.tr.Follow(t.Context(), false))

	r, _ = reviewedRig(t, nil)
	named(r).view.put(kine(nil), review(testReview, incidentAt.Add(7*time.Minute), v1alpha1.RunCompleted, testInv))
	done(r, r.tr.Follow(t.Context(), true))
	said.WriteString(r.tr.HealCommand() + "\n" + r.tr.ReviewCommand() + "\n")

	seen := map[string]bool{}
	for _, m := range adviceOf.FindAllStringSubmatch(said.String(), -1) {
		seen[m[1]] = true
		if !strings.HasSuffix(m[2], " --name lab") {
			t.Errorf("%q does not name the ground", m[0])
		}
	}
	for sub := range strings.FieldsSeq("up down reset incident follow verdict survey pisteur") {
		if !seen[sub] {
			t.Errorf("no advice to run %s was read:\n%s", sub, said.String())
		}
	}
}

// No message of the training commands writes a command by hand, which
// would leave --name out: each goes through Trainer.command. The usage
// alone does, for every ground.
func TestAdviceGoesThroughCommand(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	cli, err := filepath.Glob("../cli/training*.go")
	if err != nil || len(files) < 10 || len(cli) < 3 {
		t.Fatalf("%d and %d files, %v", len(files), len(cli), err)
	}
	usage := 0
	for _, name := range append(files, cli...) {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if v, ok := n.(*ast.ValueSpec); ok && v.Names[0].Name == "trainingUsage" {
				usage++
				return false
			}
			if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING && adviceOf.MatchString(l.Value) {
				t.Errorf("%s: %s is written by hand", set.Position(l.Pos()), l.Value)
			}
			return true
		})
	}
	if usage != 1 {
		t.Errorf("%d usages left out, want 1", usage)
	}
}
