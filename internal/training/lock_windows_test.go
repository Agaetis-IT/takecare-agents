// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// checkPrivate reads back the access control list of path: one entry, the
// current user's, nothing inherited (P: protected).
func checkPrivate(t *testing.T, path string, _ bool) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	acl := sd.String()
	if !strings.HasPrefix(acl, "D:P") || strings.Count(acl, "(") != 1 || !strings.Contains(acl, user.User.Sid.String()) {
		t.Errorf("%s has the access control list %s, want the current user alone", path, acl)
	}
}

// Windows: a directory held open can still be renamed and removed, and its
// handle then differs from what its path names.
func TestWindowsOpenDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run-1")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := openDir(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if !samePath(f, path) {
		t.Error("the path names another directory")
	}
	if err := os.Rename(path, path+sweptSuffix); err != nil {
		t.Fatalf("rename while held: %v", err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if samePath(f, path) {
		t.Error("a directory made again passes for the one held")
	}
	if err := os.Remove(path + sweptSuffix); err != nil {
		t.Errorf("remove while held: %v", err)
	}
}

// Windows: the content stays readable while the file is locked, and the
// file can be deleted by its holder, and while another process holds it.
func TestWindowsLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), sessionLockFile)
	f, err := openLock(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if ok, err := tryLock(f); !ok || err != nil {
		t.Fatalf("lock: %v, %v", ok, err)
	}
	if _, err := f.WriteString("held"); err != nil {
		t.Fatal(err)
	}
	other, err := openLock(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	if ok, err := tryLock(other); ok || err != nil {
		t.Errorf("a second lock: %v, %v", ok, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "held" {
		t.Errorf("read while locked: %q, %v", b, err)
	}
	if !samePath(f, path) {
		t.Error("the path names another file")
	}
	if err := os.Remove(path); err != nil {
		t.Errorf("delete while held: %v", err)
	}
	if samePath(f, path) {
		t.Error("a deleted file still has its path")
	}
}
