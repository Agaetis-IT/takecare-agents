// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package httpserve holds the limits of the HTTP servers TakeCare runs:
// the operator's alert intake and Rope endpoint, and the add-ons' MCP
// servers. Every server sets every timeout and a header bound, so that a
// slow or oversized client holds a connection for a bounded time.
package httpserve

import (
	"net/http"
	"time"
)

// Limits are one listener's timeouts and header bound (net/http.Server).
// ReadTimeout covers the header and the body; WriteTimeout counts from the
// end of the header read, so it bounds the handler's time too. A zero
// WriteTimeout leaves the response unbounded, for a proxy of long-lived
// streams; every other field must be set.
type Limits struct {
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	MaxHeaderBytes    int
}

// maxHeaderBytes fits a bearer token and a gateway's headers; Go's
// default is 1 MiB.
const maxHeaderBytes = 64 << 10

var (
	// Intake is the alert intake's: its handler is bounded at 45 s
	// (alerts.RequestTimeout), its body at 1 MiB.
	Intake = Limits{ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: time.Minute, IdleTimeout: time.Minute, MaxHeaderBytes: maxHeaderBytes}
	// Rope is the Rope endpoint's: a call may wait up to rope.waitSeconds
	// (120 s at most) plus the screening, so the write bound sits above.
	Rope = Limits{ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 3 * time.Minute, IdleTimeout: time.Minute, MaxHeaderBytes: maxHeaderBytes}
	// MCP is an add-on MCP server's: its longest tool call (a proposal, a
	// git operation, a release fetch) takes 2 min at most.
	MCP = Limits{ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 3 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: maxHeaderBytes}
	// Stream is a proxy of streamable HTTP sessions: no write bound, the
	// upstream MCP server's own limits apply.
	Stream = Limits{ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: maxHeaderBytes}
	// Probe is a health endpoint's.
	Probe = Limits{ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: maxHeaderBytes}
)

// MaxMCPBody bounds an MCP request's body, the go-sdk's default made
// explicit (StreamableHTTPOptions.MaxRequestBodyBytes; 413 beyond).
const MaxMCPBody = 4 << 20

// New returns a server for addr and handler with the limits set.
func New(addr string, handler http.Handler, l Limits) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: l.ReadHeaderTimeout,
		ReadTimeout:       l.ReadTimeout,
		WriteTimeout:      l.WriteTimeout,
		IdleTimeout:       l.IdleTimeout,
		MaxHeaderBytes:    l.MaxHeaderBytes,
	}
}
