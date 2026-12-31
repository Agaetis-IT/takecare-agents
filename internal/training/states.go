// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/agaetis-it/takecare-agents/demo/manifests"
)

// up and down, state by state (the table of spec 13 §13.6.1): the only
// commands that run on a cluster missing, half made or not yet running the
// demo. Both hold the session lock for their whole run, and read the record
// and choose their row only once they hold it.

// startingWait is how long the handshake of check 3 is tried again after a
// cluster was created or started; tests shorten it.
var startingWait = 60 * time.Second

// Up creates the cluster when it is not there, checks the signatures,
// installs the charts by digest and the demo's objects, and waits for the
// demo to be Ready. Run again, it changes nothing that is current.
func (t *Trainer) Up(ctx context.Context, modelKey []byte) error {
	if !releaseVersion.MatchString(t.Version) {
		return ErrDevBuild
	}
	h, err := t.localHost(ctx)
	if err != nil {
		return err
	}
	if err := t.checkDir(false); err != nil {
		return err
	}
	lock, err := t.lockSession(true)
	if err != nil {
		return err
	}
	defer lock.release()
	if err := lock.write(t.Now()); err != nil {
		return fmt.Errorf("write the session lock: %w", err)
	}
	if err := h.Prerequisites(ctx); err != nil {
		return err
	}
	if len(modelKey) == 0 {
		return fmt.Errorf("%s is not set: set it in the environment, or in the settings file --env-file names or your user settings file (takecare config view shows them)", ModelKeyEnv)
	}
	s, err := t.verifySupply(ctx)
	if err != nil {
		return err
	}
	rec, c, err := t.upCluster(ctx, h)
	if err != nil {
		return err
	}
	t.sweep(ctx)
	if err := t.installDemo(ctx, c, rec, s, modelKey); err != nil {
		return err
	}
	if !rec.DemoInstalled {
		rec.DemoInstalled = true
		if err := t.saveRecord(ctx, rec); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintf(t.Out, "the training ground %s is ready (%s). Its kubeconfig: %s\n"+
		"  takecare status --kubeconfig %s   shows it\n"+
		"  takecare training incident         starts the incident of the demo's scenario\n"+
		"  takecare training reset            brings the demo back to its healthy state\n"+
		"  takecare training down             deletes it\n",
		t.Name, t.Version, t.Kubeconfig(), shellQuote(t.Kubeconfig()))
	return nil
}

// installDemo installs the charts and the demo's objects on the cluster
// the guard proved, and waits for the demo to be Ready.
func (t *Trainer) installDemo(ctx context.Context, c *Cluster, rec *Record, s *supply, modelKey []byte) error {
	g, err := t.NewGround(c)
	if err != nil {
		return err
	}
	if err := g.Secrets(ctx, modelKey, t.Now()); err != nil {
		return err
	}
	dir, err := t.pullCharts(ctx, c, s)
	if err != nil {
		return err
	}
	if err := t.install(ctx, c, rec, dir, "takecare-crds", s, t.crdsValues(s)); err != nil {
		return err
	}
	demo, err := manifests.FS.ReadFile(manifests.Demo)
	if err != nil {
		return err
	}
	// The TakeCareDemo before the operator: its controller writes the
	// corpora the corpus servers need to be ready.
	if err := g.Apply(ctx, demo); err != nil {
		return err
	}
	if err := t.install(ctx, c, rec, dir, "takecare", s, t.takecareValues(dir, s)); err != nil {
		return err
	}
	if err := applyAll(ctx, g); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(t.Out, "waiting for the platform, the connectors, the scenery and the roles to be Ready")
	return g.WaitReady(ctx, 10*time.Minute)
}

// upCluster chooses up's row and brings the cluster to a state the guard
// proves: created when there is none, started when it is stopped.
func (t *Trainer) upCluster(ctx context.Context, h *host) (*Record, *Cluster, error) {
	rec, err := t.loadRecord()
	if errors.Is(err, errNoRecord) {
		rec, err = nil, nil
	} else if err == nil {
		rec, err = t.currentRecord()
	}
	if err != nil {
		return nil, nil, err
	}
	cs, err := h.containers(ctx)
	if err != nil {
		return nil, nil, err
	}
	if rec == nil {
		if len(cs) > 0 {
			return nil, nil, refuse(checkRecord, "a k3d cluster %s exists that takecare did not create: another --name, or delete it yourself", t.Name)
		}
		token, err := newToken()
		if err != nil {
			return nil, nil, err
		}
		return t.create(ctx, h, &Record{Name: t.Name, Token: token})
	}
	if err := h.elsewhere(rec, cs, "up"); err != nil {
		return nil, nil, err
	}
	if len(names(cs, isNode)) == 0 {
		if left := names(cs, func(container) bool { return true }); len(left) > 0 {
			return nil, nil, refuse(checkOwner, "the training cluster %s is recorded but has no server or agent node, only the containers %s, which takecare does not delete: remove them yourself (docker rm -f -v %s), then %s",
				t.Name, strings.Join(left, ", "), strings.Join(left, " "), t.command("up"))
		}
		return t.create(ctx, h, &Record{Name: t.Name, Token: rec.Token})
	}
	if err := t.owns(rec, cs); err != nil {
		return nil, nil, err
	}
	wait := time.Duration(0)
	if down := stopped(cs); len(down) > 0 {
		_, _ = fmt.Fprintf(t.Out, "starting the k3d cluster %s (stopped: %s)\n", t.Name, strings.Join(down, ", "))
		if _, err := h.k3d(ctx, "cluster", "start", t.Name); err != nil {
			return nil, nil, fmt.Errorf("start the k3d cluster %s: %w", t.Name, err)
		}
		// Its containers publish their ports again, once running.
		if cs, err = h.containers(ctx); err != nil {
			return nil, nil, err
		}
		if err := t.owns(rec, cs); err != nil {
			return nil, nil, err
		}
		wait = startingWait
	}
	kubeconfig, err := h.k3dKubeconfig(ctx)
	if err != nil {
		return nil, nil, err
	}
	c, err := t.server(ctx, rec, cs, kubeconfig, wait)
	if err != nil {
		return nil, nil, err
	}
	// A first up stopped before its end may not have made it yet.
	if rec.DemoInstalled {
		if err := c.demo(ctx, true); err != nil {
			return nil, nil, err
		}
		t.proven = c
	}
	if err := t.writeState(ctx, kubeconfigFile, kubeconfig); err != nil {
		return nil, nil, err
	}
	_, _ = fmt.Fprintf(t.Out, "the k3d cluster %s is in place\n", t.Name)
	return rec, c, nil
}

// create creates the cluster under rec's token, its API server published
// on 127.0.0.1 only, records its CA's digest before any request, and proves
// it. When check 3 fails on it, the cluster is deleted again, so that
// nothing stays where a Docker endpoint that leads elsewhere put it.
func (t *Trainer) create(ctx context.Context, h *host, rec *Record) (*Record, *Cluster, error) {
	port, err := freePort(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("find a free port on %s: %w", apiHost, err)
	}
	// Recorded before the cluster exists, so that down can remove a
	// half-made one: its nodes carry the token already.
	rec.Endpoint = resolvedEndpoint(h.endpoint)
	if err := t.saveRecord(ctx, rec); err != nil {
		return nil, nil, err
	}
	_, _ = fmt.Fprintf(t.Out, "creating the k3d cluster %s (%s)\n", t.Name, K3sImage)
	label := OwnerLabel + "=" + rec.Token
	if _, err := h.k3d(ctx, "cluster", "create", t.Name, "--image", K3sImage, "--agents", "1",
		"--k3s-arg", "--disable=traefik@server:*",
		"--api-port", net.JoinHostPort(apiHost, port),
		// The load balancer has a flag of its own: k3d ends a filter list
		// at it.
		"--runtime-label", label+"@server:*;agent:*",
		"--runtime-label", label+"@loadbalancer",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false", "--wait"); err != nil {
		err = fmt.Errorf("create the k3d cluster %s: %w", t.Name, err)
		// k3d removes what it made when it fails: the record then goes
		// too, or it would name a cluster that never was.
		if cs, listErr := h.containers(ctx); listErr == nil && len(cs) == 0 {
			return nil, nil, errors.Join(err, t.forget())
		}
		return nil, nil, fmt.Errorf("%w\n%s removes what it left", err, t.command("down"))
	}
	kubeconfig, err := h.k3dKubeconfig(ctx)
	if err != nil {
		return nil, nil, err
	}
	digest, digestErr := kubeconfigCA(kubeconfig)
	if digestErr == nil {
		rec.CADigest = digest
		if err := t.saveRecord(ctx, rec); err != nil {
			return nil, nil, err
		}
	}
	cs, err := h.containers(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := t.owns(rec, cs); err != nil {
		return nil, nil, err
	}
	var c *Cluster
	if err = digestErr; err == nil {
		c, err = t.server(ctx, rec, cs, kubeconfig, startingWait)
	}
	if err != nil {
		// An interrupt is no failed check: the next up goes on from here.
		if ctx.Err() != nil {
			return nil, nil, err
		}
		return nil, nil, t.rollBack(ctx, h, rec, err)
	}
	if err := t.writeState(ctx, kubeconfigFile, kubeconfig); err != nil {
		return nil, nil, err
	}
	return rec, c, nil
}

// rollBack deletes the cluster create has just made, once check 2 proved
// again that all k3d would delete is the command's own, its record and any
// kubeconfig of a previous one.
func (t *Trainer) rollBack(ctx context.Context, h *host, rec *Record, cause error) error {
	cs, err := h.containers(ctx)
	if err == nil {
		err = t.ownsAll(rec, cs)
	}
	if err == nil {
		_, err = h.k3d(ctx, "cluster", "delete", t.Name)
	}
	if err != nil {
		return fmt.Errorf("%w\nthe k3d cluster %s just created could not be deleted: %w: run %s", cause, t.Name, err, t.command("down"))
	}
	if err := t.forget(); err != nil {
		return errors.Join(cause, err)
	}
	return fmt.Errorf("%w\nthe k3d cluster %s just created was deleted", cause, t.Name)
}

// forget removes the record and the kubeconfig of a cluster that is gone.
func (t *Trainer) forget() error {
	var errs []error
	for _, p := range []string{t.recordPath(), t.Kubeconfig()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// kubeconfigCA is the digest of the CA of the kubeconfig k3d gives for the
// cluster it has just created.
func kubeconfigCA(kubeconfig []byte) (string, error) {
	cluster, _, err := entries(kubeconfig)
	if err != nil {
		return "", refuse(checkServer, "the kubeconfig k3d gave %w", err)
	}
	ca, err := oneCertificate(cluster.CertificateAuthorityData)
	if err != nil {
		return "", refuse(checkServer, "the certificate authority of the kubeconfig k3d gave: %w", err)
	}
	return caDigest(ca), nil
}

// freePort picks a port of 127.0.0.1 nothing listens on.
func freePort(ctx context.Context) (string, error) {
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", net.JoinHostPort(apiHost, "0"))
	if err != nil {
		return "", err
	}
	_, port, err := net.SplitHostPort(l.Addr().String())
	return port, errors.Join(err, l.Close())
}

// Reset restores the demo's state (spec 03) on the cluster it created, and
// deletes a planted flaw.
func (t *Trainer) Reset(ctx context.Context) error {
	c, err := t.Guard(ctx)
	if err != nil {
		return err
	}
	// First, so that a reset that fails leaves no planted flaw either.
	if _, err := t.healLocked(ctx, c, nil); err != nil {
		return err
	}
	g, err := t.NewGround(c)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(t.Out, "resetting: the workloads healthy, the investigations of the demo's namespace deleted")
	if err := g.Reset(ctx, t.Now(), 3*time.Minute); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(t.Out, "the demo is Ready")
	return nil
}

// Down deletes the cluster it created and its state directory, after
// confirm agreed to what it names. It sends no request to the cluster, so
// that a broken one can still be removed.
func (t *Trainer) Down(ctx context.Context, confirm func(what string) bool) error {
	h, err := t.localHost(ctx)
	if err != nil {
		return err
	}
	if err := t.checkDir(false); err != nil {
		return err
	}
	lock, err := t.lockDown()
	if err != nil {
		return err
	}
	defer lock.release()
	rec, err := t.loadRecord()
	if errors.Is(err, errNoRecord) {
		_, err = t.currentRecord()
	} else if err != nil {
		err = refuse(checkRecord, "%w", err)
	}
	if err != nil {
		return err
	}
	cs, err := h.containers(ctx)
	if err != nil {
		return err
	}
	n := len(names(cs, isNode))
	what := fmt.Sprintf("the k3d cluster %s (%d node containers) and the state directory %s", t.Name, n, t.dir())
	if n > 0 {
		if err := t.ownsAll(rec, cs); err != nil {
			return err
		}
	} else {
		if err := h.elsewhere(rec, cs, "down"); err != nil {
			return err
		}
		what = fmt.Sprintf("the state directory %s (the cluster %s has no node left on the Docker endpoint %s)", t.dir(), t.Name, resolvedEndpoint(h.endpoint))
		if left := names(cs, func(container) bool { return true }); len(left) > 0 {
			// Not nodes takecare can prove it owns: named, never deleted.
			what += fmt.Sprintf("; the containers %s stay: remove them yourself (docker rm -f -v %s)",
				strings.Join(left, ", "), strings.Join(left, " "))
		}
	}
	if err := lock.write(t.Now()); err != nil {
		return fmt.Errorf("write the session lock: %w", err)
	}
	t.sweep(ctx)
	if !confirm(what) {
		return errors.New("nothing deleted")
	}
	// The question waits without a limit, and k3d deletes by name.
	if err := t.sameAsShown(ctx, h, rec, cs); err != nil {
		return err
	}
	if n > 0 {
		if _, err := h.k3d(ctx, "cluster", "delete", t.Name); err != nil {
			return fmt.Errorf("delete the k3d cluster %s: %w", t.Name, err)
		}
	}
	left, err := t.removeState(lock)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(t.Out, "deleted %s\n", what)
	if left {
		_, _ = fmt.Fprintf(t.Out, "the state directory stays: another takecare training up made it again meanwhile\n")
	}
	return nil
}

// sameAsShown lists the containers again once the person agreed, and
// refuses when they, or the state directory, are not those shown anymore.
func (t *Trainer) sameAsShown(ctx context.Context, h *host, rec *Record, shown []container) error {
	if err := t.checkDir(false); err != nil {
		return err
	}
	now, err := h.containers(ctx)
	if err != nil {
		return err
	}
	if len(names(now, isNode)) > 0 {
		if err := t.ownsAll(rec, now); err != nil {
			return err
		}
	}
	// Whether each one runs may change meanwhile, not which ones there are.
	key := func(c container) string { return c.name + "\t" + c.role + "\t" + c.owner }
	ids := func(cs []container) []string {
		out := make([]string, 0, len(cs))
		for _, c := range cs {
			out = append(out, key(c))
		}
		slices.Sort(out)
		return out
	}
	if !slices.Equal(ids(shown), ids(now)) {
		return refuse(checkOwner, "the containers of the cluster %s changed while the question waited: nothing deleted, run %s again", t.Name, t.command("down"))
	}
	return nil
}

// lockDown takes the session lock without creating its file: without one,
// no up of this version ran here. A record an earlier version made has
// none; the file is then created for it.
func (t *Trainer) lockDown() (*session, error) {
	rec, recErr := t.loadRecord()
	lock, err := t.lockSession(recErr == nil && rec.CADigest == "")
	if errors.Is(err, fs.ErrNotExist) {
		if recErr == nil {
			return nil, refuse(checkRecord, "%s has no %s, which takecare makes with it: %s makes it again", t.dir(), sessionLockFile, t.command("up"))
		}
		_, err = t.currentRecord()
	}
	return lock, err
}

// lockedIn tells whether root is the state directory, no link to it, and
// holds the lock file this command locked.
func (t *Trainer) lockedIn(root *os.Root, lock *session) bool {
	opened, err := root.Stat(".")
	if err != nil {
		return false
	}
	named, err := os.Lstat(t.dir())
	if err != nil || !os.SameFile(opened, named) {
		return false
	}
	held, err := lock.f.Stat()
	if err != nil {
		return false
	}
	file, err := root.Lstat(sessionLockFile)
	return err == nil && os.SameFile(held, file)
}

// removeState empties the state directory, its lock file last and while
// the lock is held, then removes it unless another up made something there
// after that: left is then true. The directory is opened once and emptied
// through that handle, once it proved to be the one the lock was taken in:
// k3d ran since it was last looked at.
func (t *Trainer) removeState(lock *session) (left bool, err error) {
	root, err := os.OpenRoot(t.dir())
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	if !t.lockedIn(root, lock) {
		return false, fmt.Errorf("the state directory %s was replaced while this command ran: nothing removed from it, look at it and remove it yourself", t.dir())
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Name() != sessionLockFile {
			if err := root.RemoveAll(e.Name()); err != nil {
				return false, err
			}
		}
	}
	if err := root.Remove(sessionLockFile); err != nil {
		return false, err
	}
	t.reached(atSessionUnlinked)
	lock.release()
	_ = root.Close() // Windows removes no open directory
	if err := os.Remove(t.dir()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		if entries, readErr := os.ReadDir(t.dir()); readErr == nil && len(entries) > 0 {
			return true, nil
		}
		return false, err
	}
	return false, nil
}
