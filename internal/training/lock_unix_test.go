// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package training

import (
	"os"
	"path/filepath"
	"testing"
)

// A lock file that is a link is not opened: neither what it leads to nor a
// file it would make is the command's.
func TestOpenLockFollowsNoLink(t *testing.T) {
	dir := t.TempDir()
	letter := filepath.Join(dir, "letter")
	writeFile(t, letter, "the person's")
	for _, to := range []string{letter, filepath.Join(dir, "nowhere")} {
		link := filepath.Join(dir, runsLockFile)
		_ = os.Remove(link)
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
		for _, create := range []bool{true, false} {
			if f, err := openLock(link, create); err == nil {
				_ = f.Close()
				t.Errorf("the link to %s was followed, create %v", to, create)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "nowhere")); !os.IsNotExist(err) {
		t.Errorf("a file was made through the link: %v", err)
	}
}

func checkPrivate(t *testing.T, path string, dir bool) {
	t.Helper()
	want := os.FileMode(0o600)
	if dir {
		want = 0o700
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != want {
		t.Errorf("%s has mode %o, want %o", path, fi.Mode().Perm(), want)
	}
}
