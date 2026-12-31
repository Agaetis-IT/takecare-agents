// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// scriptedRope is a client of a Rope that answers each JSON-RPC method
// with what serve writes, and the count of the calls it made: a token is
// asked for before each.
func scriptedRope(t *testing.T, trusted bool, serve func(w http.ResponseWriter, method string, reply func(*a2a.Task))) (*rope, *atomic.Int32) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
			ID     any    `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		serve(w, req.Method, func(task *a2a.Task) {
			var result any = task
			if req.Method == methodSend {
				result = a2a.StreamResponse{Event: task}
			}
			writeJSON(w, map[string]any{keyJSONRPC: jsonrpcVersion, "id": req.ID, "result": result})
		})
	}))
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	if trusted {
		pool.AddCert(srv.Certificate())
	}
	endpoint, err := ropeEndpoint(srv.URL, stubGuide)
	if err != nil {
		t.Fatal(err)
	}
	calls := &atomic.Int32{}
	token := func(context.Context) (string, error) { calls.Add(1); return "t", nil }
	r, err := newRope(t.Context(), endpoint, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, token, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	return r, calls
}

// A read of a running turn that is cut is made once more; one that fails
// again, or is refused, names the conversation that holds the answer
// (spec 16 §6.4).
func TestGuideReadsOnceMoreWhenDropped(t *testing.T) {
	const conversation = "guide-platform-3f9a1c2e"
	task := func(s a2a.TaskState) *a2a.Task {
		return &a2a.Task{ID: conversation + ".1", ContextID: conversation, Status: a2a.TaskStatus{State: s}}
	}
	for name, tc := range map[string]struct {
		drops, refuse, gets int
		want                string
	}{
		"cut once":  {drops: 1, gets: 2},
		"cut twice": {drops: 2, gets: 2, want: "cannot be reached"},
		"refused":   {refuse: http.StatusUnauthorized, gets: 1, want: "HTTP 401"},
	} {
		t.Run(name, func(t *testing.T) {
			var sends, gets atomic.Int32
			r, _ := scriptedRope(t, true, func(w http.ResponseWriter, method string, reply func(*a2a.Task)) {
				if method == methodSend {
					sends.Add(1)
					reply(task(a2a.TaskStateWorking))
					return
				}
				switch n := int(gets.Add(1)); {
				case n <= tc.drops:
					panic(http.ErrAbortHandler)
				case tc.refuse != 0:
					http.Error(w, "authentication failed", tc.refuse)
				default:
					reply(task(a2a.TaskStateCompleted))
				}
			})
			res, err := r.ask(t.Context(), "", "how do I restart?")
			if int(gets.Load()) != tc.gets || sends.Load() != 1 {
				t.Errorf("%d reads and %d sends, want %d and 1", gets.Load(), sends.Load(), tc.gets)
			}
			if tc.want == "" {
				if err != nil || res.Conversation != conversation {
					t.Errorf("%+v, %v", res, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("served: %+v", res)
			}
			if got := ropeError(err, r.endpoint); !strings.Contains(got, tc.want) || !strings.Contains(got, conversation) {
				t.Errorf("the person reads %q, want %q and the conversation", got, tc.want)
			}
		})
	}
}

// A person who stopped waiting, a certificate that is not trusted, or a
// refusal of the gateway: the message is not sent once more.
func TestGuideSendsNoMoreAfter(t *testing.T) {
	t.Run("the person stopped waiting", func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		r, calls := scriptedRope(t, true, func(http.ResponseWriter, string, func(*a2a.Task)) {
			stop()
			panic(http.ErrAbortHandler)
		})
		if _, err := r.ask(ctx, "", "how do I restart?"); err == nil || calls.Load() != 1 {
			t.Errorf("%v after %d calls, want an error after 1", err, calls.Load())
		}
	})
	t.Run("the person stopped in the pause", func(t *testing.T) {
		r, calls := scriptedRope(t, true, func(http.ResponseWriter, string, func(*a2a.Task)) { panic(http.ErrAbortHandler) })
		r.poll = time.Hour // the pause
		ctx, stop := context.WithCancel(t.Context())
		defer time.AfterFunc(300*time.Millisecond, stop).Stop()
		if _, err := r.ask(ctx, "", "how do I restart?"); !errors.Is(err, context.Canceled) || calls.Load() != 1 {
			t.Errorf("%v after %d calls, want the cancellation after 1", err, calls.Load())
		}
	})
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(fmt.Sprintf("a refusal, HTTP %d", status), func(t *testing.T) {
			r, calls := scriptedRope(t, true, func(w http.ResponseWriter, _ string, _ func(*a2a.Task)) { http.Error(w, "refused", status) })
			_, err := r.ask(t.Context(), "", "how do I restart?")
			if refusal, ok := errors.AsType[*ropeRefusal](err); !ok || refusal.status != status || calls.Load() != 1 {
				t.Errorf("%v after %d calls, want the refusal after 1", err, calls.Load())
			}
		})
	}
	t.Run("an untrusted certificate", func(t *testing.T) {
		r, calls := scriptedRope(t, false, func(http.ResponseWriter, string, func(*a2a.Task)) { t.Error("the Rope was reached") })
		if _, err := r.ask(t.Context(), "", "how do I restart?"); err == nil || calls.Load() != 1 {
			t.Errorf("%v after %d calls, want an error after 1", err, calls.Load())
		}
	})
}

// Which ends of an answer's body are a dropped connection.
func TestRopeBody(t *testing.T) {
	for name, tc := range map[string]struct {
		body    io.Reader
		unsized bool
		dropped bool
	}{
		"whole":                       {strings.NewReader("{}"), false, false},
		"whole, of no given length":   {strings.NewReader("{}"), true, false},
		"empty, as announced":         {strings.NewReader(""), false, false},
		"empty, of no given length":   {strings.NewReader(""), true, true},
		"reset after a part":          {io.MultiReader(strings.NewReader("{"), iotest.ErrReader(syscall.ECONNRESET)), false, true},
		"shorter than it was to be":   {io.MultiReader(strings.NewReader("{"), iotest.ErrReader(io.ErrUnexpectedEOF)), true, true},
		"reset before the first byte": {iotest.ErrReader(syscall.ECONNRESET), false, true},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := io.ReadAll(&ropeBody{ReadCloser: io.NopCloser(tc.body), empty: tc.unsized})
			if _, dropped := errors.AsType[*ropeDropped](err); dropped != tc.dropped || (err != nil) != tc.dropped {
				t.Errorf("%v, dropped %t, want %t", err, dropped, tc.dropped)
			}
		})
	}
}
