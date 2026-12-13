// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mapserver

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/httpserve"
)

// TestMCPBodyBounded: a request body past httpserve.MaxMCPBody is refused
// with 413, one just under it is read.
func TestMCPBodyBounded(t *testing.T) {
	s, err := New(Config{Dir: t.TempDir(), Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return loadedAt }})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	const head = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"},"pad":"`
	const tail = `"}}`
	for _, tc := range []struct {
		name string
		size int
		want int
	}{
		{"under the bound", httpserve.MaxMCPBody - 1024, http.StatusOK},
		{"past the bound", httpserve.MaxMCPBody + 1, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := head + strings.Repeat("a", tc.size-len(head)-len(tail)) + tail
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/mcp", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			res, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if res.StatusCode != tc.want {
				t.Errorf("a %d-byte body: status %d, want %d", tc.size, res.StatusCode, tc.want)
			}
		})
	}
}
