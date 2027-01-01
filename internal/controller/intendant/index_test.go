// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// aMap answers map_at with keys, and counts the entries read. entry, when
// set, answers for an entry instead.
type aMap struct {
	keys  []string
	entry func(ctx context.Context) (mcp.Result, error)
	reads atomic.Int32
}

func (m *aMap) Call(ctx context.Context, _ mcp.Endpoint, _ string, args map[string]any) (mcp.Result, error) {
	if key, one := args["key"]; one {
		m.reads.Add(1)
		if m.entry != nil {
			return m.entry(ctx)
		}
		return mcp.Result{Text: fmt.Sprintf(`{"key":%q,"revision":"r1"}`, key)}, nil
	}
	entries := make([]map[string]string, len(m.keys))
	for i, k := range m.keys {
		entries[i] = map[string]string{"key": k}
	}
	raw, err := json.Marshal(map[string]any{"revision": "r1", "entries": entries})
	return mcp.Result{Text: string(raw)}, err
}

func services(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("service/s-%d", i)
	}
	return keys
}

// The Map is read whole up to its bounds, and not at all past one: the
// failure says which, and no entry is read when the list shows it.
func TestReadMapBounds(t *testing.T) {
	if !strings.Contains(failMapSize, fmt.Sprintf("%d entries", maxMapEntries)) {
		t.Errorf("%q does not say %d", failMapSize, maxMapEntries)
	}
	tooLong := func(context.Context) (mcp.Result, error) {
		return mcp.Result{}, fmt.Errorf("tools/call: %w", mcp.ErrCoachBody)
	}
	hung := func(ctx context.Context) (mcp.Result, error) {
		<-ctx.Done()
		return mcp.Result{}, ctx.Err()
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	for name, tc := range map[string]struct {
		run   context.Context
		m     *aMap
		class string // "": read whole
		reads bool
	}{
		"as many entries as the bound":  {t.Context(), &aMap{keys: services(maxMapEntries)}, "", true},
		"one more":                      {t.Context(), &aMap{keys: services(maxMapEntries + 1)}, failMapSize, false},
		"a key of no type":              {t.Context(), &aMap{keys: []string{"service/a", "thing/b"}}, failMapKey, false},
		"a key with a path":             {t.Context(), &aMap{keys: []string{"service/../b"}}, failMapKey, false},
		"an empty key":                  {t.Context(), &aMap{keys: []string{""}}, failMapKey, false},
		"a key too long":                {t.Context(), &aMap{keys: []string{"service/" + strings.Repeat("a", v1alpha1.EntityKeyMaxLength)}}, failMapKey, false},
		"an entry past its bound":       {t.Context(), &aMap{keys: services(1), entry: tooLong}, failMapSize, true},
		"an entry that never answers":   {t.Context(), &aMap{keys: services(1), entry: hung}, failMapTime, true},
		"the operator stopping instead": {stopped, &aMap{keys: services(1), entry: hung}, failMap, true},
	} {
		t.Run(name, func(t *testing.T) {
			by := time.Now().Add(time.Minute)
			if tc.class == failMapTime {
				by = time.Now().Add(50 * time.Millisecond)
			}
			idx, err := readMap(tc.run, tc.m, mcp.Endpoint{}, testStart, by)
			if (tc.m.reads.Load() > 0) != tc.reads {
				t.Errorf("%d entries read", tc.m.reads.Load())
			}
			if tc.class == "" {
				if err != nil || len(idx.entries) != len(tc.m.keys) || idx.entries[len(idx.entries)-1].Key != tc.m.keys[len(tc.m.keys)-1] {
					t.Errorf("%d entries of %d, %v", len(idx.entries), len(tc.m.keys), err)
				}
				return
			}
			if f, ok := errors.AsType[failed](err); !ok || f.class != tc.class || len(idx.entries) != 0 {
				t.Errorf("%d entries, %v; want %q", len(idx.entries), err, tc.class)
			}
		})
	}
}
