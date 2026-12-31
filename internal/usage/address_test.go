// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A metrics server is named by its scheme, host and path, and not at all
// when the address does not say which part is which.
func TestAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"http://prometheus:9090":                   "http://prometheus:9090",
		"https://prometheus.example/a/b%2Fc":       "https://prometheus.example/a/b%2Fc",
		"http://someone:hunter@prometheus:9090/a":  "http://prometheus:9090/a",
		"http://hunter@prometheus/":                "http://prometheus/",
		"http://prometheus/a?view=hunter#hunter":   "http://prometheus/a",
		"http://[::1]:9090":                        "http://[::1]:9090",
		"":                                         "",
		"prometheus":                               "",
		"prometheus:9090":                          "",
		"/a":                                       "",
		"someone:hunter@prometheus:9090":           "",
		"http://someone:hunter@a b":                "",
		"http://someone:hun/ter@prometheus":        "",
		"http://someone:12/hunter@prometheus":      "",
		"http://someone:12?hunter@prometheus":      "",
		"http://someone#hunter@prometheus":         "",
		"http://someone@12/hunter@prometheus:9090": "",
		"HTTP://prometheus:65535":                  "http://prometheus:65535",
		"http://10.0.0.7:9090":                     "http://10.0.0.7:9090",
		"http://prometheus.monitoring.svc/a%20b":   "http://prometheus.monitoring.svc/a%20b",
		// An @ escaped in the path.
		"http://someone:12/hunter%40prometheus.monitoring:9090": "",
		"http://prometheus:9090/a%40b":                          "",
		// Escaped elsewhere, more than once, or full-width.
		"http://someone:hun%40ter@prometheus:9090": "",
		"http://prometheus:9090/a?view=b%40c":      "",
		"http://prometheus:9090/a#b%40c":           "",
		"http://prometheus:9090/a%2540b":           "",
		"http://prometheus:9090/a?b=%252540":       "",
		"http://prometheus:9090/a＠b":               "",
		"http://prometheus:9090/a?b＠c":             "",
		"http://prometheus:9090/a%EF%BC%A0b":       "",
		"http://prometheus:9090/a%25ef%25bc%25a0b": "",
		// Not HTTP.
		"ftp://prometheus:9090":       "",
		"file://prometheus/a":         "",
		"javascript://prometheus/%0a": "",
		// No host, or one that can be read in two ways.
		"http://:9090":                   "",
		"http://someone:hunter@:9090":    "",
		"http://:":                       "",
		"http://someone:12:9090":         "",
		"http://::1:9090":                "",
		"http://[hunter]:9090":           "",
		"http://someone;hunter:9090":     "",
		"http://someone,prometheus:9090": "",
		// A port that is none.
		"http://prometheus:":       "",
		"http://[::1]:":            "",
		"http://prometheus:0":      "",
		"http://prometheus:65536":  "",
		"http://prometheus:999999": "",
	} {
		if got := Address(raw); got != want {
			t.Errorf("Address(%q) = %q, want %q", raw, got, want)
		}
		if got := At(raw); (want == "" && got != "") || (want != "" && got != " at "+want) {
			t.Errorf("At(%q) = %q", raw, got)
		}
	}
}

// issued is a certificate of ca, or one that signs itself without one, for
// front.example, valid around at.
func issued(t *testing.T, ca *tls.Certificate, at time.Time) *tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "hunter"}, DNSNames: []string{"front.example"},
		NotBefore: at.Add(-time.Hour), NotAfter: at.Add(time.Hour),
		IsCA: ca == nil, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	parent, signer := template, crypto.PrivateKey(key)
	if ca != nil {
		parent, signer = ca.Leaf, ca.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, key.Public(), signer)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// A TLS session that fails says what is to be repaired, and nothing of the
// certificates.
func TestAFailedTLSSessionSaysWhy(t *testing.T) {
	now := time.Now()
	ca, other := issued(t, nil, now), issued(t, nil, now)
	const front = "front.example"
	for name, tc := range map[string]struct {
		server, client *tls.Certificate
		name           string
		mutual         bool
		want           string
	}{
		"unknown authority":       {issued(t, other, now), nil, front, false, "its certificate is signed by an authority that is not trusted"},
		"expired":                 {issued(t, ca, now.Add(-48*time.Hour)), nil, front, false, "its certificate has expired or is not valid yet"},
		"not yet valid":           {issued(t, ca, now.Add(48*time.Hour)), nil, front, false, "its certificate has expired or is not valid yet"},
		"another name":            {issued(t, ca, now), nil, "hunter.example", false, "its certificate is not for this server name"},
		"no client certificate":   {issued(t, ca, now), nil, front, true, "it refused the client certificate, or none was given"},
		"another's client":        {issued(t, ca, now), issued(t, other, now), front, true, "it refused the client certificate, or none was given"},
		"the same, both accepted": {issued(t, ca, now), issued(t, ca, now), front, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			pool := x509.NewCertPool()
			pool.AddCert(ca.Leaf)
			srv := httptest.NewUnstartedServer(http.NotFoundHandler())
			srv.Config.ErrorLog = log.New(io.Discard, "", 0)
			srv.TLS = &tls.Config{Certificates: []tls.Certificate{*tc.server}, ClientCAs: pool, MinVersion: tls.VersionTLS12}
			if tc.mutual {
				srv.TLS.ClientAuth = tls.RequireAndVerifyClientCert
			}
			srv.StartTLS()
			defer srv.Close()
			conf := &tls.Config{RootCAs: pool, ServerName: tc.name, MinVersion: tls.VersionTLS12}
			if tc.client != nil {
				conf.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return tc.client, nil }
			}
			transport := &http.Transport{TLSClientConfig: conf}
			defer transport.CloseIdleConnections()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := (&http.Client{Transport: transport, Timeout: 10 * time.Second}).Do(req)
			if err == nil {
				_ = res.Body.Close()
			}
			if (err == nil) != (tc.want == "") {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
			if got := (&RequestError{Err: err}).Error(); err != nil && got != tc.want {
				t.Errorf("%q for %v, want %q", got, err, tc.want)
			}
		})
	}
}

// Whatever fails, the error names the server by its address alone, and
// still says what failed.
func TestErrorsNameTheAddressAlone(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://hunter-three:x@127.0.0.1:1/hunter-three")
		w.WriteHeader(http.StatusFound)
	}))
	defer away.Close()
	refusing := httptest.NewTLSServer(http.NotFoundHandler())
	defer refusing.Close()
	for name, tc := range map[string]struct{ url, want string }{
		"refused":        {"http://127.0.0.1:1", "is unreachable: the connection was refused"},
		"slow":           {slow.URL, "is unreachable: no answer in time"},
		"sent elsewhere": {away.URL, "is unreachable: the connection was refused"},
		"no trust":       {refusing.URL, "is unreachable: its certificate is signed by an authority that is not trusted"},
	} {
		t.Run(name, func(t *testing.T) {
			timeout := 5 * time.Second
			if tc.url == slow.URL {
				timeout = 200 * time.Millisecond
			}
			src := Prometheus{HTTP: &http.Client{Timeout: timeout}, URL: strings.Replace(tc.url, "://", "://hunter-one@", 1) + "/a?view=hunter-two"}
			_, err := src.Snapshot(t.Context())
			if want := "Prometheus at " + tc.url + "/a " + tc.want; err == nil || err.Error() != want {
				t.Errorf("error %v, want %q", err, want)
			}
		})
	}
}
