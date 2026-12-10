// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package equipment applies the base camp's equipment list (ADR 0019, ADR
// 0029, spec 18): the digests that pin an MCP server's tool set and a
// role's instruction set, the list's own rules, and the resolution of a
// role's connectors and instructions against the list, and what a role says
// about it. It writes nothing: the list and the connectors are read from
// the operator's cache.
package equipment

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Source resolves what a role may be equipped with from pinned
// references: the equipment list today; a registry may become a second
// source behind the same interface, the roles unchanged (ADR 0019 point 4).
type Source interface {
	Resolve(role v1alpha1.EquipmentRole, instructions string, connectors []*v1alpha1.TakeCareConnector) Resolution
}

// Resolution is a role's equipment as a source resolved it.
type Resolution struct {
	// Listed is false without a list: nothing is refused, every role is
	// equipped as before the list existed (spec 18 §8).
	Listed      bool
	Enforcement v1alpha1.EquipmentEnforcement
	// Refusals are the pieces the list does not pin, sorted by piece and
	// connector: under Audit, what Enforce would leave out.
	Refusals []Refusal
}

// Refusal is one piece the list does not pin, and why (spec 18 §5.2).
type Refusal struct {
	Piece v1alpha1.EquipmentPiece
	// Connector names the connector of an MCP server; empty for
	// instructions.
	Connector string
	Reason    string
	// Detail names the digests at stake: the server's and the entry's, or
	// the instruction set's needed.
	Detail string
	// Kept marks a report connector: shown, never left out, since the
	// operator calls it itself (spec 18 §5.2).
	Kept bool
}

// Enforced says whether the role must go without what the list refuses.
func (r Resolution) Enforced() bool {
	return r.Listed && r.Enforcement == v1alpha1.EnforcementEnforce
}

// LeftOut says whether the connector is left out of the role: refused,
// not a report connector, under Enforce.
func (r Resolution) LeftOut(connector string) bool {
	return r.Enforced() && slices.ContainsFunc(r.Refusals, func(f Refusal) bool {
		return f.Piece == v1alpha1.PieceMCPServer && f.Connector == connector && !f.Kept
	})
}

// InstructionsLeftOut says whether the role's agent must not be rendered.
func (r Resolution) InstructionsLeftOut() bool {
	return r.Enforced() && slices.ContainsFunc(r.Refusals, func(f Refusal) bool { return f.Piece == v1alpha1.PieceInstructions })
}

// List is the equipment list as a source; a nil list resolves everything.
type List struct {
	List *v1alpha1.TakeCareEquipmentList
}

// Resolve resolves each connector to the list's MCP server whose addon or
// url matches its spec.mcp and whose digests hold its status.toolsDigest,
// and the role's instructions to the list's entry for its kind.
func (l List) Resolve(role v1alpha1.EquipmentRole, instructions string, connectors []*v1alpha1.TakeCareConnector) Resolution {
	if l.List == nil {
		return Resolution{}
	}
	out := Resolution{Listed: true, Enforcement: cmp.Or(l.List.Spec.Enforcement, v1alpha1.EnforcementAudit)}
	for _, c := range connectors {
		reason, detail := l.server(c)
		if reason != "" {
			out.Refusals = append(out.Refusals, Refusal{
				Piece: v1alpha1.PieceMCPServer, Connector: c.Name, Reason: reason, Detail: detail,
				Kept: slices.Contains(c.Spec.Types, v1alpha1.ConnectorReport),
			})
		}
	}
	i := slices.IndexFunc(l.List.Spec.Instructions, func(e v1alpha1.EquipmentInstructions) bool { return e.Role == role })
	if i < 0 || !slices.Contains(l.List.Spec.Instructions[i].Digests, v1alpha1.EquipmentDigest(instructions)) {
		out.Refusals = append(out.Refusals, Refusal{Piece: v1alpha1.PieceInstructions, Reason: v1alpha1.ReasonInstructionsNotListed, Detail: "needs " + instructions})
	}
	slices.SortFunc(out.Refusals, func(a, b Refusal) int {
		return cmp.Or(strings.Compare(string(a.Piece), string(b.Piece)), strings.Compare(a.Connector, b.Connector))
	})
	return out
}

// server is why a connector's server is not pinned, or "".
func (l List) server(c *v1alpha1.TakeCareConnector) (reason, detail string) {
	if cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionToolsPinned); cond != nil && cond.Status == "False" &&
		(cond.Reason == v1alpha1.ReasonToolsVary || cond.Reason == v1alpha1.ReasonDuplicateToolName) {
		return v1alpha1.ReasonNotPinnable, cond.Reason
	}
	entry := l.entry(c.Spec.MCP)
	switch {
	case entry == nil:
		return v1alpha1.ReasonNotListed, ""
	case c.Status.ToolsDigest == "":
		return v1alpha1.ReasonNotDiscovered, ""
	case !slices.Contains(entry.ToolsDigests, v1alpha1.EquipmentDigest(c.Status.ToolsDigest)):
		listed := make([]string, len(entry.ToolsDigests))
		for i, d := range entry.ToolsDigests {
			listed[i] = string(d)
		}
		return v1alpha1.ReasonDigestNotListed, fmt.Sprintf("server %s, listed %s", c.Status.ToolsDigest, strings.Join(listed, " "))
	}
	return "", ""
}

// entry is the list's MCP server an add-on's name or a url names, the url
// compared in its normalised form (spec 18 §5.2).
func (l List) entry(m v1alpha1.MCPSpec) *v1alpha1.EquipmentMCPServer {
	want, err := NormalizeURL(m.URL)
	for i, e := range l.List.Spec.MCPServers {
		if m.Addon != "" {
			if e.Addon == m.Addon {
				return &l.List.Spec.MCPServers[i]
			}
			continue
		}
		if err != nil || e.URL == "" {
			continue
		}
		if got, err := NormalizeURL(e.URL); err == nil && got == want {
			return &l.List.Spec.MCPServers[i]
		}
	}
	return nil
}
