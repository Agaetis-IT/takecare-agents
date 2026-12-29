// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/kubeview"
)

// host is this machine's side of the guard: the local Docker endpoint its
// check 0 resolved, given explicitly to every later docker and k3d call,
// and the runners of the binaries. Only localHost makes one.
type host struct {
	t        *Trainer
	endpoint string
}

// The person's Docker settings, which check 0 alone reads.
const (
	dockerHostEnv    = "DOCKER_HOST"
	dockerContextEnv = "DOCKER_CONTEXT"
	dockerConfigEnv  = "DOCKER_CONFIG"
)

// localHost is the guard's check 0: it resolves the Docker endpoint the
// person's environment selects, as the Docker CLI does (DOCKER_HOST, else
// the context DOCKER_CONTEXT names, else the current one), and refuses one
// that is not a socket or a pipe of this machine. It reads the endpoint's
// form, not where it leads: check 3 stops one that leads elsewhere.
func (t *Trainer) localHost(ctx context.Context) (*host, error) {
	endpoint, from := getenv(t.Environ, dockerHostEnv), dockerHostEnv
	if endpoint == "" {
		var err error
		if endpoint, from, err = t.contextEndpoint(ctx); err != nil {
			return nil, refuse(checkDocker, "the Docker endpoint of %s cannot be resolved: %w", from, err)
		}
	}
	if !localEndpoint(endpoint) {
		return nil, refuse(checkDocker, "%s names the Docker endpoint %q, not a socket or a pipe of this machine: the training ground runs on a local Docker only",
			from, redact(endpoint))
	}
	endpoint, err := followSocket(endpoint)
	if err != nil {
		return nil, refuse(checkDocker, "%s names a Docker socket whose link cannot be resolved: %w", from, err)
	}
	return &host{t: t, endpoint: endpoint}, nil
}

// contextEndpoint reads the endpoint of the person's Docker context, and
// says which context that is.
func (t *Trainer) contextEndpoint(ctx context.Context) (endpoint, from string, err error) {
	from = "the current Docker context"
	env := baseEnv(t.Environ)
	for _, k := range []string{dockerContextEnv, dockerConfigEnv} {
		if v := getenv(t.Environ, k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	if name := getenv(t.Environ, dockerContextEnv); name != "" {
		from = fmt.Sprintf("the Docker context %q (%s)", kubeview.Line(name), dockerContextEnv)
	}
	out, _, err := t.exec(ctx, env, docker, "context", "inspect")
	if err != nil {
		if _, ok := errors.AsType[*exec.Error](err); ok {
			err = fmt.Errorf("docker: not found in PATH (%s)", installPages[docker])
		}
		return "", from, err
	}
	var contexts []struct {
		Name      string `json:"Name"`
		Endpoints struct {
			Docker struct {
				Host string `json:"Host"`
			} `json:"docker"`
		} `json:"Endpoints"`
	}
	if err := json.Unmarshal(out, &contexts); err != nil {
		return "", from, fmt.Errorf("docker context inspect: %w", err)
	}
	if len(contexts) != 1 || contexts[0].Endpoints.Docker.Host == "" {
		return "", from, errors.New("docker context inspect names no endpoint")
	}
	if getenv(t.Environ, dockerContextEnv) == "" {
		from = fmt.Sprintf("the current Docker context %q", kubeview.Line(contexts[0].Name))
	}
	return contexts[0].Endpoints.Docker.Host, from, nil
}

// localEndpoint accepts a unix socket by its absolute path and a Windows
// named pipe of this machine (npipe:////./pipe/<name>). A path with a dot
// segment is refused: Windows would resolve one out of the local pipes.
func localEndpoint(endpoint string) bool {
	if p, ok := strings.CutPrefix(endpoint, "unix://"); ok {
		return len(p) > 1 && path.IsAbs(p) && path.Clean(p) == p
	}
	if p, ok := strings.CutPrefix(endpoint, "npipe://"); ok {
		name, ok := strings.CutPrefix(strings.ReplaceAll(p, `\`, "/"), "//./pipe/")
		return ok && name != "" && path.Clean("/"+name) == "/"+name
	}
	return false
}

// followSocket names a unix socket by its real path, its links followed,
// and leaves any other endpoint as it is. Check 0 does it once, so that a
// link pointed at another Docker during the run is never followed. A link
// that leads nowhere is an error: it could lead somewhere later. Of a
// socket that is not there, the directories that are get their real path.
func followSocket(endpoint string) (string, error) {
	p, ok := strings.CutPrefix(endpoint, "unix://")
	if !ok {
		return endpoint, nil
	}
	missing := ""
	for {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) || p == filepath.Dir(p) {
			break
		}
		p, missing = filepath.Dir(p), filepath.Join(filepath.Base(p), missing)
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	return "unix://" + filepath.Join(real, missing), nil
}

// resolvedEndpoint names a local endpoint as a record holds it: two names
// of one socket or of one pipe are one endpoint, and a link pointed at
// another Docker since is another one.
func resolvedEndpoint(endpoint string) string {
	if strings.HasPrefix(endpoint, "unix://") {
		if real, err := followSocket(endpoint); err == nil {
			return real
		}
		return endpoint
	}
	return strings.ToLower(strings.ReplaceAll(endpoint, `\`, "/")) // a named pipe, whatever its case
}

// elsewhere refuses a cluster without a node when its record names another
// Docker endpoint than this run's: the cluster may still run there. A node
// found proves itself by its token, whatever the endpoint is called.
func (h *host) elsewhere(rec *Record, cs []container, sub string) error {
	here := resolvedEndpoint(h.endpoint)
	if rec.Endpoint == "" || rec.Endpoint == here || len(names(cs, isNode)) > 0 {
		return nil
	}
	recorded := kubeview.Line(rec.Endpoint)
	return refuse(checkOwner, "the training cluster %s was created on the Docker endpoint %s and has no node on this one, %s: nothing done. Select that Docker again (DOCKER_HOST=%s), then run %s. If that Docker is gone for good, or if both are the same one and its cluster is gone, remove the state directory yourself: rm -r %s",
		h.t.Name, recorded, here, shellQuote(recorded), h.t.command(sub), shellQuote(h.t.dir()))
}

// schemePattern is a URL's scheme: what comes before :// may otherwise be a
// user and a password.
var schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://$`)

// redact keeps the scheme and the host of an endpoint before it is printed:
// never a user, a password, a path or a query, with … where some were left
// out. It does not parse a URL: a malformed one is redacted too.
func redact(endpoint string) string {
	scheme, rest, ok := strings.Cut(endpoint, "://")
	if scheme += "://"; !ok || !schemePattern.MatchString(scheme) {
		scheme, rest = "", endpoint
	}
	host, more := rest, ""
	if i := strings.IndexAny(rest, `/?#\`); i >= 0 {
		host, more = rest[:i], rest[i:]
	}
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host, more = host[i+1:], "…"
	}
	if more != "" {
		// An @ after the host: what looks like it may be a user's.
		if strings.Contains(more, "@") {
			host = ""
		}
		host += "…"
	}
	return kubeview.Line(scheme + host)
}

// docker runs docker on the endpoint check 0 resolved.
func (h *host) docker(ctx context.Context, args ...string) ([]byte, error) {
	out, _, err := h.t.exec(ctx, baseEnv(h.t.Environ), docker, append([]string{"--host", h.endpoint}, args...)...)
	return out, err
}

// k3d runs k3d on that endpoint. Its kubeconfig is an empty scratch file:
// k3d cluster delete rewrites the default kubeconfig, which must never be
// the person's; its configuration directory is the state directory's.
func (h *host) k3d(ctx context.Context, args ...string) ([]byte, error) {
	var out []byte
	err := h.t.withRunDir(ctx, func(dir string) error {
		var err error
		out, err = h.k3dIn(ctx, dir, args...)
		return err
	})
	return out, err
}

func (h *host) k3dIn(ctx context.Context, dir string, args ...string) ([]byte, error) {
	scratch := filepath.Join(dir, "k3d-kubeconfig")
	if err := writePrivate(scratch, nil); err != nil {
		return nil, err
	}
	out, _, err := h.t.exec(ctx, append(baseEnv(h.t.Environ), dockerHostEnv+"="+h.endpoint, "KUBECONFIG="+scratch,
		"XDG_CONFIG_HOME="+filepath.Join(h.t.cacheDir(), "k3d")), k3d, args...)
	return out, err
}

// k3dKubeconfig gets the cluster's kubeconfig from k3d, through a run
// directory: nothing else is written until the guard has checked it.
func (h *host) k3dKubeconfig(ctx context.Context) ([]byte, error) {
	var b []byte
	err := h.t.withRunDir(ctx, func(dir string) error {
		p := filepath.Join(dir, "kubeconfig")
		if _, err := h.k3dIn(ctx, dir, "kubeconfig", "write", h.t.Name, "--output", p); err != nil {
			return err
		}
		var err error
		b, err = os.ReadFile(p) //nolint:gosec // G304: the file k3d just wrote in the run directory
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("get the cluster's kubeconfig from k3d: %w", err)
	}
	return b, nil
}

// runHelm runs helm with a private copy of kubeconfig, an empty one before
// the guard has checked any, and Helm's homes in the state directory. It
// returns stdout and stderr. Only the version's prerequisite and
// Cluster.helm call it.
func (t *Trainer) runHelm(ctx context.Context, kubeconfig []byte, args ...string) (stdout, stderr []byte, err error) {
	err = t.withRunDir(ctx, func(dir string) error {
		kube := filepath.Join(dir, "kubeconfig")
		if err := writePrivate(kube, kubeconfig); err != nil {
			return err
		}
		homes := filepath.Join(t.cacheDir(), "helm")
		env := append(baseEnv(t.Environ), "KUBECONFIG="+kube,
			"HELM_CACHE_HOME="+filepath.Join(homes, "cache"),
			"HELM_CONFIG_HOME="+filepath.Join(homes, "config"),
			"HELM_DATA_HOME="+filepath.Join(homes, "data"))
		var err error
		stdout, stderr, err = t.exec(ctx, env, helm, append(args, "--kubeconfig", kube)...)
		return err
	})
	return stdout, stderr, err
}

// cosign runs cosign with its TUF cache in the state directory.
func (t *Trainer) cosign(ctx context.Context, args ...string) ([]byte, error) {
	out, _, err := t.exec(ctx, append(baseEnv(t.Environ), "TUF_ROOT="+filepath.Join(t.cacheDir(), "sigstore")), cosign, args...)
	return out, err
}

// cacheDir holds what Helm, k3d and cosign keep between runs, so that no
// file is written outside the state directory (spec 13 §13.1).
func (t *Trainer) cacheDir() string { return filepath.Join(t.dir(), "cache") }

// passed are the variables of the person's environment a binary gets, with
// the locale's LC_*: nothing else reaches one, neither a kubeconfig, a
// Helm, Docker, k3d or cosign setting, nor the model key.
var (
	passed = []string{"PATH", "HOME", "TMPDIR", "TEMP", "TMP", "LANG",
		"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy"}
	passedOnWindows = []string{"SystemRoot", "USERPROFILE", "APPDATA", "LOCALAPPDATA"}
)

// baseEnv keeps of environ what a binary may see.
func baseEnv(environ []string) []string {
	names := passed
	if runtime.GOOS == goosWindows {
		names = append(slices.Clone(passed), passedOnWindows...)
	}
	var env []string
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "LC_") || slices.ContainsFunc(names, func(n string) bool { return sameVar(n, k) }) {
			env = append(env, kv)
		}
	}
	return env
}

// getenv is the value of a variable of environ, the last one set.
func getenv(environ []string, name string) string {
	v := ""
	for _, kv := range environ {
		if k, value, ok := strings.Cut(kv, "="); ok && sameVar(k, name) {
			v = value
		}
	}
	return v
}

// sameVar compares two variables' names, whatever their case on Windows
// (its PATH is Path).
func sameVar(a, b string) bool {
	return a == b || runtime.GOOS == goosWindows && strings.EqualFold(a, b)
}

// exec runs a binary from PATH with env alone, and returns its stdout and
// stderr; a failure carries the end of its stderr.
func (t *Trainer) exec(ctx context.Context, env []string, name string, args ...string) (stdout, stderr []byte, err error) {
	bin, err := lookPath(name, env)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // G204: docker, k3d, helm or cosign, with arguments the command builds
	cmd.Env = env
	cmd.Cancel = func() error { return interrupt(cmd) }
	cmd.WaitDelay = stopGrace
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil {
		what, rest := name, args
		if len(rest) > 2 && rest[0] == "--host" {
			rest = rest[2:]
		}
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			what += " " + rest[0]
		}
		msg := strings.TrimSpace(e.String())
		if len(msg) > 2000 {
			msg = "…" + msg[len(msg)-2000:]
		}
		if msg != "" {
			// Each line under the tool's name, never taken for the command's own.
			var quoted strings.Builder
			for line := range strings.SplitSeq(strings.ReplaceAll(msg, "\r", "\n"), "\n") {
				_, _ = fmt.Fprintf(&quoted, "\n  %s| %s", name, kubeview.Line(line))
			}
			return nil, nil, fmt.Errorf("%s: %w:%s", what, err, quoted.String())
		}
		return nil, nil, fmt.Errorf("%s: %w", what, err)
	}
	return o.Bytes(), e.Bytes(), nil
}

// lookPath finds name in the PATH of env, the one the binaries run with.
func lookPath(name string, env []string) (string, error) {
	for _, dir := range filepath.SplitList(getenv(env, "PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		if runtime.GOOS == goosWindows {
			p += ".exe"
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && (runtime.GOOS == goosWindows || fi.Mode().Perm()&0o111 != 0) {
			return p, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// stopGrace is how long a binary has to end after the command forwarded
// it an interrupt (Ctrl-C) before it is killed: helm then records its
// release as failed rather than leaving it pending, which blocks the next
// install. Tests shorten it.
var stopGrace = 30 * time.Second

// interrupt forwards an interrupt to a binary whose run is canceled. On
// Windows, which has no interrupt to send to a process, it kills it.
func interrupt(cmd *exec.Cmd) error {
	if runtime.GOOS == goosWindows {
		return cmd.Process.Kill()
	}
	return cmd.Process.Signal(os.Interrupt)
}
