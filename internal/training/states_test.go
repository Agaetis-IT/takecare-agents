// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/training/trainingtest"
)

func agreed(string) bool { return true }

// k3dCalls are the k3d calls that touch a cluster, by verb.
func k3dCalls(calls []string) []string {
	var out []string
	for _, c := range calls {
		if f := strings.Fields(c); f[0] == k3d && f[1] != "version" {
			out = append(out, f[1]+" "+f[2])
		}
	}
	return out
}

// lockContent is what Install leaves in guide.lock.
func (r *rig) lockContent() string {
	b, _ := os.ReadFile(r.tr.sessionLockPath())
	return string(b)
}

const (
	create  = "cluster create"
	start   = "cluster start"
	remove  = "cluster delete"
	getKube = "kubeconfig write"
)

// Each row of the table of spec 13 §13.6.1: the k3d calls of up and down in
// each state, and what they refuse.
func TestTrainingUpDownStates(t *testing.T) {
	const tok, other = trainingtest.Token, "someone-else"
	leftover := "k3d-x-tools\texited\tnoRole\t\t" + trainingtest.Made
	elsewhere := func(r *rig) {
		writeFile(r.t, r.tr.recordPath(), strings.Replace(string(mustRead(r.t, r.tr.recordPath())), trainingtest.Endpoint(), "unix:///run/other.sock", 1))
	}
	bothEndpoints := "created on the Docker endpoint unix:///run/other.sock and has no node on this one, " + trainingtest.Endpoint()
	own := func(r *rig) string { return r.api.Containers(tok, tok) }
	for _, tc := range []struct {
		name  string
		setup func(r *rig)
		check check  // of the refusal
		want  string // of the refusal, "" for none
		k3d   []string
		after func(r *rig, t *testing.T)
	}{
		{name: "up: no record, no cluster", setup: func(r *rig) { _ = os.RemoveAll(r.tr.dir()); r.gone() }, k3d: []string{create, getKube},
			after: func(r *rig, t *testing.T) {
				if rec := r.record(); rec.CADigest != r.api.Digest || !rec.DemoInstalled || rec.Token == tok || rec.Endpoint != trainingtest.Endpoint() {
					t.Errorf("record %+v", rec)
				}
			}},
		{name: "up: no record, a cluster", setup: func(r *rig) { _ = os.Remove(r.tr.recordPath()) }, check: checkRecord, want: "takecare did not create"},
		{name: "up: an earlier version's record", setup: (*rig).oldRecord, check: checkRecord, want: "run takecare training down, then takecare training up"},
		{name: "up: a record, no container", setup: func(r *rig) {
			r.gone()
			writeFile(r.t, r.tr.recordPath(), strings.Replace(string(mustRead(r.t, r.tr.recordPath())), r.api.Digest, "sha256:previous", 1))
			writeFile(r.t, r.tr.Kubeconfig(), "a previous cluster's")
		}, k3d: []string{create, getKube}, after: func(r *rig, t *testing.T) {
			if rec := r.record(); rec.CADigest != r.api.Digest || rec.Token != tok || string(mustRead(t, r.tr.Kubeconfig())) != r.api.Kubeconfig() {
				t.Errorf("record %+v, or the kubeconfig not replaced", rec)
			}
		}},
		{name: "up: a record, a leftover container", setup: func(r *rig) { r.tools.Write("nodes", leftover) }, check: checkOwner, want: "only the containers k3d-x-tools"},
		{name: "up: no node, created on another Docker", setup: func(r *rig) { elsewhere(r); r.gone() }, check: checkOwner, want: bothEndpoints},
		{name: "up: a record without its Docker endpoint", setup: func(r *rig) {
			writeFile(r.t, r.tr.recordPath(), strings.Replace(string(mustRead(r.t, r.tr.recordPath())), `"endpoint":"`+trainingtest.Endpoint()+`",`, "", 1))
		}, check: checkRecord, want: "run takecare training down, then takecare training up"},
		{name: "up: running, its Docker under another name", setup: elsewhere, k3d: []string{getKube}},
		{name: "up: a stopped cluster", setup: func(r *rig) {
			r.tools.Write("nodes", strings.NewReplacer("running", "exited", "127.0.0.1:"+r.api.Port+"->6443/tcp", "").Replace(own(r)))
		}, k3d: []string{start, getKube}},
		{name: "up: only the load balancer stopped", setup: func(r *rig) {
			r.tools.Write("nodes", strings.Replace(own(r), "serverlb\trunning", "serverlb\texited", 1))
		}, k3d: []string{start, getKube}},
		{name: "up: running", setup: func(*rig) {}, k3d: []string{getKube}, after: func(r *rig, t *testing.T) {
			if n := len(slices.DeleteFunc(r.api.Requests(), func(s string) bool { return s != "GET "+trainingtest.DemoPath })); n != 1 {
				t.Errorf("check 4 sent %d reads", n)
			}
		}},
		{name: "up: running, a first up not finished", setup: func(r *rig) {
			writeFile(r.t, r.tr.recordPath(), strings.Replace(string(mustRead(r.t, r.tr.recordPath())), `,"demoInstalled":true`, "", 1))
		}, k3d: []string{getKube}, after: func(r *rig, t *testing.T) {
			if len(r.api.Requests()) != 0 || !r.record().DemoInstalled {
				t.Errorf("requests %q, record %+v: want check 4 waived, then the demo noted", r.api.Requests(), r.record())
			}
		}},
		{name: "up: a node of another", setup: func(r *rig) { r.tools.Write("nodes", r.api.Containers(other, tok)) }, check: checkOwner, want: notOurs},
		{name: "up: a stopped cluster of another", setup: func(r *rig) {
			r.tools.Write("nodes", strings.ReplaceAll(r.api.Containers(other, tok), "running", "exited"))
		}, check: checkOwner, want: notOurs},
		{name: "up: another load balancer", setup: func(r *rig) { r.tools.Write("nodes", r.api.Containers(tok, "")) }, check: checkOwner, want: "load balancer"},
		{name: "up: check 3 fails on a running cluster", setup: func(r *rig) {
			r.tools.Write("kubeconfig", strings.Replace(r.api.Kubeconfig(), "https://127.0.0.1", "https://10.0.0.1", 1))
			writeFile(r.t, r.tr.Kubeconfig(), "as it was")
		}, check: checkServer, want: "names the API server", k3d: []string{getKube}, after: (*rig).kubeconfigAsItWas},
		{name: "down: no record", setup: func(r *rig) { _ = os.Remove(r.tr.recordPath()) }, check: checkRecord, want: "no training cluster"},
		{name: "down: no state directory", setup: func(r *rig) { _ = os.RemoveAll(r.tr.dir()) }, check: checkRecord, want: "no training cluster",
			after: func(r *rig, t *testing.T) {
				if _, err := os.Stat(r.tr.dir()); !os.IsNotExist(err) {
					t.Error("down made the state directory")
				}
			}},
		{name: "down: a record without its lock file", setup: func(r *rig) { _ = os.Remove(r.tr.sessionLockPath()) }, check: checkRecord, want: "has no guide.lock"},
		{name: "down: no node", setup: (*rig).gone, after: (*rig).stateGone},
		{name: "down: no node, a leftover container", setup: func(r *rig) { r.tools.Write("nodes", leftover) }, after: func(r *rig, t *testing.T) {
			r.stateGone(t)
			if !strings.Contains(r.out.String(), "the containers k3d-x-tools stay") {
				t.Errorf("out %s", r.out)
			}
		}},
		{name: "down: no node, created on another Docker", setup: func(r *rig) { elsewhere(r); r.gone() }, check: checkOwner, want: bothEndpoints},
		{name: "down: running, its Docker under another name", setup: elsewhere, k3d: []string{remove}, after: (*rig).stateGone},
		{name: "down: running", setup: func(*rig) {}, k3d: []string{remove}, after: (*rig).stateGone},
		{name: "down: stopped", setup: func(r *rig) { r.tools.Write("nodes", strings.ReplaceAll(own(r), "running", "exited")) }, k3d: []string{remove}, after: (*rig).stateGone},
		{name: "down: a node of another", setup: func(r *rig) { r.tools.Write("nodes", r.api.Containers(other, tok)) }, check: checkOwner, want: notOurs},
		{name: "down: an earlier version's cluster", setup: func(r *rig) {
			r.oldRecord()
			_ = os.Remove(r.tr.sessionLockPath())
			r.tools.Write("nodes", strings.ReplaceAll(r.api.Containers(tok, ""), "127.0.0.1:", "0.0.0.0:"))
		}, k3d: []string{remove}, after: (*rig).stateGone},
		{name: "down: an earlier version's record, the load balancer of another", setup: func(r *rig) {
			r.oldRecord()
			r.tools.Write("nodes", r.api.Containers(tok, other))
		}, check: checkOwner, want: "load balancer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			tc.setup(r)
			lock := r.lockContent()
			command := func() error { return r.tr.Down(t.Context(), agreed) }
			up := strings.HasPrefix(tc.name, "up")
			killed := filepath.Join(r.tr.dir(), "run-killed")
			if up {
				command = r.up
				// A killed run's directory goes only once the row's checks passed.
				if err := os.MkdirAll(killed, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			err := command()
			if _, statErr := os.Stat(killed); up && os.IsNotExist(statErr) != (tc.want == "") {
				t.Errorf("a killed run's directory: %v, after %v", statErr, err)
			}
			calls := r.calls()
			if d := cmp.Diff(tc.k3d, k3dCalls(calls)); d != "" {
				t.Errorf("k3d calls (-want +got):\n%s", d)
			}
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				wantCheck(t, err, tc.check, tc.want)
				if len(r.opened) != 0 || len(r.api.Requests()) != 0 || len(callsTo(calls, "helm pull"))+len(callsTo(calls, "helm upgrade")) != 0 {
					t.Errorf("opened %q, requests %q, calls %q", r.opened, r.api.Requests(), calls)
				}
				if !up && r.lockContent() != lock {
					t.Errorf("a refused down wrote the lock file: %q", r.lockContent())
				}
			}
			if tc.after != nil {
				tc.after(r, t)
			}
			// In each state, a remote Docker endpoint stops first.
			r = newRig(t)
			r.install()
			tc.setup(r)
			r.tr.Environ = append(r.tr.Environ, dockerHostEnv+"=tcp://far:2375")
			command = func() error { return r.tr.Down(t.Context(), agreed) }
			if up {
				command = r.up
			}
			before := trainingtest.Files(t, r.tr.StateBase)
			wantCheck(t, command(), checkDocker, "tcp://far:2375")
			if d := cmp.Diff(before, trainingtest.Files(t, r.tr.StateBase)); d != "" || len(r.calls()) != 0 {
				t.Errorf("a remote endpoint: a binary ran, or the state changed:\n%s", d)
			}
		})
	}
}

// down lists the containers again once the person agreed: others than those
// shown, and nothing is deleted.
func TestDownChecksAgainAfterTheQuestion(t *testing.T) {
	const tok, changed = trainingtest.Token, "changed while the question waited"
	const toolsOnly = "k3d-x-tools\trunning\tnoRole\t\t" + trainingtest.Made
	for name, tc := range map[string]struct {
		before string // the containers when down asks, the command's own by default
		after  func(r *rig, own string)
		want   string
	}{
		"the nodes of another":   {after: func(r *rig, _ string) { r.tools.Write("nodes", r.api.Containers("someone-else", tok)) }, want: notOurs},
		"a container of another": {after: func(r *rig, own string) { r.tools.Write("nodes", own+"mine\trunning\t\t\t"+trainingtest.Made) }, want: "did not create: mine"},
		"a node more": {after: func(r *rig, own string) {
			r.tools.Write("nodes", own+"k3d-x-agent-1\trunning\tagent\ttok\t"+trainingtest.Made)
		}, want: changed},
		"a container of another role": {before: toolsOnly, after: func(r *rig, _ string) {
			r.tools.Write("nodes", "k3d-x-tools\trunning\tother\t\t"+trainingtest.Made)
		}, want: changed},
		"a container of another owner": {before: toolsOnly, after: func(r *rig, _ string) {
			r.tools.Write("nodes", "k3d-x-tools\trunning\tnoRole\tsomeone-else\t"+trainingtest.Made)
		}, want: changed},
		"no node anymore":          {after: func(r *rig, _ string) { r.gone() }, want: changed},
		"nodes where none was":     {before: "\n", after: func(r *rig, own string) { r.tools.Write("nodes", own) }, want: changed},
		"docker not answering":     {after: func(r *rig, _ string) { r.tools.Write("fail-docker-ps", "") }, want: "list the containers"},
		"the same, stopped (none)": {after: func(r *rig, own string) { r.tools.Write("nodes", strings.ReplaceAll(own, "running", "exited")) }},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			if tc.before != "" {
				r.tools.Write("nodes", tc.before)
			}
			err := r.tr.Down(t.Context(), func(string) bool { tc.after(r, r.api.Containers(tok, tok)); return true })
			calls := k3dCalls(r.calls())
			if tc.want == "" {
				if err != nil || !slices.Equal(calls, []string{remove}) {
					t.Errorf("down: %v, %q", err, calls)
				}
				return
			}
			wantCheck(t, err, checkOwner, tc.want)
			if len(calls) != 0 || r.record().Token != tok {
				t.Errorf("k3d calls %q", calls)
			}
		})
	}
	// The state directory made a link meanwhile.
	r := newRig(t)
	r.install()
	unchanged := func(*testing.T) {}
	err := r.tr.Down(t.Context(), func(string) bool { unchanged = r.linkState(t); return true })
	wantCheck(t, err, checkRecord, "is a link")
	unchanged(t)
	if c := k3dCalls(r.calls()); len(c) != 0 {
		t.Errorf("k3d calls %q", c)
	}
}

// The state directory replaced while k3d deletes the cluster: down removes
// nothing from what is there then, whatever took its place.
func TestDownEmptiesOnlyItsOwnDirectory(t *testing.T) {
	for name, script := range map[string]string{
		"a link to a directory of the person's":     "mv STATE STATE.moved && ln -s DOCUMENTS STATE",
		"a link to the state directory's own":       "mv STATE STATE.moved && ln -s STATE.moved STATE",
		"another directory, with a lock of its own": "mv STATE STATE.moved && cp -R DOCUMENTS STATE",
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			documents := t.TempDir()
			writeFile(t, filepath.Join(documents, "letter"), "the person's")
			writeFile(t, filepath.Join(documents, sessionLockFile), "")
			r.tools.Write("on-delete", strings.NewReplacer("STATE", "'"+r.tr.dir()+"'", "DOCUMENTS", "'"+documents+"'").Replace(script))
			before := trainingtest.Files(t, documents)
			err := r.tr.Down(t.Context(), agreed)
			if err == nil || !strings.Contains(err.Error(), "was replaced while this command ran: nothing removed from it") {
				t.Errorf("down: %v", err)
			}
			if d := cmp.Diff(before, trainingtest.Files(t, documents)); d != "" {
				t.Errorf("the person's directory changed:\n%s", d)
			}
			// What stands at the path, and the directory moved away, stay whole.
			for _, p := range []string{filepath.Join(r.tr.dir(), sessionLockFile), filepath.Join(r.tr.dir()+".moved", recordFile), filepath.Join(r.tr.dir()+".moved", sessionLockFile)} {
				if _, err := os.Stat(p); err != nil {
					t.Error(err)
				}
			}
			if c := k3dCalls(r.calls()); !slices.Equal(c, []string{remove}) {
				t.Errorf("k3d calls %q", c)
			}
		})
	}
}

// A lock file with a second name is refused before anything is written in
// it, which would change the other file.
func TestSessionLockLinked(t *testing.T) {
	r := newRig(t)
	r.install()
	letter := filepath.Join(t.TempDir(), "letter")
	writeFile(t, letter, "the person's")
	_ = os.Remove(r.tr.sessionLockPath())
	if err := os.Link(letter, r.tr.sessionLockPath()); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() error{"up": r.up, cmdDown: func() error { return r.tr.Down(t.Context(), agreed) }} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "has a second name (a hard link)") {
			t.Errorf("%s: %v", name, err)
		}
		if d := cmp.Diff([]string{inspect}, r.calls()); d != "" {
			t.Errorf("%s: calls (-want +got):\n%s", name, d)
		}
	}
	if got := string(mustRead(t, letter)); got != "the person's" {
		t.Errorf("the other file now holds %q", got)
	}
}

// up on a state directory others could write in: its cache, which k3d,
// helm and cosign read, is emptied before any of them runs. One others
// could only read keeps it. An up refused by a held lock leaves the mode,
// so that the next one still sees it.
func TestUpEmptiesAnOpenCache(t *testing.T) {
	for mode, emptied := range map[os.FileMode]bool{0o770: true, 0o702: true, 0o755: false, 0o700: false} {
		r := newRig(t)
		r.install()
		planted := filepath.Join(r.tr.cacheDir(), "helm", "planted")
		if err := os.MkdirAll(filepath.Dir(planted), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, planted, "")
		chmod(t, r.tr.dir(), mode)

		held, err := r.tr.lockSession(false)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.up(); err == nil {
			t.Error("up ran while a session held the lock")
		}
		held.release()
		if fi, err := os.Stat(r.tr.dir()); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("mode %o: a refused up changed it: %v, %v", mode, fi, err)
		}

		// Closed to others before it is emptied, so that nobody fills it
		// again meanwhile.
		private := false
		r.tr.at = func(point string) {
			if point == atStatePrivate {
				private = true
				checkPrivate(t, r.tr.dir(), true)
				if _, err := os.Stat(planted); err != nil {
					t.Errorf("mode %o: emptied before the directory was closed: %v", mode, err)
				}
			}
		}
		// up stops at its prerequisites, the first calls after the lock: the
		// cache is empty already.
		r.tools.Write("fail-k3d-version", "")
		if err := r.up(); err == nil {
			t.Error("up went past a failing k3d")
		}
		if !private {
			t.Errorf("mode %o: up never closed the directory", mode)
		}
		_, err = os.Stat(planted)
		if os.IsNotExist(err) != emptied || strings.Contains(r.out.String(), "its cache is emptied") != emptied {
			t.Errorf("mode %o: the planted file: %v, out %s", mode, err, r.out)
		}
		checkPrivate(t, r.tr.dir(), true)
	}
}

// up and down on a state directory that is a link: nothing run, and the
// person's directory it leads to keeps its files and its mode.
func TestUpDownRefuseALinkedState(t *testing.T) {
	for _, up := range []bool{true, false} {
		r := newRig(t)
		r.install()
		unchanged := r.linkState(t)
		err := error(nil)
		if up {
			err = r.up()
		} else {
			err = r.tr.Down(t.Context(), agreed)
		}
		wantCheck(t, err, checkRecord, "is a link or a file, not a directory: nothing done")
		unchanged(t)
		if d := cmp.Diff([]string{inspect}, r.calls()); d != "" {
			t.Errorf("calls (-want +got):\n%s", d)
		}
	}
}

// Check 2 failing on the cluster up has just created: k3d deletes by name,
// so nothing is deleted, by the rollback of a failed check 3 neither.
func TestUpDeletesNothingItDoesNotOwn(t *testing.T) {
	r := newRig(t)
	r.tools.Write("create-nodes", r.api.Containers("someone-else", trainingtest.Token))
	wantCheck(t, r.up(), checkOwner, notOurs)
	if d := cmp.Diff([]string{create, getKube}, k3dCalls(r.calls())); d != "" {
		t.Errorf("k3d calls (-want +got):\n%s", d)
	}

	r = newRig(t)
	r.onPort(closedPort(t))
	r.tools.Write("create-more", "mine\trunning\t\t\t"+trainingtest.Made)
	wantCheck(t, r.up(), checkServer, "could not be deleted: check 2 of the training guard failed")
	if d := cmp.Diff([]string{create, getKube}, k3dCalls(r.calls())); d != "" {
		t.Errorf("k3d calls (-want +got):\n%s", d)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // G304: the test's own files
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// gone: no container of the cluster is left.
func (r *rig) gone() { _ = os.Remove(filepath.Join(r.fake, "nodes")) }

func (r *rig) kubeconfigAsItWas(t *testing.T) {
	t.Helper()
	if got := string(mustRead(t, r.tr.Kubeconfig())); got != "as it was" {
		t.Error("a failed check changed the state directory's kubeconfig")
	}
}

func (r *rig) stateGone(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(r.tr.dir()); !os.IsNotExist(err) {
		t.Errorf("the state directory is still there: %v", err)
	}
}

// Check 4 failing on a running cluster leaves the state's kubeconfig.
func TestUpWithoutTheDemo(t *testing.T) {
	r := newRigOn(t, trainingtest.NewAPI(t, answering(404, `{"kind":"Status"}`)))
	r.install()
	writeFile(t, r.tr.Kubeconfig(), "as it was")
	wantCheck(t, r.up(), checkDemo, "has no TakeCareDemo")
	r.kubeconfigAsItWas(t)
	if len(r.api.Requests()) != 1 || len(r.opened) != 0 {
		t.Errorf("requests %q, opened %q", r.api.Requests(), r.opened)
	}
}

// Check 3 failing on the cluster up has just created, after the
// handshake's bounded retries: the cluster, its record and a previous
// cluster's kubeconfig are deleted, and the person's own kubeconfig, which
// k3d cluster delete would rewrite, is not touched, by down neither.
func TestUpRollsBackACreatedCluster(t *testing.T) {
	another := trainingtest.NewAPI(t, nil)
	for name, setup := range map[string]func(r *rig){
		"nothing listening":        func(r *rig) { r.onPort(closedPort(t)) },
		"a listener of another CA": func(r *rig) { r.onPort(another.Port) },
		"a kubeconfig without a CA": func(r *rig) {
			r.tools.Write("kubeconfig", strings.Replace(r.api.Kubeconfig(), "certificate-authority-data: ", `certificate-authority-data: "" #`, 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			r.gone()
			setup(r)
			home := r.home(t)
			before := trainingtest.Files(t, home)
			startedAt := time.Now()
			wantCheck(t, r.up(), checkServer, "the k3d cluster takecare-training just created was deleted")
			if name != "a kubeconfig without a CA" && time.Since(startedAt) < startingWait {
				t.Error("the handshake was not tried again")
			}
			if d := cmp.Diff([]string{create, getKube, remove}, k3dCalls(r.calls())); d != "" {
				t.Errorf("k3d calls (-want +got):\n%s", d)
			}
			for _, p := range []string{r.tr.recordPath(), r.tr.Kubeconfig()} {
				if _, err := os.Stat(p); !os.IsNotExist(err) {
					t.Errorf("%s stays: %v", p, err)
				}
			}
			if d := cmp.Diff(before, trainingtest.Files(t, home)); d != "" {
				t.Errorf("the person's home changed:\n%s", d)
			}
			if len(another.Requests())+len(r.api.Requests()) != 0 {
				t.Error("a request was sent")
			}
		})
	}
	r := newRig(t)
	r.install()
	home := r.home(t)
	before := trainingtest.Files(t, home)
	if err := r.tr.Down(t.Context(), agreed); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(before, trainingtest.Files(t, home)); d != "" {
		t.Errorf("down changed the person's home:\n%s", d)
	}
}

// onPort has k3d publish the API server on port, where another one is.
func (r *rig) onPort(port string) {
	r.tools.Write("port", port)
	r.tools.Write("kubeconfig", strings.Replace(r.api.Kubeconfig(), r.api.Port, port, 1))
}

// home gives the rig a home whose kubeconfig has the cluster's entries.
func (r *rig) home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ".kube", "config"), "clusters:\n- name: k3d-"+DefaultName+"\ncurrent-context: k3d-"+DefaultName+"\n")
	r.tr.Environ = append(r.tr.Environ, "HOME="+home, "KUBECONFIG="+filepath.Join(home, ".kube", "config"))
	return home
}

// k3d cluster create failing: nothing of the cluster is left, so its
// record goes too and the next up starts afresh; with a container left, the
// record stays, for down.
func TestUpCreateFails(t *testing.T) {
	r := newRig(t)
	r.tools.Write("create-fails", "")
	if err := r.up(); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Fatalf("up: %v", err)
	}
	if _, err := os.Stat(r.tr.recordPath()); !os.IsNotExist(err) {
		t.Errorf("the record of a cluster that never was stays: %v", err)
	}
	_ = os.Remove(filepath.Join(r.fake, "create-fails"))
	if err := r.up(); err != nil {
		t.Errorf("the next up: %v", err)
	}
}

// up and down hold the session lock for their whole run, up from before
// its prerequisites: a held one stops them with no k3d, helm or cosign
// call, and nothing made in the state directory.
func TestSessionLockHeld(t *testing.T) {
	r := newRig(t)
	r.install()
	held, err := r.tr.lockSession(false)
	if err != nil {
		t.Fatal(err)
	}
	before := trainingtest.Files(t, r.tr.dir())
	for name, run := range map[string]func() error{"up": r.up, cmdDown: func() error { return r.tr.Down(t.Context(), agreed) }} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "process 1, started at 2026-11-30T12:00:00Z,") || !strings.Contains(err.Error(), "an earlier run") {
			t.Errorf("%s while a session runs: %v", name, err)
		}
		if d := cmp.Diff([]string{inspect}, r.calls()); d != "" {
			t.Errorf("%s: calls (-want +got):\n%s", name, d)
		}
	}
	if d := cmp.Diff(before, trainingtest.Files(t, r.tr.dir())); d != "" {
		t.Errorf("the state directory changed:\n%s", d)
	}
	// The other commands touch nothing a session holds: they run.
	if err := r.tr.Reset(t.Context()); err != nil {
		t.Errorf("reset while a session runs: %v", err)
	}
	held.release()

	// During up's waits and down's question, a session cannot start.
	probe := func(when string) {
		if s, err := r.tr.lockSession(false); err == nil {
			s.release()
			t.Errorf("a session started %s", when)
		} else if !strings.Contains(err.Error(), "another takecare training") {
			t.Errorf("%s: %v", when, err)
		}
	}
	resolve := r.tr.Resolve
	r.tr.Resolve = func(ctx context.Context, repo, tag string) (string, error) {
		probe("during up's signature checks")
		return resolve(ctx, repo, tag)
	}
	if err := r.up(); err != nil {
		t.Fatal(err)
	}
	if err := r.tr.Down(t.Context(), func(string) bool { probe("while down asks"); return true }); err != nil {
		t.Fatal(err)
	}
}

// A lock error that is not "held by another" stops the command too: here,
// a lock file that is a directory.
func TestSessionLockError(t *testing.T) {
	r := newRig(t)
	r.install()
	_ = os.Remove(r.tr.sessionLockPath())
	if err := os.Mkdir(r.tr.sessionLockPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() error{"up": r.up, cmdDown: func() error { return r.tr.Down(t.Context(), agreed) }} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "open the session lock") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if c := callsTo(r.calls(), "k3d "); len(c) != 0 {
		t.Errorf("k3d calls %q", c)
	}
}

// down against an up and a session that open the lock file before down
// unlinks it, and lock it once down has closed it: each finds the path
// changed and stops. An up that starts after the unlink makes a state
// directory of its own, which down leaves.
func TestTrainingLockInterleaving(t *testing.T) {
	for name, open := range map[string]func(r *rig) error{
		"up":      func(r *rig) error { return r.up() },
		"session": func(r *rig) error { _, err := r.tr.lockSession(false); return err },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			downer := *r.tr
			r.tr.at = func(point string) {
				if point == atSessionOpened {
					r.tr.at = nil
					if err := downer.Down(t.Context(), agreed); err != nil {
						t.Errorf("down: %v", err)
					}
				}
			}
			err := open(r)
			if err == nil || !strings.Contains(err.Error(), "was replaced while this command took it") {
				t.Errorf("%s on an unlinked lock: %v", name, err)
			}
			if c := k3dCalls(r.calls()); !slices.Equal(c, []string{remove}) {
				t.Errorf("k3d calls %q", c)
			}
			r.stateGone(t)
		})
	}
	r := newRig(t)
	r.install()
	upper := *r.tr
	r.tr.at = func(point string) {
		if point == atSessionUnlinked {
			if err := upper.Up(t.Context(), []byte(testModelKey)); err != nil {
				t.Errorf("an up after the unlink: %v", err)
			}
		}
	}
	if err := r.tr.Down(t.Context(), agreed); err != nil {
		t.Fatal(err)
	}
	if rec := r.record(); rec.Token == trainingtest.Token || !strings.Contains(r.out.String(), "the state directory stays") {
		t.Errorf("down removed what another up made: record %+v, out %s", rec, r.out)
	}
}

// A sweep removes the run directories killed runs left, keeps a running
// command's, one between its making and its lock included, and creates
// nothing.
func TestRunDirectorySweep(t *testing.T) {
	r := newRig(t)
	r.install()
	ctx := t.Context()
	guard := func() {
		t.Helper()
		if _, err := r.tr.Guard(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Nothing to sweep: nothing touched.
	before := trainingtest.Files(t, r.tr.dir())
	guard()
	if d := cmp.Diff(before, trainingtest.Files(t, r.tr.dir())); d != "" {
		t.Errorf("a healthy guard changed the state directory:\n%s", d)
	}
	leave := func(name string) string {
		dir := filepath.Join(r.tr.dir(), name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "kubeconfig"), "a killed run's")
		return dir
	}
	left := leave("run-1")
	writeFile(t, filepath.Join(left, runLockFile), "")
	unlocked, half := leave("run-2"), leave("run-3"+sweptSuffix)
	// Without runs.lock, the sweep ends there and creates none.
	guard()
	if _, err := os.Stat(r.tr.runsLockPath()); !os.IsNotExist(err) {
		t.Errorf("a sweep created runs.lock: %v", err)
	}
	if len(r.tr.runDirs()) != 3 {
		t.Errorf("swept without runs.lock: %q", r.tr.runDirs())
	}
	writeFile(t, r.tr.runsLockPath(), "")
	// A failed guard sweeps nothing.
	r.tools.Write("nodes", r.api.Containers("someone-else", ""))
	if _, err := r.tr.Guard(ctx); err == nil || len(r.tr.runDirs()) != 3 {
		t.Errorf("a failed guard: %v, left %q", err, r.tr.runDirs())
	}
	r.tools.Write("nodes", r.api.Containers(trainingtest.Token, trainingtest.Token))
	err := r.tr.withRunDir(ctx, func(running string) error {
		guard()
		if d := cmp.Diff([]string{running}, r.tr.runDirs()); d != "" {
			t.Errorf("after a sweep, without %s, %s and %s (-want +got):\n%s", left, unlocked, half, d)
		}
		return nil
	})
	if err != nil || len(r.tr.runDirs()) != 0 {
		t.Errorf("%v, left %q", err, r.tr.runDirs())
	}

	// A maker stopped between the directory's making and its lock: a sweep
	// started meanwhile waits for it, and keeps the directory.
	swept := make(chan struct{})
	r.tr.at = func(point string) {
		if point != atRunDirMade {
			return
		}
		sweeper := *r.tr
		sweeper.at = nil
		dirs := sweeper.runDirs()
		go func() { defer close(swept); sweeper.sweep(ctx) }()
		select {
		case <-swept:
			t.Error("the sweep did not wait for the maker")
		case <-time.After(300 * time.Millisecond):
		}
		if len(dirs) != 1 || len(trainingtest.Files(t, dirs[0])) != 1 {
			t.Errorf("something was written before the lock: %q", trainingtest.Files(t, dirs[0]))
		}
	}
	err = r.tr.withRunDir(ctx, func(dir string) error {
		<-swept
		_, err := os.Stat(dir)
		return err
	})
	if err != nil {
		t.Errorf("the maker's directory was swept: %v", err)
	}

	// A directory removed before its lock (runs.lock replaced meanwhile):
	// the maker sees its path changed, and makes another one.
	made := 0
	r.tr.at = func(string) {
		if made++; made == 1 {
			for _, dir := range r.tr.runDirs() {
				if err := os.RemoveAll(dir); err != nil {
					t.Error(err)
				}
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Error(err)
				}
			}
		}
	}
	if err := r.tr.withRunDir(ctx, func(string) error { return nil }); err != nil || made != 2 {
		t.Errorf("made %d directories: %v", made, err)
	}
}

// A run directory whose removal fails is removed again, once: what made the
// first one fail, a sweep's lock file made meanwhile, happens once. One
// that still fails is an error, never silent.
func TestRunDirectoryRemovedAgain(t *testing.T) {
	if runtime.GOOS == goosWindows || os.Geteuid() == 0 {
		t.Skip("a directory's mode does not stop its removal here")
	}
	for name, heals := range map[string]bool{"once": true, "twice": false} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			var stuck string
			retries := 0
			r.tr.at = func(point string) {
				if point != atRunDirLeft {
					return
				}
				retries++
				if heals {
					chmod(t, stuck, 0o700)
				}
			}
			err := r.tr.withRunDir(t.Context(), func(dir string) error {
				stuck = filepath.Join(dir, "stuck")
				if err := os.Mkdir(stuck, 0o700); err != nil {
					return err
				}
				writeFile(t, filepath.Join(stuck, "f"), "")
				chmod(t, stuck, 0o500)
				return nil
			})
			if (err == nil) != heals || retries != 1 || len(r.tr.runDirs()) != map[bool]int{true: 0, false: 1}[heals] {
				t.Errorf("%v after %d retries, left %q", err, retries, r.tr.runDirs())
			}
			if !heals {
				chmod(t, stuck, 0o700) // for the test's own cleanup
			}
		})
	}
}

// Every file and directory the command writes in the state directory is
// its owner's only.
func TestStateDirectoryIsPrivate(t *testing.T) {
	r := newRig(t)
	if err := r.up(); err != nil {
		t.Fatal(err)
	}
	checkPrivate(t, r.tr.dir(), true)
	for _, name := range []string{recordFile, kubeconfigFile, sessionLockFile, runsLockFile} {
		checkPrivate(t, filepath.Join(r.tr.dir(), name), false)
	}
	if b := r.lockContent(); !strings.Contains(b, `"pid":`) || !strings.Contains(b, "2026-11-30T12:00:00Z") {
		t.Errorf("the lock file holds %q", b)
	}
}
