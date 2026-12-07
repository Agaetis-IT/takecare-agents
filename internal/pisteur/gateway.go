// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Labels GW-01 recognizes the admitted destinations by: the ones the chart's
// policies name (lot NP), kagent 0.10.6's controller and agentgateway's
// proxy pods.
const (
	labelNamespaceName = "kubernetes.io/metadata.name"
	labelGatewayName   = "gateway.networking.k8s.io/gateway-name"
	dnsNamespace       = "kube-system"
	// kagentControllerPort is the controller's port the agents call back
	// (KAGENT_URL: sessions, tasks, A2A).
	kagentControllerPort = 8083
)

var (
	dnsPods        = map[string]string{"k8s-app": "kube-dns"}
	controllerPods = map[string]string{"app.kubernetes.io/name": "kagent", "app.kubernetes.io/component": "controller"}
)

// destination is a place an agent's egress may reach: pods of a namespace
// carrying labels (any pod when anyPod), on ports.
type destination struct {
	namespace string
	labels    map[string]string
	anyPod    bool
	ports     []port
}

type port struct {
	protocol corev1.Protocol
	number   int32
}

// gatewayChecks runs GW-01 on every agent and GW-02 once.
func gatewayChecks(inv *Inventory) []v1alpha1.PisteurFinding {
	var out []v1alpha1.PisteurFinding
	dests := destinations(inv)
	for i := range inv.Agents {
		out = appendIf(out, v1alpha1.CheckGW01, inv.Agents[i].Ref, bypass(inv, &inv.Agents[i], dests))
	}
	return appendIf(out, v1alpha1.CheckGW02, rangerRef, noMasking(inv))
}

// bypass is GW-01: an agent's pod that no egress NetworkPolicy selects,
// or a selecting policy that admits a destination other than the
// gateway's pods, DNS, the engine's controller and the platform's
// collector. NetworkPolicies add up: one admitting more is enough.
func bypass(inv *Inventory, a *Agent, dests []destination) []v1alpha1.FindingEvidence {
	var ev []v1alpha1.FindingEvidence
	seen := map[string]bool{}
	add := func(e v1alpha1.FindingEvidence) {
		if k := e.Ref.Kind + "/" + e.Ref.Name + "/" + e.Field; !seen[k] {
			seen[k] = true
			ev = append(ev, e)
		}
	}
	for _, p := range a.Pods {
		selecting := 0
		for i := range inv.NetworkPolicies {
			np := &inv.NetworkPolicies[i]
			if np.Namespace != a.Ref.Namespace || !governsEgress(np) || !selects(&np.Spec.PodSelector, p.Labels) {
				continue
			}
			selecting++
			ref := v1alpha1.ObjectReference{Group: "networking.k8s.io", Kind: "NetworkPolicy", Namespace: np.Namespace, Name: np.Name}
			for i, rule := range np.Spec.Egress {
				if len(rule.To) == 0 {
					add(v1alpha1.FindingEvidence{Ref: ref, Field: fmt.Sprintf("spec.egress[%d]", i), Reason: v1alpha1.ReasonEgressToOther})
					continue
				}
				for j, peer := range rule.To {
					if !admitted(peer, rule.Ports, np.Namespace, dests) {
						add(v1alpha1.FindingEvidence{Ref: ref, Field: fmt.Sprintf("spec.egress[%d].to[%d]", i, j), Reason: v1alpha1.ReasonEgressToOther})
					}
				}
			}
		}
		if selecting == 0 {
			add(v1alpha1.FindingEvidence{Ref: podRef(a.Ref.Namespace, p.Name), Field: "metadata.labels", Reason: v1alpha1.ReasonNoEgressPolicy})
		}
	}
	return ev
}

// governsEgress says whether a policy restricts egress: Egress among its
// policyTypes, or, with none written, egress rules (the API's default).
func governsEgress(np *networkingv1.NetworkPolicy) bool {
	if len(np.Spec.PolicyTypes) == 0 {
		return len(np.Spec.Egress) > 0
	}
	return slices.Contains(np.Spec.PolicyTypes, networkingv1.PolicyTypeEgress)
}

func selects(sel *metav1.LabelSelector, set map[string]string) bool {
	s, err := metav1.LabelSelectorAsSelector(sel)
	return err == nil && s.Matches(labels.Set(set))
}

// admitted says whether one peer of an egress rule, on the rule's ports,
// reaches only one admitted destination. A peer whose namespace cannot be
// told from its selector by name, an IP block, or ports left open are
// destinations other than those.
func admitted(peer networkingv1.NetworkPolicyPeer, ports []networkingv1.NetworkPolicyPort, policyNS string, dests []destination) bool {
	if peer.IPBlock != nil {
		return false
	}
	ns, ok := policyNS, true
	if peer.NamespaceSelector != nil {
		ns, ok = namespaceByName(peer.NamespaceSelector)
	}
	if !ok {
		return false
	}
	for _, d := range dests {
		if d.namespace == ns && (d.anyPod || narrows(peer.PodSelector, d.labels)) && within(ports, d.ports) {
			return true
		}
	}
	return false
}

// namespaceByName is the one namespace a selector names by its
// kubernetes.io/metadata.name label, and nothing else.
func namespaceByName(sel *metav1.LabelSelector) (string, bool) {
	switch {
	case len(sel.MatchLabels) == 1 && len(sel.MatchExpressions) == 0:
		v, ok := sel.MatchLabels[labelNamespaceName]
		return v, ok
	case len(sel.MatchLabels) == 0 && len(sel.MatchExpressions) == 1:
		e := sel.MatchExpressions[0]
		if e.Key == labelNamespaceName && e.Operator == metav1.LabelSelectorOpIn && len(e.Values) == 1 {
			return e.Values[0], true
		}
	}
	return "", false
}

// narrows says whether a pod selector requires every label of want: it
// then selects no pod beyond those.
func narrows(sel *metav1.LabelSelector, want map[string]string) bool {
	if sel == nil {
		return false
	}
	for k, v := range want {
		if sel.MatchLabels[k] != v {
			return false
		}
	}
	return true
}

// within says whether a rule's ports are all among a destination's: no
// port written, a range or a named port opens more than those.
func within(rule []networkingv1.NetworkPolicyPort, allowed []port) bool {
	if len(rule) == 0 {
		return false
	}
	for _, p := range rule {
		if p.Port == nil || p.Port.Type != 0 || (p.EndPort != nil && *p.EndPort != p.Port.IntVal) {
			return false
		}
		proto := corev1.ProtocolTCP
		if p.Protocol != nil {
			proto = *p.Protocol
		}
		found := false
		for _, a := range allowed {
			found = found || (a.protocol == proto && a.number == p.Port.IntVal)
		}
		if !found {
			return false
		}
	}
	return true
}

// destinations are the places GW-01 admits (spec 17 §5.4): DNS, the
// gateway's proxy pods on its port, the engine's controller, and the
// platform's collector when it exports traces to a Service.
func destinations(inv *Inventory) []destination {
	out := []destination{
		{namespace: dnsNamespace, labels: dnsPods, ports: []port{{corev1.ProtocolUDP, 53}, {corev1.ProtocolTCP, 53}}},
		{namespace: inv.EngineNamespace, labels: controllerPods, ports: []port{{corev1.ProtocolTCP, kagentControllerPort}}},
	}
	if p := inv.Platform; p != nil && p.Gateway != "" {
		if svc, ns, n, ok := service(p.GatewayURL); ok && ns == inv.OperatorNamespace {
			out = append(out, destination{namespace: ns, labels: map[string]string{labelGatewayName: p.Gateway}, ports: servicePorts(inv, svc, ns, n)})
		}
	}
	if p := inv.Platform; p != nil && p.OTLPEndpoint != "" {
		if svc, ns, n, ok := service(p.OTLPEndpoint); ok {
			out = append(out, destination{namespace: ns, anyPod: true, ports: servicePorts(inv, svc, ns, n)})
		}
	}
	return out
}

// servicePorts are a Service's port and, when the Service is in the
// operator's namespace (read already), the target port it maps it to.
func servicePorts(inv *Inventory, svc, ns string, n int32) []port {
	out := []port{{corev1.ProtocolTCP, n}}
	if t, ok := inv.ServicePorts[svc][n]; ok && ns == inv.OperatorNamespace && t != n {
		out = append(out, port{corev1.ProtocolTCP, t})
	}
	return out
}

// service reads a URL whose host is a Service name,
// <service>.<namespace>.svc[.<cluster domain>], and its port (the
// scheme's when none). A host that is not a Service name gives nothing.
// Host names are case-insensitive: the host is read in lower case.
func service(raw string) (name, namespace string, n int32, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "", "", 0, false
	}
	parts := strings.Split(strings.ToLower(u.Hostname()), ".")
	if len(parts) < 3 || parts[2] != "svc" {
		return "", "", 0, false
	}
	switch p := u.Port(); {
	case p != "":
		v, err := strconv.ParseInt(p, 10, 32)
		if err != nil {
			return "", "", 0, false
		}
		n = int32(v)
	case u.Scheme == "https":
		n = 443
	default:
		n = 80
	}
	return parts[0], parts[1], n, true
}

// noMasking is GW-02: no PII-masking Marker is enforced.
func noMasking(inv *Inventory) []v1alpha1.FindingEvidence {
	rg := inv.Ranger
	switch {
	case rg == nil:
		return evidence(rangerRef, "", v1alpha1.ReasonRangerAbsent)
	case len(rg.Spec.Masking.Builtins) == 0 && len(rg.Spec.Masking.Patterns) == 0:
		return evidence(rangerRef, "spec.masking", v1alpha1.ReasonNoMasking)
	case rg.Spec.Suspend || rg.Spec.Level == "" || rg.Spec.Level == v1alpha1.LevelApprentice:
		return evidence(rangerRef, "spec.level", v1alpha1.ReasonMaskingAudit)
	}
	return nil
}
