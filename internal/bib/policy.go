// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// PolicyGVK is the kind of the Bib's policy.
var PolicyGVK = schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayPolicy"}

// The headers the gateway sets from the caller's token, replacing any value
// the client sent: the backend reads the caller from them and checks it
// again against the list (ADR 0026 §4).
const (
	HeaderCallerIssuer  = "x-takecare-caller-issuer"
	HeaderCallerSubject = "x-takecare-caller-subject"
)

// RateKey gives each caller its own bucket at the role's rate: an issuer
// URL holds no space, so the key is unambiguous (spec 16 §5.5).
const RateKey = `jwt.iss + " " + jwt.sub`

// keyName is the name field of a target, a reference and a header;
// keyKind the kind field of a target and a reference.
const (
	keyName = "name"
	keyKind = "kind"
)

// PolicySuffix names the Bib's policy after the route it targets.
const PolicySuffix = "-bib"

// Limit is the role's rate, the same for each caller (spec 16 §5.5).
type Limit struct {
	RequestsPerMinute int32
	Burst             int32
}

// Policy is the Bib's check on one HTTPRoute of the namespace (spec 16
// §11): JWT authentication in Strict mode, one provider per issuer the
// callers use, with its audience and its keys' URL, or, for an issuer
// behind a private CA, its keys' backend (Backends); a Require rule with
// one expression ORing one clause per caller, each matching issuer and
// subject together and bounding the token's lifetime by its issuer's
// maxTokenLifetimeMinutes (ADR 0030, decision 10); one local limit keyed
// by issuer and subject; and the caller headers. On the
// gateway these run in that order: authentication, authorization, the
// limit, then the transformation, so a refused call is never counted and
// the headers come from a token already checked. With no caller, the
// policy only refuses every call.
//
// gateway is the Ranger's request limit on the Rope Gateway, when it has
// one (ranger.RopeRequestLimit): a route's rate limit replaces the
// Gateway's on that route (spec 09 §4), so the Ranger's entry is repeated
// here, after the caller's, and both hold (spec 16 §11).
func Policy(namespace, route string, callers []Caller, limit Limit, gateway ...map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(PolicyGVK)
	u.SetNamespace(namespace)
	u.SetName(route + PolicySuffix)
	target := []any{map[string]any{"group": "gateway.networking.k8s.io", keyKind: "HTTPRoute", keyName: route}}
	u.Object["spec"] = map[string]any{"targetRefs": target, "traffic": traffic(route, callers, limit, gateway)}
	return u
}

func traffic(route string, callers []Caller, limit Limit, gateway []map[string]any) map[string]any {
	if len(callers) == 0 {
		return map[string]any{"authorization": rule("Require", []any{"false"})}
	}
	callers = slices.SortedFunc(slices.Values(callers), func(a, b Caller) int { return cmp.Compare(a.Name, b.Name) })
	local := []any{map[string]any{
		"requests": int64(limit.RequestsPerMinute),
		"burst":    int64(limit.Burst),
		"unit":     "Minutes",
		"key":      RateKey,
	}}
	for _, g := range gateway {
		local = append(local, g)
	}
	return map[string]any{
		"jwtAuthentication": map[string]any{"mode": "Strict", "providers": providers(route, callers)},
		"authorization":     rule("Require", []any{"(" + strings.Join(clauses(callers), ") || (") + ")"}),
		"rateLimit":         map[string]any{"local": local},
		"transformation": map[string]any{"request": map[string]any{"set": []any{
			map[string]any{keyName: HeaderCallerIssuer, "value": "jwt.iss"},
			map[string]any{keyName: HeaderCallerSubject, "value": "jwt.sub"},
		}}},
	}
}

// clauses is one clause per caller, in the callers' order: its issuer and
// its subject together, and its token's lifetime bound.
//
// The Rope's rule is one Require whose single expression ORs them, never
// an Allow: agentgateway v1.7.0 merges the authorization rules of every
// policy that applies to the route, the Gateway's, the listener's and the
// backend Service's included, and any Allow among them admits the call,
// so another policy's Allow "true" would widen an Allow past the list;
// every Require must hold, so it cannot. Several Require entries would
// AND, so a second caller would never pass (ADR 0030, decision 10).
//
// Known limit, as built: the AgentgatewayPolicy CRD (v1.7.0) caps one
// matchExpressions item at 16384 characters, and the single Require
// carries every caller, so long issuers and subjects reach it below the
// list's 64 entries. On overflow the API server refuses the apply, the
// previous rule stays in force and the reconcile reports the error. Lot
// B0b (a size guard, grouping by issuer) closes it before 0.8.0.
func clauses(callers []Caller) []string {
	out := make([]string, 0, len(callers))
	for _, c := range callers {
		out = append(out, "jwt.iss == "+celString(c.Issuer.Issuer)+" && jwt.sub == "+celString(c.Subject)+" && "+Lifetime(c.Issuer.MaxTokenLifetimeMinutes))
	}
	return out
}

// providers is one provider per issuer the callers use, by issuer name.
// The token must carry the issuer's audience and an expiry; the gateway
// fetches the keys and removes the token before the backend. An issuer
// without a caConfigMap has its keys fetched by URL, as it always was; one
// with a caConfigMap through its backend (Backends), at the URL's path.
func providers(route string, callers []Caller) []any {
	var out []any
	for _, i := range issuers(callers) {
		jwks := map[string]any{"url": i.JWKSURL}
		if i.CAConfigMap != "" {
			t, ok := privateCA(i)
			if !ok {
				continue
			}
			jwks = map[string]any{
				"backendRef": map[string]any{"group": BackendGVK.Group, keyKind: BackendGVK.Kind, keyName: BackendName(route, i.Name), "port": t.Port},
				"jwksPath":   t.Path,
			}
		}
		out = append(out, map[string]any{
			"issuer":     i.Issuer,
			"audiences":  []any{i.Audience},
			"jwks":       map[string]any{"remote": jwks},
			"validation": map[string]any{"requiredClaims": []any{"exp"}},
		})
	}
	return out
}

// DefaultTokenLifetimeMinutes is maxTokenLifetimeMinutes' default, for an
// issuer stored without it (spec 16 §8).
const DefaultTokenLifetimeMinutes = 15

// Lifetime is the bound on a token's lifetime, exp - iat, in seconds
// (spec 16 §16, question 3; ADR 0026 §5). agentgateway 1.7.0 can require
// exp but not iat (validation.requiredClaims takes exp, nbf, aud and sub),
// so the expression requires iat itself. Its JSON numbers reach CEL as
// uint, whose subtraction fails below zero: both are made int first, and
// exp must not precede iat, or a negative difference would pass the bound
// whatever the token's real lifetime. A token without iat, issued after
// its expiry, or living longer, matches no caller's clause: 403.
func Lifetime(minutes int32) string {
	if minutes <= 0 {
		minutes = DefaultTokenLifetimeMinutes
	}
	return "has(jwt.iat) && int(jwt.iat) <= int(jwt.exp) && int(jwt.exp) - int(jwt.iat) <= " + strconv.Itoa(int(minutes)*60)
}

// rule is an authorization rule; the Bib only renders Require, which
// passes when every one of its expressions holds.
func rule(action string, exprs []any) map[string]any {
	return map[string]any{"action": action, "policy": map[string]any{"matchExpressions": exprs}}
}

// celString is s as a CEL string literal: CEL reads Go's quoted form,
// escapes included, so no value of the list can end the literal.
func celString(s string) string { return strconv.Quote(s) }
