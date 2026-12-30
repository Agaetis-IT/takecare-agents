// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package usage

import (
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
		"no trust":       {refusing.URL, "is unreachable: its certificate was not accepted"},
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
