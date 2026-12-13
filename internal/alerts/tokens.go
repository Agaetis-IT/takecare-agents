// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package alerts

import (
	"context"
	"sync"
	"time"
)

// TokenTTL is how long the intake keeps the alert tokens it read. Secrets
// are not cached (spec 02 §3): each read is a call to the API server per
// token Secret, so a burst of requests, authenticated or not, costs at
// most one read per TokenTTL. A new or rotated token is taken within it.
const TokenTTL = 10 * time.Second

// tokenMemo holds the last tokens read and when they expire. One reader at
// a time: the requests that arrive during a read wait for it and take its
// result. A failed read is not kept.
type tokenMemo struct {
	mu    sync.Mutex
	until time.Time
	list  []candidate
}

func (m *tokenMemo) get(ctx context.Context, now func() time.Time, read func(context.Context) ([]candidate, error)) ([]candidate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.list != nil && now().Before(m.until) {
		return m.list, nil
	}
	list, err := read(ctx)
	if err != nil {
		return nil, err
	}
	m.list, m.until = list, now().Add(TokenTTL)
	return list, nil
}
