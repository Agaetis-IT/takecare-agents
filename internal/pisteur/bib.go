// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/bib"
)

// Sidecar is what the checks read of an agent's Bib sidecar, from the
// Agent (ADR 0030, decision 9): the operator reads no pods in the engine
// namespace for it.
type Sidecar struct {
	Image string
	// Config is the sidecar's configuration, inline in its arguments
	// (ADR 0034).
	Config string
}

// bibLoopback says whether raw is on the Bib sidecar's loopback address
// and the agent carries that sidecar as the operator renders it: the only
// extra container of its Agent, with the pinned image (inv.BibImage), and
// a configuration whose one upstream is the gateway's Service and which
// holds no other backend. Any other loopback URL is not the gateway.
func bibLoopback(inv *Inventory, a *Agent, raw string) bool {
	if a == nil || a.Sidecar == nil || inv.BibImage == "" || a.Sidecar.Image != inv.BibImage || inv.Platform == nil {
		return false
	}
	if raw != bib.LoopbackURL() && !strings.HasPrefix(raw, bib.LoopbackURL()+"/") {
		return false
	}
	upstream, err := bib.Upstream(inv.Platform.GatewayURL)
	if err != nil {
		return false
	}
	hosts, other, err := bib.ConfigUpstreams(a.Sidecar.Config)
	return err == nil && !other && len(hosts) == 1 && strings.EqualFold(hosts[0], upstream)
}

// ThroughBib is a RemoteMCPServer's URL as the gateway sees it, when the
// server is on the Bib sidecar's loopback address of an agent that names
// it and carries the sidecar: the gateway's URL on the same path. ok is
// false for any other URL, kept as it is.
func ThroughBib(inv *Inventory, server, raw string) (string, bool) {
	for i := range inv.Agents {
		a := &inv.Agents[i]
		if !slices.ContainsFunc(a.Tools, func(t AgentTools) bool { return t.Server == server }) || !bibLoopback(inv, a, raw) {
			continue
		}
		return strings.TrimSuffix(inv.Platform.GatewayURL, "/") + strings.TrimPrefix(raw, bib.LoopbackURL()), true
	}
	return raw, false
}
