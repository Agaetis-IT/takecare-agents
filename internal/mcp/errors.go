// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// callError is a failed call named by its class, in fixed words: go-sdk's
// and the HTTP client's own errors quote the address they asked and what
// the server answered. err is the cause, for errors.Is and errors.As only.
type callError struct {
	class string
	err   error
}

func (e *callError) Error() string { return e.class }

func (e *callError) Unwrap() error { return e.err }

// tokenError is an operator's token that could not be read: the operator's
// own words, kept as they are.
type tokenError struct{ error }

func (e tokenError) Unwrap() error { return e.error }

// callFailed names a failed step of a call on ep's server: what was asked,
// the server's address as usage.Address shows it, and the failure's class.
// status is the HTTP status of the server's last response, 0 without one.
func callFailed(ctx context.Context, step string, ep Endpoint, status int, err error) error {
	return fmt.Errorf("%s%s: %w", step, usage.At(ep.URL), classed(ctx, status, err))
}

func classed(ctx context.Context, status int, err error) error {
	if cause := context.Cause(ctx); errors.Is(cause, ErrCoachBody) {
		return ErrCoachBody
	}
	if token, ok := errors.AsType[tokenError](err); ok {
		return token
	}
	if ctx.Err() != nil {
		return &usage.RequestError{Err: ctx.Err()}
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return &usage.RequestError{Err: err}
	}
	if status != 0 && status/100 != 2 {
		return &callError{class: fmt.Sprintf("the server answered HTTP %d %s", status, http.StatusText(status)), err: err}
	}
	// Last: go-sdk wraps what it refuses to send in a JSON-RPC error too.
	if rpc, ok := errors.AsType[*jsonrpc.Error](err); ok {
		return &callError{class: fmt.Sprintf("the server answered the JSON-RPC error %d", rpc.Code), err: err}
	}
	return &callError{class: "the server's answer could not be read", err: err}
}

// withStatus wraps the client so that status holds the HTTP status of its
// last response.
func withStatus(c *http.Client, status *atomic.Int64) *http.Client {
	wrapped := *c
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	wrapped.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		res, err := base.RoundTrip(r)
		if err == nil {
			status.Store(int64(res.StatusCode))
		}
		return res, err
	})
	return &wrapped
}
