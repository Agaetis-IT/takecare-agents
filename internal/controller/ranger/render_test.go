// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package ranger

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// The three policies at Practitioner, exactly as applied (spec 09 §4).
func TestRenderPractitionerGolden(t *testing.T) {
	tokens, requests, burst := int64(2000000), int32(120), int32(20)
	rg := &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
		Level: v1alpha1.LevelPractitioner,
		Masking: v1alpha1.Masking{
			Builtins: []v1alpha1.MaskingBuiltin{"CreditCard", email, phoneNumber, ssn},
			Patterns: []v1alpha1.NamedPattern{{Name: "iban", Regex: `[A-Z]{2}\d{2}[A-Z0-9]{11,30}`}},
		},
		Filtering: v1alpha1.Filtering{Patterns: []v1alpha1.NamedPattern{{Name: "internal-token", Regex: `itk_[A-Za-z0-9]{32}`}}},
		Caps:      v1alpha1.Caps{Gateway: &v1alpha1.Budget{TokensPerHour: &tokens, RequestsPerMinute: &requests, Burst: &burst}},
	}}
	rg.Spec.Caps.Models = []v1alpha1.ModelCap{{Name: modelDefault, TokensPerHour: &tokens}}
	rg.Spec.Models = []v1alpha1.RoleModels{{Kind: v1alpha1.KindTakeCareDoc, Allowed: []string{modelDefault}}}
	for _, p := range render(rg, "agentgateway-proxy", docRoutes, a2aRoutes{}) {
		out := policyYAML(t, p)
		golden.Assert(t, p.name+".yaml", out)
	}
}

const (
	journalLog   = "journal:Log"
	modelDefault = "default"
	modelBig     = "big"
	testCIDR     = "10.0.0.0/8"
)

// docRoutes are one Doc's routes to two models.
var docRoutes = []modelRoute{
	{name: "role-doc-3-doc-model-3-big", kind: v1alpha1.KindTakeCareDoc, model: modelBig},
	{name: "role-doc-3-doc-model-7-default", kind: v1alpha1.KindTakeCareDoc, model: modelDefault},
}

// The Intendant's per-model policies the tests expect.
const (
	intendantCapBig     = "ranger-cap-role-intendant-9-intendant-model-3-big"
	intendantCapDefault = "ranger-cap-role-intendant-9-intendant-model-7-default"
	intendantDenyBig    = "ranger-deny-role-intendant-9-intendant-model-3-big"
)

// policyYAML is a policy's spec and Markers, as the golden files hold them.
func policyYAML(t *testing.T, p policy) []byte {
	t.Helper()
	out, err := yaml.Marshal(map[string]any{"spec": p.spec, "markers": p.markers})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// intendantRoutes are one Intendant's routes to two models.
var intendantRoutes = []modelRoute{
	{name: "role-intendant-9-intendant-model-3-big", kind: v1alpha1.KindTakeCareIntendant, model: modelBig},
	{name: "role-intendant-9-intendant-model-7-default", kind: v1alpha1.KindTakeCareIntendant, model: modelDefault},
}

// The per-model Markers cover every role kind's model routes: a cap on a
// model caps the Intendant's route to it, a models entry for the Intendant
// refuses it the others, and a kind not listed (the Doc here) may call all.
func TestRenderIntendantRoutes(t *testing.T) {
	no := false
	tokens := int64(500000)
	rg := &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
		Level:     v1alpha1.LevelPractitioner,
		Filtering: v1alpha1.Filtering{Shipped: &no},
		Caps:      v1alpha1.Caps{Models: []v1alpha1.ModelCap{{Name: modelDefault, TokensPerHour: &tokens}}},
		Models:    []v1alpha1.RoleModels{{Kind: v1alpha1.KindTakeCareIntendant, Allowed: []string{modelDefault}}},
	}}
	policies := render(rg, "gw", append(slices.Clone(docRoutes), intendantRoutes...), a2aRoutes{})
	got := make([]string, 0, len(policies))
	for _, p := range policies {
		got = append(got, p.name)
		if p.name == intendantCapDefault || p.name == intendantDenyBig {
			out := policyYAML(t, p)
			golden.Assert(t, p.name+".yaml", out)
		}
	}
	want := []string{policyJournal,
		"ranger-cap-role-doc-3-doc-model-7-default",
		intendantDenyBig,
		intendantCapDefault}
	if !slices.Equal(got, want) {
		t.Errorf("policies %v, want %v", got, want)
	}
}

// The gateway budget on capped routes: repeated in each route cap after the
// model's entries, with its own Marker lines; a route without a model cap
// gets no policy, and a cap without a gateway budget is unchanged.
func TestRenderGatewayOnCappedRoutes(t *testing.T) {
	no := false
	tokens, gwTokens, gwRPM, gwBurst := int64(1000), int64(5000), int32(60), int32(10)
	for _, tc := range []struct {
		name    string
		gateway *v1alpha1.Budget
		local   int
		markers []string
	}{
		{"no gateway budget", nil, 1, []string{markerBudget}},
		{"a gateway budget with both kinds and a burst", &v1alpha1.Budget{TokensPerHour: &gwTokens, RequestsPerMinute: &gwRPM, Burst: &gwBurst},
			3, []string{markerBudget, "gateway-budget", "gateway-request-limit"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rg := &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
				Level:     v1alpha1.LevelPractitioner,
				Filtering: v1alpha1.Filtering{Shipped: &no},
				Caps:      v1alpha1.Caps{Gateway: tc.gateway, Models: []v1alpha1.ModelCap{{Name: modelBig, TokensPerHour: &tokens}}},
			}}
			var capped []policy
			for _, p := range render(rg, "gw", docRoutes, a2aRoutes{}) {
				if strings.HasPrefix(p.name, policyCapPrefix) {
					capped = append(capped, p)
				}
			}
			if len(capped) != 1 || capped[0].name != "ranger-cap-role-doc-3-doc-model-3-big" {
				t.Fatalf("route caps %v, want the big model's route only", capped)
			}
			local := capped[0].spec["traffic"].(map[string]any)["rateLimit"].(map[string]any)["local"].([]any)
			names := make([]string, 0, len(capped[0].markers))
			for _, m := range capped[0].markers {
				names = append(names, m.Name)
			}
			if len(local) != tc.local || !slices.Equal(names, tc.markers) {
				t.Errorf("local %v, markers %v; want %d entries and %v", local, names, tc.local, tc.markers)
			}
			if tc.gateway != nil && fmt.Sprint(local[2]) != "map[burst:10 requests:60 unit:Minutes]" {
				t.Errorf("the gateway's request limit on the route: %v", local[2])
			}
		})
	}
}

// The Expert's budget per agent: its own entries keyed on the caller's
// identity, with its own values, beside the gateway's shared ones, on the
// Gateway and repeated on a capped model route. Below Expert, or without
// perAgent, nothing is keyed: equal keyed entries would bound no agent.
func TestRenderPerAgentCaps(t *testing.T) {
	tokens, requests, burst := int64(1000), int32(60), int32(10)
	agentTokens, agentRequests, agentBurst := int64(100), int32(6), int32(2)
	gateway := &v1alpha1.Budget{TokensPerHour: &tokens, RequestsPerMinute: &requests, Burst: &burst}
	agent := &v1alpha1.Budget{TokensPerHour: &agentTokens, RequestsPerMinute: &agentRequests, Burst: &agentBurst}
	shared := []string{"map[tokens:1000 unit:Hours]", "map[burst:10 requests:60 unit:Minutes]"}
	keyed := []string{
		"map[key:" + callerKey + " tokens:100 unit:Hours]",
		"map[burst:2 key:" + callerKey + " requests:6 unit:Minutes]",
	}
	sharedMarkers := []string{"budget", "request-limit"}
	keyedMarkers := []string{"per-agent-budget", "per-agent-request-limit"}
	modelRoutes := []modelRoute{{name: "role-doc-3-doc-model-7-default", kind: "TakeCareDoc", model: "default"}}
	modelCap := "map[requests:60 unit:Minutes]"
	a2a := a2aRoutes{namespace: operatorNS, names: []string{"role-doc-3-doc-a2a", "role-intendant-9-intendant-a2a"}}
	// Past the CRD's 16384 characters (TestA2ARouteCondition).
	tooMany := a2aRoutes{namespace: operatorNS}
	for i := range 1000 {
		tooMany.names = append(tooMany.names, fmt.Sprintf("role-doc-7-doc%04d-a2a", i))
	}
	// ranger-caps' entries, each after its branch: "" for a plain local
	// list, "a2a" and "not a2a" for the A2A condition and its negation,
	// "else" for the fallback.
	branch := func(b string, entries []string) (out []string) {
		for _, e := range entries {
			out = append(out, b+" "+e)
		}
		return out
	}
	both := append(slices.Clone(shared), keyed...)
	bothMarkers := append(slices.Clone(sharedMarkers), keyedMarkers...)
	for _, tc := range []struct {
		name           string
		level          v1alpha1.Level
		gateway, agent *v1alpha1.Budget
		a2a            a2aRoutes
		caps, markers  []string
		route          []string
	}{
		{"practitioner ignores perAgent", v1alpha1.LevelPractitioner, gateway, agent, a2a, branch("", shared), sharedMarkers,
			append([]string{modelCap}, shared...)},
		{"expert without perAgent", v1alpha1.LevelExpert, gateway, nil, a2a, branch("", shared), sharedMarkers,
			append([]string{modelCap}, shared...)},
		// The A2A routes count the shared entries alone; every other route
		// without its own limit, MCP routes included, both.
		{"expert with perAgent", v1alpha1.LevelExpert, gateway, agent, a2a,
			append(branch("a2a", shared), branch("else", both)...), bothMarkers,
			append([]string{modelCap}, both...)},
		// No gateway budget: no limit on the A2A routes.
		{"expert with perAgent alone", v1alpha1.LevelExpert, nil, agent, a2a, branch("not a2a", keyed), keyedMarkers,
			append([]string{modelCap}, keyed...)},
		// No A2A route seen yet, or too many to name: every route counts
		// each agent, in one plain list.
		{"expert with perAgent, no A2A route", v1alpha1.LevelExpert, gateway, agent, a2aRoutes{namespace: operatorNS},
			branch("", both), bothMarkers, append([]string{modelCap}, both...)},
		{"expert with perAgent alone, no A2A route", v1alpha1.LevelExpert, nil, agent, a2aRoutes{},
			branch("", keyed), keyedMarkers, append([]string{modelCap}, keyed...)},
		{"expert with perAgent, A2A routes past the CRD's length", v1alpha1.LevelExpert, gateway, agent, tooMany,
			branch("", both), bothMarkers, append([]string{modelCap}, both...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rg := &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
				Level: tc.level,
				Caps:  v1alpha1.Caps{Gateway: tc.gateway, PerAgent: tc.agent, Models: []v1alpha1.ModelCap{{Name: "default", RequestsPerMinute: &requests}}},
			}}
			cond, _ := tc.a2a.condition()
			var caps, markers, route []string
			for _, p := range render(rg, "agentgateway-proxy", modelRoutes, tc.a2a) {
				traffic, _ := p.spec[keyTraffic].(map[string]any)
				rl, _ := traffic["rateLimit"].(map[string]any)
				local := func() (out []string) {
					for _, l := range rl["local"].([]any) {
						out = append(out, fmt.Sprint(l))
					}
					return out
				}
				switch {
				case p.name == policyCaps:
					caps = conditionalEntries(t, rl, cond)
					for _, m := range p.markers {
						markers = append(markers, m.Name)
					}
				case strings.HasPrefix(p.name, policyCapPrefix):
					route = local()
				}
			}
			if !slices.Equal(caps, tc.caps) || !slices.Equal(markers, tc.markers) {
				t.Errorf("ranger-caps local %v, Markers %v; want %v, %v", caps, markers, tc.caps, tc.markers)
			}
			if !slices.Equal(route, tc.route) {
				t.Errorf("route cap local %v, want %v", route, tc.route)
			}
		})
	}
}

// The fallback is said exactly when ranger-caps holds a budget per agent
// and A2A routes, yet renders no condition naming them: past the CRD's
// length, at Expert, with or without a gateway budget.
func TestA2AExclusionSkipped(t *testing.T) {
	tokens, agentTokens := int64(1000), int64(100)
	gateway := &v1alpha1.Budget{TokensPerHour: &tokens}
	agent := &v1alpha1.Budget{TokensPerHour: &agentTokens}
	some := a2aRoutes{namespace: operatorNS, names: []string{routes.A2ARouteName(routes.Role{Kind: legacyKind, Name: legacyKind})}}
	tooMany := a2aRoutes{namespace: operatorNS}
	for i := range 1000 {
		tooMany.names = append(tooMany.names, fmt.Sprintf("role-doc-7-doc%04d-a2a", i))
	}
	for _, tc := range []struct {
		name           string
		level          v1alpha1.Level
		gateway, agent *v1alpha1.Budget
		a2a            a2aRoutes
		skipped        bool
	}{
		{"expert, past the length", v1alpha1.LevelExpert, gateway, agent, tooMany, true},
		{"expert, perAgent alone, past the length", v1alpha1.LevelExpert, nil, agent, tooMany, true},
		{"expert, condition fits", v1alpha1.LevelExpert, gateway, agent, some, false},
		{"expert, no A2A route", v1alpha1.LevelExpert, gateway, agent, a2aRoutes{namespace: operatorNS}, false},
		{"expert without perAgent, past the length", v1alpha1.LevelExpert, gateway, nil, tooMany, false},
		{"practitioner ignores perAgent, past the length", v1alpha1.LevelPractitioner, gateway, agent, tooMany, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rg := &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
				Level: tc.level,
				Caps:  v1alpha1.Caps{Gateway: tc.gateway, PerAgent: tc.agent},
			}}
			if got := a2aExclusionSkipped(rg, tc.a2a); got != tc.skipped {
				t.Fatalf("a2aExclusionSkipped = %v, want %v", got, tc.skipped)
			}
			// What render does agrees: a budget per agent and A2A routes,
			// but no conditional, exactly when the fallback is said.
			for _, p := range render(rg, "agentgateway-proxy", nil, tc.a2a) {
				if p.name != policyCaps {
					continue
				}
				_, conditional := p.spec[keyTraffic].(map[string]any)[keyRateLimit].(map[string]any)["conditional"]
				fellBack := len(perAgent(rg)) > 0 && len(tc.a2a.names) > 0 && !conditional
				if fellBack != tc.skipped {
					t.Errorf("render conditional %v, fallback said %v", conditional, tc.skipped)
				}
			}
		})
	}
}

// conditionalEntries lists a rate limit's entries, each after its branch
// (TestRenderPerAgentCaps), the A2A condition being a2a. A conditional
// entry without a condition must be the last one, as the CRD's validation
// says.
func conditionalEntries(t *testing.T, rl map[string]any, a2a string) (out []string) {
	t.Helper()
	if local, ok := rl["local"].([]any); ok {
		for _, l := range local {
			out = append(out, " "+fmt.Sprint(l))
		}
		return out
	}
	entries := rl["conditional"].([]any)
	for i, e := range entries {
		entry := e.(map[string]any)
		var b string
		switch cond, has := entry["condition"]; {
		case !has:
			if i != len(entries)-1 {
				t.Errorf("conditional entry %d has no condition and is not the last one", i)
			}
			b = "else"
		case a2a != "" && cond == a2a:
			b = "a2a"
		case a2a != "" && cond == "!("+a2a+")":
			b = "not a2a"
		default:
			t.Fatalf("unexpected condition %v", cond)
		}
		for _, l := range entry["policy"].(map[string]any)["local"].([]any) {
			out = append(out, b+" "+fmt.Sprint(l))
		}
	}
	return out
}

// The A2A condition names each route exactly, with its namespace and
// kind; none without a route, nor past the CRD's 16384 characters, its
// negation included.
func TestA2ARouteCondition(t *testing.T) {
	got, ok := a2aRoutes{namespace: operatorNS, names: []string{"role-doc-3-doc-a2a", "role-kine-1-k-a2a"}}.condition()
	want := `proxy.route.namespace == "takecare-system" && proxy.route.kind == "HTTPRoute" && proxy.route.name in ["role-doc-3-doc-a2a", "role-kine-1-k-a2a"]`
	if !ok || got != want {
		t.Errorf("condition = %q, %v; want %q", got, ok, want)
	}
	if c, ok := (a2aRoutes{namespace: operatorNS}).condition(); ok {
		t.Errorf("no route: condition %q", c)
	}
	// The longest list that fits, then one more name.
	fits := a2aRoutes{namespace: operatorNS}
	for i := 0; ; i++ {
		next := a2aRoutes{namespace: fits.namespace, names: append(slices.Clone(fits.names), fmt.Sprintf("role-doc-7-doc%04d-a2a", i))}
		c, ok := next.condition()
		if !ok {
			break
		}
		if len("!("+c+")") > maxCondition {
			t.Fatalf("%d names: negated condition of %d characters accepted", len(next.names), len(c)+3)
		}
		fits = next
	}
	if c, _ := fits.condition(); len(fits.names) < 500 || len(c)+3 < maxCondition-30 {
		t.Errorf("%d names fit in %d characters", len(fits.names), len(c)+3)
	}
}

// A role's A2A route is told by its exact name, in this release or 0.8's,
// never by a suffix: an MCP or model route whose connector or model ends
// with -a2a, or another role's A2A route, is not.
func TestIsA2ARoute(t *testing.T) {
	role := routes.Role{Kind: legacyKind, Name: "x-a2a", Namespace: operatorNS}
	other := routes.Role{Kind: legacyKind, Name: "y", Namespace: operatorNS}
	for _, tc := range []struct {
		name string
		want bool
	}{
		{routes.A2ARouteName(role), true},
		{"role-doc-x-a2a-a2a", true}, // 0.8's name, until the carry-over prunes it
		{routes.MCPRouteName(role, "c-a2a"), false},
		{routes.ModelRouteName(role, "m-a2a"), false},
		{routes.A2ARouteName(other), false},
	} {
		if got := routes.IsA2ARoute(tc.name, role.Key()); got != tc.want {
			t.Errorf("IsA2ARoute(%q, %q) = %v, want %v", tc.name, role.Key(), got, tc.want)
		}
	}
	if routes.IsA2ARoute(routes.A2ARouteName(role), "") {
		t.Error("a route without a role label is no role's A2A route")
	}
}

// The Expert's extra Markers, its guards with the webhook entry, and the
// webhook's backend, exactly as applied.
func TestRenderExpertGolden(t *testing.T) {
	rg := &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
		Level: v1alpha1.LevelExpert,
		Extra: &v1alpha1.ExtraMarkers{
			SourceCIDRs: []string{testCIDR, "192.168.1.0/24"},
			Expressions: []string{`request.headers["x-team"] != ""`},
			Webhook:     &v1alpha1.WebhookGuard{URL: "https://guard.example.internal:8443"},
		},
	}}
	for _, p := range render(rg, "agentgateway-proxy", nil, a2aRoutes{}) {
		if p.name != policyExtra && p.name != policyGuards {
			continue
		}
		out := policyYAML(t, p)
		golden.Assert(t, "expert-"+p.name+".yaml", out)
	}
	spec, ok := webhook(rg)
	if !ok {
		t.Fatal("no webhook backend at Expert")
	}
	out, err := yaml.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "expert-"+backendWebhook+".yaml", out)
	rg.Spec.Level = v1alpha1.LevelPractitioner
	if _, ok := webhook(rg); ok {
		t.Error("a webhook backend below Expert")
	}
}

// Every regex guard names its scope, in the order that is the guarantee
// (spec 09 §4): the shapes masked whole in tool outputs, the PII mask, the
// Reject; at every level. 1.6 and 1.7 differ on the default scope, ours
// must never fall back to it.
func TestGuardScopes(t *testing.T) {
	for _, level := range []v1alpha1.Level{v1alpha1.LevelApprentice, v1alpha1.LevelPractitioner, v1alpha1.LevelExpert} {
		rg := &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
			Level:     level,
			Masking:   v1alpha1.Masking{Builtins: []v1alpha1.MaskingBuiltin{email, phoneNumber}},
			Filtering: v1alpha1.Filtering{Patterns: []v1alpha1.NamedPattern{{Name: "theirs", Regex: "itk_[a-z]+"}}},
		}}
		var got []string
		var theirs []int
		for _, e := range guards(rg, level != v1alpha1.LevelApprentice).request {
			entry := e.(map[string]any)
			regex, ok := entry[keyRegex].(map[string]any)
			if !ok {
				continue
			}
			scope, ok := entry[keyScope].([]any)
			if !ok || len(scope) == 0 {
				t.Fatalf("%s: a regex guard without a scope: %v", level, entry)
			}
			// The gateway's PhoneNumber and Ssn builtins take dates, ids and
			// timestamp fractions: neither is rendered, at any level.
			for b := range ourPatterns {
				if builtins, _ := regex["builtins"].([]any); slices.Contains(builtins, any(string(b))) {
					t.Errorf("%s: the gateway's %s builtin is rendered: %v", level, b, entry)
				}
			}
			got = append(got, fmt.Sprintf("%s %v", regex[keyAction], scope))
			if matches, _ := regex["matches"].([]any); slices.Contains(matches, any("itk_[a-z]+")) {
				theirs = append(theirs, len(got)-1)
			}
		}
		// The customer's filtering pattern is in the last entry, the
		// refusal, and never in a mask.
		if len(theirs) != 1 || theirs[0] != len(got)-1 {
			t.Errorf("%s: the customer's filtering pattern is in entries %v of %d", level, theirs, len(got))
		}
		mask, reject := actionMask, actionReject
		if level == v1alpha1.LevelApprentice {
			mask, reject = actionAudit, actionAudit
		}
		want := []string{mask + " [ToolOutput]", mask + " [SystemPrompt Messages ToolOutput]", reject + " [SystemPrompt Messages ToolOutput]"}
		if !slices.Equal(got, want) {
			t.Errorf("%s: guards %v, want %v", level, got, want)
		}
	}
}

// email is a gateway builtin the tests keep.
const email v1alpha1.MaskingBuiltin = "Email"

// PhoneNumber and Ssn are rendered as our patterns, exactly where the PII
// mask is (the request on every scope, and the answer), and never as the
// gateway's builtins; without them, none of their patterns is rendered
// (ADR 0020).
func TestBuiltinsAsOurPatterns(t *testing.T) {
	no := false
	for builtin, ours := range ourPatterns {
		has := func(regex map[string]any) bool {
			matches, _ := regex["matches"].([]any)
			for _, p := range ours {
				if !slices.Contains(matches, any(p)) {
					return false
				}
			}
			return true
		}
		for _, tc := range []struct {
			name     string
			builtins []v1alpha1.MaskingBuiltin
			want     []string
		}{
			{"alone", []v1alpha1.MaskingBuiltin{builtin}, []string{"[] true [SystemPrompt Messages ToolOutput]"}},
			{"with Email", []v1alpha1.MaskingBuiltin{email, builtin}, []string{"[Email] true [SystemPrompt Messages ToolOutput]"}},
			{"Email alone", []v1alpha1.MaskingBuiltin{email}, []string{"[Email] false [SystemPrompt Messages ToolOutput]"}},
		} {
			t.Run(string(builtin)+" "+tc.name, func(t *testing.T) {
				rg := &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
					Level:     v1alpha1.LevelPractitioner,
					Masking:   v1alpha1.Masking{Builtins: tc.builtins},
					Filtering: v1alpha1.Filtering{Shipped: &no},
				}}
				g := guards(rg, true)
				got := make([]string, 0, len(g.request))
				for _, e := range g.request {
					entry := e.(map[string]any)
					regex := entry[keyRegex].(map[string]any)
					builtins, _ := regex["builtins"].([]any)
					got = append(got, fmt.Sprintf("%v %t %v", builtins, has(regex), entry[keyScope]))
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("guards %v, want %v", got, tc.want)
				}
				response := g.response[keyRegex].(map[string]any)
				if builtins, _ := response["builtins"].([]any); slices.Contains(builtins, any(string(builtin))) || has(response) != slices.Contains(tc.builtins, builtin) {
					t.Errorf("answer guard %v", response)
				}
			})
		}
	}
}

// What the level and the material leave out.
func TestRenderByLevel(t *testing.T) {
	no := false
	tokens := int64(10)
	for _, tc := range []struct {
		name string
		spec v1alpha1.TakeCareRangerSpec
		want []string
	}{
		{"apprentice: no caps even when set", v1alpha1.TakeCareRangerSpec{
			Masking: v1alpha1.Masking{Builtins: []v1alpha1.MaskingBuiltin{"Ssn"}},
			Caps:    v1alpha1.Caps{Gateway: &v1alpha1.Budget{TokensPerHour: &tokens}},
		}, []string{journalLog, "secret-masking:Audit", "masking:Audit", "filtering:Audit"}},
		{"practitioner without caps nor material: the journal alone", v1alpha1.TakeCareRangerSpec{
			Level:     v1alpha1.LevelPractitioner,
			Filtering: v1alpha1.Filtering{Shipped: &no},
		}, []string{journalLog}},
		{"apprentice: no per-model Marker", v1alpha1.TakeCareRangerSpec{
			Filtering: v1alpha1.Filtering{Shipped: &no},
			Caps:      v1alpha1.Caps{Models: []v1alpha1.ModelCap{{Name: modelBig, TokensPerHour: &tokens}}},
			Models:    []v1alpha1.RoleModels{{Kind: v1alpha1.KindTakeCareDoc, Allowed: []string{modelDefault}}},
		}, []string{journalLog}},
		{"practitioner: a cap on the big model's route, the big model refused", v1alpha1.TakeCareRangerSpec{
			Level:     v1alpha1.LevelPractitioner,
			Filtering: v1alpha1.Filtering{Shipped: &no},
			Caps:      v1alpha1.Caps{Models: []v1alpha1.ModelCap{{Name: modelBig, TokensPerHour: &tokens}}},
			Models:    []v1alpha1.RoleModels{{Kind: v1alpha1.KindTakeCareDoc, Allowed: []string{modelDefault}}},
		}, []string{journalLog, "budget:Limit", "allowed-models:Deny"}},
		{"practitioner: extra Markers are the Expert's", v1alpha1.TakeCareRangerSpec{
			Level:     v1alpha1.LevelPractitioner,
			Filtering: v1alpha1.Filtering{Shipped: &no},
			Extra:     &v1alpha1.ExtraMarkers{SourceCIDRs: []string{testCIDR}},
		}, []string{journalLog}},
		{"expert renders the practitioner's", v1alpha1.TakeCareRangerSpec{
			Level: v1alpha1.LevelExpert,
			Caps:  v1alpha1.Caps{Gateway: &v1alpha1.Budget{TokensPerHour: &tokens}},
		}, []string{journalLog, "secret-masking:Mask", "filtering:Reject", "budget:Limit"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, p := range render(&v1alpha1.TakeCareRanger{Spec: tc.spec}, "gw", docRoutes, a2aRoutes{}) {
				for _, m := range p.markers {
					got = append(got, m.Name+":"+m.Action)
				}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("markers %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("markers %v, want %v", got, tc.want)
				}
			}
		})
	}
}
