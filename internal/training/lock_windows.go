// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockOffset is the high half of the offset of the one byte tryLock
// locks, far past any content: Windows makes a locked range unreadable to
// other processes, which read the content for their message.
const lockOffset = 1 << 30

// openLock opens a lock file, creating it when create is set, with
// FILE_SHARE_DELETE, so that down can delete a file that is still open.
func openLock(path string, create bool) (*os.File, error) {
	disposition := uint32(windows.OPEN_EXISTING)
	if create {
		disposition = windows.OPEN_ALWAYS
	}
	return openShared(path, windows.GENERIC_READ|windows.GENERIC_WRITE, disposition, windows.FILE_ATTRIBUTE_NORMAL)
}

// openDir opens a directory, to compare it with its path later. It reads
// its attributes only, and FILE_SHARE_DELETE lets it be renamed and removed
// meanwhile. A link is opened itself, not what it leads to.
func openDir(path string) (*os.File, error) {
	return openShared(path, windows.FILE_READ_ATTRIBUTES, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
}

// openShared opens path without keeping anyone from reading, writing,
// renaming or deleting it.
func openShared(path string, access, disposition, flags uint32) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(p, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, disposition, flags, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// tryLock takes an exclusive lock on f without waiting: false when
// another open file holds it, an error for any other failure. The kernel
// releases it when f is closed, or its process ends.
func tryLock(f *os.File) (bool, error) {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &windows.Overlapped{OffsetHigh: lockOffset})
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION), errors.Is(err, windows.ERROR_IO_PENDING):
		return false, nil
	}
	return false, &os.PathError{Op: "LockFileEx", Path: f.Name(), Err: err}
}

// linked is not read on Windows, where the state directory's access
// control list lets nobody else make a name in it.
func linked(*os.File) bool { return false }

// restrict gives a file or a directory, and what is made in it, to the
// current user only: an access control list of that one entry, with
// nothing inherited from the parent.
func restrict(path string, dir bool) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return &os.PathError{Op: "restrict", Path: path, Err: err}
	}
	inherit := uint32(windows.NO_INHERITANCE)
	if dir {
		inherit = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inherit,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, nil)
	if err != nil {
		return &os.PathError{Op: "restrict", Path: path, Err: err}
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return &os.PathError{Op: "restrict", Path: path, Err: err}
	}
	return nil
}
