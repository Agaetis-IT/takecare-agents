// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package routes

import (
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/internal/bib"
)

// The two role kinds of TestNamesUnambiguous.
const nameKindDoc, nameKindIntendant = "doc", "intendant"

// nameTokens are the words a role, connector or model name is built from
// in TestNamesUnambiguous: the plain ones, and every word the generated
// names use as a separator or a suffix, so that a name can mimic another
// object's.
var nameTokens = []string{"x", "y", "mcp", "model", "a2a", "calls", "bib", "1", "3"}

// tokenNames are every name of one or two tokens joined by "-": enough
// for each ambiguity of a "-"-joined scheme (a Doc x with a connector
// mcp-x and a Doc x-mcp with a connector x, for one).
func tokenNames() []string {
	out := append([]string(nil), nameTokens...)
	for _, a := range nameTokens {
		for _, b := range nameTokens {
			out = append(out, a+"-"+b)
		}
	}
	return out
}

// TestNamesUnambiguous renders the names of every gateway object a role
// owns, for roles of two kinds and every name, connector and model of
// tokenNames, and requires that no two objects of one kind share a name:
// two roles never write the same route or policy, and within a role a
// connector's allow-list never takes another route's argument rule or Bib
// policy. The objects are those of this package (MCP, A2A and model routes,
// the allow-list and argument-rule policies, the A2A backend), the Bib's
// (bib.PolicySuffix, bib.BackendName) and the Ranger's per-model policies.
func TestNamesUnambiguous(t *testing.T) {
	const (
		route   = "HTTPRoute"
		policy  = "AgentgatewayPolicy"
		backend = "AgentgatewayBackend"
		issuer  = "cluster"
	)
	owner := map[[2]string]string{}
	add := func(kind, name, what string) {
		k := [2]string{kind, name}
		if prev, ok := owner[k]; ok && prev != what {
			t.Errorf("%s %s is both %s and %s", kind, name, prev, what)
			return
		}
		owner[k] = what
	}
	all := tokenNames()
	for _, kind := range []string{nameKindDoc, nameKindIntendant} {
		for _, name := range all {
			r := Role{Kind: kind, Name: name, Namespace: ns}
			id := kind + " " + name
			a2a := a2aName(r)
			add(route, a2a, id+" a2a")
			add(backend, a2a, id+" a2a")
			add(policy, a2a+bib.PolicySuffix, id+" a2a bib")
			add(backend, bib.BackendName(a2a, issuer), id+" a2a bib backend")
			for _, other := range all {
				mcp := MCPRouteName(r, other)
				add(route, mcp, id+" mcp "+other)
				add(policy, MCPPolicyName(r, other), id+" mcp "+other+" allow-list")
				add(policy, CallsPolicyName(r, other), id+" mcp "+other+" calls")
				add(policy, mcp+bib.PolicySuffix, id+" mcp "+other+" bib")
				add(backend, bib.BackendName(mcp, issuer), id+" mcp "+other+" bib backend")
				model := ModelRouteName(r, other)
				add(route, model, id+" model "+other)
				add(policy, model+bib.PolicySuffix, id+" model "+other+" bib")
				add(backend, bib.BackendName(model, issuer), id+" model "+other+" bib backend")
				add(policy, "ranger-cap-"+model, id+" model "+other+" ranger cap")
				add(policy, "ranger-deny-"+model, id+" model "+other+" ranger deny")
			}
		}
		if t.Failed() {
			return
		}
	}
}

// TestNamesBounded: the longest names, for the longest role name (an
// Intendant's, 44 characters), connector and model names (63) and Bib
// issuer names (63), stay within the 253 characters of an object name and
// of a policy's targetRefs name (Gateway API ObjectName, agentgateway
// v1.7.0).
func TestNamesBounded(t *testing.T) {
	r := Role{Kind: nameKindIntendant, Name: strings.Repeat("i", 44), Namespace: ns}
	long := strings.Repeat("c", 63)
	for _, n := range []string{
		CallsPolicyName(r, long),
		bib.BackendName(MCPRouteName(r, long), long),
		bib.BackendName(ModelRouteName(r, long), long),
		"ranger-deny-" + ModelRouteName(r, long),
	} {
		if len(n) > 253 {
			t.Errorf("%s is %d characters, more than 253", n, len(n))
		}
	}
}
