// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package training

import (
	"os"
	"testing"
)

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
