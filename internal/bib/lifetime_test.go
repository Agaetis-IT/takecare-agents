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
)

// Spec 16 §16, question 3: each caller's Allow expression bounds its
// token's lifetime by its issuer's maxTokenLifetimeMinutes, 15 when the
// issuer was stored without it.
func TestPolicyBoundsTokenLifetime(t *testing.T) {
	l := sample()
	l.Spec.Issuers[0].MaxTokenLifetimeMinutes = 0 // corp-idp: the default
	l.Spec.Issuers[1].MaxTokenLifetimeMinutes = 5 // partner-idp
	for _, e := range allowOf(t, Policy(testNamespace, testRoute, all(l), spec16Limit)) {
		want := "<= 900"
		if strings.Contains(e, "partner.example.org") {
			want = "<= 300"
		}
		if !strings.HasSuffix(e, " && has(jwt.iat) && int(jwt.iat) <= int(jwt.exp) && int(jwt.exp) - int(jwt.iat) "+want) {
			t.Errorf("expression %q does not bound the lifetime %s", e, want)
		}
	}
}

// The expression as the gateway reads it: agentgateway 1.7.0 gives JSON
// numbers to CEL as uint (its serde serializer), and a uint subtraction
// below zero is an error, which the Allow rule reads as no match; the
// expression makes them int, so it refuses an exp before iat itself. cel-go
// stands in for the gateway's CEL engine; the chart smoke runs the
// long-lived and iat-less tokens against the pinned gateway.
func TestLifetimeExpression(t *testing.T) {
	const iss, sub = "https://idp.example.com/realms/teams", "41b7e9a2-alice"
	expr := allowOf(t, Policy(testNamespace, testRoute, []Caller{{
		Name: alice, Kind: v1alpha1.CallerPerson, Subject: sub,
		Issuer: v1alpha1.ApprovedIssuer{Name: corpIDP, Issuer: iss, Audience: ropeAudience, MaxTokenLifetimeMinutes: 15},
	}}, spec16Limit))[0]
	env, err := cel.NewEnv(cel.Variable("jwt", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss2 := env.Compile(expr)
	if iss2.Err() != nil {
		t.Fatal(iss2.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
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
		{"another subject", map[string]any{claimIat: iat, claimExp: iat + 60, "sub": "bob"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := map[string]any{"iss": iss, "sub": sub}
			maps.Copy(claims, tc.claims)
			out, _, err := prg.Eval(map[string]any{"jwt": claims})
			got := err == nil && out.Value() == true
			if got != tc.want {
				t.Errorf("claims %v: allowed %v (err %v), want %v", claims, got, err, tc.want)
			}
		})
	}
}
