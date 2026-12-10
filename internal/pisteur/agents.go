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
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// ProviderKeyVariables are the provider keys AGT-03 looks for, by name
// (spec 17 §5.2); their values are never read.
var ProviderKeyVariables = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "AZURE_OPENAI_API_KEY", "GOOGLE_API_KEY", "MISTRAL_API_KEY"}

// injectedKey is the variable kagent 0.10.6 sets on an agent's pod from its
// ModelConfig's apiKeySecret, per provider (adk_api_translator.go at tag
// v0.10.6).
var injectedKey = map[string]string{
	"OpenAI": "OPENAI_API_KEY", "Anthropic": "ANTHROPIC_API_KEY", "AzureOpenAI": "AZURE_OPENAI_API_KEY", "Gemini": "GOOGLE_API_KEY",
}

// injectedContainer is the one container kagent 0.10.6 gives that variable:
// the agent's own, named kagent (manifest_builder.go at tag v0.10.6).
const injectedContainer = "spec.containers[kagent]"

var (
	rangerRef = v1alpha1.ObjectReference{Group: v1alpha1.GroupVersion.Group, Kind: "TakeCareRanger", Name: "main"}
	policyGK  = struct{ group, kind string }{"agentgateway.dev", "AgentgatewayPolicy"}
)

// agentChecks runs AGT-01, AGT-03 and AGT-04 on every agent; AGT-02 is a
// blind spot until the Bib of TakeCare's agents (spec 16 lot G6).
func agentChecks(inv *Inventory) []v1alpha1.PisteurFinding {
	var out []v1alpha1.PisteurFinding
	for i := range inv.Agents {
		a := &inv.Agents[i]
		out = appendIf(out, v1alpha1.CheckAGT01, a.Ref, noCap(inv, a))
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
	_, rest, ok := strings.Cut(u.Path, "/roles/"+a.Role.Kind+"."+a.Role.Name+"/models/")
	if !ok {
		return ""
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
// that admits more tools than the agent is given.
func widerTools(inv *Inventory, a *Agent) []v1alpha1.FindingEvidence {
	r := a.Role
	if r == nil {
		return nil
	}
	ref := a.Ref
	var ev []v1alpha1.FindingEvidence
	for i, t := range a.Tools {
		connector := strings.TrimPrefix(t.Server, a.Ref.Name+"-")
		c := inv.Connectors[connector]
		if c == nil {
			continue
		}
		for j, name := range t.Names {
			if !allowed(classOf(c, name), name, r) {
				ev = append(ev, v1alpha1.FindingEvidence{Ref: ref, Field: "spec.declarative.tools[" + fieldKey(t.Server, i) + "].toolNames[" + fieldKey(name, j) + "]", Reason: v1alpha1.ReasonClassAboveLevel})
			}
		}
		policy := routes.MCPPolicyName(routes.Role{Kind: r.Kind, Name: r.Name, Namespace: r.Namespace}, connector)
		admitted, ok := inv.AllowLists[policy]
		if !ok {
			continue
		}
		if admitted == nil || slices.ContainsFunc(admitted, func(n string) bool { return !slices.Contains(t.Names, n) }) {
			ev = append(ev, v1alpha1.FindingEvidence{
				Ref:   v1alpha1.ObjectReference{Group: policyGK.group, Kind: policyGK.kind, Namespace: r.Namespace, Name: policy},
				Field: "spec.backend.mcp.authorization.policy.matchExpressions[0]", Reason: v1alpha1.ReasonAllowListWider,
			})
		}
	}
	return ev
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
// from Practitioner, act at Expert and in actTools only (ADR 0008).
func allowed(class v1alpha1.ToolClass, name string, r *Role) bool {
	switch class {
	case v1alpha1.ToolRead:
		return true
	case v1alpha1.ToolPropose:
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
