// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
)

const (
	testNamespace = "takecare-system"
	testRoute     = "rope-guide-platform"
)

// spec16Limit is spec 16 §3.1's default rate.
var spec16Limit = Limit{RequestsPerMinute: 10, Burst: 3}

func all(list *v1alpha1.TakeCareApprovedList) []Caller {
	wants := make([]Want, 0, len(list.Spec.Callers))
	for _, c := range list.Spec.Callers {
		wants = append(wants, Want{Name: c.Name, Kind: c.Kind})
	}
	callers, _ := Resolve(list, wants)
	return callers
}

func marshal(t *testing.T, u *unstructured.Unstructured) []byte {
	t.Helper()
	out, err := yaml.Marshal(u.Object)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Spec 16 §14: the Bib's rendering, by golden files.
func TestPolicyGolden(t *testing.T) {
	tests := []struct {
		file    string
		callers []Caller
		limit   Limit
	}{
		// Two issuers, three callers: one provider each, one expression
		// per caller, one limit, the headers.
		{"two-issuers.yaml", all(sample()), spec16Limit},
		// One issuer used: the other is not rendered.
		{"one-issuer.yaml", all(sample())[:1], Limit{RequestsPerMinute: 120}},
		// No resolved caller: every call refused.
		{"no-caller.yaml", nil, spec16Limit},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			golden.Assert(t, tt.file, marshal(t, Policy(testNamespace, testRoute, tt.callers, tt.limit)))
		})
	}
}

// traffic returns the rendered policy's traffic section.
func trafficOf(t *testing.T, u *unstructured.Unstructured) map[string]any {
	t.Helper()
	tr, ok, err := unstructured.NestedMap(u.Object, "spec", "traffic")
	if err != nil || !ok {
		t.Fatalf("no spec.traffic: %v", err)
	}
	return tr
}

func allowOf(t *testing.T, u *unstructured.Unstructured) []string {
	t.Helper()
	exprs, _, err := unstructured.NestedStringSlice(trafficOf(t, u), "authorization", "policy", "matchExpressions")
	if err != nil {
		t.Fatal(err)
	}
	return exprs
}

// The policy targets the route it is named after, in the namespace given.
func TestPolicyTargetsTheRoute(t *testing.T) {
	u := Policy(testNamespace, testRoute, all(sample()), spec16Limit)
	if u.GetName() != testRoute+"-bib" || u.GetNamespace() != testNamespace || u.GroupVersionKind() != PolicyGVK {
		t.Errorf("policy %s %s/%s", u.GroupVersionKind(), u.GetNamespace(), u.GetName())
	}
	refs, _, _ := unstructured.NestedSlice(u.Object, "spec", "targetRefs")
	want := []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": testRoute}}
	if !slices.EqualFunc(refs, want, func(a, b any) bool { return yamlEqual(t, a, b) }) {
		t.Errorf("targetRefs %v, want %v", refs, want)
	}
}

func yamlEqual(t *testing.T, a, b any) bool {
	t.Helper()
	x, err := yaml.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := yaml.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(x) == string(y)
}

// 64 callers: 64 Allow expressions, and still exactly one local limit,
// keyed by issuer and subject (spec 16 §5.5: agentgateway bounds the
// local and conditional lists to 16 entries).
func TestPolicySixtyFourCallers(t *testing.T) {
	l := sample()
	l.Spec.Callers = manyCallers(MaxCallers)
	u := Policy(testNamespace, testRoute, all(l), spec16Limit)
	if got := len(allowOf(t, u)); got != MaxCallers {
		t.Errorf("%d Allow expressions, want %d", got, MaxCallers)
	}
	local, _, err := unstructured.NestedSlice(trafficOf(t, u), "rateLimit", "local")
	if err != nil {
		t.Fatal(err)
	}
	if len(local) != 1 {
		t.Fatalf("%d local limits, want exactly 1", len(local))
	}
	entry, _ := local[0].(map[string]any)
	if entry["key"] != RateKey || entry["requests"] != int64(10) || entry["burst"] != int64(3) || entry["unit"] != "Minutes" {
		t.Errorf("local limit %v", entry)
	}
	providers, _, _ := unstructured.NestedSlice(trafficOf(t, u), "jwtAuthentication", "providers")
	if len(providers) != 1 {
		t.Errorf("%d providers for one issuer used, want 1", len(providers))
	}
}

// Spec 16 §14, D8: a caller removed from the list disappears from the
// rendered rule; the others stay.
func TestPolicyCallerRemoved(t *testing.T) {
	before := allowOf(t, Policy(testNamespace, testRoute, all(sample()), spec16Limit))
	l := sample()
	l.Spec.Callers = slices.DeleteFunc(l.Spec.Callers, func(c v1alpha1.ApprovedCaller) bool { return c.Name == shopBot })
	after := allowOf(t, Policy(testNamespace, testRoute, all(l), spec16Limit))
	if len(after) != len(before)-1 {
		t.Fatalf("%d expressions after the removal, want %d", len(after), len(before)-1)
	}
	for _, e := range after {
		if strings.Contains(e, "8c1d2f0e-shop-assistant") {
			t.Errorf("the removed caller is still allowed: %s", e)
		}
	}
	// The last caller removed: the route refuses every call.
	l.Spec.Callers = nil
	tr := trafficOf(t, Policy(testNamespace, testRoute, all(l), spec16Limit))
	if a, _, _ := unstructured.NestedString(tr, "authorization", "action"); a != "Require" {
		t.Errorf("with no caller the rule is %q, want Require", a)
	}
	if got := allowOf(t, Policy(testNamespace, testRoute, nil, spec16Limit)); !slices.Equal(got, []string{"false"}) {
		t.Errorf("with no caller the expressions are %v, want [false]", got)
	}
	for _, k := range []string{"jwtAuthentication", "rateLimit", "transformation"} {
		if _, ok := tr[k]; ok {
			t.Errorf("with no caller the policy still renders %s", k)
		}
	}
}

// Each expression matches the issuer and the subject together: a token of
// one issuer cannot pass as the same subject of another.
func TestPolicyMatchesIssuerAndSubjectTogether(t *testing.T) {
	for _, e := range allowOf(t, Policy(testNamespace, testRoute, all(sample()), spec16Limit)) {
		if !strings.HasPrefix(e, "jwt.iss == ") || !strings.Contains(e, " && jwt.sub == ") {
			t.Errorf("expression %q does not match issuer and subject together", e)
		}
	}
}

// The caller headers are set, never added: a value the client sent is
// replaced (ADR 0026 §3).
func TestPolicySetsCallerHeaders(t *testing.T) {
	tr := trafficOf(t, Policy(testNamespace, testRoute, all(sample()), spec16Limit))
	req, _, _ := unstructured.NestedMap(tr, "transformation", "request")
	if _, ok := req["add"]; ok {
		t.Error("the caller headers are added, so a forged value would stay")
	}
	set, _ := req["set"].([]any)
	got := map[string]any{}
	for _, s := range set {
		h, _ := s.(map[string]any)
		got[h["name"].(string)] = h["value"]
	}
	if got[HeaderCallerIssuer] != "jwt.iss" || got[HeaderCallerSubject] != "jwt.sub" || len(got) != 2 {
		t.Errorf("headers set %v", got)
	}
}

// Every provider requires the audience and an expiry, authenticates in
// Strict mode, and never keeps the token for the backend.
func TestPolicyAuthenticationIsStrict(t *testing.T) {
	tr := trafficOf(t, Policy(testNamespace, testRoute, all(sample()), spec16Limit))
	jwt, _, _ := unstructured.NestedMap(tr, "jwtAuthentication")
	if jwt["mode"] != "Strict" {
		t.Errorf("mode %v, want Strict", jwt["mode"])
	}
	if _, ok := jwt["preserveToken"]; ok {
		t.Error("the token is preserved for the backend")
	}
	providers, _ := jwt["providers"].([]any)
	if len(providers) != 2 {
		t.Fatalf("%d providers, want one per issuer used", len(providers))
	}
	for _, p := range providers {
		m, _ := p.(map[string]any)
		if aud, _ := m["audiences"].([]any); len(aud) != 1 || aud[0] != "takecare-rope" {
			t.Errorf("provider %v: audiences %v", m["issuer"], m["audiences"])
		}
		claims, _, _ := unstructured.NestedSlice(m, "validation", "requiredClaims")
		if !slices.Contains(claims, any("exp")) {
			t.Errorf("provider %v does not require exp", m["issuer"])
		}
		if _, _, err := unstructured.NestedString(m, "jwks", "remote", "url"); err != nil {
			t.Errorf("provider %v: %v", m["issuer"], err)
		}
		if _, ok, _ := unstructured.NestedFieldNoCopy(m, "jwks", "inline"); ok {
			t.Errorf("provider %v has inline keys", m["issuer"])
		}
	}
}

// The rendering is the same whatever the callers' order.
func TestPolicyIsDeterministic(t *testing.T) {
	callers := all(sample())
	want := marshal(t, Policy(testNamespace, testRoute, callers, spec16Limit))
	slices.Reverse(callers)
	if got := marshal(t, Policy(testNamespace, testRoute, callers, spec16Limit)); string(got) != string(want) {
		t.Errorf("the order of the callers changes the policy:\n%s\nvs\n%s", got, want)
	}
}

// No value of the list can end the CEL literal it is written into.
func TestCELString(t *testing.T) {
	tests := map[string]string{
		"41b7e9a2-alice":   `"41b7e9a2-alice"`,
		`a" || true || "b`: `"a\" || true || \"b"`,
		`back\slash`:       `"back\\slash"`,
		"line\nbreak":      `"line\nbreak"`,
	}
	for in, want := range tests {
		if got := celString(in); got != want {
			t.Errorf("celString(%q) = %s, want %s", in, got, want)
		}
	}
}

// The Ranger's request limit on the Rope Gateway is repeated on the route,
// after the caller's own: a route's limit replaces the Gateway's there
// (spec 09 §4), so without it the Ranger's limit would never bite on a
// Rope route. With no caller nothing is limited: every call is refused.
func TestPolicyRepeatsTheRangerLimit(t *testing.T) {
	ranger := map[string]any{"requests": int64(600), "unit": "Minutes"}
	local, _, err := unstructured.NestedSlice(trafficOf(t, Policy(testNamespace, testRoute, all(sample()), spec16Limit, ranger)), "rateLimit", "local")
	if err != nil {
		t.Fatal(err)
	}
	if len(local) != 2 {
		t.Fatalf("%d local limits, want the caller's and the Ranger's", len(local))
	}
	if first, _ := local[0].(map[string]any); first["key"] != RateKey {
		t.Errorf("the caller's limit is not first: %v", local[0])
	}
	if !yamlEqual(t, local[1], ranger) {
		t.Errorf("the Ranger's limit is %v, want %v", local[1], ranger)
	}
	if _, ok := trafficOf(t, Policy(testNamespace, testRoute, nil, spec16Limit, ranger))["rateLimit"]; ok {
		t.Error("a policy with no caller renders a limit")
	}
}
