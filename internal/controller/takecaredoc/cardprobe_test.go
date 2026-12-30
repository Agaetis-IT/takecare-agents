// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package takecaredoc

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
)

// The probe says what failed in fixed words, never an address or a text it
// was answered, and follows no redirect.
func TestTheCardProbeFollowsNoRedirect(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for name, tc := range map[string]struct{ location, want string }{
		"a card":                    {"", ""},
		"sent to a server":          {other.URL, "get the agent card: HTTP 302"},
		"sent to none":              {closed.URL + "/banner?view=banner", "get the agent card: HTTP 302"},
		"sent to what is no server": {"banner://banner", "get the agent card: HTTP 302"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.location != "" {
					w.Header().Set("Location", tc.location)
					w.WriteHeader(http.StatusFound)
				}
			}))
			defer srv.Close()
			checkProbe(t, srv.URL, tc.want)
		})
	}
	if n := elsewhere.Load(); n != 0 {
		t.Errorf("%d requests followed a redirect", n)
	}
	checkProbe(t, closed.URL+"/banner", "get the agent card: the connection was refused")
	checkProbe(t, "http://ban ner", "build request: the request failed")
}

func checkProbe(t *testing.T, url, want string) {
	t.Helper()
	got := ""
	if err := HTTPCardProbe(&http.Client{Timeout: 5 * time.Second}, nil)(t.Context(), url, types.NamespacedName{}); err != nil {
		got = err.Error()
	}
	if got != want {
		t.Errorf("error %q, want %q", got, want)
	}
}
