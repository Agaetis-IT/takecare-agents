// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package testenv

import (
	"errors"
	"os"
	"syscall"
)

// lockSlot takes an exclusive flock(2) on f without waiting: false when
// another open file holds it.
func lockSlot(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// unlockSlot releases lockSlot's lock.
func unlockSlot(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
