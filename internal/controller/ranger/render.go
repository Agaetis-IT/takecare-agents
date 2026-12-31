// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package ranger

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	shapes "github.com/agaetis-it/takecare-agents/internal/ranger"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// The Ranger's policies on the gateway (spec 09 §4), in the operator
// namespace. Frontend policies merge field by field on one target: the
// journal sets only frontend.accessLog, never frontend.tracing, which the
// platform's tracing policy owns on the same Gateway. Both guards live in
// one policy, so that they do not fight for backend.ai.
const (
	policyJournal = "ranger-journal"
	policyGuards  = "ranger-guards"
	policyCaps    = "ranger-caps"
	policyExtra   = "ranger-extra"
	// On the Rope Gateway (spec 16 §11, ADR 0027 §6): the journal, with the
	// caller, and the gateway request limit. No model Marker: no model
	// route is on it.
	policyRopeJournal = "ranger-rope-journal"
	policyRopeLimit   = "ranger-rope-limit"
	// Per role route: a cap per model, a refusal of a model not allowed.
	policyCapPrefix  = "ranger-cap-"
	policyDenyPrefix = "ranger-deny-"
	// backendWebhook is the customer's guard, reached as a gateway backend.
	backendWebhook = "ranger-webhook"

	// RejectMessage is what a caller reads when the filtering Marker refuses
	// its request; the engine recognizes the same constant.
	RejectMessage = shapes.RejectMessage

	keyTargetRefs = "targetRefs"
	keyRegex      = "regex"
	keyName       = "name"
	keyExpression = "expression"
	keyKind       = "kind"
	keyScope      = "scope"
	keyAction     = "action"
	keyGroup      = "group"
	keyMatch      = "matchExpressions"
	keyUnit       = "unit"
	keyTraffic    = "traffic"
	keyRateLimit  = "rateLimit"
	keyLocal      = "local"
	keyPolicy     = "policy"
	// GatewayAPIGroup is the group of the Gateway and HTTPRoute targets.
	gatewayAPIGroup = "gateway.networking.k8s.io"
)

// Gateway policy actions, and the status lines' own.
const (
	actionAudit  = "Audit"
	actionMask   = "Mask"
	actionReject = "Reject"
	actionLimit  = "Limit"
	actionLog    = "Log"
	actionDeny   = "Deny"
	// actionRequire: the request passes only if the Marker's rule holds.
	actionRequire = "Require"
)

// modelRoute is a role's route to one of the platform's models (spec 01):
// the per-model Markers target it, since a gateway policy cannot target a
// backend's traffic (spec 09 §10).
type modelRoute struct {
	name  string // the HTTPRoute
	kind  string // the role's kind, TakeCareDoc
	model string // the platform model it leads to
}

// journal is the access log's configuration: the gateway's default fields,
// never the content (ADR 0006), and the journal's mark. The gateway logs
// requests without it too, so the mark is what says the journal is in
// place (spec 09 §7).
func journal() map[string]any {
	return map[string]any{"attributes": map[string]any{"add": []any{
		map[string]any{keyName: semconv.Journal, keyExpression: `"ranger"`},
	}}}
}

// ropeJournal is the journal on the Rope Gateway: the same mark, and the
// caller's identity on each line, the token's issuer and subject as the
// Bib's limit keys them, under a key of its own (spec 09 §7). The gateway
// only knows the token: the approved list's entry name is in the record
// and on the turn's trace, under takecare.caller (spec 16 §7, §12). A line without a verified token
// (a refused call) has no jwt, so the attribute is left out of it.
// agentgateway v1.8.1 logs http.path with its query, before any token is
// checked: here it is replaced by the path alone (spec 16 §11).
func ropeJournal() map[string]any {
	j := callerJournal()
	add, _ := j["attributes"].(map[string]any)
	add["add"] = append(add["add"].([]any), map[string]any{keyName: "http.path", keyExpression: "request.path"})
	return j
}

// callerJournal is the journal with the caller's identity on each line:
// on the Rope Gateway the Guide's callers, on the platform's Gateway each
// agent's Bib and the operator's (ADR 0030; spec 09 §7). At every level,
// since the Bib is.
func callerJournal() map[string]any {
	j := journal()
	add, _ := j["attributes"].(map[string]any)
	add["add"] = append(add["add"].([]any), map[string]any{keyName: semconv.CallerIdentity, keyExpression: callerKey})
	return j
}

// callerKey is a caller's identity, the token's issuer and subject: the
// Rope's limit key (bib.RateKey) and the Expert's budget key.
const callerKey = `jwt.iss + " " + jwt.sub`

// RopeRequestLimit is the Ranger's gateway request limit as it holds on
// the Rope Gateway: the requests only, since no model traffic goes there;
// none below Practitioner, when suspended, or without a request limit
// (spec 09 §4, spec 16 §11). A route's own limit replaces the Gateway's on
// that route, so the Bib's policy repeats this entry (bib.Policy).
func RopeRequestLimit(rg *v1alpha1.TakeCareRanger) (map[string]any, bool) {
	b := rg.Spec.Caps.Gateway
	if rg.Spec.Suspend || level(rg) == v1alpha1.LevelApprentice || b == nil || b.RequestsPerMinute == nil {
		return nil, false
	}
	limit := map[string]any{"requests": int64(*b.RequestsPerMinute), keyUnit: "Minutes"}
	if b.Burst != nil {
		limit["burst"] = int64(*b.Burst)
	}
	return limit, true
}

// renderRope returns the Ranger's policies on the Rope Gateway: the
// journal at every level, the request limit once enforcing.
func renderRope(rg *v1alpha1.TakeCareRanger, gateway string) []policy {
	lvl := level(rg)
	target := targetRef("Gateway", gateway)
	marker := func(name, pol, action string) v1alpha1.Marker {
		return v1alpha1.Marker{Name: name, Policy: pol, Target: "Gateway/" + gateway, Action: action, Level: lvl}
	}
	out := []policy{{
		name:    policyRopeJournal,
		spec:    map[string]any{keyTargetRefs: target, "frontend": map[string]any{"accessLog": ropeJournal()}},
		markers: []v1alpha1.Marker{marker("journal", policyRopeJournal, actionLog)},
	}}
	if limit, ok := RopeRequestLimit(rg); ok {
		out = append(out, policy{
			name:    policyRopeLimit,
			spec:    map[string]any{keyTargetRefs: target, keyTraffic: map[string]any{keyRateLimit: map[string]any{keyLocal: []any{limit}}}},
			markers: []v1alpha1.Marker{marker("request-limit", policyRopeLimit, actionLimit)},
		})
	}
	return out
}

// policy is one rendered AgentgatewayPolicy and the Markers it carries.
type policy struct {
	name    string
	spec    map[string]any
	markers []v1alpha1.Marker
}

// level is the Ranger's level, Apprentice when unset.
func level(rg *v1alpha1.TakeCareRanger) v1alpha1.Level {
	if rg.Spec.Level == "" {
		return v1alpha1.LevelApprentice
	}
	return rg.Spec.Level
}

// render returns the policies the Ranger's spec and level call for on the
// named Gateway and on the roles' model routes (spec 09 §3, §4); the roles'
// A2A routes are left out of the budget per agent. The Expert renders the
// Practitioner's Markers and its extra ones.
func render(rg *v1alpha1.TakeCareRanger, gateway string, routes []modelRoute, a2a a2aRoutes) []policy {
	lvl := level(rg)
	enforcing := lvl != v1alpha1.LevelApprentice
	target := targetRef("Gateway", gateway)
	marker := func(name, pol, action string) v1alpha1.Marker {
		return v1alpha1.Marker{Name: name, Policy: pol, Target: "Gateway/" + gateway, Action: action, Level: lvl}
	}

	out := []policy{{
		name:    policyJournal,
		spec:    map[string]any{keyTargetRefs: target, "frontend": map[string]any{"accessLog": callerJournal()}},
		markers: []v1alpha1.Marker{marker("journal", policyJournal, actionLog)},
	}}

	if g := guards(rg, enforcing); len(g.request) > 0 {
		promptGuard := map[string]any{"request": g.request}
		if g.response != nil {
			promptGuard["response"] = []any{g.response}
		}
		markers := make([]v1alpha1.Marker, 0, len(g.markers))
		for _, m := range g.markers {
			markers = append(markers, marker(m[0], policyGuards, m[1]))
		}
		out = append(out, policy{
			name:    policyGuards,
			spec:    map[string]any{keyTargetRefs: target, "backend": map[string]any{"ai": map[string]any{"promptGuard": promptGuard}}},
			markers: markers,
		})
	}

	if !enforcing {
		return out
	}
	var shared []namedBudget
	if b := rg.Spec.Caps.Gateway; b != nil {
		shared = append(shared, namedBudget{budget: *b})
	}
	if p, ok := gatewayCaps(target, shared, perAgent(rg), a2a, func(name string) v1alpha1.Marker { return marker(name, policyCaps, actionLimit) }); ok {
		out = append(out, p)
	}
	out = append(out, routePolicies(rg, routes, lvl)...)
	if p, ok := extra(rg, target, marker); ok {
		out = append(out, p)
	}
	return out
}

// capPolicy is a local rate limit: each budget's token budget and request
// limit, one Marker line each, named with the budget's prefix.
func capPolicy(name string, target []any, budgets []namedBudget, marker func(string) v1alpha1.Marker) policy {
	local, markers := limits(budgets, marker)
	return policy{
		name:    name,
		spec:    map[string]any{keyTargetRefs: target, keyTraffic: map[string]any{keyRateLimit: map[string]any{keyLocal: local}}},
		markers: markers,
	}
}

// a2aRoutes are the roles' A2A routes the Ranger found in the operator
// namespace, each named exactly as its role's (routes.IsA2ARoute;
// Reconciler.a2aRoutes), sorted.
type a2aRoutes struct {
	namespace string
	names     []string
}

// maxCondition is the length agentgateway v1.7.0's CRD allows a
// rateLimit.conditional entry's condition (maxLength 16384).
const maxCondition = 16384

// condition holds on a request to one of the routes, named exactly: its
// namespace, kind and name, which agentgateway v1.7.0 sets as it selects
// the route, before the route's policies run (schema/cel.md: proxy.route;
// httpproxy.rs). None without a route, or when the expression, negated,
// would not fit in maxCondition.
func (a a2aRoutes) condition() (string, bool) {
	if len(a.names) == 0 {
		return "", false
	}
	quoted := make([]string, len(a.names))
	for i, n := range a.names {
		quoted[i] = strconv.Quote(n)
	}
	c := fmt.Sprintf(`proxy.route.namespace == %s && proxy.route.kind == "HTTPRoute" && proxy.route.name in [%s]`,
		strconv.Quote(a.namespace), strings.Join(quoted, ", "))
	if len(c)+len("!()") > maxCondition {
		return "", false
	}
	return c, true
}

// gatewayCaps is ranger-caps on the Gateway: the gateway budget, shared,
// and the Expert's budget per agent, keyed by caller. The per-agent entries
// stay off the roles' A2A routes, which only the operator calls, one caller
// for every role's runs and card checks (ADR 0030, decision 5): there the
// policy counts the shared entries alone. agentgateway v1.7.0 runs the
// first conditional entry whose condition holds (rateLimit.conditional),
// and builds each entry's buckets of its own, so the gateway budget is
// counted twice over: once on the A2A routes together, once on every other
// route without a limit of its own; MCP routes included. Without a budget
// per agent, the shared entries hold everywhere in one bucket, as before;
// without a gateway budget, the A2A routes have no limit.
//
// The condition names the A2A routes the Ranger has seen. Without one, or
// past maxCondition, the policy is a plain list of every entry, the budget
// per agent counted on every route: a new A2A route counts the operator as
// one agent until the Ranger re-renders, which errs on the side of a limit.
func gatewayCaps(target []any, shared, keyed []namedBudget, a2a a2aRoutes, marker func(string) v1alpha1.Marker) (policy, bool) {
	cond, ok := a2a.condition()
	if len(keyed) == 0 || !ok {
		all := append(slices.Clone(shared), keyed...)
		if len(all) == 0 {
			return policy{}, false
		}
		return capPolicy(policyCaps, target, all, marker), true
	}
	sharedLocal, sharedMarkers := limits(shared, marker)
	keyedLocal, keyedMarkers := limits(keyed, marker)
	var conditional []any
	if len(sharedLocal) > 0 {
		conditional = []any{
			map[string]any{"condition": cond, keyPolicy: map[string]any{keyLocal: sharedLocal}},
			map[string]any{keyPolicy: map[string]any{keyLocal: append(slices.Clone(sharedLocal), keyedLocal...)}},
		}
	} else {
		conditional = []any{map[string]any{"condition": "!(" + cond + ")", keyPolicy: map[string]any{keyLocal: keyedLocal}}}
	}
	return policy{
		name:    policyCaps,
		spec:    map[string]any{keyTargetRefs: target, keyTraffic: map[string]any{keyRateLimit: map[string]any{"conditional": conditional}}},
		markers: append(sharedMarkers, keyedMarkers...),
	}, true
}

// limits are the local rate limit entries of the budgets, each budget's
// token budget and request limit, one Marker line each, named with the
// budget's prefix.
func limits(budgets []namedBudget, marker func(string) v1alpha1.Marker) ([]any, []v1alpha1.Marker) {
	var local []any
	var markers []v1alpha1.Marker
	for _, nb := range budgets {
		b := nb.budget
		if b.TokensPerHour != nil {
			limit := map[string]any{"tokens": *b.TokensPerHour, keyUnit: "Hours"}
			if nb.key != "" {
				limit["key"] = nb.key
			}
			local = append(local, limit)
			markers = append(markers, marker(nb.prefix+"budget"))
		}
		if b.RequestsPerMinute != nil {
			limit := map[string]any{"requests": int64(*b.RequestsPerMinute), keyUnit: "Minutes"}
			if b.Burst != nil {
				limit["burst"] = int64(*b.Burst)
			}
			if nb.key != "" {
				limit["key"] = nb.key
			}
			local = append(local, limit)
			markers = append(markers, marker(nb.prefix+"request-limit"))
		}
	}
	return local, markers
}

// perAgent is the Expert's budget per agent (spec 09 §4), keyed on the
// caller's identity: each agent gets its own buckets, beside the shared ones
// in the same policy. agentgateway applies every local entry of a policy and
// a request passes only when it passes all of them, a refusal handing back
// what the others took (localratelimit.rs, v1.7.0); the API keeps the
// agent's budget below the gateway's, so one agent is refused before the
// shared budget runs out. A request without a token counts in the entry's
// shared bucket, held to the agent's budget. It counts MCP calls too: a
// refused one is answered 200 with the JSON-RPC error -32003, or a tool
// result with isError, never 429 (mcp/mod.rs, maybe_convert_mcp_error,
// v1.7.0). Not on the A2A routes (gatewayCaps). None below Expert.
func perAgent(rg *v1alpha1.TakeCareRanger) []namedBudget {
	b := rg.Spec.Caps.PerAgent
	if b == nil || level(rg) != v1alpha1.LevelExpert {
		return nil
	}
	return []namedBudget{{budget: *b, prefix: perAgentPrefix, key: callerKey}}
}

// namedBudget is a budget, the prefix of its Marker lines and, for a budget
// counted per caller, the key of its buckets.
type namedBudget struct {
	budget v1alpha1.Budget
	prefix string
	key    string
}

// gatewayPrefix names the Marker lines of the gateway budget repeated on a
// capped route: a person reading the status sees what is counted there.
const gatewayPrefix = "gateway-"

// perAgentPrefix names the Marker lines of the Expert's budget per agent.
const perAgentPrefix = "per-agent-"

// routePolicies are the per-model Markers, on each role's route to a model:
// the model's cap (counted per route: a budget shared by every role on one
// model needs the gateway's global rate limit service, spec 09 §10), and the
// refusal of a model the role's kind may not call.
func routePolicies(rg *v1alpha1.TakeCareRanger, routes []modelRoute, lvl v1alpha1.Level) []policy {
	var out []policy
	for _, r := range routes {
		target := targetRef("HTTPRoute", r.name)
		marker := func(name, pol, action string) v1alpha1.Marker {
			return v1alpha1.Marker{Name: name, Policy: pol, Target: "HTTPRoute/" + r.name, Action: action, Level: lvl}
		}
		for _, c := range rg.Spec.Caps.Models {
			if c.Name == r.model {
				name := policyCapPrefix + r.name
				// A route-level limit replaces the gateway's on that route
				// (agentgateway 1.6, rate-limit-http): the gateway budget is
				// repeated here, counted on this route alone (spec 09 §4), and
				// so is the Expert's budget per agent.
				budgets := []namedBudget{{budget: c.Budget}}
				if g := rg.Spec.Caps.Gateway; g != nil {
					budgets = append(budgets, namedBudget{budget: *g, prefix: gatewayPrefix})
				}
				budgets = append(budgets, perAgent(rg)...)
				out = append(out, capPolicy(name, target, budgets, func(m string) v1alpha1.Marker { return marker(m, name, actionLimit) }))
			}
		}
		if allowed, listed := allowedModels(rg, r.kind); listed && !slices.Contains(allowed, r.model) {
			name := policyDenyPrefix + r.name
			out = append(out, policy{
				name:    name,
				spec:    map[string]any{keyTargetRefs: target, keyTraffic: map[string]any{"authorization": require([]any{"false"})}},
				markers: []v1alpha1.Marker{marker("allowed-models", name, actionDeny)},
			})
		}
	}
	return out
}

// targetRef is a policy's one target: a Gateway or an HTTPRoute.
func targetRef(kind, name string) []any {
	return []any{map[string]any{keyGroup: gatewayAPIGroup, keyKind: kind, keyName: name}}
}

// require is an authorization rule: the request passes only if every
// expression holds.
func require(exprs []any) map[string]any {
	return map[string]any{keyAction: actionRequire, keyPolicy: map[string]any{keyMatch: exprs}}
}

// allowedModels are the models a role kind may call; not listed, all.
func allowedModels(rg *v1alpha1.TakeCareRanger, kind string) ([]string, bool) {
	for _, m := range rg.Spec.Models {
		if m.Kind == kind {
			return m.Allowed, true
		}
	}
	return nil, false
}

// extra is the Expert's own Markers on the Gateway: the networks requests
// may come from, and the customer's expressions that must hold. CEL is the
// customer's, validated by the gateway (a refusal is MarkerRefused).
func extra(rg *v1alpha1.TakeCareRanger, target []any, marker func(name, pol, action string) v1alpha1.Marker) (policy, bool) {
	x := rg.Spec.Extra
	if level(rg) != v1alpha1.LevelExpert || x == nil {
		return policy{}, false
	}
	spec := map[string]any{keyTargetRefs: target}
	var markers []v1alpha1.Marker
	if len(x.SourceCIDRs) > 0 {
		// The API accepts only CIDRs: nothing else reaches the expression.
		in := make([]string, 0, len(x.SourceCIDRs))
		for _, c := range x.SourceCIDRs {
			in = append(in, fmt.Sprintf("cidr(%q).containsIP(source.address)", c))
		}
		spec["frontend"] = map[string]any{"networkAuthorization": require([]any{strings.Join(in, " || ")})}
		markers = append(markers, marker("source-networks", policyExtra, actionRequire))
	}
	if len(x.Expressions) > 0 {
		exprs := make([]any, 0, len(x.Expressions))
		for _, e := range x.Expressions {
			exprs = append(exprs, e)
		}
		spec["traffic"] = map[string]any{"authorization": require(exprs)}
		markers = append(markers, marker("expressions", policyExtra, actionRequire))
	}
	if len(markers) == 0 {
		return policy{}, false
	}
	return policy{name: policyExtra, spec: spec, markers: markers}, true
}

// webhook is the backend of the Expert's webhook guard, from its URL (host
// and port, TLS with its SNI): called without credentials (spec 09 §10).
func webhook(rg *v1alpha1.TakeCareRanger) (map[string]any, bool) {
	x := rg.Spec.Extra
	if level(rg) != v1alpha1.LevelExpert || x == nil || x.Webhook == nil {
		return nil, false
	}
	u, err := url.Parse(x.Webhook.URL)
	if err != nil || u.Hostname() == "" {
		return nil, false
	}
	port := int64(443)
	if p := u.Port(); p != "" {
		_, _ = fmt.Sscan(p, &port)
	}
	return map[string]any{
		"static":   map[string]any{"host": u.Hostname(), "port": port},
		"policies": map[string]any{"tls": map[string]any{"sni": u.Hostname()}},
	}, true
}

// guardEntries are the prompt guard's entries and their status lines
// (name, action).
type guardEntries struct {
	request  []any
	response map[string]any
	markers  [][2]string
}

// The parts of a request a regex guard inspects (agentgateway 1.6 prompt
// guard scope). Every regex entry names its scope: 1.6 leaves tool outputs
// out by default and 1.7 puts them in, so ours behave alike on both.
// phoneNumber and ssn are the masking builtins rendered as our own
// patterns (ADR 0020).
const (
	phoneNumber v1alpha1.MaskingBuiltin = "PhoneNumber"
	ssn         v1alpha1.MaskingBuiltin = "Ssn"
)

// ourPatterns are the patterns rendered in place of those builtins: the
// gateway's take dates, ids and timestamp fractions (spec 09 §4).
var ourPatterns = map[v1alpha1.MaskingBuiltin][]string{
	phoneNumber: shapes.PhonePatterns,
	ssn:         shapes.SsnPatterns,
}

var (
	scopeToolOutput = []any{"ToolOutput"}
	scopeAll        = []any{"SystemPrompt", "Messages", "ToolOutput"}
)

// guards builds the request guards in an order that is the guarantee
// (spec 09 §4): first the shipped secret shapes, masked whole in tool
// outputs; then the PII mask; then the Reject, on messages and tool outputs
// alike. A secret the first entry masked whole no longer matches the
// Reject, so the run goes on; a shape it could not match whole (a key
// without its END line) keeps its marker and is refused; the PII mask runs
// after the shapes, which it would otherwise cut (a token's digits read as
// a phone number). The customer's own filtering patterns are never masks:
// they refuse. Below Practitioner every action is Audit (spec 09 §3). Then
// the Expert's webhook guard, which cannot take a scope. The PII mask also
// guards the model's answers when they are not streamed.
func guards(rg *v1alpha1.TakeCareRanger, enforcing bool) guardEntries {
	var g guardEntries
	f := rg.Spec.Filtering
	shipped := f.Shipped == nil || *f.Shipped
	var matches, whole []any
	if shipped {
		for _, p := range shapes.ShippedPatterns {
			matches = append(matches, p.Regex)
			whole = append(whole, p.MaskRegex())
		}
	}
	for _, p := range f.Patterns {
		matches = append(matches, p.Regex)
	}
	if len(whole) > 0 {
		action := pick(enforcing, actionMask)
		g.request = append(g.request, map[string]any{
			keyRegex: map[string]any{keyAction: action, "matches": whole},
			keyScope: scopeToolOutput,
		})
		g.markers = append(g.markers, [2]string{"secret-masking", action})
	}

	// The PII mask, on the system prompt, the messages and what tools
	// return. PhoneNumber and Ssn are rendered as our own patterns, not the
	// gateway's builtins (ADR 0020): on 1.6.0 and 1.7.0 alike, the phone
	// builtin takes ISO dates, timestamps' dates and ids such as
	// INC-2024-0312, and the Ssn builtin any nine-digit run, an alert's
	// nanosecond fraction among them. The customer's own masking patterns
	// follow (spec 09 §2).
	m := rg.Spec.Masking
	var builtins, patterns []any
	for _, b := range m.Builtins {
		if ours, ok := ourPatterns[b]; ok {
			for _, p := range ours {
				patterns = append(patterns, p)
			}
			continue
		}
		builtins = append(builtins, string(b))
	}
	for _, p := range m.Patterns {
		patterns = append(patterns, p.Regex)
	}
	if len(builtins) > 0 || len(patterns) > 0 {
		action := pick(enforcing, actionMask)
		regex := map[string]any{"action": action}
		if len(builtins) > 0 {
			regex["builtins"] = builtins
		}
		if len(patterns) > 0 {
			regex["matches"] = patterns
		}
		g.request = append(g.request, map[string]any{keyRegex: regex, keyScope: scopeAll})
		g.response = map[string]any{keyRegex: regex}
		g.markers = append(g.markers, [2]string{"masking", action})
	}

	if len(matches) > 0 {
		action := pick(enforcing, actionReject)
		g.request = append(g.request, map[string]any{
			keyRegex:   map[string]any{keyAction: action, "matches": matches},
			keyScope:   scopeAll,
			"response": map[string]any{"message": RejectMessage},
		})
		g.markers = append(g.markers, [2]string{"filtering", action})
	}
	if _, ok := webhook(rg); ok {
		g.request = append(g.request, map[string]any{"webhook": map[string]any{
			keyAction:    actionReject,
			"backendRef": map[string]any{keyGroup: "agentgateway.dev", keyKind: "AgentgatewayBackend", keyName: backendWebhook},
		}})
		g.markers = append(g.markers, [2]string{"webhook", actionReject})
	}
	return g
}

// pick is the action once enforcing, Audit before.
func pick(enforcing bool, action string) string {
	if enforcing {
		return action
	}
	return actionAudit
}
