// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"

	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// errLarge ends the reading of an answer past its call's limit.
var errLarge = errors.New("the answer is large")

// meter counts the bytes one call reads, as they arrive. Past limit, when
// there is one, it ends the call: decoding an answer takes many times its
// size, so what is not read is what keeps the memory bounded.
type meter struct {
	limit int64
	read  atomic.Int64
	end   context.CancelFunc
}

// over says whether the call was ended for its size.
func (m *meter) over() bool { return m.limit > 0 && m.read.Load() > m.limit }

// endpoint is the endpoint with its responses read through the meter.
func (m *meter) endpoint(c *mcp.Client, ep mcp.Endpoint) mcp.Endpoint {
	var client http.Client
	if own := cmp.Or(ep.HTTP, c.HTTP); own != nil {
		client = *own
	}
	client.Transport = metered{base: client.Transport, meter: m}
	ep.HTTP = &client
	return ep
}

type metered struct {
	base  http.RoundTripper
	meter *meter
}

func (t metered) RoundTrip(r *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	res, err := base.RoundTrip(r)
	if err == nil {
		res.Body = meteredBody{ReadCloser: res.Body, meter: t.meter}
	}
	return res, err
}

type meteredBody struct {
	io.ReadCloser
	meter *meter
}

func (b meteredBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.meter.read.Add(int64(n))
	if b.meter.over() {
		b.meter.end()
		return 0, errLarge
	}
	return n, err
}
