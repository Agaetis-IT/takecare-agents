// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/training"
)

// quietChildEnv carries, to the child process, the command line it runs.
const quietChildEnv = "TAKECARE_QUIET_LOGS_CHILD"

// unreachable is the API server of the child's kubeconfig: nothing listens
// there, so every command fails on its first request, after it built its
// clients.
const unreachable = "127.0.0.1:1"

// TestNoSetLoggerTrace runs commands that build controller-runtime clients
// in a process older than 30 seconds, the age after which controller-runtime
// prints "log.SetLogger(...) was never called" and a goroutine stack when no
// logger was set (training up meets it after creating its cluster). Each
// command runs in a child process: the stack goes to the process's own
// stderr, and controller-runtime prints it once per process.
func TestNoSetLoggerTrace(t *testing.T) {
	if testing.Short() {
		t.Skip("waits 31 seconds in a child process")
	}
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	writeUnreachableKubeconfig(t, kubeconfig)
	// The training commands read their cluster's own kubeconfig in the
	// state directory, after a fake docker listed the recorded nodes.
	state, bin := t.TempDir(), t.TempDir()
	dir := filepath.Join(state, "takecare", "training", training.DefaultName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "record.json"), []byte(`{"name":"`+training.DefaultName+`","token":"tok"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeUnreachableKubeconfig(t, filepath.Join(dir, "kubeconfig"))
	script := "#!/bin/sh\nprintf 'k3d-x-server-0\\tserver\\ttok\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: the test's fake docker must run
		t.Fatal(err)
	}
	trainingEnv := []string{envState + "=" + state, envPath + "=" + bin}
	for _, c := range []struct {
		args []string
		env  []string
	}{
		{args: []string{cmdStatus, flagKubecfg, kubeconfig}},
		{args: []string{"discover", flagKubecfg, kubeconfig}},
		{args: []string{cmdReview, "--maintenance", "m", flagKubecfg, kubeconfig}},
		{args: []string{cmdVerdict, "investigation", "i", "right", flagKubecfg, kubeconfig}},
		{args: []string{cmdPause, docName, "d", "--for", "1h", "-yes", flagKubecfg, kubeconfig}},
		{args: []string{cmdResume, docName, "d", flagKubecfg, kubeconfig}},
		{args: []string{cmdTraining, trainFollow}, env: trainingEnv},
		{args: []string{cmdTraining, trainIncident}, env: trainingEnv},
	} {
		args := c.args
		name := args[0]
		if name == cmdTraining {
			name += "_" + args[1]
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			line, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			// The test binary itself, run again as TestQuietLogsChild.
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestQuietLogsChild$", "-test.timeout=2m") //nolint:gosec // G204: os.Args[0] is this test binary

			cmd.Env = append(append(os.Environ(), quietChildEnv+"="+string(line)), c.env...)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("child: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
			}
			out := stderr.String()
			// The command must have reached the cluster, so its clients
			// were built: otherwise this test proves nothing.
			if !strings.Contains(out, unreachable) {
				t.Fatalf("takecare %s never reached the cluster, so it built no client; stderr:\n%s",
					strings.Join(args, " "), out)
			}
			for _, bad := range []string{"SetLogger", "goroutine"} {
				if strings.Contains(out, bad) {
					t.Errorf("takecare %s printed %q on stderr:\n%s", strings.Join(args, " "), bad, out)
				}
			}
		})
	}
}

// writeUnreachableKubeconfig writes, at path, a kubeconfig whose API
// server is unreachable, on this machine.
func writeUnreachableKubeconfig(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(`apiVersion: v1
kind: Config
clusters:
- name: none
  cluster:
    server: https://`+unreachable+`
    insecure-skip-tls-verify: true
contexts:
- name: none
  context:
    cluster: none
    user: none
current-context: none
users:
- name: none
  user:
    token: not-a-credential
`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestQuietLogsChild is the child of TestNoSetLoggerTrace: it waits until
// the process is older than controller-runtime's 30 seconds, then runs the
// command line of quietChildEnv through Run, with the process's stderr.
func TestQuietLogsChild(t *testing.T) {
	line := os.Getenv(quietChildEnv)
	if line == "" {
		t.Skip("run by TestNoSetLoggerTrace only")
	}
	var args []string
	if err := json.Unmarshal([]byte(line), &args); err != nil {
		t.Fatal(err)
	}
	time.Sleep(31 * time.Second) // controller-runtime's threshold, from the process's start
	code := Run(context.Background(), args, io.Discard, os.Stderr)
	if code != ExitError {
		t.Fatalf("takecare %s: exit code %d, want %d (the cluster is unreachable)", strings.Join(args, " "), code, ExitError)
	}
}
