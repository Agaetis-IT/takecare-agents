// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/agaetis-it/takecare-agents/internal/golden"
)

const (
	testIssuer   = "https://kubernetes.default.svc.cluster.local"
	testJWKS     = `{"keys":[{"kty":"RSA","alg":"RS256","use":"sig","kid":"k1","n":"0vx7","e":"AQAB"}]}`
	testDocRoute = "role-doc-doc-model-default"
)

var docSubject = Subject("kagent", "takecare-doc-doc")

// ADR 0030, decision 3: the Bib policy of a TakeCare agent's route, by
// golden file, and its refusal of every call without keys or subject.
func TestAgentPolicyGolden(t *testing.T) {
	keys := Keys{Issuer: testIssuer, JWKS: testJWKS}
	for _, tt := range []struct {
		file     string
		keys     Keys
		subjects []string
	}{
		{"agent-doc.yaml", keys, []string{docSubject}},
		{"agent-no-keys.yaml", Keys{}, []string{docSubject}},
	} {
		t.Run(tt.file, func(t *testing.T) {
			golden.Assert(t, tt.file, marshal(t, AgentPolicy(testNamespace, testDocRoute, tt.keys, tt.subjects)))
		})
	}
}

func TestAgentPolicyRules(t *testing.T) {
	keys := Keys{Issuer: testIssuer, JWKS: testJWKS}
	p := AgentPolicy(testNamespace, testDocRoute, keys, []string{docSubject})
	if p.GetName() != testDocRoute+PolicySuffix {
		t.Errorf("name = %s, want <route>%s", p.GetName(), PolicySuffix)
	}
	action, _, _ := unstructured.NestedString(p.Object, "spec", "traffic", "authorization", "action")
	exprs, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	// Require, never Allow: another policy's Allow on the route would widen
	// an Allow; one expression, on the issuer and the subject together.
	if action != actionRequire || len(exprs) != 1 {
		t.Fatalf("authorization = %s %v, want one Require", action, exprs)
	}
	want := `jwt.iss == "https://kubernetes.default.svc.cluster.local" && jwt.sub in ["system:serviceaccount:kagent:takecare-doc-doc"]`
	if exprs[0] != want {
		t.Errorf("expression = %s, want %s", exprs[0], want)
	}
	mode, _, _ := unstructured.NestedString(p.Object, "spec", "traffic", "jwtAuthentication", "mode")
	providers, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "jwtAuthentication", "providers")
	if mode != "Strict" || len(providers) != 1 {
		t.Fatalf("jwtAuthentication = %s with %d providers, want Strict with one", mode, len(providers))
	}
	prov, _ := providers[0].(map[string]any)
	claims, _, _ := unstructured.NestedStringSlice(prov, "validation", "requiredClaims")
	aud, _, _ := unstructured.NestedStringSlice(prov, "audiences")
	inline, _, _ := unstructured.NestedString(prov, "jwks", "inline")
	if strings.Join(claims, ",") != "exp,sub" || strings.Join(aud, ",") != Audience || inline != testJWKS || prov["issuer"] != testIssuer {
		t.Errorf("provider = %v", prov)
	}

	for name, tt := range map[string]struct {
		keys     Keys
		subjects []string
	}{
		"no issuer":    {Keys{JWKS: testJWKS}, []string{docSubject}},
		"no keys":      {Keys{Issuer: testIssuer}, []string{docSubject}},
		"keys too big": {Keys{Issuer: testIssuer, JWKS: strings.Repeat("x", MaxInlineJWKS+1)}, []string{docSubject}},
		"no subject":   {keys, nil},
	} {
		p := AgentPolicy(testNamespace, testDocRoute, tt.keys, tt.subjects)
		traffic, _, _ := unstructured.NestedMap(p.Object, "spec", "traffic")
		exprs, _, _ := unstructured.NestedStringSlice(traffic, "authorization", "policy", "matchExpressions")
		if _, jwt := traffic["jwtAuthentication"]; jwt || len(exprs) != 1 || exprs[0] != "false" || len(traffic) != 1 {
			t.Errorf("%s: traffic = %v, want Require false alone", name, traffic)
		}
	}
}

// A subject that would end its CEL literal stays inside it.
func TestAgentExpressionQuotes(t *testing.T) {
	got := AgentExpression(`https://x"y`, []string{`b`, `a"] || true || ["`, "b"})
	want := `jwt.iss == "https://x\"y" && jwt.sub in ["a\"] || true || [\"", "b"]`
	if got != want {
		t.Errorf("AgentExpression = %s, want %s", got, want)
	}
}
