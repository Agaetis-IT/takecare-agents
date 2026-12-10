// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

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
// keyKind the kind field of a target and a reference; the others are the
// field names the policies and the sidecar's configuration repeat.
const (
	keyName          = "name"
	keyKind          = "kind"
	keyGroup         = "group"
	keyAuthorization = "authorization"
	keyPort          = "port"
	keyKey           = "key"
	actionRequire    = "Require"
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
// one expression ORing one clause per issuer, each matching the issuer
// and its callers' subjects together and bounding the token's lifetime by
// the issuer's maxTokenLifetimeMinutes (Expression; ADR 0030, decision
// 10); one local limit keyed by issuer and subject; and the caller
// headers. On the gateway these run in that order: authentication,
// authorization, the limit, then the transformation, so a refused call is
// never counted and the headers come from a token already checked. With
// no caller, or a rule past the CRD's cap (RuleFits), the policy only
// refuses every call.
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
	target := []any{map[string]any{keyGroup: "gateway.networking.k8s.io", keyKind: "HTTPRoute", keyName: route}}
	u.Object["spec"] = map[string]any{"targetRefs": target, "traffic": traffic(route, callers, limit, gateway)}
	return u
}

func traffic(route string, callers []Caller, limit Limit, gateway []map[string]any) map[string]any {
	expr := Expression(callers)
	if len(callers) == 0 || utf8.RuneCountInString(expr) > MaxExpressionLength {
		return map[string]any{keyAuthorization: require([]any{refuseAll})}
	}
	callers = slices.SortedFunc(slices.Values(callers), func(a, b Caller) int { return cmp.Compare(a.Name, b.Name) })
	local := []any{map[string]any{
		"requests": int64(limit.RequestsPerMinute),
		"burst":    int64(limit.Burst),
		"unit":     "Minutes",
		keyKey:     RateKey,
	}}
	for _, g := range gateway {
		local = append(local, g)
	}
	return map[string]any{
		"jwtAuthentication": map[string]any{"mode": "Strict", "providers": providers(route, callers)},
		keyAuthorization:    require([]any{expr}),
		"rateLimit":         map[string]any{"local": local},
		"transformation": map[string]any{"request": map[string]any{"set": []any{
			map[string]any{keyName: HeaderCallerIssuer, "value": "jwt.iss"},
			map[string]any{keyName: HeaderCallerSubject, "value": "jwt.sub"},
		}}},
	}
}

// MaxExpressionLength is the AgentgatewayPolicy CRD's bound on one
// matchExpressions item (agentgateway v1.7.0: maxLength 16384), which the
// API server counts in characters, not bytes.
const MaxExpressionLength = 16384

// refuseAll is the rule's expression when no caller may pass.
const refuseAll = "false"

// Expression is the Rope's rule: one expression ORing one clause per
// issuer the callers use, by iss, each matching its iss, its callers'
// subjects in a list, sorted, and its tokens' lifetime bound; "false"
// with no caller. A subject is only ever matched with its own issuer.
//
// The Rope's rule is one Require whose single expression ORs them, never
// an Allow: agentgateway v1.7.0 merges the authorization rules of every
// policy that applies to the route, the Gateway's, the listener's and the
// backend Service's included, and any Allow among them admits the call,
// so another policy's Allow "true" would widen an Allow past the list;
// every Require must hold, so it cannot. Several Require entries would
// AND, so a second caller would never pass (ADR 0030, decision 10).
//
// The single expression carries every caller, and the CRD caps it at
// MaxExpressionLength characters. Grouping by issuer writes each issuer
// and its lifetime bound once, so 64 long subjects of one issuer fit;
// the list's maxima do not. Past the cap, Policy renders Require "false"
// instead, refusing every call, and the Guide says why (RopeReady False,
// RopeRuleTooLarge): the API server would refuse the longer rule, and
// the previous one would stay in force, a removed caller still passing.
func Expression(callers []Caller) string {
	if len(callers) == 0 {
		return refuseAll
	}
	subjects := map[string][]string{}
	lifetimes := map[string]int32{}
	for _, c := range callers {
		subjects[c.Issuer.Issuer] = append(subjects[c.Issuer.Issuer], c.Subject)
		lifetimes[c.Issuer.Issuer] = c.Issuer.MaxTokenLifetimeMinutes
	}
	clauses := make([]string, 0, len(subjects))
	for _, iss := range slices.Sorted(maps.Keys(subjects)) {
		subs := slices.Compact(slices.Sorted(slices.Values(subjects[iss])))
		quoted := make([]string, 0, len(subs))
		for _, s := range subs {
			quoted = append(quoted, celString(s))
		}
		clauses = append(clauses, "jwt.iss == "+celString(iss)+" && jwt.sub in ["+strings.Join(quoted, ", ")+"] && "+Lifetime(lifetimes[iss]))
	}
	return "(" + strings.Join(clauses, ") || (") + ")"
}

// RuleFits says whether the callers' rule fits the CRD's cap; when it
// does not, Policy refuses every call.
func RuleFits(callers []Caller) bool {
	return utf8.RuneCountInString(Expression(callers)) <= MaxExpressionLength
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
				"backendRef": map[string]any{keyGroup: BackendGVK.Group, keyKind: BackendGVK.Kind, keyName: BackendName(route, i.Name), keyPort: t.Port},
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

// require is an authorization rule with the action Require, the only one
// the Bib renders: it passes when every one of its expressions holds.
func require(exprs []any) map[string]any {
	return map[string]any{"action": actionRequire, "policy": map[string]any{"matchExpressions": exprs}}
}

// celString is s as a CEL string literal: CEL reads Go's quoted form,
// escapes included, so no value of the list can end the literal.
func celString(s string) string { return strconv.Quote(s) }
