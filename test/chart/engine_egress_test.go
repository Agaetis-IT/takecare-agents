// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	engineAgentsEgress = "takecare-engine-agents-egress"
	// agentLabel is the app label kagent 0.10.6 sets on every agent pod.
	agentLabel = "kagent"
	// agentSelectorKey is the label key kagent puts agentLabel under.
	agentSelectorKey = "app"
	profileDemo      = "demo"
)

// egressPeer is one egress rule, flattened for comparison: the peer's
// namespace (empty: the policy's own), its pod labels and its ports.
type egressPeer struct {
	Namespace string
	Pods      map[string]string
	Ports     []string
}

func engineEgressPeers(t *testing.T, objs []*unstructured.Unstructured) []egressPeer {
	t.Helper()
	o := named(objs, "NetworkPolicy", engineAgentsEgress)
	if o == nil {
		t.Fatalf("NetworkPolicy %s missing", engineAgentsEgress)
	}
	var np networkingv1.NetworkPolicy
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &np); err != nil {
		t.Fatal(err)
	}
	if np.Namespace != engineNamespace {
		t.Errorf("%s in namespace %q, want %q", np.Name, np.Namespace, engineNamespace)
	}
	// kagent 0.10.6 labels every agent pod app=kagent and nothing else of
	// its chart (translator/agent/manifest_builder.go): the controller
	// and the database keep their own egress.
	if diff := cmp.Diff(map[string]string{agentSelectorKey: agentLabel}, np.Spec.PodSelector.MatchLabels); diff != "" || len(np.Spec.PodSelector.MatchExpressions) != 0 {
		t.Errorf("%s selects (-want +got):\n%s", np.Name, diff)
	}
	if len(np.Spec.PolicyTypes) != 1 || np.Spec.PolicyTypes[0] != networkingv1.PolicyTypeEgress {
		t.Errorf("%s policyTypes %v, want [Egress]", np.Name, np.Spec.PolicyTypes)
	}
	peers := make([]egressPeer, 0, len(np.Spec.Egress))
	for i, r := range np.Spec.Egress {
		if len(r.To) != 1 {
			t.Fatalf("egress rule %d has %d peers, want 1: a rule with none admits every destination", i, len(r.To))
		}
		to := r.To[0]
		if to.IPBlock != nil {
			t.Errorf("egress rule %d reaches an address range %v", i, to.IPBlock)
		}
		if to.PodSelector == nil || len(to.PodSelector.MatchLabels) == 0 {
			t.Errorf("egress rule %d selects every pod of its namespace", i)
		}
		if len(r.Ports) == 0 {
			t.Errorf("egress rule %d admits every port", i)
		}
		p := egressPeer{}
		if to.NamespaceSelector != nil {
			p.Namespace = to.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"]
			if p.Namespace == "" {
				t.Errorf("egress rule %d selects namespaces by %v, not by name", i, to.NamespaceSelector)
			}
		}
		if to.PodSelector != nil {
			p.Pods = to.PodSelector.MatchLabels
		}
		for _, port := range r.Ports {
			p.Ports = append(p.Ports, string(*port.Protocol)+"/"+port.Port.String())
		}
		peers = append(peers, p)
	}
	return peers
}

var (
	dnsPeer     = egressPeer{"kube-system", map[string]string{"k8s-app": "kube-dns"}, []string{"UDP/53", "TCP/53"}}
	gatewayPeer = egressPeer{releaseNamespace, map[string]string{"gateway.networking.k8s.io/gateway-name": "agentgateway-proxy"}, []string{"TCP/80"}}
	kagentPeer  = egressPeer{"", map[string]string{"app.kubernetes.io/name": agentLabel, "app.kubernetes.io/component": "controller"}, []string{"TCP/8083"}}
)

// The engine's agent pods reach DNS, the gateway and the kagent controller
// only, plus the collector where one is set (ADR 0004, ADR 0008): no rule
// leads outside the cluster, so an agent cannot bypass the gateway. The
// demo sends the agents' spans to its collector; the prod profile names
// none until the installer does.
func TestEngineAgentsEgress(t *testing.T) {
	collector := egressPeer{releaseNamespace, map[string]string{"app.kubernetes.io/name": "opentelemetry-collector"}, []string{"TCP/4317"}}
	prod := append(profileArgs(profileProd), prodSets...)
	tests := []struct {
		name string
		args []string
		want []egressPeer
	}{
		{profileProd, prod, []egressPeer{dnsPeer, gatewayPeer, kagentPeer}},
		{profileDemo, profileArgs(profileDemo), []egressPeer{dnsPeer, gatewayPeer, kagentPeer, collector}},
		{"prod with a collector", append(append([]string{}, prod...),
			flagSet, "kagent.otel.tracing.exporter.otlp.endpoint=http://otel.observability.svc:4317",
			flagSet, "networkPolicies.engineAgentsEgress.otlp.namespace=observability",
			flagSet, "networkPolicies.engineAgentsEgress.otlp.podSelector.app=otel",
			flagSet, "networkPolicies.engineAgentsEgress.otlp.port=4317"),
			[]egressPeer{dnsPeer, gatewayPeer, kagentPeer, {"observability", map[string]string{"app": "otel"}, []string{"TCP/4317"}}}},
		{"another gateway port", append(append([]string{}, prod...), flagSet, "gateway.port=8080"),
			[]egressPeer{dnsPeer, {releaseNamespace, gatewayPeer.Pods, []string{"TCP/8080"}}, kagentPeer}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, engineEgressPeers(t, render(t, releaseName, tt.args...))); diff != "" {
				t.Errorf("egress (-want +got):\n%s", diff)
			}
		})
	}
}

// The policy follows its toggles: off with its own switch, with the
// NetworkPolicies, or without the chart's kagent.
func TestEngineAgentsEgressToggles(t *testing.T) {
	for _, set := range []string{"networkPolicies.engineAgentsEgress.enabled=false", "networkPolicies.enabled=false", "kagent.enabled=false"} {
		t.Run(set, func(t *testing.T) {
			if named(render(t, releaseName, append(profileArgs(profileDemo), flagSet, set)...), "NetworkPolicy", engineAgentsEgress) != nil {
				t.Errorf("%s still renders %s", set, engineAgentsEgress)
			}
		})
	}
}

// With the engine's spans on and no collector named, the chart refuses to
// render rather than drop the agents' spans silently, and says what to set.
func TestEngineAgentsEgressNeedsTheCollector(t *testing.T) {
	args := append(append(profileArgs(profileProd), prodSets...), flagSet, "kagent.otel.tracing.exporter.otlp.endpoint=http://otel.observability.svc:4317")
	out, err := helmTemplate(t, releaseName, releaseNamespace, args...).CombinedOutput()
	if err == nil {
		t.Fatal("the chart rendered the engine's spans with no collector in the agents' egress")
	}
	if !strings.Contains(string(out), "networkPolicies.engineAgentsEgress.otlp is REQUIRED") {
		t.Errorf("the failure does not say what to set:\n%s", out)
	}
	// Turning the policy off is the other way out.
	render(t, releaseName, append(args, flagSet, "networkPolicies.engineAgentsEgress.enabled=false")...)
}

// A half-named collector refuses to render rather than widen the rule:
// with no podSelector the agents would reach every pod of the collector's
// namespace, with no port every TCP port of the selected pods. The check
// holds whether tracing is on or not, since the rule renders from otlp.
func TestEngineAgentsEgressNeedsAWholeCollector(t *testing.T) {
	const (
		otlpNamespace = "networkPolicies.engineAgentsEgress.otlp.namespace=observability"
		otlpPods      = "networkPolicies.engineAgentsEgress.otlp.podSelector.app=otel"
		otlpPort      = "networkPolicies.engineAgentsEgress.otlp.port=4317"
		noPods        = "otlp.podSelector is REQUIRED"
		noPort        = "otlp.port is REQUIRED"
	)
	prod := append(profileArgs(profileProd), prodSets...)
	tests := []struct {
		name, missing string
		sets          []string
	}{
		{"namespace alone", noPods, []string{otlpNamespace}},
		{"no podSelector", noPods, []string{otlpNamespace, otlpPort}},
		{"port alone", noPods, []string{otlpPort}},
		{"no port", noPort, []string{otlpNamespace, otlpPods}},
	}
	for _, tt := range tests {
		for _, tracing := range []bool{false, true} {
			args := append([]string{}, prod...)
			if tracing {
				args = append(args, flagSet, "kagent.otel.tracing.exporter.otlp.endpoint=http://otel.observability.svc:4317")
			}
			for _, s := range tt.sets {
				args = append(args, flagSet, s)
			}
			name := tt.name
			if tracing {
				name += ", tracing on"
			}
			t.Run(name, func(t *testing.T) {
				out, err := helmTemplate(t, releaseName, releaseNamespace, args...).CombinedOutput()
				if err == nil {
					t.Fatal("the chart rendered a collector rule with a key missing")
				}
				if !strings.Contains(string(out), "networkPolicies.engineAgentsEgress."+tt.missing) {
					t.Errorf("the failure does not name the missing key %q:\n%s", tt.missing, out)
				}
			})
		}
	}
}
