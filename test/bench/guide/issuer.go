// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// The bench's test issuer (spec 16 §13): an RSA key made at each run, its
// public half served as the JWKS in the demo cluster, and short tokens
// signed with it for the bench's caller. Signing as test/ropeissuer does
// (RS256, RFC 7515, 7518).
const (
	keyID   = "bench-guide"
	keyFile = "issuer.key"
	// tokenLifetime stays under the issuer's 15 minutes (spec 16 §16,
	// question 3); a token is made for each request.
	tokenLifetime = 5 * time.Minute
)

// newIssuer makes the key into dir/issuer.key (0600) and writes the JWKS
// to dir/jwks.json. dir is the bench's temporary directory, removed on its
// exit: the key is never in the repository.
func newIssuer(dir string) error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("generate the key: %w", err)
	}
	jwks, err := json.Marshal(map[string]any{"keys": []any{publicJWK(&key.PublicKey)}})
	if err != nil {
		return err
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	if err := os.WriteFile(filepath.Join(dir, keyFile), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der}), 0o600); err != nil { //nolint:gosec // G703: the bench's own temporary directory
		return err
	}
	return os.WriteFile(filepath.Join(dir, "jwks.json"), jwks, 0o600) //nolint:gosec // G703: the bench's own temporary directory
}

// readKey reads the key newIssuer wrote.
func readKey(path string) (*rsa.PrivateKey, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the bench's own temporary file
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("the issuer's key file holds no PEM block")
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

// claims are a token's claims.
type claims struct {
	Iss, Sub, Aud string
	Iat, Exp      time.Time
}

// token signs a token for sub, valid from now for tokenLifetime.
func token(key *rsa.PrivateKey, iss, sub, aud string, now time.Time) (string, error) {
	return sign(key, claims{Iss: iss, Sub: sub, Aud: aud, Iat: now.Add(-30 * time.Second), Exp: now.Add(tokenLifetime)})
}

// sign returns the RS256 token of the claims.
func sign(key *rsa.PrivateKey, c claims) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": keyID})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(map[string]any{"iss": c.Iss, "sub": c.Sub, "aud": c.Aud, "iat": c.Iat.Unix(), "exp": c.Exp.Unix()})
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
