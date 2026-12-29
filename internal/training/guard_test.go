// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/training/trainingtest"
)

// wantCheck fails unless err is the failure of check c, saying want.
func wantCheck(t *testing.T, err error, c check, want string) {
	t.Helper()
	var g *GuardError
	if !errors.As(err, &g) || g.check != c || !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want check %d saying %q", err, int(c), want)
	}
}

// contextNamed is docker context inspect's answer for one context.
func contextNamed(name, endpoint string) string {
	return `[{"Name":"` + name + `","Endpoints":{"docker":{"Host":"` + endpoint + `"}}}]`
}

// Check 0 resolves the endpoint as the Docker CLI does and accepts only a
// socket or a pipe of this machine, before any other call.
func TestGuardRefusesARemoteDocker(t *testing.T) {
	for _, tc := range []struct {
		name, host, context, answer string
		want                        string // "" accepts
		calls                       []string
	}{
		{name: "the default context", calls: []string{inspect}},
		{name: "a local DOCKER_HOST", host: "unix:///run/user/1000/docker.sock"},
		{name: "DOCKER_HOST wins over DOCKER_CONTEXT", host: "unix:///run/docker.sock", context: "far", answer: contextNamed("far", "tcp://far:2376")},
		{name: "tcp DOCKER_HOST", host: "tcp://127.0.0.1:2375", want: `DOCKER_HOST names the Docker endpoint "tcp://127.0.0.1:2375"`},
		{name: "ssh DOCKER_HOST", host: "ssh://someone:" + "word@far", want: `the Docker endpoint "ssh://far…"`},
		{name: "a remote context by name", context: "far", answer: contextNamed("far", "ssh://far"), want: `the Docker context "far" (DOCKER_CONTEXT)`, calls: []string{inspect}},
		{name: "a remote current context", answer: contextNamed("far", "tcp://far:2376"), want: `the current Docker context "far"`, calls: []string{inspect}},
		{name: "a context without an endpoint", answer: contextNamed("k", ""), want: "names no endpoint", calls: []string{inspect}},
		{name: "an answer that is not JSON", answer: "none", want: "cannot be resolved", calls: []string{inspect}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			if tc.answer != "" {
				r.tools.Write("context", tc.answer)
			}
			for k, v := range map[string]string{dockerHostEnv: tc.host, dockerContextEnv: tc.context} {
				if v != "" {
					r.tr.Environ = append(r.tr.Environ, k+"="+v)
				}
			}
			h, err := r.tr.localHost(t.Context())
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				if tc.host != "" && h.endpoint != resolvedEndpoint(tc.host) {
					t.Errorf("endpoint %q", h.endpoint)
				}
			} else {
				wantCheck(t, err, checkDocker, tc.want)
			}
			if d := cmp.Diff(tc.calls, r.calls()); d != "" {
				t.Errorf("calls (-want +got):\n%s", d)
			}
		})
	}
	r := newRig(t)
	r.tr.Environ = []string{"PATH=" + t.TempDir()}
	_, err := r.tr.localHost(t.Context())
	wantCheck(t, err, checkDocker, installPages[docker])

	for endpoint, ok := range map[string]bool{
		localSocket: true, "npipe:////./pipe/docker_engine": true, `npipe://\\.\pipe\docker_engine`: true,
		"unix://": false, "unix:///": false, "unix://docker.sock": false, "unix:///run/../x.sock": false,
		"npipe:////far/pipe/docker_engine": false, "npipe:////./pipe/": false, "npipe:////./pipe/../UNC/far/pipe/docker": false,
		`npipe:////./pipe/..\UNC\far\pipe\docker`: false, "tcp://127.0.0.1:2375": false, "ssh://far": false, "http://127.0.0.1": false,
		"fd://": false, "/var/run/docker.sock": false, "": false,
	} {
		if localEndpoint(endpoint) != ok {
			t.Errorf("localEndpoint(%q) = %v", endpoint, !ok)
		}
	}

	// What a refusal prints of an endpoint: its scheme and its host only.
	for endpoint, want := range map[string]string{
		"tcp://far:2376": "tcp://far:2376", "far:2375": "far:2375", "ssh://u:word@far": "ssh://far…", "u:word@far": "far…",
		"ssh://u@far/x?k=word#word": "ssh://far…", "tcp://far?k=word": "tcp://far…", "ssh://u:wo/word@far": "ssh://…",
		"tcp://far?k=word@word": "tcp://…", "u:word@far://x": "far:…", "u:word://x@far": "…", "word://far": "word://far", "npipe:////far/pipe/x": "npipe://…", "/run/x.sock": "…",
	} {
		if got := redact(endpoint); got != want {
			t.Errorf("redact(%q) = %q, want %q", endpoint, got, want)
		}
	}
}

// The endpoint a record holds: two names of one socket are one, and a link
// pointed at another Docker since is another one.
func TestResolvedEndpoint(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "docker.sock")
	for _, name := range []string{"a.sock", "b.sock"} {
		writeFile(t, filepath.Join(dir, name), "")
		_ = os.Remove(link)
		if err := os.Symlink(filepath.Join(dir, name), link); err != nil {
			t.Fatal(err)
		}
		want := "unix://" + filepath.Join(real, name)
		for _, p := range []string{link, filepath.Join(dir, name)} {
			if got := resolvedEndpoint("unix://" + p); got != want {
				t.Errorf("resolvedEndpoint(%s) = %s, want %s", p, got, want)
			}
		}
	}
	if got := resolvedEndpoint("unix:///none/x.sock"); got != "unix:///none/x.sock" {
		t.Errorf("a missing socket: %s", got)
	}
	if a, b := resolvedEndpoint(`npipe://\\.\pipe\Docker_Engine`), resolvedEndpoint("npipe:////./pipe/docker_engine"); a != b {
		t.Errorf("one pipe has two names: %s, %s", a, b)
	}
}

// Check 0 refuses a socket behind a link that leads nowhere, the socket
// itself or a directory on its way: it could lead to another Docker later.
// Only docker context inspect may have run, and here not even that.
func TestGuardRefusesADanglingSocket(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), link); err != nil {
		t.Fatal(err)
	}
	for _, socket := range []string{link, filepath.Join(link, "run", "docker.sock")} {
		r := newRig(t)
		r.install()
		r.tr.Environ = append(r.tr.Environ, dockerHostEnv+"=unix://"+socket)
		_, err := r.tr.localHost(t.Context())
		wantCheck(t, err, checkDocker, "a Docker socket whose link cannot be resolved")
		if calls := r.calls(); len(calls) != 0 {
			t.Errorf("%s: calls %q", socket, calls)
		}
	}
	// A socket that is not there, behind no link: Docker does not run.
	missing := "unix://" + filepath.Join(dir, "run", "docker.sock")
	if got, err := followSocket(missing); err != nil || got != missing {
		t.Errorf("a missing socket: %s, %v", got, err)
	}
}

// Check 0 follows the socket's links once: every later docker and k3d call
// stays on that socket when the link is pointed at another one meanwhile.
func TestTheSocketIsResolvedOnce(t *testing.T) {
	r := newRig(t)
	r.install()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link, first := filepath.Join(dir, "docker.sock"), filepath.Join(dir, "first.sock")
	writeFile(t, first, "")
	writeFile(t, filepath.Join(dir, "second.sock"), "")
	if err := os.Symlink(first, link); err != nil {
		t.Fatal(err)
	}
	r.tr.Environ = append(r.tr.Environ, dockerHostEnv+"=unix://"+link)
	err = r.tr.Down(t.Context(), func(string) bool {
		_ = os.Remove(link)
		return os.Symlink(filepath.Join(dir, "second.sock"), link) == nil
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := r.calls()
	for _, c := range calls {
		if strings.HasPrefix(c, "docker ") && !strings.HasPrefix(c, "docker --host unix://"+first+" ps ") {
			t.Errorf("ran %q", c)
		}
	}
	env := string(mustRead(t, filepath.Join(r.fake, "env")))
	if len(calls) != 3 || strings.Count(env, "\n"+dockerHostEnv+"=unix://"+first+"\n") != 1 || strings.Contains(env, "second.sock") {
		t.Errorf("calls %q, want two docker ps and one k3d on the first socket; environments:\n%s", calls, env)
	}
}

// A record naming another Docker endpoint, no node on this one: the
// guard's own refusal, after docker ps, names the command the person typed.
func TestGuardOnAnotherDocker(t *testing.T) {
	r := newRig(t)
	r.install()
	r.gone()
	r.tr.Command = "follow"
	rec := r.record()
	rec.Endpoint = "unix:///run/other.sock"
	if err := r.tr.saveRecord(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	_, err := r.tr.Guard(t.Context())
	wantCheck(t, err, checkOwner, "created on the Docker endpoint unix:///run/other.sock and has no node on this one, "+trainingtest.Endpoint()+": nothing done")
	wantCheck(t, err, checkOwner, "then run takecare training follow. If")
	if c := r.calls(); len(c) != 2 || len(r.api.Requests()) != 0 {
		t.Errorf("calls %q, requests %q", c, r.api.Requests())
	}
}

// Every command but up and down: a state directory that is a link, or that
// others may open, and a kubeconfig others may read or not made yet, stop
// it with nothing changed; the message says what to run.
func TestGuardChecksTheStateDirectory(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, r *rig)
		check check
		want  string
		ps    bool // docker ps ran first
	}{
		{"a link", func(t *testing.T, r *rig) { r.linkState(t) }, checkRecord, "is a link or a file, not a directory", false},
		{"a file", func(t *testing.T, r *rig) {
			_ = os.RemoveAll(r.tr.dir())
			writeFile(t, r.tr.dir(), "")
		}, checkRecord, "is a link or a file, not a directory", false},
		{"open to others", func(t *testing.T, r *rig) { chmod(t, r.tr.dir(), 0o750) }, checkRecord, "chmod 700 '", false},
		{"others can write", func(t *testing.T, r *rig) { chmod(t, r.tr.dir(), 0o720) }, checkRecord, "run takecare training up, which empties its cache", false},
		{"a kubeconfig open to others", func(t *testing.T, r *rig) { chmod(t, r.tr.Kubeconfig(), 0o604) }, checkServer, "chmod 600 '", true},
		{"no kubeconfig yet", func(_ *testing.T, r *rig) { _ = os.Remove(r.tr.Kubeconfig()) }, checkServer, "takecare training up finishes it", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == goosWindows && strings.Contains(tc.name, "others") { // each row of a mode
				t.Skip("Windows has access control lists instead of modes")
			}
			r := newRig(t)
			r.install()
			tc.setup(t, r)
			before := trainingtest.Files(t, r.tr.StateBase)
			_, err := r.tr.Guard(t.Context())
			wantCheck(t, err, tc.check, tc.want)
			if calls := r.calls(); calls[0] != inspect || (len(calls) == 2) != tc.ps || len(calls) > 2 {
				t.Errorf("calls %q", calls)
			}
			if d := cmp.Diff(before, trainingtest.Files(t, r.tr.StateBase)); d != "" || len(r.api.Requests()) != 0 {
				t.Errorf("a request was sent, or the state changed:\n%s", d)
			}
		})
	}
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// linkState moves the state directory's content to a directory of the
// person's, open to their group, and leaves a link to it: the returned
// check fails when that directory changed.
func (r *rig) linkState(t *testing.T) (unchanged func(t *testing.T)) {
	t.Helper()
	target := filepath.Join(t.TempDir(), "documents")
	if err := os.Rename(r.tr.dir(), target); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(target, "letter"), "the person's")
	chmod(t, target, 0o750)
	if err := os.Symlink(target, r.tr.dir()); err != nil {
		t.Fatal(err)
	}
	before := trainingtest.Files(t, target)
	return func(t *testing.T) {
		t.Helper()
		if d := cmp.Diff(before, trainingtest.Files(t, target)); d != "" {
			t.Errorf("the link's target changed:\n%s", d)
		}
		if fi, err := os.Stat(target); err != nil || runtime.GOOS != goosWindows && fi.Mode().Perm() != 0o750 {
			t.Errorf("the link's target has another mode: %v, %v", fi, err)
		}
	}
}

// Check 2 before a deletion: k3d deletes every container labeled app=k3d
// with the cluster's name, so down refuses while one of them is not the
// command's, k3d's tools container aside.
func TestDownRefusesOtherContainers(t *testing.T) {
	const tools = "k3d-" + DefaultName + "-tools"
	for _, tc := range []struct {
		name, line string
		refused    bool
	}{
		{"a node added without a role", "mine\trunning\t\t\t\tk3d", true},
		{"another container with no role", "mine\trunning\tnoRole\t\t\tk3d", true},
		{"a tools container's name, another role", tools + "\trunning\tother\t\t\tk3d", true},
		{"another token", "mine\trunning\tnoRole\tsomeone-else\t\tk3d", true},
		{"a registry", "mine\trunning\tregistry\t\t\tk3d", true},
		{"a registry of another token", "mine\texited\tregistry\tsomeone-else\t\tk3d", true},
		{"k3d's tools container", tools + "\trunning\tnoRole\t\t\tk3d", false},
		{"a container k3d did not make", "mine\trunning\t\t\t\t", false},
		{"one with the token", "mine\trunning\tnoRole\t" + trainingtest.Token + "\t\tk3d", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			r.tools.Write("nodes", r.api.Containers(trainingtest.Token, trainingtest.Token)+tc.line+"\n")
			before := trainingtest.Files(t, r.tr.dir())
			asked := false
			err := r.tr.Down(t.Context(), func(string) bool { asked = true; return true })
			deleted := k3dCalls(r.calls())
			if !tc.refused {
				if err != nil || !slices.Equal(deleted, []string{remove}) {
					t.Errorf("down: %v, %q", err, deleted)
				}
				return
			}
			name, _, _ := strings.Cut(tc.line, "\t")
			wantCheck(t, err, checkOwner, "containers takecare did not create: "+name+": nothing deleted")
			wantCheck(t, err, checkOwner, "docker rm -f -v "+name+"), then run takecare training down")
			if d := cmp.Diff(before, trainingtest.Files(t, r.tr.dir())); d != "" || len(deleted) != 0 || asked {
				t.Errorf("asked %v, deleted %q, changed:\n%s", asked, deleted, d)
			}
		})
	}
}

// Check 1: without a record, or with one an earlier version made, nothing
// but docker context inspect ran, and the message says what to run.
func TestGuardRefusesWithoutRecord(t *testing.T) {
	old := `{"name":"` + DefaultName + `","token":"tok","charts":{"takecare":"sha256:x"}}`
	for _, tc := range []struct {
		name, record, cluster, want string
	}{
		{"no record", "", DefaultName, "no training cluster takecare-training was created by takecare"},
		{"an earlier version's record", old, DefaultName, "made by an earlier version of takecare, or by an up stopped while it created the cluster): run takecare training down, then takecare training up"},
		{"another name", strings.ReplaceAll(old, DefaultName, "lab"), "lab", "run takecare training down --name lab, then takecare training up --name lab"},
		{"another cluster's record", strings.ReplaceAll(old, DefaultName, "lab"), DefaultName, "does not record the cluster"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.tr.Name = tc.cluster
			r.install()
			if tc.record == "" {
				_ = os.Remove(r.tr.recordPath())
			} else {
				writeFile(t, r.tr.recordPath(), tc.record)
			}
			_, err := r.tr.Guard(t.Context())
			wantCheck(t, err, checkRecord, tc.want)
			if d := cmp.Diff([]string{inspect}, r.calls()); d != "" {
				t.Errorf("calls (-want +got):\n%s", d)
			}
			if got := r.api.Requests(); len(got) != 0 {
				t.Errorf("requests %q", got)
			}
		})
	}
}

// Check 2, for the guard and for down, on a record with and without a CA
// digest.
func TestGuardRefusesForeignOwnerToken(t *testing.T) {
	const tok, other = trainingtest.Token, "someone-else"
	secondLB := "k3d-y-serverlb\trunning\tloadbalancer\ttok\t" + trainingtest.Made
	for _, tc := range []struct {
		name  string
		nodes func(a *trainingtest.API) string
		old   bool   // a record without a CA digest
		want  string // "" passes check 2
	}{
		{"the command's own", func(a *trainingtest.API) string { return a.Containers(tok, tok) }, false, ""},
		{"another token", func(a *trainingtest.API) string { return a.Containers(other, tok) }, false, "k3d-x-server-0, k3d-x-agent-0"},
		{"a node without a token", func(a *trainingtest.API) string {
			return strings.Replace(a.Containers(tok, tok), "agent\ttok", "agent\t", 1)
		}, false, "label of k3d-x-agent-0"},
		{noLB, func(a *trainingtest.API) string {
			return strings.Join(strings.SplitAfter(a.Containers(tok, tok), "\n")[:2], "")
		}, false, noLB},
		{"two load balancers", func(a *trainingtest.API) string { return a.Containers(tok, tok) + secondLB }, false, "2 load balancers, want one: k3d-x-serverlb, k3d-y-serverlb"},
		{"a load balancer without a token", func(a *trainingtest.API) string { return a.Containers(tok, "") }, false, lbNamed},
		{"a load balancer of another", func(a *trainingtest.API) string { return a.Containers(tok, other) }, false, lbNamed},
		{"an earlier version's, no token on the load balancer", func(a *trainingtest.API) string { return a.Containers(tok, "") }, true, ""},
		{"an earlier version's, a load balancer of another", func(a *trainingtest.API) string { return a.Containers(tok, other) }, true, lbNamed},
		{"an earlier version's, two load balancers", func(a *trainingtest.API) string { return a.Containers(tok, "") + secondLB }, true, "2 load balancers"},
		{"an earlier version's, no load balancer", func(a *trainingtest.API) string {
			return strings.Join(strings.SplitAfter(a.Containers(tok, tok), "\n")[:2], "")
		}, true, noLB},
		{"an earlier version's, another token", func(a *trainingtest.API) string { return a.Containers(other, "") }, true, "k3d-x-server-0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			if tc.old {
				r.oldRecord()
			}
			r.tools.Write("nodes", tc.nodes(r.api))
			_, err := r.tr.Guard(t.Context())
			switch {
			case tc.old:
				wantCheck(t, err, checkRecord, "earlier version")
			case tc.want == "":
				if err != nil {
					t.Error(err)
				}
			default:
				wantCheck(t, err, checkOwner, tc.want)
			}
			if tc.want != "" && len(r.api.Requests()) != 0 {
				t.Errorf("requests %q", r.api.Requests())
			}
			r.calls()
			before := trainingtest.Files(t, r.tr.dir())
			err = r.tr.Down(t.Context(), func(string) bool { return true })
			deleted := callsTo(r.calls(), "k3d ")
			if tc.want == "" {
				if err != nil || !slices.Equal(deleted, []string{"k3d cluster delete " + DefaultName}) {
					t.Errorf("down: %v, %q", err, deleted)
				}
				return
			}
			wantCheck(t, err, checkOwner, tc.want)
			if d := cmp.Diff(before, trainingtest.Files(t, r.tr.dir())); d != "" || len(deleted) != 0 {
				t.Errorf("a refused down called %q and changed (-before +after):\n%s", deleted, d)
			}
		})
	}
	// The containers to remove by hand include k3d's tools container, which
	// would stop the next up.
	t.Run("no load balancer, k3d's tools container", func(t *testing.T) {
		r := newRig(t)
		r.install()
		r.tools.Write("nodes", strings.Join(strings.SplitAfter(r.api.Containers(tok, tok), "\n")[:2], "")+"k3d-x-tools\trunning\tnoRole\t\t"+trainingtest.Made)
		_, err := r.tr.Guard(t.Context())
		wantCheck(t, err, checkOwner, "docker rm -f -v k3d-x-server-0 k3d-x-agent-0 k3d-x-tools")
	})
	// Without a token, the load balancer may still be the person's to delete;
	// with another one's, no line tells how to.
	for lb, line := range map[string]bool{"": true, other: false} {
		r := newRig(t)
		r.install()
		r.tools.Write("nodes", r.api.Containers(tok, lb))
		_, err := r.tr.Guard(t.Context())
		if got := strings.Contains(fmt.Sprint(err), "It carries none: if this cluster is yours to delete, remove its containers yourself (docker rm -f -v k3d-x-server-0 k3d-x-agent-0 k3d-x-serverlb), then run takecare training down"); got != line {
			t.Errorf("a load balancer of token %q: %v", lb, err)
		}
	}
	// A load balancer of the command's own, alone: down's case is a row of
	// TestTrainingUpDownStates.
	t.Run("no node", func(t *testing.T) {
		r := newRig(t)
		r.install()
		r.tools.Write("nodes", strings.SplitAfter(r.api.Containers(tok, tok), "\n")[2])
		_, err := r.tr.Guard(t.Context())
		wantCheck(t, err, checkOwner, "has no server or agent node")
	})
}

// oldRecord makes the record one of an earlier version, which had neither
// a CA digest nor a lock file beside it.
func (r *rig) oldRecord() {
	r.t.Helper()
	writeFile(r.t, r.tr.recordPath(), `{"name":"`+r.tr.Name+`","token":"`+trainingtest.Token+`"}`)
}

// serverRow changes what check 3 reads: the kubeconfig, or docker ps's.
type serverRow struct {
	name       string
	kubeconfig func(kc string) string
	nodes      func(ps string) string
	want       string
}

func checkServerRows(t *testing.T, rows []serverRow) {
	t.Helper()
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			if tc.kubeconfig != nil {
				kc := tc.kubeconfig(r.api.Kubeconfig())
				if kc == r.api.Kubeconfig() {
					t.Fatal("the row changes nothing")
				}
				writeFile(t, r.tr.Kubeconfig(), kc)
			}
			if tc.nodes != nil {
				ps := r.api.Containers(trainingtest.Token, trainingtest.Token)
				if tc.nodes(ps) == ps {
					t.Fatal("the row changes nothing")
				}
				r.tools.Write("nodes", tc.nodes(ps))
			}
			_, err := r.tr.Guard(t.Context())
			wantCheck(t, err, checkServer, tc.want)
			if got := r.api.Requests(); len(got) != 0 {
				t.Errorf("the server got %q", got)
			}
			if err == nil {
				return // wantCheck said it
			}
			if strings.Contains(err.Error(), "LS0t") || strings.Contains(err.Error(), "PRIVATE KEY") {
				t.Errorf("the refusal quotes the kubeconfig's key: %v", err)
			}
		})
	}
}

func swap(from, to string) func(string) string {
	return func(s string) string { return strings.Replace(s, from, to, 1) }
}

// Check 3: a kubeconfig naming another machine, or another address of this
// one than 127.0.0.1.
func TestGuardRefusesForeignAPIServer(t *testing.T) {
	hosts := []string{"k8s.example.com", "10.0.0.1", "0.0.0.0", "127.0.0.2", "[::1]", "[::]", "localhost", "host.docker.internal", "someone:word@127.0.0.1"}
	rows := make([]serverRow, 0, len(hosts))
	for _, host := range hosts {
		rows = append(rows, serverRow{name: host, kubeconfig: swap("https://127.0.0.1", "https://"+host), want: "the training kubeconfig names the API server"})
	}
	checkServerRows(t, rows)
}

// Check 3: a loopback API server on another port than the one Docker
// publishes for this cluster, a cluster published elsewhere than on
// 127.0.0.1, and a stopped one.
func TestGuardRefusesAPIServerOnAnotherPort(t *testing.T) {
	const names, publishes = "the training kubeconfig names the API server", "publishes the API server on"
	checkServerRows(t, []serverRow{
		{name: "another port in the kubeconfig", kubeconfig: swap("https://127.0.0.1:", "https://127.0.0.1:1"), want: names},
		{name: "another port published", nodes: swap("127.0.0.1:", "127.0.0.1:0"), want: names},
		{name: "every interface", nodes: swap("127.0.0.1:", "0.0.0.0:"), want: publishes},
		{name: "every IPv6 interface", nodes: swap("127.0.0.1:", "[::]:"), want: publishes},
		{name: "another loopback address", nodes: swap("127.0.0.1:", "127.0.0.2:"), want: publishes},
		{name: "two bindings", nodes: swap("80/tcp", "0.0.0.0:6550->6443/tcp"), want: "publishes 6443/tcp 2 times"},
		{name: "no binding", nodes: swap("->6443/tcp", "->443/tcp"), want: "publishes 6443/tcp 0 times"},
		{name: "a stopped load balancer", nodes: swap("k3d-x-serverlb\trunning", "k3d-x-serverlb\texited"), want: "is stopped (k3d-x-serverlb): takecare training up starts it"},
		{name: "a stopped cluster", nodes: func(s string) string { return strings.ReplaceAll(s, "running", "exited") },
			want: "is stopped (k3d-x-server-0, k3d-x-agent-0, k3d-x-serverlb)"},
	})
}

// Check 3: the right address and port, but not the recorded cluster, or a
// kubeconfig that weakens, redirects or runs something.
func TestGuardRefusesAnotherClusterOnTheSamePort(t *testing.T) {
	another := trainingtest.NewAPI(t, nil)
	ca64 := func(pem []byte) string { return base64.StdEncoding.EncodeToString(pem) }
	inCluster := func(line string) func(string) string {
		return swap("    certificate-authority-data:", "    "+line+"\n    certificate-authority-data:")
	}
	inUser := func(line string) func(string) string {
		return swap("    client-certificate-data:", "    "+line+"\n    client-certificate-data:")
	}
	caLine := func(kc string) string {
		_, after, _ := strings.Cut(kc, "certificate-authority-data: ")
		ca, _, _ := strings.Cut(after, "\n")
		return ca
	}
	path := func(suffix string) func(string) string {
		return func(kc string) string {
			return strings.Replace(kc, "\n    certificate-authority-data", suffix+"\n    certificate-authority-data", 1)
		}
	}
	const never, one, server = "which takecare never writes", "want one of each", "names the API server"
	checkServerRows(t, []serverRow{
		{name: "another CA", kubeconfig: func(kc string) string { return strings.Replace(kc, caLine(kc), ca64(another.CA), 1) }, want: "not the cluster takecare created"},
		{name: "two certificates", kubeconfig: func(kc string) string {
			own, _ := base64.StdEncoding.DecodeString(caLine(kc))
			return strings.Replace(kc, caLine(kc), ca64(append(own, another.CA...)), 1)
		}, want: "not exactly one certificate"},
		{name: "no certificate", kubeconfig: func(kc string) string { return strings.Replace(kc, caLine(kc), `""`, 1) }, want: "not exactly one certificate"},
		{name: "http", kubeconfig: swap("https://", "http://"), want: server},
		{name: "user information", kubeconfig: swap("https://", "https://u:p@"), want: server},
		{name: "a path", kubeconfig: path("/x"), want: server},
		{name: "a slash", kubeconfig: path("/"), want: server},
		{name: "a query", kubeconfig: path("?x"), want: server},
		{name: "a fragment", kubeconfig: path("#x"), want: server},
		{name: "insecure", kubeconfig: inCluster("insecure-skip-tls-verify: true"), want: "insecure-skip-tls-verify, " + never},
		{name: "a proxy", kubeconfig: inCluster("proxy-url: http://127.0.0.1:1"), want: "proxy-url, " + never},
		{name: "a TLS server name", kubeconfig: inCluster("tls-server-name: x"), want: "tls-server-name, " + never},
		{name: "another cluster setting", kubeconfig: inCluster("disable-compression: true"), want: moreOrLess},
		{name: "a CA path", kubeconfig: inCluster("certificate-authority: /x"), want: "certificate-authority path, " + never},
		{name: "exec", kubeconfig: inUser("exec: {apiVersion: client.authentication.k8s.io/v1, command: /bin/true, interactiveMode: Never}"), want: "exec, " + never},
		{name: "auth-provider", kubeconfig: inUser("auth-provider: {name: oidc}"), want: "auth-provider, " + never},
		{name: "a token", kubeconfig: inUser("token: t"), want: moreOrLess},
		{name: "an impersonation", kubeconfig: inUser("as: someone"), want: moreOrLess},
		{name: "no client key", kubeconfig: func(kc string) string { before, _, _ := strings.Cut(kc, "    client-key-data"); return before }, want: moreOrLess},
		{name: "an unknown field", kubeconfig: inCluster("other: x"), want: "cannot be read"},
		{name: "no cluster", kubeconfig: func(kc string) string {
			_, after, _ := strings.Cut(kc, "contexts:\n")
			return "clusters: []\ncontexts:\n" + after
		}, want: one},
		{name: "two clusters", kubeconfig: swap("clusters:\n", "clusters:\n- name: k3d-x\n  cluster: {server: https://127.0.0.1:1}\n"), want: one},
		{name: "no context", kubeconfig: swap("contexts:\n- name: k3d-x\n  context:\n    cluster: k3d-x\n    user: admin@k3d-x\n", "contexts: []\n"), want: one},
		{name: "two contexts", kubeconfig: swap("contexts:\n", "contexts:\n- name: y\n  context: {cluster: k3d-x, user: admin@k3d-x}\n"), want: one},
		{name: "no user", kubeconfig: func(kc string) string { before, _, _ := strings.Cut(kc, "users:\n"); return before }, want: one},
		{name: "two users", kubeconfig: swap("users:\n", "users:\n- name: y\n  user: {token: t}\n"), want: one},
		{name: "no current context", kubeconfig: swap("current-context: k3d-x", `current-context: ""`), want: "current context"},
		{name: "another current context", kubeconfig: swap("current-context: k3d-x", "current-context: y"), want: "current context"},
		{name: "a context of another cluster", kubeconfig: swap("    cluster: k3d-x\n", "    cluster: y\n"), want: "does not name its cluster"},
		{name: "a context of another user", kubeconfig: swap("    user: admin@k3d-x\n", "    user: y\n"), want: "does not name its cluster"},
	})

	// The recorded CA and the published port, but another server, or none,
	// on it: check 3's own handshake refuses, before any client is opened.
	for name, port := range map[string]string{"a server of another CA": another.Port, "nothing listening": closedPort(t)} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.install()
			writeFile(t, r.tr.Kubeconfig(), strings.Replace(r.api.Kubeconfig(), r.api.Port, port, 1))
			r.tools.Write("nodes", strings.Replace(r.api.Containers(trainingtest.Token, trainingtest.Token), r.api.Port, port, 1))
			_, err := r.tr.Guard(t.Context())
			wantCheck(t, err, checkServer, "does not present the training cluster's certificate")
			if n := len(r.api.Requests()) + len(another.Requests()); n != 0 {
				t.Errorf("%d requests", n)
			}
		})
	}
}

func closedPort(t *testing.T) string {
	t.Helper()
	port, err := freePort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", net.JoinHostPort(apiHost, port)); err == nil {
		_ = c.Close()
		t.Fatalf("something listens on %s", port)
	}
	return port
}

// The clients and the helm runner open only from what the guard returns:
// none opens on a Cluster nobody proved, and the package makes one, runs a
// binary, and runs helm, in one place each.
func TestTrainingClientsNeedTheGuard(t *testing.T) {
	for _, c := range []*Cluster{nil, {}} {
		_, ground := NewGround(c)
		_, view := NewView(c)
		_, writer := NewVerdictWriter(c)
		for name, err := range map[string]error{openGround: ground, openView: view, "writer": writer} {
			if err == nil || !strings.Contains(err.Error(), "not checked by the guard") {
				t.Errorf("%s opened: %v", name, err)
			}
		}
	}
	// Who may call or build each of these, by function.
	allowed := map[string][]string{
		"Cluster{}":      {roleServer},
		"host{}":         {"localHost"},
		"CommandContext": {"exec"},
		"runHelm":        {"helm", "toolVersion"},
		roleServer:       {"Guard", "create", "upCluster"},
		"k3dIn":          {"k3d", "k3dKubeconfig"},
		"LoadFromFile":   nil, "BuildConfigFromFlags": nil, "RESTConfigFromKubeConfig": nil, "NewDefaultClientConfigLoadingRules": nil,
	}
	seen := map[string][]string{}
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				what := ""
				switch n := n.(type) {
				case *ast.CallExpr:
					if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
						what = sel.Sel.Name
					}
				case *ast.CompositeLit:
					if id, ok := n.Type.(*ast.Ident); ok {
						what = id.Name + "{}"
					}
				}
				if _, ok := allowed[what]; ok && !slices.Contains(seen[what], fn.Name.Name) {
					seen[what] = append(seen[what], fn.Name.Name)
				}
				return true
			})
		}
	}
	for what, want := range allowed {
		slices.Sort(seen[what])
		if !slices.Equal(want, seen[what]) {
			t.Errorf("%s in %q, want %q", what, seen[what], want)
		}
	}
}

// The person's settings none of which may reach a binary, with a word a
// test finds.
func personEnv(home string) []string {
	unwanted := []string{kubeconfigEnv, "HELM_KUBECONTEXT", "HELM_KUBEAPISERVER", "HELM_KUBETOKEN", "HELM_NAMESPACE", "HELM_DRIVER", "HELM_DRIVER_SQL_CONNECTION_STRING",
		helmCacheEnv, helmConfigEnv, helmDataEnv, "HELM_PLUGINS", "HELM_REGISTRY_CONFIG", "HELM_REPOSITORY_CACHE", "HELM_REPOSITORY_CONFIG",
		dockerContextEnv, dockerConfigEnv, "DOCKER_CERT_PATH", "XDG_CONFIG_HOME", tufRootEnv, "SIGSTORE_ROOT_FILE", "COSIGN_PASSWORD", "K3D_CONFIG", "AWS_PROFILE"}
	env := make([]string, 0, 5+len(unwanted))
	env = append(env, "HOME="+home, "LANG=C", "LC_ALL=C", "https_proxy=http://127.0.0.1:1", ModelKeyEnv+"="+testModelKey)
	for _, k := range unwanted {
		env = append(env, k+"=person-"+strings.ToLower(k))
	}
	return env
}

// The environment of each binary is the allow-list and the values §13.6.1
// adds for it, every path in the state directory; docker context inspect
// alone sees the person's Docker settings.
func TestRunnersEnvironment(t *testing.T) {
	r := newRig(t)
	home := t.TempDir()
	r.tr.Environ = append([]string{"PATH=" + r.tools.Bin + ":/usr/bin:/bin"}, personEnv(home)...)
	if err := r.up(); err != nil {
		t.Fatalf("up: %v\n%s", err, r.out)
	}
	state := r.tr.dir() + string(filepath.Separator)
	base := []string{"HOME", "LANG", "LC_ALL", "PATH", "https_proxy"}
	added := map[string][]string{
		docker: nil,
		k3d:    {dockerHostEnv, kubeconfigEnv, "XDG_CONFIG_HOME"},
		helm:   {helmCacheEnv, helmConfigEnv, helmDataEnv, kubeconfigEnv},
		cosign: {tufRootEnv},
	}
	b, err := os.ReadFile(filepath.Join(r.fake, "env"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for block := range strings.SplitSeq(strings.TrimPrefix(string(b), "== "), "\n== ") {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		tool, _, _ := strings.Cut(lines[0], " ")
		seen[tool]++
		var got []string
		for _, line := range lines[1:] {
			k, v, _ := strings.Cut(line, "=")
			// The shell's own, set by the fake itself.
			if slices.Contains([]string{"PWD", "SHLVL", "_", "OLDPWD", "__CF_USER_TEXT_ENCODING"}, k) {
				continue
			}
			got = append(got, k)
			if slices.Contains(added[tool], k) && k != dockerHostEnv && !strings.HasPrefix(v, state) {
				t.Errorf("%s got %s outside the state directory", lines[0], line)
			}
			if k == dockerHostEnv && v != trainingtest.Endpoint() {
				t.Errorf("%s got %s", lines[0], line)
			}
		}
		want := slices.Concat(base, added[tool])
		if lines[0] == inspect {
			want = append(want, dockerContextEnv, dockerConfigEnv)
		} else if tool == docker && !strings.HasPrefix(lines[0], "docker --host "+trainingtest.Endpoint()+" ") {
			t.Errorf("%s: not on the endpoint check 0 resolved", lines[0])
		}
		slices.Sort(got)
		slices.Sort(want)
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("%s: environment (-want +got):\n%s", lines[0], d)
		}
	}
	for tool := range added {
		if seen[tool] == 0 {
			t.Errorf("%s never ran", tool)
		}
	}

	// Each call's kubeconfig: a private copy of the checked one for helm on
	// the cluster, an empty scratch file for k3d and helm version, in a
	// run directory of mode 0700, all gone at the end.
	b, err = os.ReadFile(filepath.Join(r.fake, "kubeconfigs"))
	if err != nil {
		t.Fatal(err)
	}
	copies := 0
	for block := range strings.SplitSeq(strings.TrimPrefix(string(b), "== "), "\n== ") {
		call, rest, _ := strings.Cut(block, "\n")
		if runtime.GOOS != goosWindows && (!strings.HasPrefix(rest, "drwx------") || !strings.Contains(rest, "\n-rw-------")) {
			t.Errorf("%s: a run directory or kubeconfig others can read", call)
		}
		onCluster := strings.HasPrefix(call, "helm ") && !strings.HasPrefix(call, "helm version")
		if strings.Contains(rest+"\n", r.api.Kubeconfig()) != onCluster || strings.Contains(rest, "apiVersion") != onCluster {
			t.Errorf("%s: not the kubeconfig it should get", call)
		}
		if onCluster {
			copies++
		}
	}
	if copies < 4 || len(r.tr.runDirs()) != 0 {
		t.Errorf("%d helm calls on the cluster, run directories left: %q", copies, r.tr.runDirs())
	}
	if d := cmp.Diff(map[string]string{"./": ""}, trainingtest.Files(t, home)); d != "" {
		t.Errorf("the person's home changed:\n%s", d)
	}
}

// What the guard returned holds the checked kubeconfig: the state
// directory's file changed after the check changes nothing helm reads.
func TestHelmReadsTheCheckedKubeconfig(t *testing.T) {
	r := newRig(t)
	r.install()
	c, err := r.tr.Guard(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff([]string{"GET " + trainingtest.DemoPath}, r.api.Requests()); d != "" {
		t.Errorf("the guard's requests (-want +got):\n%s", d)
	}
	writeFile(t, r.tr.Kubeconfig(), "changed")
	c.releaseStatus(t.Context(), "takecare")
	b, err := os.ReadFile(filepath.Join(r.fake, "kubeconfigs"))
	if err != nil || !strings.Contains(string(b), r.api.Kubeconfig()) || strings.Contains(string(b), "changed") {
		t.Errorf("helm read another kubeconfig than the checked one: %v", err)
	}
}

// Check 4's client lets through the one read of the TakeCareDemo.
func TestGuardFence(t *testing.T) {
	r := newRig(t)
	r.install()
	c, err := r.tr.Guard(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	wantCheck(t, c.demo(ctx, true), checkDemo, "context canceled")
	// On a first up that never ended, up alone finishes it.
	never := newRigOn(t, trainingtest.NewAPI(t, answering(404, `{"kind":"Status"}`)))
	never.install()
	writeFile(t, never.tr.recordPath(), strings.Replace(string(mustRead(t, never.tr.recordPath())), `,"demoInstalled":true`, "", 1))
	_, err = never.tr.Guard(t.Context())
	wantCheck(t, err, checkDemo, "takecare training up finishes it")
	for name, answer := range map[string]string{"another object": strings.ReplaceAll(trainingtest.Demo, `"demo"`, `"x"`), "no JSON": "<html>"} {
		api := trainingtest.NewAPI(t, answering(200, answer))
		r := newRigOn(t, api)
		r.install()
		_, err := r.tr.Guard(t.Context())
		wantCheck(t, err, checkDemo, "answered 200")
		if len(api.Requests()) != 1 {
			t.Errorf("%s: requests %q", name, api.Requests())
		}
	}
	for code, answer := range map[int]string{403: `{"kind":"Status"}`, 500: trainingtest.Demo} {
		r := newRigOn(t, trainingtest.NewAPI(t, answering(code, answer)))
		r.install()
		_, err := r.tr.Guard(t.Context())
		wantCheck(t, err, checkDemo, fmt.Sprintf("answered %d", code))
	}
}
