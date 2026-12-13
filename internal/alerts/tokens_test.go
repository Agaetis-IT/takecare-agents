// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package alerts

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The tokens are read once per TokenTTL: a rotation is taken after it,
// never before; a failed read is not kept.
func TestTokenMemoExpiry(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	clock := func() time.Time { return now }
	const first, second = "first", "second"
	value, fail := first, false
	var reads int
	read := func(context.Context) ([]candidate, error) {
		reads++
		if fail {
			return nil, errors.New("api server unavailable")
		}
		return []candidate{{token: []byte(value)}}, nil
	}
	var m tokenMemo
	get := func() string {
		t.Helper()
		list, err := m.get(context.Background(), clock, read)
		if err != nil {
			return "error"
		}
		return string(list[0].token)
	}
	steps := []struct {
		name    string
		advance time.Duration
		rotate  string
		fail    bool
		want    string
		reads   int
	}{
		{name: "first request reads", want: first, reads: 1},
		{name: "within the TTL: kept", advance: TokenTTL - time.Second, rotate: second, want: first, reads: 1},
		{name: "at the TTL: read again, the rotation is seen", advance: time.Second, want: second, reads: 2},
		{name: "a failed read is answered as such", advance: TokenTTL, fail: true, want: "error", reads: 3},
		{name: "and not kept: the next request reads", want: second, reads: 4},
	}
	for _, s := range steps {
		now = now.Add(s.advance)
		if s.rotate != "" {
			value = s.rotate
		}
		fail = s.fail
		if got := get(); got != s.want || reads != s.reads {
			t.Errorf("%s: got %q after %d reads, want %q after %d", s.name, got, reads, s.want, s.reads)
		}
	}
}

// Requests arriving together cost one read (single flight).
func TestTokenMemoSingleFlight(t *testing.T) {
	var reads atomic.Int32
	release := make(chan struct{})
	read := func(context.Context) ([]candidate, error) { //nolint:unparam // the memo's read signature
		reads.Add(1)
		<-release
		return []candidate{{token: []byte("t")}}, nil
	}
	var m tokenMemo
	const callers = 20
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Go(func() {
			if _, err := m.get(context.Background(), time.Now, read); err != nil {
				errs <- err
			}
		})
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("%d concurrent requests made %d reads, want 1", callers, n)
	}
}

// A request waiting behind a slow read gives up when its own context is
// done, without waiting for the read to end.
func TestTokenMemoWaiterGivesUp(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	read := func(context.Context) ([]candidate, error) { //nolint:unparam // the memo's read signature
		close(started)
		<-release
		return []candidate{{token: []byte("t")}}, nil
	}
	var m tokenMemo
	done := make(chan error, 1)
	go func() {
		_, err := m.get(context.Background(), time.Now, read)
		done <- err
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.get(ctx, time.Now, read); !errors.Is(err, context.Canceled) {
		t.Errorf("waiter with a done context: %v, want %v", err, context.Canceled)
	}
	close(release)
	if err := <-done; err != nil {
		t.Errorf("reader: %v", err)
	}
}
