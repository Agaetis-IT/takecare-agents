// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// sessionLockFile is the lock up, down and a Guide's session hold for
// their whole run, one at a time (spec 13 §13.6.1). The lock decides,
// never the file's presence nor what it holds.
const sessionLockFile = "guide.lock"

func (t *Trainer) sessionLockPath() string { return filepath.Join(t.dir(), sessionLockFile) }

// session is the held session lock.
type session struct{ f *os.File }

// holder is what the lock file says of the process holding it, for
// another process's message only.
type holder struct {
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
}

// lockSession takes the session lock without waiting, creating its file,
// and the state directory, when create is set. A missing file, not to be
// created, is fs.ErrNotExist; a lock held by another process, any other
// lock error, a file replaced while it was being locked and one with a
// second name are refused.
func (t *Trainer) lockSession(create bool) (*session, error) {
	if create {
		if err := os.MkdirAll(t.dir(), 0o700); err != nil {
			return nil, err
		}
	}
	path := t.sessionLockPath()
	f, err := openLock(path, create)
	if err != nil {
		return nil, fmt.Errorf("open the session lock: %w", err)
	}
	t.reached(atSessionOpened)
	s := &session{f: f}
	ok, err := tryLock(f)
	switch {
	case err != nil:
		s.release()
		return nil, fmt.Errorf("the session lock cannot be taken: %w: nothing done", err)
	case !ok:
		who := s.holder()
		s.release()
		return nil, fmt.Errorf("another takecare training command (up, down or guide) runs on %s: %s holds %s%s: nothing done", t.Name, who, path, sinceStale)
	case !samePath(f, path):
		s.release()
		return nil, fmt.Errorf("the session lock %s was replaced while this command took it (a %s ended meanwhile): nothing done, run the command again", path, t.command("down"))
	case linked(f):
		// This command writes the file in place: under its other name too.
		s.release()
		return nil, fmt.Errorf("the session lock %s has a second name (a hard link), which takecare never gives it: nothing done; remove it yourself, then run the command again", path)
	}
	if create {
		if err := t.makePrivate(); err != nil {
			s.release()
			return nil, err
		}
	}
	return s, nil
}

// makePrivate gives the state directory to its owner only, its lock held.
// When others could write in it, it first empties the cache, whose files
// k3d, helm and cosign would read as their own.
func (t *Trainer) makePrivate() error {
	fi, err := os.Lstat(t.dir())
	if err != nil {
		return err
	}
	// First, so that nobody puts a file back once the cache is emptied.
	if err := restrict(t.dir(), true); err != nil {
		return err
	}
	t.reached(atStatePrivate)
	if !writableByOthers(fi) {
		return nil
	}
	if err := os.RemoveAll(t.cacheDir()); err != nil {
		// The mode is what tells the next up to empty it.
		return errors.Join(fmt.Errorf("empty the cache of the state directory, which others could write in: %w", err), os.Chmod(t.dir(), fi.Mode().Perm()))
	}
	_, _ = fmt.Fprintf(t.Out, "others could write in the state directory %s: its cache is emptied, and it is yours only again\n", t.dir())
	return nil
}

// sinceStale: the holder writes its process into the file only once its
// own checks passed.
const sinceStale = " (as the file says; until the holder has written it, it may name an earlier run)"

// samePath tells whether path still names the open file f: the same
// device and inode, or the same file identifier on Windows.
func samePath(f *os.File, path string) bool {
	held, err := f.Stat()
	if err != nil {
		return false
	}
	now, err := os.Lstat(path)
	return err == nil && os.SameFile(held, now)
}

// holder names the process the lock file holds.
func (s *session) holder() string {
	var h holder
	b, err := io.ReadAll(io.NewSectionReader(s.f, 0, 4096))
	if err != nil || json.Unmarshal(b, &h) != nil || h.PID == 0 {
		return "a process the file does not name"
	}
	return fmt.Sprintf("process %d, started at %s,", h.PID, h.Started.UTC().Format(time.RFC3339))
}

// write puts this process's id and start time in the held file, in place.
func (s *session) write(now time.Time) error {
	b, err := json.Marshal(holder{PID: os.Getpid(), Started: now.UTC()})
	if err != nil {
		return err
	}
	if err := s.f.Truncate(0); err != nil {
		return err
	}
	_, err = s.f.WriteAt(append(b, '\n'), 0)
	return err
}

func (s *session) release() { _ = s.f.Close() }

// The run directories (spec 13 §13.6.1): each call of k3d or helm gets one
// of its own inside the state directory, for its kubeconfig, removed after
// the call. It holds a lock file locked for as long as the call runs, so
// that a sweep removes only what a killed run left. Making one and sweeping
// them happen under a short lock on runs.lock.
const (
	runsLockFile = "runs.lock"
	runPrefix    = "run-"
	runLockFile  = "lock"
	// sweptSuffix ends the name of a directory a sweep is removing.
	sweptSuffix = ".swept"
	// runsLockWait bounds the wait for runs.lock.
	runsLockWait = 10 * time.Second
)

func (t *Trainer) runsLockPath() string { return filepath.Join(t.dir(), runsLockFile) }

// withRunDir runs fn with a new run directory, removed after it.
func (t *Trainer) withRunDir(ctx context.Context, fn func(dir string) error) error {
	for range 5 {
		dir, lock, err := t.makeRunDir(ctx)
		if err != nil {
			return fmt.Errorf("%w: %w", errRunDir, err)
		}
		if lock == nil {
			continue // swept before it was locked: another one
		}
		err = fn(dir)
		// Removed before its lock is released, so that no sweep meets it. One
		// that listed it before may make its lock file again meanwhile, once.
		rmErr := os.RemoveAll(dir)
		if rmErr != nil {
			t.reached(atRunDirLeft)
			rmErr = os.RemoveAll(dir)
		}
		_ = lock.Close()
		return errors.Join(err, rmErr)
	}
	return fmt.Errorf("%w in %s: each one was removed before it was locked", errRunDir, t.dir())
}

// errRunDir: no run directory could be made, so no binary ran.
var errRunDir = errors.New("make a run directory")

// makeRunDir makes a run directory and locks its lock file, under
// runs.lock. It returns no lock when the path no longer names the
// directory it made.
func (t *Trainer) makeRunDir(ctx context.Context) (string, *os.File, error) {
	runs, err := t.lockRuns(ctx)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = runs.Close() }()
	dir, err := os.MkdirTemp(t.dir(), runPrefix)
	if err != nil {
		return "", nil, err
	}
	// Held open until the comparison: a directory made again meanwhile could
	// otherwise get the same inode.
	made, err := openDir(dir)
	if err != nil {
		if _, gone := os.Lstat(dir); os.IsNotExist(gone) {
			return "", nil, nil
		}
		return "", nil, err
	}
	defer func() { _ = made.Close() }()
	if err := restrict(dir, true); err != nil {
		return "", nil, err
	}
	t.reached(atRunDirMade)
	lock, err := openLock(filepath.Join(dir, runLockFile), true)
	if err != nil {
		if _, gone := os.Lstat(dir); os.IsNotExist(gone) {
			return "", nil, nil
		}
		return "", nil, err
	}
	ok, err := tryLock(lock)
	if err != nil {
		_ = lock.Close()
		return "", nil, err
	}
	if !ok || !samePath(made, dir) {
		_ = lock.Close()
		return "", nil, nil
	}
	return dir, lock, nil
}

// lockRuns takes runs.lock, until its file is closed.
func (t *Trainer) lockRuns(ctx context.Context) (*os.File, error) {
	runs, err := openLock(t.runsLockPath(), true)
	if err != nil {
		return nil, err
	}
	if err := waitLock(ctx, runs); err != nil {
		_ = runs.Close()
		return nil, err
	}
	return runs, nil
}

// waitLock takes the lock on f, waiting at most runsLockWait.
func waitLock(ctx context.Context, f *os.File) error {
	deadline := time.Now().Add(runsLockWait)
	for {
		ok, err := tryLock(f)
		if ok || err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("another takecare training command still holds %s after %s: run this command again once it is done", f.Name(), runsLockWait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// sweep removes the run directories killed runs left: those whose lock is
// free. It runs once the guard has passed, and touches nothing when there
// is none. It never creates runs.lock: a missing one ends the sweep, as
// any failure does, the directories left to the next command's.
func (t *Trainer) sweep(ctx context.Context) {
	if len(t.runDirs()) == 0 {
		return
	}
	runs, err := openLock(t.runsLockPath(), false)
	if err != nil {
		return
	}
	defer func() { _ = runs.Close() }()
	if waitLock(ctx, runs) != nil {
		return
	}
	for _, dir := range t.runDirs() {
		sweepRunDir(dir)
	}
}

// runDirs are the run directories in the state directory.
func (t *Trainer) runDirs() []string {
	entries, err := os.ReadDir(t.dir())
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), runPrefix) {
			dirs = append(dirs, filepath.Join(t.dir(), e.Name()))
		}
	}
	return dirs
}

// sweepRunDir removes dir when its lock is free, holding that lock
// meanwhile. The directory is renamed first, so that a maker about to lock
// it finds its path changed; Windows refuses that rename while the lock
// file is open, and the directory is then removed under its own name.
func sweepRunDir(dir string) {
	lock, err := openLock(filepath.Join(dir, runLockFile), true)
	if err != nil {
		return
	}
	defer func() { _ = lock.Close() }()
	if ok, err := tryLock(lock); !ok || err != nil {
		return
	}
	if !strings.HasSuffix(dir, sweptSuffix) && os.Rename(dir, dir+sweptSuffix) == nil {
		dir += sweptSuffix
	}
	_ = os.RemoveAll(dir)
}

// writeState writes a file of the state directory, for its owner only:
// into a run directory, then renamed over the file, which is never half
// written.
func (t *Trainer) writeState(ctx context.Context, name string, content []byte) error {
	return t.withRunDir(ctx, func(dir string) error {
		tmp := filepath.Join(dir, name)
		if err := writePrivate(tmp, content); err != nil {
			return err
		}
		return os.Rename(tmp, filepath.Join(t.dir(), name))
	})
}

// writePrivate creates a file only its owner reads.
func writePrivate(path string, content []byte) error {
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return err
	}
	return restrict(path, false)
}

// The points of a run a test stops at, to interleave another one.
const (
	atSessionOpened   = "session lock opened"
	atSessionUnlinked = "session lock unlinked"
	atStatePrivate    = "state directory made private"
	atRunDirMade      = "run directory made"
	atRunDirLeft      = "run directory not removed yet"
)

func (t *Trainer) reached(point string) {
	if t.at != nil {
		t.at(point)
	}
}
