// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// ReasonAddressNotValid says that a connector's mcp.url is not an address the
// operator and the gateway read the same way: nothing is called, and no
// backend is kept.
const ReasonAddressNotValid = "AddressNotValid"

// addressNotValid is the whole message: it never repeats the address, which
// may hold a credential.
const addressNotValid = "mcp.url is not an address TakeCare takes: give http:// or https://, a host name or an IP address, a port from 1 to 65535 if any, and a path, with no user, password, query or fragment"

const schemeHTTPS = "https"

// maxHostName is the longest DNS name.
const maxHostName = 253

var (
	// hostName is a DNS name without its final dot; an underscore is taken,
	// as resolvers do.
	hostName = regexp.MustCompile(`^[A-Za-z0-9_]([-A-Za-z0-9_]{0,61}[A-Za-z0-9_])?(\.[A-Za-z0-9_]([-A-Za-z0-9_]{0,61}[A-Za-z0-9_])?)*$`)
	// numericEnd is a name whose last label is a number: some resolvers read
	// it as a short or hexadecimal IPv4 address, others as a name.
	numericEnd = regexp.MustCompile(`(^|\.)([0-9]+|0[xX][0-9A-Fa-f]*)$`)
)

// address is a url connector's address, read once for the operator's own
// calls and for the gateway's backend.
type address struct {
	// host is a name or an IP address, an IPv6 one without its brackets:
	// the gateway's API takes "Hostname or IP address" (agentgateway 1.8.1,
	// McpTarget.host). It is in lower case, as the gateway's API wants the
	// server name of an https address, and keeps its final dot: without it,
	// a resolver may try its search domains first.
	host string
	port int64
	// path is the one the operator's HTTP client asks for, still escaped.
	path string
	tls  bool
}

// ip says whether the host is an IP address, which has no SNI.
func (a address) ip() bool { return net.ParseIP(a.host) != nil }

// serverName is the host as TLS sends it and compares it with a certificate:
// without its final dot.
func (a address) serverName() string { return strings.TrimSuffix(a.host, ".") }

// url is the address as the operator calls it: the gateway's host, port and
// path.
func (a address) url() string {
	u := url.URL{Scheme: "http", Host: a.host}
	usual := int64(80)
	if a.tls {
		u.Scheme, usual = schemeHTTPS, 443
	}
	switch {
	case a.port != usual:
		u.Host = net.JoinHostPort(a.host, strconv.FormatInt(a.port, 10))
	case strings.Contains(a.host, ":"):
		u.Host = "[" + a.host + "]"
	}
	return u.String() + a.path // already escaped
}

// parseAddress reads a connector's url with net/url. It gives false for an
// address with a user, a password, a query or a fragment, even empty, or
// whose host or port is not valid.
func parseAddress(raw string) (address, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != schemeHTTPS) || u.User != nil || strings.ContainsAny(raw, "?#") {
		return address{}, false
	}
	a := address{host: u.Hostname(), port: 80, path: u.RequestURI(), tls: u.Scheme == schemeHTTPS}
	if a.tls {
		a.port = 443
	}
	switch {
	case strings.HasPrefix(u.Host, "["):
		if !a.ip() || !strings.Contains(a.host, ":") {
			return address{}, false
		}
	case a.ip():
	default:
		if name := a.serverName(); len(name) > maxHostName || !hostName.MatchString(name) || numericEnd.MatchString(name) {
			return address{}, false
		}
	}
	a.host = strings.ToLower(a.host) // ASCII by now
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return address{}, false
		}
		a.port = int64(n) //nolint:gosec // 16 bits
	} else if strings.HasSuffix(u.Host, ":") {
		return address{}, false
	}
	return a, true
}
