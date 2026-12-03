// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	ropeName   = "takecare-rope"
	ropeHost   = "rope.example.com"
	ropeSecret = "rope-tls"
)

// ropeArgs turns the Rope on, with its REQUIRED values, over a profile.
func ropeArgs(profile string, extra ...string) []string {
	args := profileArgs(profile)
	if profile == profileProd {
		args = append(args, prodSets...)
	}
	args = append(args, flagSet, "rope.enabled=true", flagSet, "rope.host="+ropeHost, flagSet, "rope.tls.secretName="+ropeSecret)
	return append(args, extra...)
}

func named(objs []*unstructured.Unstructured, kind, name string) *unstructured.Unstructured {
	for _, o := range ofKind(objs, kind) {
		if o.GetName() == name {
			return o
		}
	}
	return nil
}

func operatorArgs(t *testing.T, objs []*unstructured.Unstructured) []string {
	t.Helper()
	d := named(objs, "Deployment", "takecare-operator")
	if d == nil {
		t.Fatal("no operator Deployment")
	}
	containers, _, _ := unstructured.NestedSlice(d.Object, "spec", "template", "spec", "containers")
	args, _, _ := unstructured.NestedStringSlice(containers[0].(map[string]any), "args")
	return args
}

// Off by default: nothing of the Rope is rendered, in either profile, and
// the operator is not told of a Rope Gateway (ADR 0027: nothing exposed
// when it is off).
func TestRopeOffRendersNothing(t *testing.T) {
	for _, p := range profiles {
		t.Run(p, func(t *testing.T) {
			args := profileArgs(p)
			if p == profileProd {
				args = append(args, prodSets...)
			}
			objs := render(t, releaseName, args...)
			for _, o := range objs {
				if strings.Contains(o.GetName(), "rope") || o.GetLabels()["app.kubernetes.io/component"] == "rope" {
					t.Errorf("rope off renders %s %s", o.GetKind(), o.GetName())
				}
			}
			if len(ofKind(objs, "AgentgatewayParameters")) != 0 {
				t.Error("rope off renders AgentgatewayParameters")
			}
			for _, a := range operatorArgs(t, objs) {
				if strings.HasPrefix(a, "--rope-gateway") {
					t.Errorf("rope off passes %s", a)
				}
			}
		})
	}
}

// On: one Gateway of its own with one HTTPS listener on 443 for the host
// only, TLS terminated with the named Secret, routes from the release
// namespace only; its Service shaped through its own parameters; the
// operator told its name; the internal Gateway unchanged (ADR 0027 §1-§4).
func TestRopeGateway(t *testing.T) {
	for _, p := range profiles {
		t.Run(p, func(t *testing.T) {
			objs := render(t, releaseName, ropeArgs(p)...)
			if n := len(ofKind(objs, "Gateway")); n != 2 {
				t.Fatalf("%d Gateways, want the internal one and the Rope's", n)
			}
			gw := named(objs, "Gateway", ropeName)
			if gw == nil {
				t.Fatal("no Rope Gateway")
			}
			listeners, _, _ := unstructured.NestedSlice(gw.Object, "spec", "listeners")
			if len(listeners) != 1 {
				t.Fatalf("%d listeners, want one", len(listeners))
			}
			l := listeners[0].(map[string]any)
			if l["protocol"] != "HTTPS" || l["port"] != int64(443) || l["hostname"] != ropeHost {
				t.Errorf("listener %v", l)
			}
			if mode, _, _ := unstructured.NestedString(l, "tls", "mode"); mode != "Terminate" {
				t.Errorf("TLS mode %q", mode)
			}
			refs, _, _ := unstructured.NestedSlice(l, "tls", "certificateRefs")
			if len(refs) != 1 || refs[0].(map[string]any)["name"] != ropeSecret || refs[0].(map[string]any)["kind"] != "Secret" {
				t.Errorf("certificateRefs %v", refs)
			}
			if from, _, _ := unstructured.NestedString(l, "allowedRoutes", "namespaces", "from"); from != "Same" {
				t.Errorf("routes attach from %q", from)
			}
			kinds, _, _ := unstructured.NestedSlice(l, "allowedRoutes", "kinds")
			if len(kinds) != 1 || kinds[0].(map[string]any)["kind"] != "HTTPRoute" {
				t.Errorf("route kinds %v", kinds)
			}
			ref, _, _ := unstructured.NestedStringMap(gw.Object, "spec", "infrastructure", "parametersRef")
			params := named(objs, "AgentgatewayParameters", ref["name"])
			if ref["kind"] != "AgentgatewayParameters" || ref["group"] != "agentgateway.dev" || params == nil {
				t.Fatalf("parametersRef %v does not name the rendered parameters", ref)
			}
			if typ, _, _ := unstructured.NestedString(params.Object, "spec", "service", "spec", "type"); typ != "LoadBalancer" {
				t.Errorf("Service type %q, want LoadBalancer by default", typ)
			}
			if !slices.Contains(operatorArgs(t, objs), "--rope-gateway="+ropeName) {
				t.Errorf("the operator is not told of the Rope Gateway: %v", operatorArgs(t, objs))
			}
			internal := named(objs, "Gateway", "agentgateway-proxy")
			if internal == nil {
				t.Fatal("no internal Gateway")
			}
			if _, ok, _ := unstructured.NestedMap(internal.Object, "spec", "infrastructure"); ok {
				t.Error("the internal Gateway gained parameters")
			}
		})
	}
}

// ClusterIP behind the customer's ingress, with the load balancer's
// annotations on the Service.
func TestRopeServiceClusterIP(t *testing.T) {
	objs := render(t, releaseName, ropeArgs("demo", flagSet, "rope.service.type=ClusterIP", flagSet, "rope.service.annotations.example\\.com/lb=internal")...)
	params := named(objs, "AgentgatewayParameters", ropeName)
	if typ, _, _ := unstructured.NestedString(params.Object, "spec", "service", "spec", "type"); typ != "ClusterIP" {
		t.Errorf("Service type %q", typ)
	}
	if a, _, _ := unstructured.NestedStringMap(params.Object, "spec", "service", "metadata", "annotations"); a["example.com/lb"] != "internal" {
		t.Errorf("annotations %v", a)
	}
}

// The Rope proxy's NetworkPolicies: anyone on 443 and the scrapers on the
// metrics port, nothing else in; out, DNS, the control plane, the
// operator's Rope port and the JWKS egress only: no rule reaches kagent,
// the internal Gateway or another namespace's pods.
func TestRopeNetworkPolicies(t *testing.T) {
	objs := render(t, releaseName, ropeArgs("demo")...)
	in := named(objs, "NetworkPolicy", "takecare-rope-ingress")
	out := named(objs, "NetworkPolicy", "takecare-rope-egress")
	if in == nil || out == nil {
		t.Fatal("the Rope's NetworkPolicies are missing")
	}
	for _, np := range []*unstructured.Unstructured{in, out} {
		if sel, _, _ := unstructured.NestedStringMap(np.Object, "spec", "podSelector", "matchLabels"); len(sel) != 1 || sel["gateway.networking.k8s.io/gateway-name"] != ropeName {
			t.Errorf("%s selects %v", np.GetName(), sel)
		}
	}
	rules, _, _ := unstructured.NestedSlice(in.Object, "spec", "ingress")
	var ports []int64
	for _, r := range rules {
		ps, _ := r.(map[string]any)["ports"].([]any)
		for _, p := range ps {
			ports = append(ports, p.(map[string]any)["port"].(int64))
		}
	}
	slices.Sort(ports)
	if !slices.Equal(ports, []int64{443, 15020}) {
		t.Errorf("ingress ports %v, want 443 and the metrics port", ports)
	}
	egress, _, _ := unstructured.NestedSlice(out.Object, "spec", "egress")
	if len(egress) != 4 {
		t.Fatalf("%d egress rules, want DNS, control plane, operator, JWKS", len(egress))
	}
	for _, r := range egress {
		for _, to := range r.(map[string]any)["to"].([]any) {
			peer := to.(map[string]any)
			if ns, ok := peer["namespaceSelector"].(map[string]any); ok {
				if l, _, _ := unstructured.NestedStringMap(ns, "matchLabels"); l["kubernetes.io/metadata.name"] != "kube-system" {
					t.Errorf("egress reaches namespace %v", l)
				}
			}
			if ip, ok := peer["ipBlock"].(map[string]any); ok {
				if except, _ := ip["except"].([]any); ip["cidr"] == "0.0.0.0/0" && len(except) == 0 {
					t.Error("JWKS egress to every address, the cluster's included")
				}
			}
		}
	}
	// The control plane is agentgateway's controller only, by the
	// subchart's selector labels, never every pod of the namespace.
	cp := egress[1].(map[string]any)["to"].([]any)
	if len(cp) != 1 {
		t.Fatalf("control-plane egress %v", cp)
	}
	if l, _, _ := unstructured.NestedStringMap(cp[0].(map[string]any), "podSelector", "matchLabels"); len(l) != 2 ||
		l["agentgateway"] != "agentgateway" || l["app.kubernetes.io/instance"] != releaseName {
		t.Errorf("control-plane egress selects %v", l)
	}
	if p := egress[1].(map[string]any)["ports"].([]any)[0].(map[string]any)["port"]; p != int64(9978) {
		t.Errorf("control-plane port %v", p)
	}
	operator := egress[2].(map[string]any)
	if p := operator["ports"].([]any)[0].(map[string]any)["port"]; p != int64(8444) {
		t.Errorf("operator port %v", p)
	}
	// A private identity provider: its CIDR only.
	objs = render(t, releaseName, ropeArgs("demo", flagSet, "rope.jwksEgress.cidrs={10.20.0.0/16}")...)
	egress, _, _ = unstructured.NestedSlice(named(objs, "NetworkPolicy", "takecare-rope-egress").Object, "spec", "egress")
	jwks := egress[3].(map[string]any)["to"].([]any)
	if len(jwks) != 1 || jwks[0].(map[string]any)["ipBlock"].(map[string]any)["cidr"] != "10.20.0.0/16" {
		t.Errorf("JWKS egress %v", jwks)
	}
	// Without NetworkPolicies, none.
	objs = render(t, releaseName, ropeArgs("demo", flagSet, "networkPolicies.enabled=false")...)
	if named(objs, "NetworkPolicy", "takecare-rope-egress") != nil {
		t.Error("networkPolicies.enabled=false still renders the Rope's")
	}
}

// The values the Rope needs are checked, and the failure names them.
func TestRopeRefusesIncompleteValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no host", append(profileArgs("demo"), flagSet, "rope.enabled=true", flagSet, "rope.tls.secretName=x"), "rope.host is REQUIRED"},
		{"a wildcard host", ropeArgs("demo", flagSet, "rope.host=*.example.com"), "not a wildcard"},
		{"no TLS Secret", append(profileArgs("demo"), flagSet, "rope.enabled=true", flagSet, "rope.host=h.example.com"), "rope.tls.secretName is REQUIRED"},
		{"another Service type", ropeArgs("demo", flagSet, "rope.service.type=NodePort"), "rope.service.type must be"},
		{"the internal Gateway's name", ropeArgs("demo", flagSet, "rope.name=agentgateway-proxy"), "rope.name must differ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := helmTemplate(t, releaseName, releaseNamespace, tc.args...).CombinedOutput()
			if err == nil {
				t.Fatal("rendered")
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("the failure does not say %q:\n%s", tc.want, out)
			}
		})
	}
}
