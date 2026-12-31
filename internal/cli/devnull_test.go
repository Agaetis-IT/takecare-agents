// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// devNull opens the null device, a character device as a terminal is.
func devNull(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestIsTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = r.Close(), w.Close() })
	for name, f := range map[string]*os.File{os.DevNull: devNull(t), "a pipe": r} {
		if isTerminal(f) {
			t.Errorf("%s passes for a terminal", name)
		}
	}
	if runtime.GOOS != "linux" {
		t.Skip("a pseudo-terminal is opened without a library on Linux only")
	}
	pty, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pty.Close() }()
	if !isTerminal(pty) {
		t.Error("a pseudo-terminal does not pass for a terminal")
	}
}

// Run itself reads what standard input is.
func TestRunWithDevNull(t *testing.T) {
	stdin := os.Stdin
	t.Cleanup(func() { os.Stdin = stdin })
	os.Stdin = devNull(t)
	var errOut bytes.Buffer
	if code := Run(t.Context(), []string{cmdGuide, stubGuide}, io.Discard, &errOut); code != ExitError || !strings.Contains(errOut.String(), noTerminal) {
		t.Errorf("exit %d, stderr %s", code, errOut.String())
	}
}

// Every command that asks a question takes /dev/null for what it is: no
// question, and the refusal, or the default, it has without a terminal.
func TestDevNullAnswersNoQuestion(t *testing.T) {
	// A command that asks all the same must not hold the test up.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	onNull := func(t *testing.T, a *app) *app {
		null := devNull(t)
		a.stdin, a.terminal = null, isTerminal(null)
		return a
	}
	// plain runs args; trained runs them on a recorded training cluster.
	plain := func(args ...string) func(*testing.T) reviewRun {
		return func(t *testing.T) reviewRun {
			var out, errOut bytes.Buffer
			a := onNull(t, &app{stdout: &out, stderr: &errOut, now: func() time.Time { return testNow }})
			return reviewRun{a.run(ctx, args), out.String(), errOut.String()}
		}
	}
	trained := func(args ...string) func(*testing.T) reviewRun {
		return func(t *testing.T) reviewRun {
			a, out, errOut := recordedTraining(t, "", true, &fakeWriter{})
			return reviewRun{onNull(t, a).run(ctx, append([]string{cmdTraining}, args...)), out.String(), errOut.String()}
		}
	}
	for name, tc := range map[string]struct {
		run  func(*testing.T) reviewRun
		code int
		want string // in the output or the error
	}{
		"init": {func(t *testing.T) reviewRun { return plain(cmdInit, flagDir, t.TempDir(), flagNoCommit)(t) }, ExitError, "pass --answers <file>"},
		cmdReview: {func(t *testing.T) reviewRun {
			var out, errOut bytes.Buffer
			a := onNull(t, &app{stdout: &out, stderr: &errOut, now: func() time.Time { return testNow }})
			dir := t.TempDir()
			writeTree(t, dir, fixtureMap)
			o := reviewOpts{mapDir: dir, stateDir: t.TempDir(), noCommit: true}
			o.output, o.namespace = outputText, testNS
			code := a.runReview(ctx, reviewReader(t, surveyObjects(v1alpha1.RunCompleted, true)...), &o)
			return reviewRun{code, out.String(), errOut.String()}
		}, ExitError, noTerminal},
		"review --maintenance": {func(t *testing.T) reviewRun {
			var out, errOut bytes.Buffer
			a := onNull(t, &app{stdout: &out, stderr: &errOut, now: func() time.Time { return testNow }})
			o := reviewOpts{plan: planOpts{maintenance: maintName}}
			o.output, o.namespace = outputText, testNS
			code := a.runPlanReview(ctx, reviewReader(t, maintenance(v1alpha1.RunCompleted)), nil, &o)
			return reviewRun{code, out.String(), errOut.String()}
		}, ExitOK, maintName},
		"verdict": {plain(cmdVerdict, wordInv, invName), ExitError, noTerminal},
		"pause": {func(t *testing.T) reviewRun {
			path := actionsAPI(t, testNow.Add(time.Hour).Format(time.RFC3339))
			return plain(cmdPause, docRef, flagFor, "2h", flagKubecfg, path)(t)
		}, ExitError, "is already paused until"},
		"guide":                {plain(cmdGuide, stubGuide), ExitError, noTerminal},
		"training verdict":     {trained(trainVerdict), ExitError, noTerminal},
		"training maintenance": {trained(trainMaintenance), ExitError, noTerminal},
		"training survey":      {trained(trainSurvey, flagNew), ExitError, noTerminal},
		"training down":        {trained(trainDown), ExitError, noTerminal},
		"training pisteur": {func(t *testing.T) reviewRun {
			p := demoPisteur()
			p.Status.Findings = []v1alpha1.PisteurFinding{finding(v1alpha1.CheckMCP03, v1alpha1.SeverityMedium, plantService)}
			f := &fakeFlaw{}
			a, text := guardrailTraining(t, "", true, p, nil, f) //nolint:contextcheck // the helper reads its fake with the test's context
			code := onNull(t, a).run(ctx, []string{cmdTraining, trainPisteur, flagPlant, plantMCP03})
			out, errOut := text()
			return reviewRun{code, out, errOut}
		}, ExitOK, "no finding on it is open"},
	} {
		t.Run(name, func(t *testing.T) {
			got := tc.run(t)
			if got.code != tc.code || !strings.Contains(got.stdout+got.stderr, tc.want) {
				t.Errorf("exit %d, want %d and %q:\n%s\n%s", got.code, tc.code, tc.want, got.stdout, got.stderr)
			}
			for _, question := range []string{"[Y/n]", "[y/N]", "[r] right", "[a]"} {
				if strings.Contains(got.stdout, question) {
					t.Errorf("asked %s:\n%s", question, got.stdout)
				}
			}
		})
	}
}
