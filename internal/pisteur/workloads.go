// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// TraceEndpointVariables are the variables by which kagent 0.10.6's
// controller gives an agent its traces' endpoint: its chart sets one of
// them on the controller only when otel.tracing has an endpoint
// (helm/kagent/templates/controller-configmap.yaml at tag v0.10.6), and the
// controller copies its OTEL_* settings into the agent pods. Their names
// only: OTEL_TRACING_ENABLED is set either way, and its value is never read.
var TraceEndpointVariables = []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"}

var platformRef = v1alpha1.ObjectReference{Group: v1alpha1.GroupVersion.Group, Kind: "TakeCarePlatform", Name: "main"}

// podRef names a pod in an evidence.
func podRef(namespace, name string) v1alpha1.ObjectReference {
	return v1alpha1.ObjectReference{Kind: "Pod", Namespace: namespace, Name: name}
}

// workloadChecks runs SUP-01 on the agents' and the MCP servers' pods, and
// TRC-01 on the agents.
func workloadChecks(inv *Inventory) []v1alpha1.PisteurFinding {
	var out []v1alpha1.PisteurFinding
	for i := range inv.Agents {
		a := &inv.Agents[i]
		out = appendIf(out, v1alpha1.CheckSUP01, a.Ref, tagOnly(a.Pods))
		out = appendIf(out, v1alpha1.CheckTRC01, a.Ref, noTraces(inv, a))
	}
	for i := range inv.MCPServers {
		s := &inv.MCPServers[i]
		out = appendIf(out, v1alpha1.CheckSUP01, s.Ref, tagOnly(s.Pods))
	}
	return out
}

// tagOnly is SUP-01: a container or init container naming an image without
// a digest.
func tagOnly(pods []Pod) []v1alpha1.FindingEvidence {
	var ev []v1alpha1.FindingEvidence
	seen := map[string]bool{}
	for _, p := range pods {
		for _, img := range p.Images {
			field := img.Container + ".image"
			if strings.Contains(img.Image, "@sha256:") || seen[field] {
				continue
			}
			seen[field] = true
			ev = append(ev, v1alpha1.FindingEvidence{Ref: podRef(p.Namespace, p.Name), Field: field, Reason: v1alpha1.ReasonTagOnly})
		}
	}
	return ev
}

// noTraces is TRC-01: the platform exports no traces, or the agent's pod
// is given no traces' endpoint by its engine. An agent with no pod running
// has nothing to read.
func noTraces(inv *Inventory, a *Agent) []v1alpha1.FindingEvidence {
	if inv.Platform == nil || inv.Platform.OTLPEndpoint == "" {
		return evidence(platformRef, "spec.observability.otlp", v1alpha1.ReasonNoTraceExport)
	}
	for _, p := range a.Pods {
		if !slices.ContainsFunc(p.Env, func(e EnvName) bool {
			return e.Container == injectedContainer && slices.Contains(TraceEndpointVariables, e.Name)
		}) {
			return []v1alpha1.FindingEvidence{{
				Ref: podRef(a.Ref.Namespace, p.Name), Field: injectedContainer + ".env", Reason: v1alpha1.ReasonEngineTracingOff,
			}}
		}
	}
	return nil
}
