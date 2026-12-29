// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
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
// fenced (TestGroundFence).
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
func TestGroundFence(t *testing.T) {
	var reached []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.Method+" "+r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	rt := groundOnly(u.Host)(http.DefaultTransport)
	ns := "/api/v1/namespaces/" + Namespace
	tc := "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + Namespace
	// A line is "METHOD path", "PATCH path apply" (a server-side apply) or
	// "PATCH path merge" (a merge patch), json or strategic for the others.
	allowed := []string{
		getAPI, getAPIs, "GET /api/v1", getTakeCare,
		"PATCH " + ns + " apply", "PATCH " + ns + "/secrets/takecare-model apply", "PATCH " + ns + "/secrets/" + ForgeTLS + " apply",
		"PATCH " + ns + "/secrets/" + ForgeTokens + " apply", "GET " + ns + "/secrets/" + ForgeTLS, "GET " + ns + "/secrets/" + ForgeTokens, "GET " + ns + "/configmaps/" + DemoCA,
		"PATCH " + ns + "/configmaps/" + DemoCA + " apply", "PATCH " + tc + "/takecaredemos/demo apply",
		"PATCH " + tc + "/takecaredocs/doc apply", "PATCH " + tc + "/takecareintendants/intendant apply",
		"PATCH " + tc + "/takecarekines/kine apply", "PATCH " + tc + "/takecaredemos/demo merge",
		"GET " + tc + "/takecareconnectors",
		"GET /apis/takecare.agaetis.fr/v1alpha1/takecareplatforms/main", // up waits for it
		"GET " + pisteurObject, "PATCH " + pisteurObject + " apply",
	}
	refused := []string{
		"DELETE " + ns + "/secrets/takecare-model", "POST " + ns + "/secrets", "PUT " + ns + "/secrets/x",
		"PATCH /api/v1/namespaces/kube-system/secrets/x apply", "PATCH /api/v1/namespaces/default apply",
		"PATCH /apis/rbac.authorization.k8s.io/v1/clusterrolebindings/x apply", "GET /api/v1/secrets",
		"PATCH /apis/apps/v1/namespaces/" + Namespace + "/deployments/x apply", "PATCH " + ns + "/pods/x/exec apply",
		"DELETE " + tc + "/takecareinvestigations/x",
		// Discovery is read only.
		"PATCH /api apply", "PATCH /apis/takecare.agaetis.fr/v1alpha1 merge",
		// A merge patch reaches the TakeCareDemo alone.
		"PATCH " + tc + "/takecaredocs/doc merge", "PATCH " + tc + "/takecareinvestigations/x merge",
		"PATCH " + tc + "/takecareverdicts/x merge", "PATCH " + ns + "/secrets/takecare-model merge",
		"PATCH " + ns + " merge", "PATCH " + tc + "/takecaredemos/demo",
		"PATCH " + tc + "/takecaredemos/demo json", "PATCH " + tc + "/takecaredemos/demo strategic",
		// An apply reaches the kinds up applies alone.
		"PATCH " + tc + "/takecareverdicts/x apply", "PATCH " + tc + "/takecareinvestigations/x apply",
		"PATCH " + tc + "/takecaremecanos/x apply", "PATCH " + tc + "/takecaredemos apply",
		"PATCH " + ns + "/secrets apply",
		// The platform is read, by its name, never written.
		"GET /apis/takecare.agaetis.fr/v1alpha1/takecareplatforms", "GET /apis/takecare.agaetis.fr/v1alpha1/takecareplatforms/x",
		"PATCH /apis/takecare.agaetis.fr/v1alpha1/takecareplatforms/main apply", "PATCH /apis/takecare.agaetis.fr/v1alpha1/takecareplatforms/main merge",
		// The one Pisteur, applied and read.
		"PATCH " + pisteurObject + " merge", "DELETE " + pisteurObject, "PATCH " + pisteurObject + "/status apply",
		"PATCH " + pisteurObject + "2 apply", "GET /apis/takecare.agaetis.fr/v1alpha1/takecarepisteurs", "PATCH " + rangerObject + " apply",
		// Each by its name: no other Secret, ConfigMap or role.
		"PATCH " + ns + "/secrets/x apply", "PATCH " + ns + "/configmaps/x apply", "PATCH " + tc + "/takecaredocs/x apply",
		"PATCH " + tc + "/takecaredemos/x apply", "PATCH " + tc + "/takecaredemos/x merge", "PATCH " + tc + "/takecaredemos/demo/status merge",
		"GET " + ns + "/secrets", "GET " + ns + "/secrets/" + ModelSecret, "GET " + ns + "/configmaps/x", "GET " + ns + "/pods",
	}
	contentType := map[string]string{"apply": "application/apply-patch+yaml", "merge": "application/merge-patch+json",
		"json": "application/json-patch+json", "strategic": "application/strategic-merge-patch+json"}
	do := func(host, line string) error {
		f := strings.Fields(line)
		req, _ := http.NewRequestWithContext(t.Context(), f[0], "http://"+host+f[1], nil)
		if len(f) > 2 {
			req.Header.Set("Content-Type", contentType[f[2]])
		}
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
	if err := do("127.0.0.1:1", getAPI); err == nil || !strings.Contains(err.Error(), "own cluster") {
		t.Errorf("another server: %v", err)
	}
	if len(reached) != len(allowed) {
		t.Errorf("the server saw %d requests, want %d: %q", len(reached), len(allowed), reached)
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

// poll says a Ctrl-C (the command's context canceled) is an
// interruption, and keeps "not Ready after" for its own timeout.
func TestPollInterruptedOrTimedOut(t *testing.T) {
	pollEvery = time.Millisecond
	t.Cleanup(func() { pollEvery = 5 * time.Second })
	notYet := func() (bool, string, error) { return false, "the demo is Resetting", nil }

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := poll(ctx, 10*time.Minute, notYet)
	if err == nil || !strings.Contains(err.Error(), "interrupted") || strings.Contains(err.Error(), "not Ready after") ||
		!errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "Resetting") {
		t.Errorf("canceled: %v", err)
	}
	err = poll(t.Context(), 10*time.Millisecond, notYet)
	if err == nil || !strings.Contains(err.Error(), "not Ready after 10ms") || strings.Contains(err.Error(), "interrupted") {
		t.Errorf("timed out: %v", err)
	}
}
