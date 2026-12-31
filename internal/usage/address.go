// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// hostName is a host that can only be read as a name or an IPv4 address.
var hostName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// disguisedAt is an @ that is not written as one: escaped, once or more, or
// full-width, as it is or escaped.
var disguisedAt = regexp.MustCompile(`(?i)%(25)*40|＠|%(25)*EF%(25)*BC%(25)*A0`)

// Address is a server's address for a status, a log or an error: its
// scheme, host and path, and nothing else of it. It is empty when raw is
// not an HTTP address with a host and a possible port, or when an @ outside
// the user's place, or one in disguise anywhere, leaves a doubt on where
// the host starts.
func Address(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !plainHost(u) || disguisedAt.MatchString(raw) {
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

// plainHost says whether u's host is a name or an address, alone or with a
// port from 1 to 65535. Between brackets, url.Parse takes an IPv6 address
// only.
func plainHost(u *url.URL) bool {
	if !strings.HasPrefix(u.Host, "[") && !hostName.MatchString(u.Hostname()) {
		return false
	}
	if u.Port() == "" {
		return !strings.HasSuffix(u.Host, ":")
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	return err == nil && port > 0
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
	var remote *net.OpError
	switch {
	case errors.Is(e.Err, context.Canceled):
		return "the request was canceled"
	case errors.Is(e.Err, context.DeadlineExceeded), errors.As(e.Err, &timeout) && timeout.Timeout():
		return "no answer in time"
	case errors.Is(e.Err, syscall.ECONNREFUSED):
		return "the connection was refused"
	case errors.As(e.Err, &name):
		return "its host name was not resolved"
	case errors.As(e.Err, &remote) && remote.Op == "remote error": // crypto/tls: an alert the server sent
		if strings.Contains(remote.Err.Error(), "certificate") {
			return "it refused the client certificate, or none was given"
		}
		return "it refused the TLS session"
	}
	return cmp.Or(certificateRefused(e.Err), "the request failed")
}

// certificateRefused says why the server's certificate was not accepted, as
// what is to be repaired, or "" when that is not the failure.
func certificateRefused(err error) string {
	var certificate *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var name x509.HostnameError
	switch {
	case errors.As(err, &authority):
		return "its certificate is signed by an authority that is not trusted"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired: // both ends of its validity
		return "its certificate has expired or is not valid yet"
	case errors.As(err, &name):
		return "its certificate is not for this server name"
	case errors.As(err, &certificate):
		return "its certificate was not accepted"
	}
	return ""
}

func (e *RequestError) Unwrap() error { return e.Err }
