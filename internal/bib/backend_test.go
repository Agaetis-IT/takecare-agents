// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
)

const (
	testCA      = "corp-idp-ca"
	privateJWKS = "https://idp.takecare-system.svc:8443/realms/teams/protocol/openid-connect/certs"
	exampleHost = "idp.example.com"
	wantURL     = "https URL"
	wantPort    = "port"
)

// privateSample is sample() with corp-idp behind a private CA, on a port
// of its own; partner-idp keeps its URL.
func privateSample() *v1alpha1.TakeCareApprovedList {
	l := sample()
	l.Spec.Issuers[0].JWKSURL = privateJWKS
	l.Spec.Issuers[0].CAConfigMap = testCA
	return l
}

// providerOf returns the policy's provider for an issuer's iss.
func providerOf(t *testing.T, u *unstructured.Unstructured, iss string) map[string]any {
	t.Helper()
	ps, _, err := unstructured.NestedSlice(trafficOf(t, u), "jwtAuthentication", "providers")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if m := p.(map[string]any); m["issuer"] == iss {
			return m
		}
	}
	t.Fatalf("no provider for %s", iss)
	return nil
}

func remoteOf(t *testing.T, provider map[string]any) map[string]any {
	t.Helper()
	r, ok, err := unstructured.NestedMap(provider, "jwks", "remote")
	if err != nil || !ok {
		t.Fatalf("no jwks.remote: %v", err)
	}
	return r
}

// The backend's rendering and the policy that names it, by golden file:
// one issuer behind a private CA, one by URL.
func TestBackendGolden(t *testing.T) {
	callers := all(privateSample())
	out := make([]byte, 0, 4096)
	for _, b := range Backends(testNamespace, testRoute, callers) {
		out = append(out, "---\n"...)
		out = append(out, marshal(t, b)...)
	}
	out = append(out, "---\n"...)
	out = append(out, marshal(t, Policy(testNamespace, testRoute, callers, spec16Limit))...)
	golden.Assert(t, "private-ca.yaml", out)
}

// An issuer without a caConfigMap renders no backend and keeps its URL,
// with no backendRef and no jwksPath: the existing issuers' policy does
// not change (the other golden files).
func TestURLIssuerHasNoBackend(t *testing.T) {
	callers := all(sample())
	if b := Backends(testNamespace, testRoute, callers); len(b) != 0 {
		t.Fatalf("%d backends for issuers without a CA", len(b))
	}
	u := Policy(testNamespace, testRoute, callers, spec16Limit)
	for _, i := range sample().Spec.Issuers {
		r := remoteOf(t, providerOf(t, u, i.Issuer))
		if diff := cmp.Diff(map[string]any{"url": i.JWKSURL}, r); diff != "" {
			t.Errorf("issuer %s's jwks.remote (-want +got):\n%s", i.Name, diff)
		}
	}
	// In a mixed list, the URL issuer is still rendered by URL.
	mixed := Policy(testNamespace, testRoute, all(privateSample()), spec16Limit)
	partner := sample().Spec.Issuers[1]
	if diff := cmp.Diff(map[string]any{"url": partner.JWKSURL}, remoteOf(t, providerOf(t, mixed, partner.Issuer))); diff != "" {
		t.Errorf("the URL issuer beside a private one (-want +got):\n%s", diff)
	}
}

// An issuer behind a private CA: the provider names the backend, in the
// policy's own namespace (no namespace in the reference), at its port and
// the URL's path, and never the URL; the backend connects to the URL's
// host and port, verified by the issuer's CA ConfigMap, with nothing that
// turns the verification off or narrows it to other names.
func TestPrivateCAIssuerGoesThroughItsBackend(t *testing.T) {
	callers := all(privateSample())
	backends := Backends(testNamespace, testRoute, callers)
	if len(backends) != 1 {
		t.Fatalf("%d backends, want 1", len(backends))
	}
	b := backends[0]
	if b.GroupVersionKind() != BackendGVK || b.GetNamespace() != testNamespace || b.GetName() != "rope-guide-platform-bib-corp-idp" {
		t.Errorf("backend %s %s/%s", b.GroupVersionKind(), b.GetNamespace(), b.GetName())
	}
	spec, _, _ := unstructured.NestedMap(b.Object, "spec")
	want := map[string]any{
		"static": map[string]any{"host": "idp.takecare-system.svc", wantPort: int64(8443)},
		"policies": map[string]any{"tls": map[string]any{
			"caCertificateRefs": []any{map[string]any{keyKind: "ConfigMap", keyName: testCA, "key": "ca.crt"}},
		}},
	}
	if diff := cmp.Diff(want, spec); diff != "" {
		t.Errorf("backend spec (-want +got):\n%s", diff)
	}

	u := Policy(testNamespace, testRoute, callers, spec16Limit)
	r := remoteOf(t, providerOf(t, u, privateSample().Spec.Issuers[0].Issuer))
	wantRemote := map[string]any{
		"backendRef": map[string]any{"group": "agentgateway.dev", keyKind: "AgentgatewayBackend", keyName: b.GetName(), wantPort: int64(8443)},
		"jwksPath":   "/realms/teams/protocol/openid-connect/certs",
	}
	if diff := cmp.Diff(wantRemote, r); diff != "" {
		t.Errorf("jwks.remote (-want +got):\n%s", diff)
	}
}

// One backend per issuer, whatever the number of its callers, and none
// for an issuer no caller of the route uses.
func TestBackendsPerIssuerUsed(t *testing.T) {
	l := privateSample()
	l.Spec.Issuers[1].CAConfigMap = "partner-ca"
	callers := all(l)
	if got := len(Backends(testNamespace, testRoute, callers)); got != 2 {
		t.Errorf("%d backends for two private issuers, want 2", got)
	}
	var corpOnly []Caller
	for _, c := range callers {
		if c.Issuer.Name == corpIDP {
			corpOnly = append(corpOnly, c)
		}
	}
	got := Backends(testNamespace, testRoute, corpOnly)
	if len(got) != 1 || !strings.HasSuffix(got[0].GetName(), "-"+corpIDP) {
		t.Errorf("backends for corp-idp's two callers: %d", len(got))
	}
	if got := Backends(testNamespace, testRoute, nil); len(got) != 0 {
		t.Errorf("%d backends without callers", len(got))
	}
}

func TestParseJWKS(t *testing.T) {
	tests := []struct {
		raw     string
		want    JWKSTarget
		wantErr string
	}{
		{"https://idp.example.com/realms/teams/certs", JWKSTarget{exampleHost, 443, "/realms/teams/certs"}, ""},
		{"https://idp.example.com", JWKSTarget{exampleHost, 443, "/"}, ""},
		{"https://idp.example.com/", JWKSTarget{exampleHost, 443, "/"}, ""},
		{"https://idp.ns.svc:8443/keys", JWKSTarget{"idp.ns.svc", 8443, "/keys"}, ""},
		{"https://10.0.0.7:65535/k%20s", JWKSTarget{"10.0.0.7", 65535, "/k%20s"}, ""},
		{"https://idp.example.com:0/keys", JWKSTarget{}, wantPort},
		{"https://idp.example.com:65536/keys", JWKSTarget{}, wantPort},
		{"https://idp.example.com:https/keys", JWKSTarget{}, wantURL},
		{"http://idp.example.com/keys", JWKSTarget{}, wantURL},
		{"https://:8443/keys", JWKSTarget{}, wantURL},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := ParseJWKS(tt.raw)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// The new field's rules: a ConfigMap name, and with it a jwksURL whose
// port a backend can carry. Without it, the URL's rules are unchanged.
func TestValidateCAConfigMap(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.ApprovedIssuer)
		want   string
	}{
		{"a private CA", func(*v1alpha1.ApprovedIssuer) {}, ""},
		{"a dotted name", func(i *v1alpha1.ApprovedIssuer) { i.CAConfigMap = "corp.idp-ca" }, ""},
		{"an upper-case name", func(i *v1alpha1.ApprovedIssuer) { i.CAConfigMap = "Corp-CA" }, "caConfigMap is not a ConfigMap name"},
		{"a name too long", func(i *v1alpha1.ApprovedIssuer) { i.CAConfigMap = strings.Repeat("a", 254) }, "caConfigMap is not a ConfigMap name"},
		{"a port out of range", func(i *v1alpha1.ApprovedIssuer) {
			i.JWKSURL = "https://idp.ns.svc:70000/keys"
		}, "port is not a number"},
		{"a leading zero", func(i *v1alpha1.ApprovedIssuer) { i.JWKSURL = "https://idp.ns.svc:08443/keys" }, "port is not a number"},
		{"an IPv6 literal", func(i *v1alpha1.ApprovedIssuer) { i.JWKSURL = "https://[fd00::7]:8443/keys" }, "IPv4 address"},
		{"the highest port, no path", func(i *v1alpha1.ApprovedIssuer) { i.JWKSURL = "https://10.0.0.7:65535" }, ""},
		{"no CA, the same port", func(i *v1alpha1.ApprovedIssuer) {
			i.CAConfigMap, i.JWKSURL = "", "https://idp.ns.svc:70000/keys"
		}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := privateSample()
			tt.mutate(&l.Spec.Issuers[0])
			err := Validate(l)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("err %v, want %q", err, tt.want)
			}
		})
	}
}

// An issuer behind a private CA that breaks the rules is left out, its
// callers IssuerMissing, and nothing is rendered for it: no provider, no
// backend.
func TestInvalidPrivateIssuerIsLeftOut(t *testing.T) {
	l := privateSample()
	l.Spec.Issuers[0].JWKSURL = "https://idp.ns.svc:0/keys"
	callers, entries := Resolve(l, []Want{{shopBot, v1alpha1.CallerAssistant}, {payBot, v1alpha1.CallerAssistant}})
	if entries[0].Resolution != IssuerMissing || entries[1].Resolution != Resolved {
		t.Fatalf("resolutions %+v", entries)
	}
	if got := len(Backends(testNamespace, testRoute, callers)); got != 0 {
		t.Errorf("%d backends", got)
	}
}
