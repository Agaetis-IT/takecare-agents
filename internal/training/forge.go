// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"time"
)

// The fake forge's run-time material (spec 12 §16), as hack/demo-forge.sh
// makes it for make demo-up: a CA, the fake forge's certificate signed by
// it, and one random placeholder token per repository. Made in memory and
// sent to the cluster only: nothing is written to disk.
const (
	// DemoCA is the ConfigMap the chart's global.caBundle names.
	DemoCA = "takecare-demo-ca"
	// ForgeTLS and ForgeTokens are the Secrets the chart's fake forge mounts.
	ForgeTLS    = "takecare-fake-forge-tls"
	ForgeTokens = "takecare-fake-forge-tokens" //nolint:gosec // G101: a Secret's name, not a credential
	// ModelSecret holds the model key (values-demo.yaml).
	ModelSecret = "takecare-model"
	// forgeValidity: the material is made again when less than a day is left.
	forgeValidity = 30 * 24 * time.Hour
	forgeRenew    = 24 * time.Hour
)

// ForgeTokenKeys are the fake forge's repositories' token keys
// (internal/fakeforge Repositories; a test keeps them equal).
var ForgeTokenKeys = []string{"github-platform", "gitlab-platform", "github-sandbox"}

// forgeHost is the fake forge's Service in the demo's namespace.
const forgeHost = "takecare-fake-forge." + Namespace + ".svc"

// forge is the material, PEM-encoded.
type forge struct {
	caCert, cert, key []byte
	tokens            map[string][]byte
}

// newForge makes a P-256 CA and the forge's certificate, both signed
// with ECDSA and SHA-256, valid from now.
func newForge(now time.Time) (*forge, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	ca := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "takecare-demo-ca"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(forgeValidity),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		SignatureAlgorithm: x509.ECDSAWithSHA256,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	leaf := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: forgeHost},
		DNSNames:  []string{forgeHost, forgeHost + ".cluster.local"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(forgeValidity),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm: x509.ECDSAWithSHA256,
	}
	caParsed, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caParsed, &key.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	f := &forge{
		caCert: pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: caDER}),
		cert:   pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: leafDER}),
		key:    pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		tokens: map[string][]byte{},
	}
	for _, k := range ForgeTokenKeys {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		f.tokens[k] = []byte(hex.EncodeToString(b))
	}
	return f, nil
}

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return big.NewInt(time.Now().UnixNano())
	}
	return n
}

// current reports whether certPEM is a certificate valid for more than a
// day after now.
func current(certPEM []byte, now time.Time) bool {
	b, _ := pem.Decode(certPEM)
	if b == nil {
		return false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	return err == nil && c.NotAfter.After(now.Add(forgeRenew))
}
