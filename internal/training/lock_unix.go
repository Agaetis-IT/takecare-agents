// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package training

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// openLock opens a lock file, creating it when create is set. It follows no
// link: what one leads to is not the command's to write.
func openLock(path string, create bool) (*os.File, error) {
	flags := os.O_RDWR | unix.O_NOFOLLOW
	if create {
		flags |= os.O_CREATE
	}
	return os.OpenFile(path, flags, 0o600) //nolint:gosec // G304: a lock file of the training state directory
}

// openDir opens a directory, to compare it with its path later.
func openDir(path string) (*os.File, error) {
	return os.Open(path) //nolint:gosec // G304: a run directory of the training state directory
}

// tryLock takes an exclusive advisory lock on f without waiting: false
// when another open file holds it, an error for any other failure. The
// kernel releases it when f is closed, or its process ends.
func tryLock(f *os.File) (bool, error) {
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) //nolint:gosec // G115: a file descriptor fits an int
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, unix.EINTR):
		case errors.Is(err, unix.EWOULDBLOCK):
			return false, nil
		default:
			return false, &os.PathError{Op: "flock", Path: f.Name(), Err: err}
		}
	}
}

// linked tells whether the open file f has more than one name.
func linked(f *os.File) bool {
	var st unix.Stat_t
	err := unix.Fstat(int(f.Fd()), &st) //nolint:gosec // G115: a file descriptor fits an int
	return err != nil || st.Nlink > 1
}

// restrict gives a file or a directory to its owner only.
func restrict(path string, dir bool) error {
	if dir {
		return os.Chmod(path, 0o700) //nolint:gosec // G302: a directory needs its search bit
	}
	return os.Chmod(path, 0o600)
}
