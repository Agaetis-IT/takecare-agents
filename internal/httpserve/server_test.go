// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package httpserve

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestEveryLimitIsSet(t *testing.T) {
	for name, l := range map[string]Limits{"intake": Intake, "rope": Rope, "mcp": MCP, "stream": Stream, "probe": Probe} {
		t.Run(name, func(t *testing.T) {
			s := New(":0", http.NotFoundHandler(), l)
			if s.ReadHeaderTimeout <= 0 || s.ReadTimeout <= 0 || s.IdleTimeout <= 0 || s.MaxHeaderBytes <= 0 {
				t.Errorf("a limit is unset: %+v", l)
			}
			if s.MaxHeaderBytes > 64<<10 {
				t.Errorf("MaxHeaderBytes %d, want at most 64 KiB", s.MaxHeaderBytes)
			}
			if s.ReadHeaderTimeout > s.ReadTimeout {
				t.Errorf("ReadHeaderTimeout %v past ReadTimeout %v", s.ReadHeaderTimeout, s.ReadTimeout)
			}
			if name == "stream" {
				if s.WriteTimeout != 0 {
					t.Errorf("a stream proxy got a write timeout %v", s.WriteTimeout)
				}
			} else if s.WriteTimeout <= 0 {
				t.Errorf("no write timeout: %+v", l)
			}
		})
	}
	// The Rope waits up to 120 s (rope.waitSeconds), an MCP tool call
	// up to 2 min: the write bound sits above both.
	for name, w := range map[string]time.Duration{"rope": Rope.WriteTimeout, "mcp": MCP.WriteTimeout} {
		if w <= 2*time.Minute {
			t.Errorf("%s: WriteTimeout %v, want above 2m", name, w)
		}
	}
}

// serve starts s on a loopback port and returns its address.
func serve(t *testing.T, s *http.Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if err := s.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { _ = s.Close() })
	return ln.Addr().String()
}

func TestSlowClientsAreCut(t *testing.T) {
	read := make(chan error, 1)
	s := New("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		read <- err
	}), Limits{ReadHeaderTimeout: 200 * time.Millisecond, ReadTimeout: 300 * time.Millisecond, WriteTimeout: time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 1 << 10})
	addr := serve(t, s)

	t.Run("a header never finished", func(t *testing.T) {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprint(conn, "POST / HTTP/1.1\r\nHost: x\r\n")
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadAll(conn); err != nil {
			t.Errorf("the server kept the connection: %v", err)
		}
	})
	t.Run("a body sent too slowly", func(t *testing.T) {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprint(conn, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\nabc")
		select {
		case err := <-read:
			if err == nil {
				t.Error("the handler read a body that never came")
			}
		case <-time.After(5 * time.Second):
			t.Error("the body read was not cut")
		}
	})
	t.Run("a header past the bound", func(t *testing.T) {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: x\r\nX-Big: %s\r\n\r\n", strings.Repeat("a", 8<<10))
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
			t.Errorf("an 8 KiB header over a 1 KiB bound: %d, want 431", resp.StatusCode)
		}
	})
}

// A handler that runs longer than ReadTimeout keeps its context: the read
// bound covers the request, not the work (net/http clears the deadline once
// the body is read).
func TestReadTimeoutDoesNotCutTheHandler(t *testing.T) {
	done := make(chan error, 1)
	s := New("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		select {
		case <-r.Context().Done():
			done <- r.Context().Err()
		case <-time.After(600 * time.Millisecond):
			done <- nil
			w.WriteHeader(http.StatusNoContent)
		}
	}), Limits{ReadHeaderTimeout: 100 * time.Millisecond, ReadTimeout: 200 * time.Millisecond, WriteTimeout: 2 * time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 1 << 10})
	addr := serve(t, s)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post("http://"+addr, "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if err := <-done; err != nil {
		t.Errorf("the handler's context ended after ReadTimeout: %v", err)
	}
}
