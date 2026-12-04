// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// The issuer's flag and the stub's JWKS URL the tests pass.
const (
	flagOut  = "-out"
	stubJWKS = "http://stub.test/jwks.json"
)

const (
	claimSub = "sub"
	claimAud = "aud"
	claimIss = "iss"
	caseShop = "shop"
)

// Every token verifies against the JWKS written beside it, and carries the
// case's claims: a token the gateway refuses must be refused for its own
// reason, never for a bad signature.
func TestTokensVerifyAgainstTheJWKS(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	if err := runAt(t, dir, now); err != nil {
		t.Fatal(err)
	}
	pub := readJWKS(t, dir)
	for name, want := range map[string]map[string]any{
		caseShop:         {claimSub: subjectShop, claimAud: "takecare-rope", claimIss: "https://issuer.smoke.test"},
		"pay":            {claimSub: subjectPay},
		"stranger":       {claimSub: subjectStranger},
		"wrong-aud":      {claimAud: "another-application"},
		"unknown-issuer": {claimIss: "https://unknown.smoke.test"},
	} {
		c := verify(t, pub, filepath.Join(dir, name+".jwt"))
		for k, v := range want {
			if c[k] != v {
				t.Errorf("%s: %s = %v, want %v", name, k, c[k], v)
			}
		}
		if exp := int64(c["exp"].(float64)); exp <= now.Unix() {
			t.Errorf("%s expired at %d", name, exp)
		}
	}
	if exp := int64(verify(t, pub, filepath.Join(dir, "expired.jwt"))["exp"].(float64)); exp >= now.Unix() {
		t.Errorf("the expired token expires at %d, after now", exp)
	}
	// The lifetime cases (spec 16 §16, question 3): shop's subject, valid
	// for the gateway's authentication, refused by the Allow rule alone.
	for name, c := range map[string]map[string]any{
		caseShop:     verify(t, pub, filepath.Join(dir, caseShop+".jwt")),
		"long-lived": verify(t, pub, filepath.Join(dir, "long-lived.jwt")),
		"no-iat":     verify(t, pub, filepath.Join(dir, "no-iat.jwt")),
	} {
		iat, hasIat := c["iat"].(float64)
		life := int64(c["exp"].(float64) - iat)
		switch {
		case c[claimSub] != subjectShop:
			t.Errorf("%s: sub %v", name, c[claimSub])
		case name == "no-iat" && hasIat:
			t.Error("the no-iat token carries iat")
		case name == "long-lived" && (!hasIat || life <= 15*60):
			t.Errorf("the long-lived token lives %d s, not past 15 minutes", life)
		case name == caseShop && (!hasIat || life > 15*60):
			t.Errorf("a valid token lives %d s, past 15 minutes", life)
		}
	}
}

// The policies are the operator's builder's: two callers, then one once
// pay is removed, on the smoke's route, at the smoke's rate.
func TestPolicies(t *testing.T) {
	dir := t.TempDir()
	if err := runAt(t, dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	for file, n := range map[string]int{"bib.yaml": 2, "bib-removed.yaml": 1} {
		var p map[string]any
		data, err := os.ReadFile(filepath.Join(dir, file)) //nolint:gosec // the test's own temporary file
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(data, &p); err != nil {
			t.Fatal(err)
		}
		traffic := p["spec"].(map[string]any)["traffic"].(map[string]any)
		exprs := traffic["authorization"].(map[string]any)["policy"].(map[string]any)["matchExpressions"].([]any)
		if len(exprs) != n {
			t.Errorf("%s: %d callers, want %d", file, len(exprs), n)
		}
		if file == "bib-removed.yaml" && strings.Contains(string(data), subjectPay) {
			t.Errorf("%s still names pay", file)
		}
		local := traffic["rateLimit"].(map[string]any)["local"].([]any)[0].(map[string]any)
		if local["requests"] != float64(2) || local["burst"] != float64(1) {
			t.Errorf("%s: limit %v", file, local)
		}
		providers := traffic["jwtAuthentication"].(map[string]any)["providers"].([]any)
		url := providers[0].(map[string]any)["jwks"].(map[string]any)["remote"].(map[string]any)["url"]
		if url != stubJWKS {
			t.Errorf("%s: JWKS URL %v", file, url)
		}
	}
}

// With -operator-route, the same callers' policy targets that route too.
func TestOperatorRoutePolicy(t *testing.T) {
	dir := t.TempDir()
	if err := run([]string{flagOut, dir, "-jwks-url", stubJWKS, "-operator-route", "smoke-rope-operator"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "bib-operator.yaml")) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "name: smoke-rope-operator") || !strings.Contains(string(data), subjectPay) || !strings.Contains(string(data), subjectShop) {
		t.Errorf("bib-operator.yaml:\n%s", data)
	}
	without := t.TempDir()
	if err := runAt(t, without, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(without, "bib-operator.yaml")); err == nil {
		t.Error("bib-operator.yaml written without -operator-route")
	}
}

func TestRequiredFlags(t *testing.T) {
	if err := run([]string{flagOut, t.TempDir()}, time.Now()); err == nil {
		t.Error("ran without -jwks-url")
	}
}

func runAt(t *testing.T, dir string, now time.Time) error {
	t.Helper()
	return run([]string{flagOut, dir, "-jwks-url", stubJWKS}, now)
}

func readJWKS(t *testing.T, dir string) *rsa.PublicKey {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "jwks.json")) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	var set struct{ Keys []map[string]string }
	if err := json.Unmarshal(data, &set); err != nil || len(set.Keys) != 1 {
		t.Fatalf("jwks.json: %v, %d keys", err, len(set.Keys))
	}
	k := set.Keys[0]
	if k["kid"] != keyID || k["alg"] != "RS256" || k["d"] != "" {
		t.Fatalf("jwk %v", k)
	}
	n, err := base64.RawURLEncoding.DecodeString(k["n"])
	if err != nil {
		t.Fatal(err)
	}
	e, err := base64.RawURLEncoding.DecodeString(k["e"])
	if err != nil {
		t.Fatal(err)
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
}

func verify(t *testing.T, pub *rsa.PublicKey, file string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(file) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(data), ".")
	if len(parts) != 3 {
		t.Fatalf("%s: %d parts", file, len(parts))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	if err := json.Unmarshal(payload, &c); err != nil {
		t.Fatal(err)
	}
	return c
}
