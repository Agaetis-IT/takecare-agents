// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const bibImage = "cr.agentgateway.dev/agentgateway:v1.7.0@sha256:60216aafb03d37f94e952ff3d51d2f630a65b10ecaebdc0a864882f92610c45b"

func bibSidecarConfig(upstream string) string {
	s := bib.Sidecar{Image: bibImage, CPURequest: resource.MustParse("10m"), MemoryRequest: resource.MustParse("32Mi"), MemoryLimit: resource.MustParse("128Mi"), ReadinessPort: 15021}
	return s.Config(upstream)
}

// onLoopback is a hand-written configuration whose one gateway is on
// loopback, with routeList, a JSON list.
func onLoopback(routeList string) string {
	return `{"gateways":{"bib":{"bindAddress":"127.0.0.1"}},"routes":` + routeList + `}`
}

// setModelBase moves the Doc's model configuration to base, the rest of
// the healthy platform's kept.
func setModelBase(inv *Inventory, base string) {
	k := NamespacedName{engNS, docAgent}
	mc := inv.ModelConfigs[k]
	mc.BaseURL = base
	inv.ModelConfigs[k] = mc
}

// withBib is the healthy platform with the Doc's agent on its Bib sidecar,
// as the operator renders it (ADR 0030): its model and its MCP server on
// the sidecar's loopback address, the sidecar's one upstream the gateway.
func withBib(inv *Inventory) {
	inv.BibImage = bibImage
	a := &inv.Agents[0]
	a.Sidecar = &Sidecar{Image: bibImage, Args: []string{"--config", bibSidecarConfig("agentgateway-proxy.takecare-system.svc:80")}}
	setModelBase(inv, bib.LoopbackURL()+docModelPath+"/v1")
	inv.MCPServers[1].URL = bib.LoopbackURL() + routes.MCPPath(routes.Role{Kind: roleDoc, Name: roleDoc, Namespace: opNS}, connKubernetes)
}

// ADR 0030, decision 9: AGT-03 reads the Doc's loopback model as the
// gateway's when the agent carries the operator's sidecar, so that the
// Pisteur never flags TakeCare's own agents; MCP-02 does not read the
// loopback address as plain HTTP outside the cluster.
func TestBibAgentHasNoFinding(t *testing.T) {
	inv := healthy()
	withBib(inv)
	if res := Sweep(inv, nil); len(res.Findings) != 0 {
		t.Fatalf("findings on the healthy platform with the Bib: %+v", summarize(res.Findings))
	}
}

// Any other loopback model is still not the gateway: a foreign image, a
// second upstream, another backend, no sidecar, no known pinned image, a
// sidecar that is not on the loopback port.
func TestBibLoopbackFlaws(t *testing.T) {
	// Not the gateway, the dummy key kagent injects is no longer exempt;
	// and the tool server on the loopback is not the role's own route
	// through this agent's Bib: AGT-04 fails closed on its tools.
	notGateway := []got{{
		v1alpha1.CheckAGT03, v1alpha1.SeverityCritical,
		[]v1alpha1.FindingReason{v1alpha1.ReasonNotGateway, v1alpha1.ReasonProviderKeyVariable},
		[]string{fieldOpenAIBaseURL, fieldKagentOpenAIKey},
	}, {
		v1alpha1.CheckAGT04, v1alpha1.SeverityCritical,
		[]v1alpha1.FindingReason{v1alpha1.ReasonClassAboveLevel, v1alpha1.ReasonClassAboveLevel},
		[]string{"spec.declarative.tools[" + docServer + "].toolNames[" + toolPodsList + "]", "spec.declarative.tools[" + docServer + "].toolNames[" + toolEventsList + "]"},
	}}
	bibFlaw := func(name string, mutate func(*Inventory)) flaw {
		return flaw{name, func(inv *Inventory) { withBib(inv); mutate(inv) }, notGateway}
	}
	runFlaws(t, []flaw{
		bibFlaw("AGT-03: a sidecar of another image", func(inv *Inventory) { inv.Agents[0].Sidecar.Image = "evil/proxy:1@sha256:00" }),
		bibFlaw("AGT-03: the pinned image unknown", func(inv *Inventory) { inv.BibImage = "" }),
		bibFlaw("AGT-03: no sidecar", func(inv *Inventory) { inv.Agents[0].Sidecar = nil }),
		bibFlaw("AGT-03: the sidecar aimed at another upstream", func(inv *Inventory) {
			inv.Agents[0].Sidecar.Args[1] = bibSidecarConfig("api.openai.com:443")
		}),
		bibFlaw("AGT-03: a second upstream", func(inv *Inventory) {
			inv.Agents[0].Sidecar.Args[1] = onLoopback(`[{"backends":[{"host":"agentgateway-proxy.takecare-system.svc:80"}]},{"backends":[{"host":"api.openai.com:443"}]}]`)
		}),
		bibFlaw("AGT-03: an ai backend beside the gateway", func(inv *Inventory) {
			inv.Agents[0].Sidecar.Args[1] = onLoopback(`[{"backends":[{"host":"agentgateway-proxy.takecare-system.svc:80"},{"ai":{}}]}]`)
		}),
		// The sidecar listening on the pod's address would lend the agent's
		// token to any pod that reaches it.
		bibFlaw("AGT-03: the sidecar's gateway on the pod's address", func(inv *Inventory) {
			inv.Agents[0].Sidecar.Args[1] = strings.Replace(inv.Agents[0].Sidecar.Args[1], `"bindAddress":"127.0.0.1"`, `"bindAddress":"0.0.0.0"`, 1)
		}),
		bibFlaw("AGT-03: a second gateway beside the loopback one", func(inv *Inventory) {
			inv.Agents[0].Sidecar.Args[1] = `{"gateways":{"bib":{"bindAddress":"127.0.0.1"},"open":{"bindAddress":"::"}},"routes":[{"backends":[{"host":"agentgateway-proxy.takecare-system.svc:80"}]}]}`
		}),
		// What the container reads must be what the Agent shows.
		bibFlaw("AGT-03: a configuration file beside the inline one", func(inv *Inventory) {
			inv.Agents[0].Sidecar.Args = append(inv.Agents[0].Sidecar.Args, "-f", "/etc/other.yaml")
		}),
		bibFlaw("AGT-03: a configuration file instead", func(inv *Inventory) {
			inv.Agents[0].Sidecar.Args = []string{"--file", "/etc/other.yaml"}
		}),
		bibFlaw("AGT-03: a --file= argument", func(inv *Inventory) {
			inv.Agents[0].Sidecar.Args = []string{"--config", inv.Agents[0].Sidecar.Args[1], "--file=/etc/other.yaml"}
		}),
		bibFlaw("AGT-03: a command override", func(inv *Inventory) {
			inv.Agents[0].Sidecar.Command = []string{"/bin/sh", "-c", "agentgateway -f /tmp/x.yaml"}
		}),
		// The sidecar itself is sound: its tool server stays the role's route.
		{"AGT-03: loopback on another port", func(inv *Inventory) {
			withBib(inv)
			setModelBase(inv, "http://127.0.0.1:8081/roles/doc.doc/models/default/v1")
		}, notGateway[:1]},
	})
}

// ThroughBib gives the collector the gateway's URL of a server on the
// Doc's sidecar, so that MCP-03 finds its connector; any other server
// keeps its URL.
func TestThroughBib(t *testing.T) {
	inv := healthy()
	withBib(inv)
	server := docServer
	path := routes.MCPPath(routes.Role{Kind: roleDoc, Name: roleDoc, Namespace: opNS}, connKubernetes)
	got, ok := ThroughBib(inv, server, bib.LoopbackURL()+path)
	if !ok || got != gatewayURL+path || ConnectorOf(inv, got, nil) != connKubernetes {
		t.Fatalf("ThroughBib = %q, %t; want the gateway's URL of the kubernetes route", got, ok)
	}
	if _, ok := ThroughBib(inv, "someone-else", bib.LoopbackURL()+path); ok {
		t.Error("a server no Bib agent names was read through the Bib")
	}
	// A reference of the same name that is not a RemoteMCPServer of the
	// agent's namespace does not name this server.
	for name, mutate := range map[string]func(*AgentTools){
		"another kind":      func(t *AgentTools) { t.Kind = kindMCPServer },
		"another group":     func(t *AgentTools) { t.Group = groupOther },
		"another namespace": func(t *AgentTools) { t.Namespace = opNS },
	} {
		other := healthy()
		withBib(other)
		mutate(&other.Agents[0].Tools[0])
		if _, ok := ThroughBib(other, server, bib.LoopbackURL()+path); ok {
			t.Errorf("%s: a loopback URL was read through the Bib of an agent that does not name the server", name)
		}
	}
	inv.Agents[0].Sidecar.Image = "evil/proxy:1@sha256:00"
	if _, ok := ThroughBib(inv, server, bib.LoopbackURL()+path); ok {
		t.Error("a server on a foreign sidecar was read through the Bib")
	}
}
