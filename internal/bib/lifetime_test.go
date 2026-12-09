// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"maps"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The token's claims the bound reads.
const (
	claimIat = "iat"
	claimExp = "exp"
	claimIss = "iss"
	claimSub = "sub"
)

// The samples' subjects (sample()).
const (
	subjectShop  = "8c1d2f0e-shop-assistant"
	subjectAlice = "41b7e9a2-alice"
	subjectPay   = "service-account-payments"
)

// Spec 16 §16, question 3: each caller's clause bounds its token's
// lifetime by its issuer's maxTokenLifetimeMinutes, 15 when the issuer was
// stored without it.
func TestPolicyBoundsTokenLifetime(t *testing.T) {
	l := sample()
	l.Spec.Issuers[0].MaxTokenLifetimeMinutes = 0 // corp-idp: the default
	l.Spec.Issuers[1].MaxTokenLifetimeMinutes = 5 // partner-idp
	for _, e := range clausesOf(t, all(l), spec16Limit) {
		want := "<= 900"
		if strings.Contains(e, "partner.example.org") {
			want = "<= 300"
		}
		if !strings.HasSuffix(e, " && has(jwt.iat) && int(jwt.iat) <= int(jwt.exp) && int(jwt.exp) - int(jwt.iat) "+want) {
			t.Errorf("clause %q does not bound the lifetime %s", e, want)
		}
	}
}

// compile is expr as a program of cel-go, which stands in for the
// gateway's CEL engine; it says whether claims satisfy it. An evaluation
// error is no match, as the gateway reads it.
func compile(t *testing.T, expr string) func(claims map[string]any) bool {
	t.Helper()
	env, err := cel.NewEnv(cel.Variable("jwt", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	ast, issues := env.Compile(expr)
	if issues.Err() != nil {
		t.Fatal(issues.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	return func(claims map[string]any) bool {
		out, _, err := prg.Eval(map[string]any{"jwt": claims})
		return err == nil && out.Value() == true
	}
}

// The Require's one expression, as the gateway reads it: each listed
// caller passes with its own issuer, while a stranger, a listed subject
// under another listed issuer, and a listed caller's long-lived token are
// refused; a clause that does not match never makes another fail.
func TestRequireExpression(t *testing.T) {
	ok := compile(t, requireOf(t, Policy(testNamespace, testRoute, all(sample()), spec16Limit)))
	const iat = uint64(1_796_000_000)
	const corp, partner = "https://idp.example.com/realms/teams", "https://partner.example.org/realms/teams"
	for _, tc := range []struct {
		name, iss, sub string
		life           uint64
		want           bool
	}{
		{"shop", corp, subjectShop, 600, true},
		{"alice", corp, subjectAlice, 600, true},
		{"pay, the other issuer", partner, subjectPay, 600, true},
		{"a stranger", corp, "someone-else", 600, false},
		{"shop's subject under the other issuer", partner, subjectShop, 600, false},
		{"pay's subject under the first issuer", corp, subjectPay, 600, false},
		{"alice's subject under the other issuer", partner, subjectAlice, 600, false},
		{"an unlisted issuer", "https://other.example.net/realms/teams", subjectShop, 600, false},
		{"a subject's prefix", corp, subjectShop[:8], 600, false},
		{"shop's token living an hour", corp, subjectShop, 3600, false},
		{"pay's token living an hour", partner, subjectPay, 3600, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := map[string]any{claimIss: tc.iss, claimSub: tc.sub, claimIat: iat, claimExp: iat + tc.life}
			if got := ok(claims); got != tc.want {
				t.Errorf("claims %v: passed %v, want %v", claims, got, tc.want)
			}
		})
	}
	if compile(t, requireOf(t, Policy(testNamespace, testRoute, nil, spec16Limit)))(map[string]any{claimIss: corp, claimSub: subjectAlice, claimIat: iat, claimExp: iat + 60}) {
		t.Error("with no caller the rule passes a token")
	}
}

// The lifetime bound as the gateway reads it: agentgateway 1.7.0 gives
// JSON numbers to CEL as uint (its serde serializer), and a uint
// subtraction below zero is an error, which the rule reads as no match;
// the clause makes them int, so it refuses an exp before iat itself. The
// chart smoke runs the long-lived and iat-less tokens against the pinned
// gateway.
func TestLifetimeExpression(t *testing.T) {
	const iss, sub = "https://idp.example.com/realms/teams", subjectAlice
	ok := compile(t, requireOf(t, Policy(testNamespace, testRoute, []Caller{{
		Name: alice, Kind: v1alpha1.CallerPerson, Subject: sub,
		Issuer: v1alpha1.ApprovedIssuer{Name: corpIDP, Issuer: iss, Audience: ropeAudience, MaxTokenLifetimeMinutes: 15},
	}}, spec16Limit)))
	const iat = uint64(1_796_000_000)
	for _, tc := range []struct {
		name   string
		claims map[string]any
		want   bool
	}{
		{"15 minutes exactly", map[string]any{claimIat: iat, claimExp: iat + 900}, true},
		{"one second more", map[string]any{claimIat: iat, claimExp: iat + 901}, false},
		{"an hour", map[string]any{claimIat: iat, claimExp: iat + 3600}, false},
		{"no iat", map[string]any{claimExp: iat + 60}, false},
		{"exp before iat", map[string]any{claimIat: iat, claimExp: iat - 60}, false},
		{"iat far past exp", map[string]any{claimIat: iat + 10*365*86400, claimExp: iat + 86400}, false},
		{"numbers as doubles", map[string]any{claimIat: float64(iat), claimExp: float64(iat + 600)}, true},
		{"another subject", map[string]any{claimIat: iat, claimExp: iat + 60, claimSub: "bob"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := map[string]any{claimIss: iss, claimSub: sub}
			maps.Copy(claims, tc.claims)
			if got := ok(claims); got != tc.want {
				t.Errorf("claims %v: passed %v, want %v", claims, got, tc.want)
			}
		})
	}
}
