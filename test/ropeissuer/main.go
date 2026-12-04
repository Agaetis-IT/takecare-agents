// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Command ropeissuer is the chart smoke's test issuer for the Rope (spec 16
// §14). Test only. At each run it makes an RSA key, and writes into -out:
//
//   - jwks.json, the key's public half, which the smoke's stub serves at
//     the JWKS URL the gateway fetches;
//   - one token per case, <case>.jwt: shop and pay (two listed callers),
//     stranger (the issuer's, a subject not listed), wrong-aud, expired,
//     unknown-issuer (signed by the same key), and long-lived (an hour, past
//     the issuer's 15 minutes) and no-iat (a listed caller's, without iat);
//   - bib.yaml, the Bib's policy on the smoke's route, rendered with the
//     operator's own builder (internal/bib) for shop and pay, and
//     bib-removed.yaml, the same once pay is removed from the list, and,
//     with -operator-route, bib-operator.yaml, the same callers' policy on
//     the smoke's route to the operator's Rope endpoint;
//   - subjects.env, the callers' issuer and subjects, for the smoke's checks.
//
// The key never leaves the process: nothing of it is written, and the
// repository holds no token, key or JWKS (they are made at run time).
package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
)

// Smoke's callers: two listed, one known to the issuer but not listed.
const (
	subjectShop     = "smoke-shop-assistant"
	subjectPay      = "smoke-pay-assistant"
	subjectStranger = "smoke-stranger"
	keyID           = "smoke"
)

func main() {
	if err := run(os.Args[1:], time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "ropeissuer:", err)
		os.Exit(1)
	}
}

type options struct {
	out, issuer, jwksURL, audience, namespace, route, operatorRoute string
	requests, burst                                                 int
}

func run(args []string, now time.Time) error {
	fs := flag.NewFlagSet("ropeissuer", flag.ContinueOnError)
	var o options
	fs.StringVar(&o.out, "out", "", "Directory the files are written to (created).")
	fs.StringVar(&o.issuer, "issuer", "https://issuer.smoke.test", "The tokens' iss.")
	fs.StringVar(&o.jwksURL, "jwks-url", "", "Where the gateway fetches jwks.json.")
	fs.StringVar(&o.audience, "audience", "takecare-rope", "The Rope's audience.")
	fs.StringVar(&o.namespace, "namespace", "takecare-system", "The route's namespace.")
	fs.StringVar(&o.route, "route", "smoke-rope", "The HTTPRoute the Bib's policy targets.")
	fs.StringVar(&o.operatorRoute, "operator-route", "", "A second HTTPRoute, to the operator's Rope endpoint, given the same callers' policy; none when empty.")
	fs.IntVar(&o.requests, "requests", 2, "Each caller's requests per minute.")
	fs.IntVar(&o.burst, "burst", 1, "Each caller's burst.")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if o.out == "" || o.jwksURL == "" {
		return errors.New("-out and -jwks-url are required")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("generate the key: %w", err)
	}
	return write(o, key, now)
}

func write(o options, key *rsa.PrivateKey, now time.Time) error {
	if err := os.MkdirAll(o.out, 0o700); err != nil {
		return err
	}
	jwks, err := json.Marshal(map[string]any{"keys": []any{publicJWK(&key.PublicKey)}})
	if err != nil {
		return err
	}
	files := map[string][]byte{"jwks.json": jwks}
	valid := now.Add(10 * time.Minute)
	for name, c := range map[string]claims{
		"shop":           {Iss: o.issuer, Sub: subjectShop, Aud: o.audience, Exp: valid},
		"pay":            {Iss: o.issuer, Sub: subjectPay, Aud: o.audience, Exp: valid},
		"stranger":       {Iss: o.issuer, Sub: subjectStranger, Aud: o.audience, Exp: valid},
		"wrong-aud":      {Iss: o.issuer, Sub: subjectShop, Aud: "another-application", Exp: valid},
		"expired":        {Iss: o.issuer, Sub: subjectShop, Aud: o.audience, Exp: now.Add(-10 * time.Minute)},
		"unknown-issuer": {Iss: "https://unknown.smoke.test", Sub: subjectShop, Aud: o.audience, Exp: valid},
		"long-lived":     {Iss: o.issuer, Sub: subjectShop, Aud: o.audience, Exp: now.Add(time.Hour)},
		"no-iat":         {Iss: o.issuer, Sub: subjectShop, Aud: o.audience, Exp: valid, NoIat: true},
	} {
		c.Iat = now.Add(-time.Minute)
		tok, err := sign(key, c)
		if err != nil {
			return err
		}
		files[name+".jwt"] = []byte(tok)
	}
	issuer := v1alpha1.ApprovedIssuer{Name: "smoke", Issuer: o.issuer, JWKSURL: o.jwksURL, Audience: o.audience}
	shop := bib.Caller{Name: "shop", Kind: v1alpha1.CallerAssistant, Issuer: issuer, Subject: subjectShop}
	pay := bib.Caller{Name: "pay", Kind: v1alpha1.CallerAssistant, Issuer: issuer, Subject: subjectPay}
	limit := bib.Limit{RequestsPerMinute: int32(o.requests), Burst: int32(o.burst)} //nolint:gosec // small flag values
	for name, callers := range map[string][]bib.Caller{"bib.yaml": {shop, pay}, "bib-removed.yaml": {shop}} {
		out, err := yaml.Marshal(bib.Policy(o.namespace, o.route, callers, limit).Object)
		if err != nil {
			return err
		}
		files[name] = out
	}
	if o.operatorRoute != "" {
		out, err := yaml.Marshal(bib.Policy(o.namespace, o.operatorRoute, []bib.Caller{shop, pay}, limit).Object)
		if err != nil {
			return err
		}
		files["bib-operator.yaml"] = out
	}
	files["subjects.env"] = fmt.Appendf(nil, "ROPE_ISSUER=%s\nROPE_SHOP=%s\nROPE_PAY=%s\n", o.issuer, subjectShop, subjectPay)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(o.out, name), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

type claims struct {
	Iss, Sub, Aud string
	Iat, Exp      time.Time
	NoIat         bool
}

// sign returns the RS256 token of the claims.
func sign(key *rsa.PrivateKey, c claims) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": keyID})
	if err != nil {
		return "", err
	}
	body := map[string]any{"iss": c.Iss, "sub": c.Sub, "aud": c.Aud, "iat": c.Iat.Unix(), "exp": c.Exp.Unix()}
	if c.NoIat {
		delete(body, "iat")
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	input := b64(header) + "." + b64(payload)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("sign: %w", err)
	}
	return input + "." + b64(sig), nil
}

// publicJWK is the key's public half as a JWK (RFC 7517, 7518 §6.3.1).
func publicJWK(pub *rsa.PublicKey) map[string]string {
	return map[string]string{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": keyID,
		"n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes()),
	}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
