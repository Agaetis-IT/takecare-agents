// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package report

import (
	"context"
	"sync"

	"k8s.io/apimachinery/pkg/types"
)

// Locks serialize each role's publications: from reading what it posted
// last to recording the outcome, so that two publications of the same role
// never compare with the same reference, nor post the same record twice. A
// lock goes when no one holds or waits for it. The zero value is ready.
type Locks struct {
	mu    sync.Mutex
	locks map[types.NamespacedName]*roleLock
}

type roleLock struct {
	ch    chan struct{} // holds one token while the lock is held
	users int           // holders and waiters
}

// Lock takes the role's lock, or gives up when ctx ends; unlock is called
// once, after a successful lock.
func (l *Locks) Lock(ctx context.Context, role types.NamespacedName) (unlock func(), err error) {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[types.NamespacedName]*roleLock{}
	}
	e := l.locks[role]
	if e == nil {
		e = &roleLock{ch: make(chan struct{}, 1)}
		l.locks[role] = e
	}
	e.users++
	l.mu.Unlock()
	release := func() {
		l.mu.Lock()
		if e.users--; e.users == 0 {
			delete(l.locks, role)
		}
		l.mu.Unlock()
	}
	select {
	case e.ch <- struct{}{}:
		return func() { <-e.ch; release() }, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
}

// Users counts the publications that hold or wait for the role's lock; -1
// when the lock is gone.
func (l *Locks) Users(role types.NamespacedName) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.locks[role]; e != nil {
		return e.users
	}
	return -1
}
