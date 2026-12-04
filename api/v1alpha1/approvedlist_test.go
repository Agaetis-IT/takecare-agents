// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"context"
	"fmt"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	corpIDP      = "corp-idp"
	wantHTTPSURL = "should match '^https://"
	corpCA       = "corp-idp-ca"
	wantCAPort   = "jwksURL's port"
)

func approvedIssuer(name, host string) v1alpha1.ApprovedIssuer {
	base := "https://" + host + "/realms/teams"
	return v1alpha1.ApprovedIssuer{
		Name: name, Issuer: base, JWKSURL: base + "/protocol/openid-connect/certs",
		DiscoveryURL: base + "/.well-known/openid-configuration", Audience: "takecare-rope",
	}
}

// approvedList is spec 16 §8's example.
func approvedList(name string) *v1alpha1.TakeCareApprovedList {
	return &v1alpha1.TakeCareApprovedList{
		Name: name,
		Spec: v1alpha1.TakeCareApprovedListSpec{
			Issuers: []v1alpha1.ApprovedIssuer{approvedIssuer(corpIDP, "idp.example.com")},
			Callers: []v1alpha1.ApprovedCaller{
				{Name: callerShop, Kind: v1alpha1.CallerAssistant, Issuer: corpIDP, Subject: "8c1d2f0e-shop-assistant"},
				{Name: personAlice, Kind: v1alpha1.CallerPerson, Issuer: corpIDP, Subject: "41b7e9a2-alice"},
			},
		},
	}
}

// Spec 16 §8 and §14: the approved list's rules.
func TestApprovedListValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCareApprovedList)
		want   string
	}{
		{"spec 16's list", func(*v1alpha1.TakeCareApprovedList) {}, ""},
		{"an empty list", func(l *v1alpha1.TakeCareApprovedList) { l.Spec = v1alpha1.TakeCareApprovedListSpec{} }, ""},
		{"another name", func(l *v1alpha1.TakeCareApprovedList) { l.Name = "second" }, "the approved list is named main"},
		{"a duplicate caller", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Callers = append(l.Spec.Callers, v1alpha1.ApprovedCaller{Name: "shop-again", Kind: v1alpha1.CallerAssistant, Issuer: corpIDP, Subject: "8c1d2f0e-shop-assistant"})
		}, "an issuer and a subject name one caller only"},
		{"a caller's name twice", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Callers = append(l.Spec.Callers, v1alpha1.ApprovedCaller{Name: personAlice, Kind: v1alpha1.CallerPerson, Issuer: corpIDP, Subject: "another"})
		}, wantDuplicate},
		{"an unknown issuer", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Issuer = "other-idp" }, "a caller's issuer names an entry of issuers"},
		{"callers without issuers", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers = nil }, "a caller's issuer names an entry of issuers"},
		{"an issuer's name twice", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers = append(l.Spec.Issuers, approvedIssuer(corpIDP, "other.example.com"))
		}, wantDuplicate},
		{"an iss twice", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers = append(l.Spec.Issuers, approvedIssuer("corp-idp-2", "idp.example.com"))
		}, "an issuer's iss is listed once"},
		{"an http JWKS URL", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].JWKSURL = "http://idp.example.com/certs" }, wantHTTPSURL},
		{"a JWKS URL with a query", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].JWKSURL = "https://idp.example.com/certs?x=1"
		}, wantHTTPSURL},
		{"an http issuer", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].Issuer = "http://idp.example.com/realms/teams"
		}, wantHTTPSURL},
		{"an http discovery URL", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].DiscoveryURL = "http://idp.example.com/.well-known/openid-configuration"
		}, wantHTTPSURL},
		{"no audience", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].Audience = "" }, "audience"},
		{"a lifetime past an hour", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].MaxTokenLifetimeMinutes = 61 }, "maxTokenLifetimeMinutes"},
		{"a caller without a kind", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Kind = "" }, "kind"},
		{"a caller of another kind", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Kind = "Group" }, wantUnsupported},
		{"a subject with a space", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Subject = "a b" }, "subject"},
		{"an empty subject", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Subject = "" }, "subject"},
		{"an empty JWKS URL", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].JWKSURL = "" }, "jwksURL"},
		{"a caller's name that is not a DNS label", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Name = "Team_Shop" }, "name"},
		{"nine issuers", func(l *v1alpha1.TakeCareApprovedList) {
			for i := range 8 {
				l.Spec.Issuers = append(l.Spec.Issuers, approvedIssuer(fmt.Sprintf("idp-%d", i), fmt.Sprintf("idp%d.example.com", i)))
			}
		}, "issuers"},
		{"an issuer behind a private CA", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].CAConfigMap = corpCA
			l.Spec.Issuers[0].JWKSURL = "https://idp.takecare-system.svc:8443/realms/teams/certs"
		}, ""},
		{"a private CA on the default port", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].CAConfigMap = "corp.idp-ca" }, ""},
		{"a CA ConfigMap that is not a name", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].CAConfigMap = "Corp_CA" }, "caConfigMap"},
		{"a private CA on port 0", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].CAConfigMap = corpCA
			l.Spec.Issuers[0].JWKSURL = "https://idp.example.com:0/certs"
		}, wantCAPort},
		{"a private CA past port 65535", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].CAConfigMap = corpCA
			l.Spec.Issuers[0].JWKSURL = "https://idp.example.com:65536/certs"
		}, wantCAPort},
		{"a private CA on a named port", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].CAConfigMap = corpCA
			l.Spec.Issuers[0].JWKSURL = "https://idp.example.com:https/certs"
		}, wantCAPort},
		{"a private CA on an IPv6 literal", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].CAConfigMap = corpCA
			l.Spec.Issuers[0].JWKSURL = "https://[fd00::7]:8443/certs"
		}, wantCAPort},
		{"no CA, any port the URL pattern takes", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].JWKSURL = "https://idp.example.com:65536/certs"
		}, ""},
		{"64 callers", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers = callers(64) }, ""},
		{"65 callers", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers = callers(65) }, "callers"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := approvedList("main")
			tt.mutate(l)
			checkError(t, create(t, l), tt.want)
		})
	}
}

func callers(n int) []v1alpha1.ApprovedCaller {
	out := make([]v1alpha1.ApprovedCaller, 0, n)
	for i := range n {
		out = append(out, v1alpha1.ApprovedCaller{Name: fmt.Sprintf("assistant-%02d", i), Kind: v1alpha1.CallerAssistant, Issuer: corpIDP, Subject: fmt.Sprintf("subject-%02d", i)})
	}
	return out
}

// The token lifetime defaults to 15 minutes (ADR 0026 §5).
func TestApprovedListDefaults(t *testing.T) {
	l := approvedList("main")
	checkError(t, create(t, l), "")
	var got v1alpha1.TakeCareApprovedList
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(l), &got); err != nil {
		t.Fatal(err)
	}
	if m := got.Spec.Issuers[0].MaxTokenLifetimeMinutes; m != 15 {
		t.Errorf("maxTokenLifetimeMinutes %d, want 15", m)
	}
}
