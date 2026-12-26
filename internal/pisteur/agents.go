// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// ProviderKeyVariables are the provider keys AGT-03 looks for, by name
// (spec 17 §5.2); their values are never read.
var ProviderKeyVariables = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "AZURE_OPENAI_API_KEY", "GOOGLE_API_KEY", "MISTRAL_API_KEY"}

// injectedKey is the variable kagent 0.10.7 sets on an agent's pod from its
// ModelConfig's apiKeySecret, per provider (adk_api_translator.go at tag
// v0.10.7).
var injectedKey = map[string]string{
	"OpenAI": "OPENAI_API_KEY", "Anthropic": "ANTHROPIC_API_KEY", "AzureOpenAI": "AZURE_OPENAI_API_KEY", "Gemini": "GOOGLE_API_KEY",
}

// injectedContainer is the one container kagent 0.10.7 gives that variable:
// the agent's own, named kagent (manifest_builder.go at tag v0.10.7).
const injectedContainer = "spec.containers[kagent]"

var (
	rangerRef = v1alpha1.ObjectReference{Group: v1alpha1.GroupVersion.Group, Kind: "TakeCareRanger", Name: "main"}
	policyGK  = struct{ group, kind string }{"agentgateway.dev", "AgentgatewayPolicy"}
)

// agentChecks runs AGT-01 to AGT-04 on every agent.
func agentChecks(inv *Inventory) []v1alpha1.PisteurFinding {
	var out []v1alpha1.PisteurFinding
	for i := range inv.Agents {
		a := &inv.Agents[i]
		out = appendIf(out, v1alpha1.CheckAGT01, a.Ref, noCap(inv, a))
		out = appendIf(out, v1alpha1.CheckAGT02, a.Ref, noBib(inv, a))
		out = appendIf(out, v1alpha1.CheckAGT03, a.Ref, directModel(inv, a))
		out = appendIf(out, v1alpha1.CheckAGT04, a.Ref, widerTools(inv, a))
	}
	return out
}

func appendIf(out []v1alpha1.PisteurFinding, id v1alpha1.PisteurCheck, o v1alpha1.ObjectReference, ev []v1alpha1.FindingEvidence) []v1alpha1.PisteurFinding {
	if len(ev) == 0 {
		return out
	}
	if len(ev) > 16 {
		ev = ev[:16]
	}
	return append(out, newFinding(id, o, ev...))
}

// noCap is AGT-01: no token budget and no request limit applies to the
// agent's model route. A suspended Ranger renders nothing: it counts as
// below Practitioner.
func noCap(inv *Inventory, a *Agent) []v1alpha1.FindingEvidence {
	rg := inv.Ranger
	switch {
	case rg == nil:
		return evidence(rangerRef, "", v1alpha1.ReasonRangerAbsent)
	case rg.Spec.Suspend || rg.Spec.Level == "" || rg.Spec.Level == v1alpha1.LevelApprentice:
		return evidence(rangerRef, "spec.level", v1alpha1.ReasonRangerBelowPractitioner)
	case rg.Spec.Caps.Gateway != nil:
		return nil
	}
	if m := platformModel(inv, a); m != "" && slices.ContainsFunc(rg.Spec.Caps.Models, func(c v1alpha1.ModelCap) bool { return c.Name == m }) {
		return nil
	}
	return evidence(rangerRef, "spec.caps", v1alpha1.ReasonNoCap)
}

// noBib is AGT-02: the agent's routes carry no identity of their caller.
//
// A TakeCare agent's identity is its Bib, a floor the Ranger does not
// render (ADR 0030, decision 9): each route of its role must have its own
// <route>-bib policy, accepted by the gateway whole, with the cluster's
// issuer and the subjects the role declares (the agent on its model and
// MCP routes, the operator besides on the Intendant's and the Mécano's MCP
// routes, the operator alone on its A2A route). Anything else names the
// route or the policy, with NoIdentityMarker; a role whose routes were not
// read names the agent's role labels.
//
// Any other agent's identity is the Ranger's Identity Marker (spec 09
// §4), which renders none for it before 1.0: RangerAbsent without a
// Ranger, NoIdentityMarker otherwise.
func noBib(inv *Inventory, a *Agent) []v1alpha1.FindingEvidence {
	if a.Role == nil {
		if inv.Ranger == nil {
			return evidence(rangerRef, "", v1alpha1.ReasonRangerAbsent)
		}
		return evidence(rangerRef, "spec", v1alpha1.ReasonNoIdentityMarker)
	}
	// An Unverified role shares its key with the role it claims: it is
	// never judged against that role's routes, none is read for it.
	rs := inv.RoleRoutes[a.Role.Key()]
	if a.Role.Unverified || len(rs) == 0 {
		return evidence(a.Ref, "metadata.labels", v1alpha1.ReasonNoIdentityMarker)
	}
	agent := bib.Subject(a.Ref.Namespace, a.Ref.Name)
	var ev []v1alpha1.FindingEvidence
	for _, r := range rs {
		p := r.Bib
		if p == nil {
			ev = append(ev, v1alpha1.FindingEvidence{Ref: routeRef(a.Role.Namespace, r.Name), Field: "spec.rules", Reason: v1alpha1.ReasonNoIdentityMarker})
			continue
		}
		ref := v1alpha1.ObjectReference{Group: policyGK.group, Kind: policyGK.kind, Namespace: a.Role.Namespace, Name: p.Name}
		switch {
		case p.Verdict != "":
			ev = append(ev, v1alpha1.FindingEvidence{Ref: ref, Field: "status.ancestors", Reason: v1alpha1.ReasonNoIdentityMarker})
		case len(p.Targets) != 1 || p.Targets[0] != r.Name:
			// Retargeted: the route's own name no longer says what it checks.
			ev = append(ev, v1alpha1.FindingEvidence{Ref: ref, Field: "spec.targetRefs", Reason: v1alpha1.ReasonNoIdentityMarker})
		case inv.BibIssuer == "":
			// No issuer read: the platform's BibReady says why, and the
			// policies refuse every call meanwhile.
		case len(p.Issuers) != 1 || p.Issuers[0] != inv.BibIssuer || p.Mode != "Strict" || !slices.Equal(p.Audiences, []string{bib.Audience}):
			ev = append(ev, v1alpha1.FindingEvidence{Ref: ref, Field: "spec.traffic.jwtAuthentication", Reason: v1alpha1.ReasonNoIdentityMarker})
		case len(p.Expressions) != 1 || p.Expressions[0] != bib.AgentExpression(inv.BibIssuer, bibSubjects(inv, a.Role.Kind, r.Kind, agent)):
			ev = append(ev, v1alpha1.FindingEvidence{Ref: ref, Field: "spec.traffic.authorization", Reason: v1alpha1.ReasonNoIdentityMarker})
		}
	}
	return ev
}

// bibSubjects are the subjects a role's route admits (ADR 0030, decision
// 5): the operator alone on its A2A route; the agent on its model and MCP
// routes, and the operator besides on the MCP routes of the roles whose
// routes it calls itself.
func bibSubjects(inv *Inventory, role, route, agent string) []string {
	switch {
	case route == RouteA2A:
		return []string{inv.OperatorSubject}
	case route == RouteMCP && operatorCalls[role]:
		return []string{inv.OperatorSubject, agent}
	}
	return []string{agent}
}

// operatorCalls are the roles whose MCP routes the operator calls with its
// own token: the Intendant's and the Mécano's, as the Intendant's
// attestation reads them (its operatorCalls).
var operatorCalls = map[string]bool{"intendant": true, "mecano": true}

func routeRef(namespace, name string) v1alpha1.ObjectReference {
	return v1alpha1.ObjectReference{Group: "gateway.networking.k8s.io", Kind: "HTTPRoute", Namespace: namespace, Name: name}
}

// platformModel is the platform model a TakeCare role's agent reaches: the
// segment after /models/ of its ModelConfig's base URL, which names the
// role's model route (routes.ModelPath). Empty for any other agent.
func platformModel(inv *Inventory, a *Agent) string {
	mc, ok := inv.ModelConfigs[NamespacedName{a.Ref.Namespace, a.ModelConfig}]
	if !ok || a.Role == nil {
		return ""
	}
	u, err := url.Parse(mc.BaseURL)
	if err != nil {
		return ""
	}
	key := a.Role.Kind + "." + a.Role.Name
	_, rest, ok := strings.Cut(u.Path, "/roles/"+a.Role.Namespace+"/"+key+"/models/")
	if !ok {
		// The path of 0.8, without the namespace: an agent still on its
		// previous render (removed at 1.0.0-rc.1 with routes' legacy.go).
		if _, rest, ok = strings.Cut(u.Path, "/roles/"+key+"/models/"); !ok {
			return ""
		}
	}
	m, _, _ := strings.Cut(rest, "/")
	return m
}

// directModel is AGT-03: the agent's ModelConfig names a base URL that is
// not the gateway's, or its pods carry a provider's key by name. A base
// URL on the Bib sidecar's loopback address is the gateway's when the
// agent carries the sidecar the operator renders (bibLoopback; ADR 0030,
// decision 9); any other loopback address is not. The one
// variable kagent sets, in its kagent container, from a ModelConfig that
// reaches the gateway with the engine's dummy key, and takes from that
// Secret by name (a secretKeyRef, adk_api_translator.go), is not one: the gateway
// holds the provider's key, the pod holds the dummy (ADR 0004). The same
// name in any other container is a finding.
func directModel(inv *Inventory, a *Agent) []v1alpha1.FindingEvidence {
	mc, ok := inv.ModelConfigs[NamespacedName{a.Ref.Namespace, a.ModelConfig}]
	if !ok || inv.Platform == nil || inv.Platform.GatewayURL == "" {
		return nil
	}
	ref := v1alpha1.ObjectReference{Group: "kagent.dev", Kind: "ModelConfig", Namespace: a.Ref.Namespace, Name: a.ModelConfig}
	var ev []v1alpha1.FindingEvidence
	viaGateway := mc.BaseURL != "" && (sameOrigin(mc.BaseURL, inv.Platform.GatewayURL) || bibLoopback(inv, a, mc.BaseURL))
	if !viaGateway {
		field := mc.Field
		if field == "" {
			field = "spec.provider"
		}
		ev = evidence(ref, field, v1alpha1.ReasonNotGateway)
	}
	exempt := ""
	if viaGateway && mc.APIKeySecret != "" && mc.APIKeySecret == inv.DummyKeySecret {
		exempt = injectedKey[mc.Provider]
	}
	seen := map[string]bool{}
	for _, p := range a.Pods {
		for _, e := range p.Env {
			field := e.Container + ".env[" + e.Name + "]"
			if (e.Name == exempt && e.Container == injectedContainer && e.Secret == inv.DummyKeySecret) || seen[field] || !slices.Contains(ProviderKeyVariables, e.Name) {
				continue
			}
			seen[field] = true
			ev = append(ev, v1alpha1.FindingEvidence{
				Ref:   podRef(a.Ref.Namespace, p.Name),
				Field: field, Reason: v1alpha1.ReasonProviderKeyVariable,
			})
		}
	}
	return ev
}

// sameOrigin says whether a URL has the gateway's scheme, host and port.
func sameOrigin(raw, gateway string) bool {
	u, err := url.Parse(raw)
	g, gerr := url.Parse(gateway)
	return err == nil && gerr == nil && u.Host != "" && u.Scheme == g.Scheme && strings.EqualFold(u.Host, g.Host)
}

// widerTools is AGT-04, on TakeCare's roles only: a tool of a class the
// role's level does not allow (ADR 0008), or an MCP route's allow-list
// that admits more tools than the agent is given. An agent that only
// wears a role's labels (Role.Unverified) is judged at Apprentice, with
// no allow-list.
func widerTools(inv *Inventory, a *Agent) []v1alpha1.FindingEvidence {
	r := a.Role
	if r == nil {
		return nil
	}
	ref := a.Ref
	var ev []v1alpha1.FindingEvidence
	for i, t := range a.Tools {
		// No toolNames gives every tool of the server (kagent 0.10.7),
		// whatever the server reaches: the operator never renders one
		// (kagent0103.ErrEmptyAllowList), so it is flagged, resolved or not.
		if len(t.Names) == 0 {
			ev = append(ev, v1alpha1.FindingEvidence{Ref: ref, Field: "spec.declarative.tools[" + fieldKey(t.Server, i) + "].toolNames", Reason: v1alpha1.ReasonClassAboveLevel})
		}
		connector, resolved := serverConnector(inv, a, &t)
		if !resolved {
			// No connector's status lists a tool of a server the sweep
			// cannot place: each counts as act (classOf), never a pass.
			for j, name := range t.Names {
				if !allowed(v1alpha1.ToolAct, name, r) {
					ev = append(ev, v1alpha1.FindingEvidence{Ref: ref, Field: "spec.declarative.tools[" + fieldKey(t.Server, i) + "].toolNames[" + fieldKey(name, j) + "]", Reason: v1alpha1.ReasonClassAboveLevel})
				}
			}
			continue
		}
		c := inv.Connectors[connector]
		for j, name := range t.Names {
			if !allowed(classOf(c, name), name, r) {
				ev = append(ev, v1alpha1.FindingEvidence{Ref: ref, Field: "spec.declarative.tools[" + fieldKey(t.Server, i) + "].toolNames[" + fieldKey(name, j) + "]", Reason: v1alpha1.ReasonClassAboveLevel})
			}
		}
		if r.Unverified {
			// The role's allow-list binds the role's own agent, not one
			// that only wears its labels.
			continue
		}
		policy := routes.MCPPolicyName(routes.Role{Kind: r.Kind, Name: r.Name, Namespace: r.Namespace}, connector)
		admitted, ok := inv.AllowLists[policy]
		if !ok {
			continue
		}
		// An agent given every tool (no toolNames, flagged above) is
		// bounded by the allow-list itself: it is wider only when it
		// admits every tool too.
		wider := admitted == nil
		if len(t.Names) > 0 {
			wider = wider || slices.ContainsFunc(admitted, func(n string) bool { return !slices.Contains(t.Names, n) })
		}
		if wider {
			ev = append(ev, v1alpha1.FindingEvidence{
				Ref:   v1alpha1.ObjectReference{Group: policyGK.group, Kind: policyGK.kind, Namespace: r.Namespace, Name: policy},
				Field: "spec.backend.mcp.authorization.policy.matchExpressions[0]", Reason: v1alpha1.ReasonAllowListWider,
			})
		}
	}
	return ev
}

// The group and kind of kagent's tool servers.
const (
	kagentGroup         = "kagent.dev"
	kindRemoteMCPServer = "RemoteMCPServer"
)

// serverConnector is the connector an agent's tool server reaches, read
// from the URL of the RemoteMCPServer the sweep collected, never from a
// name: whoever edits the Agent chooses a name, the URL is what is
// called. The URL must be the role's own MCP route to a connector of the
// sweep, as the operator renders it (ownRoute). Anything else is
// unresolved and the caller fails closed on its tools: a reference of
// another kind or namespace, a server the sweep did not collect, a
// collected server whose URL is not that route.
func serverConnector(inv *Inventory, a *Agent, t *AgentTools) (connector string, resolved bool) {
	if !t.remote(a.Ref.Namespace) {
		return "", false
	}
	for i := range inv.MCPServers {
		s := &inv.MCPServers[i]
		if s.Ref.Group == kagentGroup && s.Ref.Kind == kindRemoteMCPServer && s.Ref.Namespace == a.Ref.Namespace && s.Ref.Name == t.Server {
			return ownRoute(inv, a, s.URL)
		}
	}
	return "", false
}

// ownRoute is the connector whose MCP route of the agent's own role a URL
// is, exactly as the operator renders it: the platform's gateway URL, or
// the Bib sidecar's loopback address of this very agent (bibLoopback),
// followed by routes.MCPPath(role, connector) for a connector of the
// sweep, with nothing after it: the URL is compared as a string, so a
// query, a fragment, an escape, a path after the route, another role's
// route, another port or a direct URL to a server is not the role's
// route, and is unresolved. MCP-03's ConnectorOf is wider on purpose (it
// asks whether any connector names a server, not which allow-list binds
// this role) and is not used here.
func ownRoute(inv *Inventory, a *Agent, raw string) (string, bool) {
	if inv.Platform == nil || inv.Platform.GatewayURL == "" || a.Role == nil || a.Role.Namespace != inv.OperatorNamespace {
		return "", false
	}
	role := routes.Role{Kind: a.Role.Kind, Name: a.Role.Name, Namespace: a.Role.Namespace}
	prefix := routes.MCPPath(role, "")
	var path string
	switch gateway := inv.Platform.GatewayURL; {
	case strings.HasPrefix(raw, gateway+prefix):
		path = strings.TrimPrefix(raw, gateway)
	case strings.HasPrefix(raw, bib.LoopbackURL()+prefix) && bibLoopback(inv, a, raw):
		path = strings.TrimPrefix(raw, bib.LoopbackURL())
	default:
		return "", false
	}
	connector := strings.TrimPrefix(path, prefix)
	if connector == "" || inv.Connectors[connector] == nil || routes.MCPPath(role, connector) != path {
		return "", false
	}
	return connector, true
}

// maxFieldKey bounds a list item's key in an evidence field: two keys and
// the fixed path stay under the field's 512 characters (the API's bound),
// whatever names a person writes on an agent (kagent bounds none of them).
const maxFieldKey = 200

// fieldKey names a list item in an evidence field by its key, or, past
// maxFieldKey, by its index and a short hash of the key: still the same
// item at each sweep, never a status the API refuses.
func fieldKey(key string, index int) string {
	if len(key) <= maxFieldKey {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return "#" + strconv.Itoa(index) + "~" + hex.EncodeToString(sum[:4])
}

// classOf is a tool's class in its connector's status; a tool the status
// does not list is act, as an untrusted server's are (spec 05).
func classOf(c *v1alpha1.TakeCareConnector, name string) v1alpha1.ToolClass {
	for _, t := range c.Status.Tools {
		if t.Name == name {
			return t.Class
		}
	}
	return v1alpha1.ToolAct
}

// allowed says whether a role's level allows a tool of a class: propose
// from Practitioner, act at Expert and in actTools only (ADR 0008). A role
// an agent only claims is held to Apprentice, whatever it says.
func allowed(class v1alpha1.ToolClass, name string, r *Role) bool {
	switch {
	case class == v1alpha1.ToolRead:
		return true
	case r.Unverified:
		return false
	case class == v1alpha1.ToolPropose:
		return r.Level == v1alpha1.LevelPractitioner || r.Level == v1alpha1.LevelExpert
	}
	return r.Level == v1alpha1.LevelExpert && slices.Contains(r.ActTools, name)
}

func evidence(ref v1alpha1.ObjectReference, field string, reason v1alpha1.FindingReason) []v1alpha1.FindingEvidence {
	return []v1alpha1.FindingEvidence{{Ref: ref, Field: field, Reason: reason}}
}

// ParseAllowList reads an allow-list as routes.Expression writes it: the
// tools it admits, empty for "false", nil for any other expression.
func ParseAllowList(expr string) []string {
	if expr == "false" {
		return []string{}
	}
	const prefix = "mcp.tool.name in ["
	inner, ok := strings.CutPrefix(expr, prefix)
	if !ok || !strings.HasSuffix(inner, "]") {
		return nil
	}
	out := []string{}
	for q := range strings.SplitSeq(strings.TrimSuffix(inner, "]"), ", ") {
		t, err := strconv.Unquote(q)
		if err != nil {
			return nil
		}
		out = append(out, t)
	}
	return out
}
