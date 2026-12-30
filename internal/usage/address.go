// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/url"
	"strings"
	"syscall"
)

// Address is a metrics server's address for a status, a log or an error:
// its scheme, host and path, and nothing else of it. It is empty when raw
// is not such an address, or when an @ outside the user's place leaves a
// doubt on where the host starts.
func Address(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	at := 0
	if u.User != nil {
		at = 1
	}
	if strings.Count(raw, "@") != at {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}).String()
}

// At is " at <address>", for a sentence that names the server, or nothing
// when Address gives none.
func At(raw string) string {
	if a := Address(raw); a != "" {
		return " at " + a
	}
	return ""
}

// RequestError is a request that got no answer, named by its class: the
// HTTP client's own error quotes the address it asked. Err is the cause,
// for errors.Is and errors.As only.
type RequestError struct{ Err error }

func (e *RequestError) Error() string {
	var timeout net.Error
	var name *net.DNSError
	var certificate *tls.CertificateVerificationError
	switch {
	case errors.Is(e.Err, context.Canceled):
		return "the request was canceled"
	case errors.Is(e.Err, context.DeadlineExceeded), errors.As(e.Err, &timeout) && timeout.Timeout():
		return "no answer in time"
	case errors.Is(e.Err, syscall.ECONNREFUSED):
		return "the connection was refused"
	case errors.As(e.Err, &name):
		return "its host name was not resolved"
	case errors.As(e.Err, &certificate):
		return "its certificate was not accepted"
	}
	return "the request failed"
}

func (e *RequestError) Unwrap() error { return e.Err }
