// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakeslack

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestRope(t *testing.T) {
	jwks := filepath.Join(t.TempDir(), "jwks.json")
	if err := os.WriteFile(jwks, []byte(`{"keys":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer((&Rope{JWKSFile: jwks}).Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/jwks.json")
	if err != nil {
		t.Fatal(err)
	}
	var set map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("jwks: %d %v", resp.StatusCode, err)
	}
	_ = resp.Body.Close()

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/rope/smoke/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(headerCallerIssuer, "https://issuer.test")
	req.Header.Set(headerCallerSubject, "someone")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var seen RopeSeen
	if err := json.NewDecoder(resp.Body).Decode(&seen); err != nil {
		t.Fatal(err)
	}
	if seen != (RopeSeen{Issuer: "https://issuer.test", Subject: "someone"}) {
		t.Errorf("seen %+v", seen)
	}
}
