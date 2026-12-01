// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/training"
)

const (
	trainVersion = "v0.6.0"
	cmdTraining  = "training"
	devBuildWord = "dev build"
)

// What training refuses before it runs a binary or opens a cluster.
func TestTrainingRefusals(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		args    []string
		want    string
	}{
		{"kubeconfig", trainVersion, []string{trainUp, "--kubeconfig", "/x"}, "--kubeconfig is refused"},
		{"kubeconfig=", trainVersion, []string{trainReset, "--kubeconfig=/x"}, "--kubeconfig is refused"},
		{"context", trainVersion, []string{trainDown, "-context", "prod", "--yes"}, "--context is refused"},
		{"unknown command", trainVersion, []string{"bench"}, "unknown command"},
		{"no command", trainVersion, nil, "Usage"},
		{"name", trainVersion, []string{trainUp, "--name", "Prod_Cluster"}, "--name"},
		{"json", trainVersion, []string{trainUp, "--output", "json"}, "text only"},
		{"down without a terminal", trainVersion, []string{trainDown}, "pass --yes"},
		{"devel", "(devel)", []string{trainUp}, devBuildWord},
		{"pseudo-version", "v0.6.1-0.20261130120000-0123456789ab", []string{trainUp}, devBuildWord},
		{"reset of nothing", trainVersion, []string{trainReset}, "no training cluster takecare-training was created by takecare"},
		{"down of nothing", trainVersion, []string{trainDown, "--yes"}, "no training cluster"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			state := t.TempDir()
			env := map[string]string{"XDG_STATE_HOME": state, "PATH": t.TempDir()}
			opened := false
			a := &app{stdout: &out, stderr: &errOut, now: time.Now, cliVersion: tc.version,
				getenv: func(k string) string { return env[k] },
				trainer: func(tr *training.Trainer) {
					tr.NewGround = func(string) (training.Ground, error) { opened = true; return nil, context.Canceled }
				}}
			code := a.run(t.Context(), append([]string{cmdTraining}, tc.args...))
			if code != ExitError || !strings.Contains(errOut.String(), tc.want) {
				t.Errorf("exit %d, stderr %q; want 2 and %q", code, errOut.String(), tc.want)
			}
			if opened {
				t.Error("a cluster was opened")
			}
		})
	}
}

// Without its binaries, up names every missing one; the help names where
// the model key comes from.
func TestTrainingPrerequisitesAndHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	env := map[string]string{"XDG_STATE_HOME": t.TempDir(), "PATH": t.TempDir()}
	a := &app{stdout: &out, stderr: &errOut, now: time.Now, cliVersion: trainVersion,
		getenv: func(k string) string { return env[k] }}
	if code := a.run(t.Context(), []string{cmdTraining, trainUp}); code != ExitError ||
		!strings.Contains(errOut.String(), "k3d: not found in PATH") || !strings.Contains(errOut.String(), "cosign: not found") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
	if help := (&app{stdout: &out, stderr: &errOut}).run(t.Context(), []string{cmdTraining, "-h"}); help != ExitOK ||
		!strings.Contains(out.String(), training.ModelKeyEnv) {
		t.Errorf("help: exit %d, %q", help, out.String())
	}
}
