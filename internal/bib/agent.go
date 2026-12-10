// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Keys are the cluster's ServiceAccount issuer and its keys, read by the
// operator with its own identity (ADR 0030, decision 4).
type Keys struct {
	// Issuer is the discovery document's issuer, which the tokens carry
	// as iss.
	Issuer string
	// JWKS is the issuer's key set, compact JSON.
	JWKS string
}

// Known says whether the keys can be rendered: an issuer and a key set
// within the CRD's bound on jwks.inline.
func (k Keys) Known() bool { return k.Issuer != "" && k.JWKS != "" && len(k.JWKS) <= MaxInlineJWKS }

// MaxInlineJWKS is the AgentgatewayPolicy CRD's bound on jwks.inline
// (agentgateway v1.7.0: maxLength 65536).
const MaxInlineJWKS = 65536

// Subject is the subject of the tokens of a ServiceAccount: an agent's is
// the one kagent creates for its Agent, named after it, in the engine
// namespace.
func Subject(namespace, serviceAccount string) string {
	return "system:serviceaccount:" + namespace + ":" + serviceAccount
}

// AgentPolicy is the Bib's check on one route of a TakeCare agent (ADR
// 0030, decision 3), named after the route: JWT authentication in Strict
// mode with one provider, the cluster's issuer, the audience Audience, the
// keys inline and exp and sub required; and one Require on the issuer and
// the subjects together, so that another policy's JWT block on the route,
// which would replace this provider, cannot let a token of another issuer
// carrying the same sub through. Require, never Allow: every Require of
// every policy on the route must hold, while any Allow would pass.
//
// With no keys or no subject, the policy refuses every call: never an
// open route. The caller sets the labels and the owner of the route's
// other objects.
func AgentPolicy(namespace, route string, keys Keys, subjects []string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(PolicyGVK)
	u.SetNamespace(namespace)
	u.SetName(route + PolicySuffix)
	target := []any{map[string]any{keyGroup: "gateway.networking.k8s.io", keyKind: "HTTPRoute", keyName: route}}
	u.Object["spec"] = map[string]any{"targetRefs": target, "traffic": agentTraffic(keys, subjects)}
	return u
}

func agentTraffic(keys Keys, subjects []string) map[string]any {
	if !keys.Known() || len(subjects) == 0 {
		return map[string]any{keyAuthorization: require([]any{refuseAll})}
	}
	return map[string]any{
		"jwtAuthentication": map[string]any{"mode": "Strict", "providers": []any{map[string]any{
			"issuer":     keys.Issuer,
			"audiences":  []any{Audience},
			"jwks":       map[string]any{"inline": keys.JWKS},
			"validation": map[string]any{"requiredClaims": []any{"exp", "sub"}},
		}}},
		keyAuthorization: require([]any{AgentExpression(keys.Issuer, subjects)}),
	}
}

// AgentExpression is the Bib's rule on a TakeCare agent's route: the
// cluster's issuer and one of the subjects, sorted.
func AgentExpression(issuer string, subjects []string) string {
	subs := slices.Compact(slices.Sorted(slices.Values(subjects)))
	quoted := make([]string, 0, len(subs))
	for _, s := range subs {
		quoted = append(quoted, celString(s))
	}
	return "jwt.iss == " + celString(issuer) + " && jwt.sub in [" + strings.Join(quoted, ", ") + "]"
}
