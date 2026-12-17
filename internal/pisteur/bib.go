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
	// Command is the container's command override, empty as the operator
	// renders it; Args its arguments, the configuration inline after
	// --config (ADR 0034).
	Command []string
	Args    []string
}

// Config is the sidecar's inline configuration, ok only when the
// container runs as the operator renders it: no command override, and
// exactly the two arguments --config (or -c) and the configuration. A
// configuration file (-f, --file) or any other argument is not the
// operator's: what the container would read cannot be seen on the Agent.
func (s *Sidecar) Config() (string, bool) {
	if len(s.Command) != 0 || len(s.Args) != 2 || (s.Args[0] != "--config" && s.Args[0] != "-c") {
		return "", false
	}
	for _, a := range s.Args {
		if a == "-f" || a == "--file" || strings.HasPrefix(a, "--file=") || strings.HasPrefix(a, "-f=") {
			return "", false
		}
	}
	return s.Args[1], true
}

// bibLoopback says whether raw is on the Bib sidecar's loopback address
// and the agent carries that sidecar as the operator renders it: the only
// extra container of its Agent, with the pinned image (inv.BibImage), no
// command override and its configuration inline, every gateway of it bound
// to 127.0.0.1, its one upstream the gateway's Service and no other
// backend. Any other loopback URL is not the gateway.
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
	config, ok := a.Sidecar.Config()
	if !ok || !bib.LoopbackOnly(config) {
		return false
	}
	hosts, other, err := bib.ConfigUpstreams(config)
	return err == nil && !other && len(hosts) == 1 && strings.EqualFold(hosts[0], upstream)
}

// ThroughBib is a RemoteMCPServer's URL as the gateway sees it, when the
// server is on the Bib sidecar's loopback address of an agent that names
// it and carries the sidecar: the gateway's URL on the same path. ok is
// false for any other URL, kept as it is.
func ThroughBib(inv *Inventory, server, raw string) (string, bool) {
	for i := range inv.Agents {
		a := &inv.Agents[i]
		if !slices.ContainsFunc(a.Tools, func(t AgentTools) bool { return t.Server == server && t.remote(a.Ref.Namespace) }) || !bibLoopback(inv, a, raw) {
			continue
		}
		return strings.TrimSuffix(inv.Platform.GatewayURL, "/") + strings.TrimPrefix(raw, bib.LoopbackURL()), true
	}
	return raw, false
}
