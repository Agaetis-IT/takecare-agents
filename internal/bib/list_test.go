// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	wantJWKS    = "jwksURL is not an https URL"
	wantSubject = "subject is empty or not printable"
	corpIDP     = "corp-idp"
	partnerIDP  = "partner-idp"
	shopBot     = "team-shop-assistant"
	payBot      = "team-payments-assistant"
	alice       = "alice"
	// ropeAudience is the Rope's audience in the samples.
	ropeAudience = "takecare-rope"
)

func issuer(name, host string) v1alpha1.ApprovedIssuer {
	base := "https://" + host + "/realms/teams"
	return v1alpha1.ApprovedIssuer{
		Name: name, Issuer: base, JWKSURL: base + "/protocol/openid-connect/certs",
		DiscoveryURL: base + "/.well-known/openid-configuration", Audience: ropeAudience, MaxTokenLifetimeMinutes: 15,
	}
}

func caller(name string, kind v1alpha1.CallerKind, iss, subject string) v1alpha1.ApprovedCaller {
	return v1alpha1.ApprovedCaller{Name: name, Kind: kind, Issuer: iss, Subject: subject}
}

// sample is spec 16 §8's list, with a second issuer.
func sample() *v1alpha1.TakeCareApprovedList {
	return &v1alpha1.TakeCareApprovedList{
		Name: ListName,
		Spec: v1alpha1.TakeCareApprovedListSpec{
			Issuers: []v1alpha1.ApprovedIssuer{issuer(corpIDP, "idp.example.com"), issuer(partnerIDP, "partner.example.org")},
			Callers: []v1alpha1.ApprovedCaller{
				caller(shopBot, v1alpha1.CallerAssistant, corpIDP, "8c1d2f0e-shop-assistant"),
				caller(payBot, v1alpha1.CallerAssistant, partnerIDP, "service-account-payments"),
				caller(alice, v1alpha1.CallerPerson, corpIDP, "41b7e9a2-alice"),
			},
		},
	}
}

// Spec 16 §8 and §14: the rules the CRD declares, read again by the
// operator.
func TestValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCareApprovedList)
		want   string
	}{
		{"spec 16's list", func(*v1alpha1.TakeCareApprovedList) {}, ""},
		{"an empty list", func(l *v1alpha1.TakeCareApprovedList) { l.Spec = v1alpha1.TakeCareApprovedListSpec{} }, ""},
		{"another name", func(l *v1alpha1.TakeCareApprovedList) { l.Name = "second" }, `named main, not "second"`},
		{"a duplicate caller", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Callers = append(l.Spec.Callers, caller("shop-again", v1alpha1.CallerAssistant, corpIDP, "8c1d2f0e-shop-assistant"))
		}, "caller shop-again: its issuer and subject name another caller"},
		{"the same subject at two issuers", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Callers = append(l.Spec.Callers, caller("shop-partner", v1alpha1.CallerAssistant, partnerIDP, "8c1d2f0e-shop-assistant"))
		}, ""},
		{"a caller's name twice", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Callers = append(l.Spec.Callers, caller(alice, v1alpha1.CallerPerson, partnerIDP, "alice"))
		}, "caller alice is listed twice"},
		{"an unknown issuer", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Issuer = "other-idp" }, "issuer other-idp is not listed"},
		{"an issuer's name twice", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers = append(l.Spec.Issuers, issuer(corpIDP, "third.example.net"))
		}, "issuer corp-idp is listed twice"},
		{"an iss twice", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers = append(l.Spec.Issuers, issuer("corp-idp-2", "idp.example.com"))
		}, "issuer corp-idp-2: its iss is already listed"},
		{"an http JWKS URL", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].JWKSURL = "http://idp.example.com/certs"
		}, wantJWKS},
		{"a JWKS URL with a query", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].JWKSURL = "https://idp.example.com/certs?x=1"
		}, wantJWKS},
		{"a JWKS URL with credentials", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].JWKSURL = "https://user@idp.example.com/certs"
		}, wantJWKS},
		{"an issuer without a host", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].Issuer = "https:///realms" }, "issuer is not an https URL"},
		{"an http discovery URL", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].DiscoveryURL = "http://idp.example.com/.well-known/openid-configuration"
		}, "discoveryURL is not an https URL"},
		{"no audience", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].Audience = "" }, "audience is empty"},
		{"a lifetime past an hour", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].MaxTokenLifetimeMinutes = 61 }, "maxTokenLifetimeMinutes"},
		{"a caller without a kind", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Kind = "" }, "kind is neither"},
		{"a subject with a space", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Subject = "a b" }, wantSubject},
		{"a name that is not a DNS label", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Name = "Shop" }, "not a DNS label"},
		{"an empty subject", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Subject = "" }, wantSubject},
		{"a subject of 255 characters", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[0].Subject = strings.Repeat("s", 255) }, ""},
		{"a subject of 256 characters", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Callers[0].Subject = strings.Repeat("s", 256)
		}, wantSubject},
		{"an empty JWKS URL", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].JWKSURL = "" }, wantJWKS},
		{"an iss of 256 characters", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Issuers[0].Issuer = longIss(256) }, ""},
		{"an iss of 257 characters", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Issuers[0].Issuer = longIss(257)
		}, "issuer is not an https URL"},
		{"nine issuers", func(l *v1alpha1.TakeCareApprovedList) {
			for i := range 7 {
				l.Spec.Issuers = append(l.Spec.Issuers, issuer(fmt.Sprintf("idp-%d", i), fmt.Sprintf("idp%d.example.com", i)))
			}
		}, "9 issuers, at most 8"},
		{"65 callers", func(l *v1alpha1.TakeCareApprovedList) {
			l.Spec.Callers = manyCallers(65)
		}, "65 callers, at most 64"},
		{"64 callers", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers = manyCallers(64) }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := sample()
			tt.mutate(l)
			err := Validate(l)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("error %v, want one containing %q", err, tt.want)
			}
		})
	}
}

// A refusal names the entry, never its subject or audience.
func TestValidateNamesNoSecretMaterial(t *testing.T) {
	l := sample()
	l.Spec.Callers = append(l.Spec.Callers, caller("shop-again", v1alpha1.CallerAssistant, corpIDP, "8c1d2f0e-shop-assistant"))
	err := Validate(l)
	if err == nil || strings.Contains(err.Error(), "8c1d2f0e") {
		t.Fatalf("error %v names the subject", err)
	}
}

// longIss is an https iss of n characters: agentgateway's JWT provider
// takes an issuer of 256 characters at most.
func longIss(n int) string {
	const base = "https://idp.example.com/"
	return base + strings.Repeat("r", n-len(base))
}

func manyCallers(n int) []v1alpha1.ApprovedCaller {
	out := make([]v1alpha1.ApprovedCaller, 0, n)
	for i := range n {
		out = append(out, caller(fmt.Sprintf("assistant-%02d", i), v1alpha1.CallerAssistant, corpIDP, fmt.Sprintf("subject-%02d", i)))
	}
	return out
}

// Spec 16 §3.1: each named entry is resolved or says why not; the others
// stay served.
func TestResolve(t *testing.T) {
	assistant := func(n string) Want { return Want{Name: n, Kind: v1alpha1.CallerAssistant} }
	person := func(n string) Want { return Want{Name: n, Kind: v1alpha1.CallerPerson} }
	tests := []struct {
		name    string
		list    func() *v1alpha1.TakeCareApprovedList
		wants   []Want
		callers []string
		res     []Resolution
	}{
		{"every entry listed", sample, []Want{assistant(shopBot), assistant(payBot), person(alice)},
			[]string{shopBot, payBot, alice}, []Resolution{Resolved, Resolved, Resolved}},
		{"an entry not listed", sample, []Want{assistant(shopBot), assistant("team-ops-assistant")},
			[]string{shopBot}, []Resolution{Resolved, NotInList}},
		{"a person named as an assistant", sample, []Want{assistant(alice), person(shopBot)},
			nil, []Resolution{WrongKind, WrongKind}},
		{"no list", func() *v1alpha1.TakeCareApprovedList { return nil }, []Want{assistant(shopBot)},
			nil, []Resolution{NotInList}},
		{"a list not named main", func() *v1alpha1.TakeCareApprovedList { l := sample(); l.Name = "second"; return l },
			[]Want{assistant(shopBot)}, nil, []Resolution{NotInList}},
		{"an issuer stored invalid", func() *v1alpha1.TakeCareApprovedList {
			l := sample()
			l.Spec.Issuers[1].JWKSURL = "http://partner.example.org/certs"
			return l
		}, []Want{assistant(shopBot), assistant(payBot)}, []string{shopBot}, []Resolution{Resolved, IssuerMissing}},
		{"a caller of an unlisted issuer", func() *v1alpha1.TakeCareApprovedList {
			l := sample()
			l.Spec.Callers[1].Issuer = "gone-idp"
			return l
		}, []Want{assistant(payBot), person(alice)}, []string{alice}, []Resolution{IssuerMissing, Resolved}},
		{"two entries with one issuer and subject", func() *v1alpha1.TakeCareApprovedList {
			l := sample()
			l.Spec.Callers = append(l.Spec.Callers, caller("shop-again", v1alpha1.CallerAssistant, corpIDP, "8c1d2f0e-shop-assistant"))
			return l
		}, []Want{assistant(shopBot), assistant("shop-again"), person(alice)}, []string{alice}, []Resolution{NotInList, NotInList, Resolved}},
		{"an iss listed twice", func() *v1alpha1.TakeCareApprovedList {
			l := sample()
			l.Spec.Issuers[1].Issuer = l.Spec.Issuers[0].Issuer
			return l
		}, []Want{assistant(shopBot), assistant(payBot)}, nil, []Resolution{IssuerMissing, IssuerMissing}},
		{"an issuer's name listed twice", func() *v1alpha1.TakeCareApprovedList {
			l := sample()
			l.Spec.Issuers = append(l.Spec.Issuers, issuer(corpIDP, "other.example.com"))
			return l
		}, []Want{assistant(shopBot), assistant(payBot), person(alice)}, []string{payBot}, []Resolution{IssuerMissing, Resolved, IssuerMissing}},
		{"a caller's name listed twice", func() *v1alpha1.TakeCareApprovedList {
			l := sample()
			l.Spec.Callers = append(l.Spec.Callers, caller(alice, v1alpha1.CallerPerson, partnerIDP, "another-alice"))
			return l
		}, []Want{assistant(shopBot), person(alice)}, []string{shopBot}, []Resolution{Resolved, NotInList}},
		{"65 callers stored", func() *v1alpha1.TakeCareApprovedList {
			l := sample()
			l.Spec.Callers = manyCallers(65)
			return l
		}, []Want{assistant("assistant-00")}, nil, []Resolution{NotInList}},
		{"64 callers stored", func() *v1alpha1.TakeCareApprovedList {
			l := sample()
			l.Spec.Callers = manyCallers(64)
			return l
		}, []Want{assistant("assistant-00")}, []string{"assistant-00"}, []Resolution{Resolved}},
		{"a caller stored without a kind", func() *v1alpha1.TakeCareApprovedList {
			l := sample()
			l.Spec.Callers[0].Kind = ""
			return l
		}, []Want{assistant(shopBot)}, nil, []Resolution{NotInList}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			callers, entries := Resolve(tt.list(), tt.wants)
			var names []string
			for _, c := range callers {
				names = append(names, c.Name)
			}
			if diff := cmp.Diff(tt.callers, names); diff != "" {
				t.Errorf("callers (-want +got):\n%s", diff)
			}
			var res []Resolution
			for i, e := range entries {
				if e.Name != tt.wants[i].Name || e.Kind != tt.wants[i].Kind {
					t.Errorf("entry %d is %s/%s, want %s/%s", i, e.Name, e.Kind, tt.wants[i].Name, tt.wants[i].Kind)
				}
				res = append(res, e.Resolution)
			}
			if diff := cmp.Diff(tt.res, res); diff != "" {
				t.Errorf("resolutions (-want +got):\n%s", diff)
			}
		})
	}
}

// A resolved caller carries its issuer's whole entry and its subject.
func TestResolveCarriesTheIssuer(t *testing.T) {
	callers, _ := Resolve(sample(), []Want{{Name: payBot, Kind: v1alpha1.CallerAssistant}})
	want := []Caller{{Name: payBot, Kind: v1alpha1.CallerAssistant, Issuer: issuer(partnerIDP, "partner.example.org"), Subject: "service-account-payments"}}
	if diff := cmp.Diff(want, callers); diff != "" {
		t.Errorf("callers (-want +got):\n%s", diff)
	}
}
