// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os/exec"
	"path/filepath"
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
			// The callers' tokens are the customer's: the gateway's log and
			// spans name the subject, never the email, a group or the session a
			// caller names in a header (spec 16 §11).
			attrs, _, _ := unstructured.NestedStringMap(params.Object, "spec", "rawConfig", "config", "standardAttributes")
			const none = "null" // the CEL literal
			if !maps.Equal(attrs, map[string]string{"user": "jwt.sub", "group": none, "session": none}) {
				t.Errorf("standardAttributes %v, want the subject, no group and no session", attrs)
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
// metrics port, nothing else in; out, DNS, the control plane and the
// operator's Rope port only: no rule reaches kagent, the internal Gateway,
// another namespace's pods or an address outside the cluster.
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
	if len(egress) != 3 {
		t.Fatalf("%d egress rules, want DNS, control plane, operator", len(egress))
	}
	// Nothing outside the cluster: agentgateway's controller fetches the
	// issuers' keys, never the proxy (v1.8.1, controller/pkg/agentgateway/jwks).
	for _, r := range egress {
		for _, to := range r.(map[string]any)["to"].([]any) {
			peer := to.(map[string]any)
			if ns, ok := peer["namespaceSelector"].(map[string]any); ok {
				if l, _, _ := unstructured.NestedStringMap(ns, "matchLabels"); l["kubernetes.io/metadata.name"] != "kube-system" {
					t.Errorf("egress reaches namespace %v", l)
				}
			}
			if ip, ok := peer["ipBlock"]; ok {
				t.Errorf("egress to an address range %v", ip)
			}
		}
	}
	if dns := egress[0].(map[string]any); !slices.Equal(rulePorts(dns), []int64{53, 53}) {
		t.Errorf("DNS ports %v", rulePorts(dns))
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
	if p := rulePorts(egress[1].(map[string]any)); !slices.Equal(p, []int64{9978}) {
		t.Errorf("control-plane ports %v", p)
	}
	operator := egress[2].(map[string]any)
	if p := rulePorts(operator); !slices.Equal(p, []int64{8444}) {
		t.Errorf("operator ports %v", p)
	}
	// The control plane's port is the subchart's own, not a copy: it
	// follows the subchart's value, as the controller's container port does.
	objs = render(t, releaseName, ropeArgs("demo", flagSet, "agentgateway.controller.service.ports.agwGrpc=9979")...)
	egress, _, _ = unstructured.NestedSlice(named(objs, "NetworkPolicy", "takecare-rope-egress").Object, "spec", "egress")
	if p := rulePorts(egress[1].(map[string]any)); !slices.Equal(p, []int64{9979}) {
		t.Errorf("control-plane ports %v with the subchart's port at 9979", p)
	}
}

// ropeEgressCheck runs hack/rope-egress-policy.sh, the assertion the chart
// smoke makes before its outside probe of the Rope's proxy, on a list of
// NetworkPolicies. It returns the script's exit code and what it wrote.
func ropeEgressCheck(t *testing.T, stdin []byte) (int, string) {
	t.Helper()
	cmd := exec.Command(filepath.Join(repoRoot, "hack", "rope-egress-policy.sh"), //nolint:gosec // the repository's own script and fixed arguments
		"takecare-rope-egress", "gateway.networking.k8s.io/gateway-name="+ropeName)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, string(out)
	case errors.As(err, &exit):
		return exit.ExitCode(), string(out)
	}
	t.Fatalf("run hack/rope-egress-policy.sh: %v", err)
	return 0, ""
}

// The smoke's assertion on the Rope proxy's egress bites: it passes on the
// release namespace's NetworkPolicies as the chart renders them, and fails
// when takecare-rope-egress is missing, is loosened, or is not the only
// policy closing the egress of a pod with the proxy's label. The last case
// is the smoke's own smoke-rope-stub, which once selected the probe and let
// the outside probe pass without the chart's policy. A list the script
// cannot read is an error, never a pass.
func TestRopeEgressSmokeAssertionBites(t *testing.T) {
	var rendered []*unstructured.Unstructured
	for _, o := range ofKind(render(t, releaseName, ropeArgs("demo")...), "NetworkPolicy") {
		if o.GetNamespace() == releaseNamespace {
			rendered = append(rendered, o)
		}
	}
	if named(rendered, "NetworkPolicy", "takecare-rope-egress") == nil || len(rendered) < 2 {
		t.Fatalf("%d NetworkPolicies rendered in %s, takecare-rope-egress and others wanted", len(rendered), releaseNamespace)
	}
	decode := func(doc string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(doc), &m); err != nil {
			t.Fatalf("decode %s: %v", doc, err)
		}
		return m
	}
	// edit changes the chart's policy in the list: left out, some fields of
	// its spec replaced (a JSON object), or one egress rule added (JSON).
	type edit struct {
		drop bool
		set  string
		rule string
	}
	// list is the namespace's policies as kubectl prints them, the chart's
	// own edited, with other policies beside them.
	list := func(e edit, extra ...map[string]any) []byte {
		items := make([]any, 0, len(rendered)+len(extra))
		for _, o := range rendered {
			c := o.DeepCopy()
			if c.GetName() != "takecare-rope-egress" {
				items = append(items, c.Object)
				continue
			}
			if e.drop {
				continue
			}
			spec, _, _ := unstructured.NestedMap(c.Object, "spec")
			if e.set != "" {
				maps.Copy(spec, decode(e.set))
			}
			if e.rule != "" {
				rules, _, _ := unstructured.NestedSlice(spec, "egress")
				spec["egress"] = append(rules, decode(e.rule))
			}
			c.Object["spec"] = spec
			items = append(items, c.Object)
		}
		for _, x := range extra {
			items = append(items, x)
		}
		b, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// policy is a NetworkPolicy of the release namespace, its spec as JSON.
	policy := func(name, spec string) map[string]any {
		o := &unstructured.Unstructured{Object: map[string]any{}}
		o.SetAPIVersion("networking.k8s.io/v1")
		o.SetKind("NetworkPolicy")
		o.SetName(name)
		o.SetNamespace(releaseNamespace)
		o.Object["spec"] = decode(spec)
		return o.Object
	}
	const (
		proxyOnly  = `{"matchLabels":{"gateway.networking.k8s.io/gateway-name":"` + ropeName + `"}}`
		unreadable = "could not be read"
	)
	// The smoke's stub as it was: the probe's own selector.
	stub := policy("smoke-rope-stub", `{"podSelector":`+proxyOnly+`,"policyTypes":["Egress"],"egress":[
		{"to":[{"podSelector":{"matchLabels":{"app":"smoke-rope-stub"}}}],"ports":[{"protocol":"TCP","port":8080}]}]}`)
	for _, tc := range []struct {
		name  string
		stdin []byte
		exit  int
		want  string
	}{
		{"as rendered", list(edit{}), 0, ""},
		{"beside an egress policy on other pods",
			list(edit{}, policy("other", `{"podSelector":{"matchLabels":{"app":"other"}},"policyTypes":["Egress"]}`)), 0, ""},
		{"beside an ingress policy on every pod",
			list(edit{}, policy("deny-in", `{"podSelector":{},"policyTypes":["Ingress"]}`)), 0, ""},
		{"beside the smoke's stub as it is now, selecting the proxy by its name too",
			list(edit{}, policy("smoke-rope-stub", `{"policyTypes":["Egress"],"podSelector":{"matchLabels":{
				"gateway.networking.k8s.io/gateway-name":"`+ropeName+`","app.kubernetes.io/name":"`+ropeName+`"}}}`)), 0, ""},
		{"the chart's policy missing", list(edit{drop: true}), 1, "no NetworkPolicy takecare-rope-egress"},
		{"the chart's policy missing, the smoke's stub in its place", list(edit{drop: true}, stub), 1, "no NetworkPolicy takecare-rope-egress"},
		{"not an egress policy", list(edit{set: `{"policyTypes":["Ingress"]}`}), 1, "policyTypes"},
		{"ingress and egress", list(edit{set: `{"policyTypes":["Ingress","Egress"]}`}), 1, "policyTypes"},
		{"another selector", list(edit{set: `{"podSelector":{"matchLabels":{
			"gateway.networking.k8s.io/gateway-name":"` + ropeName + `","app":"x"}}}`}), 1, "podSelector"},
		{"a rule open to every destination", list(edit{rule: `{"ports":[{"protocol":"TCP","port":443}]}`}), 1, `has no "to"`},
		{"a rule to an address range", list(edit{rule: `{"to":[{"ipBlock":{"cidr":"0.0.0.0/0"}}]}`}), 1, "ipBlock"},
		{"the smoke's stub beside it", list(edit{}, stub), 1, "smoke-rope-stub also closes the egress"},
		{"an egress policy on every pod beside it",
			list(edit{}, policy("deny-out", `{"podSelector":{},"policyTypes":["Egress"]}`)), 1, "deny-out also closes the egress"},
		{"an egress policy by its rules only beside it",
			list(edit{}, policy("implicit", `{"podSelector":`+proxyOnly+`,"egress":[]}`)), 1, "implicit also closes the egress"},
		{"an egress policy by expressions beside it",
			list(edit{}, policy("expr", `{"podSelector":{"matchExpressions":[{"key":"app","operator":"Exists"}]},"policyTypes":["Egress"]}`)),
			1, "expr also closes the egress"},
		{"nothing on stdin", nil, 2, unreadable},
		{"not a list", []byte(`{"kind":"NetworkPolicy"}`), 2, unreadable},
		{"not JSON", []byte("No resources found"), 2, unreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exit, out := ropeEgressCheck(t, tc.stdin)
			if exit != tc.exit || !strings.Contains(out, tc.want) || (tc.exit == 0 && out != "") {
				t.Errorf("exit %d, want %d with %q; output:\n%s", exit, tc.exit, tc.want, out)
			}
		})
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
		{"no NetworkPolicies, demo", ropeArgs("demo", flagSet, "networkPolicies.enabled=false"), "rope.enabled needs networkPolicies.enabled"},
		{"no NetworkPolicies, prod", ropeArgs(profileProd, flagSet, "networkPolicies.enabled=false"), "trusts the gateway's caller headers"},
		{"the alert webhook's port", ropeArgs("demo", flagSet, "rope.backendPort=8080"), "rope.backendPort (8080) must differ"},
		{"the probes' port", ropeArgs("demo", flagSet, "rope.backendPort=8081"), "rope.backendPort (8081) must differ"},
		{"the metrics port", ropeArgs("demo", flagSet, "rope.backendPort=9443", flagSet, "operator.metrics.port=9443"), "rope.backendPort (9443) must differ"},
		{"without the bundled agentgateway", ropeArgs("demo", flagSet, "agentgateway.enabled=false"), "rope.enabled needs the bundled agentgateway"},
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

// The operator's Rope endpoint (spec 16 §5.1, §11): its Service, the
// operator's --rope-service, its container port, and the NetworkPolicy
// that lets only the Rope Gateway's proxy reach that port while the
// operator's other ports stay open to anyone, as without a policy (the
// alert webhook, the metrics, the probes).
func TestRopeOperatorEndpoint(t *testing.T) {
	for _, p := range profiles {
		t.Run(p, func(t *testing.T) {
			objs := render(t, releaseName, ropeArgs(p)...)
			svc := named(objs, "Service", "takecare-operator-rope")
			if svc == nil {
				t.Fatal("no operator Rope Service")
			}
			ports, _, _ := unstructured.NestedSlice(svc.Object, "spec", "ports")
			if len(ports) != 1 || ports[0].(map[string]any)["port"] != int64(8444) || ports[0].(map[string]any)["targetPort"] != "rope" {
				t.Errorf("Service ports %v", ports)
			}
			sel, _, _ := unstructured.NestedStringMap(svc.Object, "spec", "selector")
			pods, _, _ := unstructured.NestedStringMap(named(objs, "Deployment", "takecare-operator").Object, "spec", "selector", "matchLabels")
			if len(sel) == 0 || !maps.Equal(sel, pods) {
				t.Errorf("Service selector %v, the operator's pods %v", sel, pods)
			}
			if !slices.Contains(operatorArgs(t, objs), "--rope-service=takecare-operator-rope") {
				t.Errorf("the operator is not told its Rope Service: %v", operatorArgs(t, objs))
			}
			np := named(objs, "NetworkPolicy", "takecare-operator-rope")
			if np == nil {
				t.Fatal("no NetworkPolicy on the operator's Rope port")
			}
			npSel, _, _ := unstructured.NestedStringMap(np.Object, "spec", "podSelector", "matchLabels")
			if !maps.Equal(npSel, sel) {
				t.Errorf("the policy selects %v, the Service %v", npSel, sel)
			}
			if types, _, _ := unstructured.NestedStringSlice(np.Object, "spec", "policyTypes"); !slices.Equal(types, []string{"Ingress"}) {
				t.Errorf("policyTypes %v: the operator's egress must stay as it is", types)
			}
			rules, _, _ := unstructured.NestedSlice(np.Object, "spec", "ingress")
			if len(rules) != 2 {
				t.Fatalf("%d ingress rules, want the Rope's and the open ports'", len(rules))
			}
			rope := rules[0].(map[string]any)
			from, _ := rope["from"].([]any)
			if len(from) != 1 {
				t.Fatalf("the Rope port admits %d peers, want the Rope proxy only", len(from))
			}
			peer := from[0].(map[string]any)
			if _, ok := peer["namespaceSelector"]; ok {
				t.Error("the Rope port admits another namespace")
			}
			if l, _, _ := unstructured.NestedStringMap(peer, "podSelector", "matchLabels"); len(l) != 1 || l["gateway.networking.k8s.io/gateway-name"] != ropeName {
				t.Errorf("the Rope port admits %v", l)
			}
			if got := rulePorts(rope); !slices.Equal(got, []int64{8444}) {
				t.Errorf("the Rope rule's ports %v", got)
			}
			open := rules[1].(map[string]any)
			if _, ok := open["from"]; ok {
				t.Error("the operator's other ports gained a source restriction")
			}
			if got := rulePorts(open); !slices.Equal(got, []int64{8080, 8081, 8443}) {
				t.Errorf("open ports %v, want the alerts, the probes and the metrics", got)
			}
			if slices.Contains(rulePorts(open), 8444) {
				t.Error("the Rope port is open to anyone")
			}
		})
	}
	// Without NetworkPolicies the Rope is refused (TestRopeRefusesIncompleteValues):
	// nothing would keep other pods off the Rope port.
}

func rulePorts(rule map[string]any) []int64 {
	ps, _ := rule["ports"].([]any)
	out := make([]int64, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.(map[string]any)["port"].(int64))
	}
	slices.Sort(out)
	return out
}
