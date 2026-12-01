// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// Spec 13 §13.1: the training client reaches its own cluster and nothing
// else. Its methods are the ground's, the demo's scenario and incident
// among them (§13.3), it holds one client, and that client's transport is
// fenced (TestGroundOnly).
func TestGroundMethodSet(t *testing.T) {
	var got []string //nolint:prealloc // filled by an iterator
	for m := range reflect.TypeFor[*kubeGround]().Methods() {
		got = append(got, m.Name)
	}
	slices.Sort(got)
	if diff := cmp.Diff([]string{"Apply", "Demo", "Reset", "Secrets", "StartIncident", "SwitchScenario", "WaitReady"}, got); diff != "" {
		t.Errorf("*kubeGround's exported methods (-want +got):\n%s", diff)
	}
	if n := reflect.TypeFor[kubeGround]().NumField(); n != 1 {
		t.Errorf("kubeGround has %d fields, want 1", n)
	}
	var want []string //nolint:prealloc // filled by an iterator
	for m := range reflect.TypeFor[Ground]().Methods() {
		want = append(want, m.Name)
	}
	if !slices.Equal(want, got) {
		t.Errorf("Ground's methods %q, kubeGround's %q", want, got)
	}
}

// The transport lets through reads and applies in the demo's namespace on
// the training cluster's server, and refuses every other request before
// it leaves the process.
func TestGroundOnly(t *testing.T) {
	var reached []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.Method+" "+r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	rt := groundOnly(u.Host)(http.DefaultTransport)
	ns := "/api/v1/namespaces/" + Namespace
	tc := "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + Namespace
	allowed := []string{
		"GET /api", "GET /apis", "GET /api/v1", "GET /apis/takecare.agaetis.fr/v1alpha1",
		"PATCH " + ns, "PATCH " + ns + "/secrets/takecare-model", "GET " + ns + "/secrets/" + ForgeTLS,
		"PATCH " + ns + "/configmaps/" + DemoCA, "PATCH " + tc + "/takecaredemos/demo", "GET " + tc + "/takecareconnectors",
	}
	refused := []string{
		"DELETE " + ns + "/secrets/takecare-model", "POST " + ns + "/secrets", "PUT " + ns + "/secrets/x",
		"PATCH /api/v1/namespaces/kube-system/secrets/x", "PATCH /api/v1/namespaces/default",
		"PATCH /apis/rbac.authorization.k8s.io/v1/clusterrolebindings/x", "GET /api/v1/secrets",
		"PATCH /apis/apps/v1/namespaces/" + Namespace + "/deployments/x", "PATCH " + ns + "/pods/x/exec",
		"DELETE " + tc + "/takecareinvestigations/x",
	}
	do := func(host, line string) error {
		method, path, _ := strings.Cut(line, " ")
		req, _ := http.NewRequestWithContext(t.Context(), method, "http://"+host+path, nil)
		resp, err := rt.RoundTrip(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	for _, line := range allowed {
		if err := do(u.Host, line); err != nil {
			t.Errorf("%s refused: %v", line, err)
		}
	}
	for _, line := range refused {
		if err := do(u.Host, line); err == nil || !strings.Contains(err.Error(), "own cluster") {
			t.Errorf("%s: %v, want a refusal", line, err)
		}
	}
	// Another server, the same path: refused.
	if err := do("127.0.0.1:1", "GET /api"); err == nil || !strings.Contains(err.Error(), "own cluster") {
		t.Errorf("another server: %v", err)
	}
	if len(reached) != len(allowed) {
		t.Errorf("the server saw %d requests, want %d: %q", len(reached), len(allowed), reached)
	}
}

// NewGround opens only a cluster on this machine: a kubeconfig pointing
// elsewhere is refused before any request.
func TestNewGroundRefusesARemoteServer(t *testing.T) {
	for host, ok := range map[string]bool{
		"https://0.0.0.0:6443": true, "https://127.0.0.1:52345": true, "https://localhost:6443": true,
		"https://host.docker.internal:6443": true, "https://[::1]:6443": true,
		"https://k8s.example.com:6443": false, "https://10.0.0.1:6443": false,
	} {
		path := filepath.Join(t.TempDir(), "kubeconfig")
		kc := "apiVersion: v1\nkind: Config\nclusters:\n- name: c\n  cluster:\n    server: " + host +
			"\ncontexts:\n- name: c\n  context:\n    cluster: c\n    user: u\ncurrent-context: c\nusers:\n- name: u\n  user:\n    token: t\n"
		if err := os.WriteFile(path, []byte(kc), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := NewGround(path)
		if refused := err != nil && strings.Contains(err.Error(), "not at a cluster on this machine"); refused == ok {
			t.Errorf("%s: %v", host, err)
		}
	}
}

// The fake forge's material is what Go and kubectl accept: P-256 keys on
// the named curve, ECDSA with SHA-256, the forge's Service names, one
// token per repository.
func TestForgeMaterial(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	f, err := newForge(now)
	if err != nil {
		t.Fatal(err)
	}
	ca := parseCert(t, f.caCert)
	leaf := parseCert(t, f.cert)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: forgeHost, Roots: pool, CurrentTime: now.Add(time.Hour)}); err != nil {
		t.Errorf("the forge's certificate does not verify: %v", err)
	}
	for _, c := range []*x509.Certificate{ca, leaf} {
		if c.SignatureAlgorithm != x509.ECDSAWithSHA256 {
			t.Errorf("%s signed with %s", c.Subject.CommonName, c.SignatureAlgorithm)
		}
	}
	if !slices.Contains(leaf.DNSNames, forgeHost+".cluster.local") {
		t.Errorf("SANs %q", leaf.DNSNames)
	}
	b, _ := pem.Decode(f.key)
	key, err := x509.ParseECPrivateKey(b.Bytes)
	if err != nil || key.Curve != elliptic.P256() {
		t.Errorf("the forge's key: %v", err)
	}
	if !leaf.PublicKey.(*ecdsa.PublicKey).Equal(&key.PublicKey) {
		t.Error("the key is not the certificate's")
	}
	if len(f.tokens) != len(ForgeTokenKeys) {
		t.Errorf("tokens %d", len(f.tokens))
	}
	if !current(f.cert, now) || current(f.cert, now.Add(forgeValidity-time.Hour)) || current([]byte("x"), now) {
		t.Error("current() does not renew a day before the end")
	}
}

func parseCert(t *testing.T, p []byte) *x509.Certificate {
	t.Helper()
	b, _ := pem.Decode(p)
	if b == nil {
		t.Fatal("no PEM block")
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
