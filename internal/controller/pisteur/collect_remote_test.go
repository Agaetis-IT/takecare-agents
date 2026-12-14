// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

const (
	tDeclarative  = "declarative"
	tBaseURL      = "baseUrl"
	tOpenAI       = "OpenAI"
	tOpenAIKey    = "OPENAI_API_KEY"
	tEmail        = "Email"
	tSpec         = "spec"
	tServer       = "server"
	tClusterAdmin = "cluster-admin"
	tRole         = "Role"
	tClusterRole  = "ClusterRole"
	tAgent        = "Agent"
	tKagent       = "kagent"
	tDirect       = "direct"
	tModelConfig  = "modelConfig"
	tOpenAIField  = "openAI"
	tOpenAIURL    = "https://api.openai.com/v1"
	tProvider     = "provider"
)

const (
	shopNS      = "shop-agents"
	connKube    = "kubernetes"
	connMap     = "map"
	refund      = "refund"
	toolsServer = "tools"
	// unrelatedBinding binds no agent's and no server's account.
	unrelatedBinding = "zz-elsewhere"
	tRoleBinding     = "RoleBinding"
	tCRB             = "ClusterRoleBinding"
	tService         = "Service"
	tPod             = "Pod"
	// hangGuard ends a call nothing canceled, so a collector without its
	// timeout fails its test instead of holding it.
	hangGuard = 5 * time.Second
	// keyLiteral is a variable's value the collector must never keep.
	keyLiteral = "literal-value-never-kept"
)

// fakeCluster answers resources_list and resources_get as
// kubernetes-mcp-server v0.0.67 does, over a set of objects; the kinds in
// forbidden answer "is forbidden", and unreachable fails every call. A
// kind in odd answers in a shape the collector must not take for a
// reading; hang keeps every call until its context ends.
type fakeCluster struct {
	objects     map[[2]string][]map[string]any
	forbidden   map[string]bool
	odd         map[string]oddAnswer
	unreachable bool
	hang        bool
	calls       []string
	entries     map[string][]map[string]string
}

// oddAnswer is an answer of the server's that is no reading of a kind.
type oddAnswer int

const (
	// listNoLabels: the list's table has no Labels column.
	listNoLabels oddAnswer = iota + 1
	// listTextOnly: the list is text, with no structured content.
	listTextOnly
	// listOtherNamespace: the list's items are of another namespace.
	listOtherNamespace
	// getOtherObject: a get answers another object than the one asked.
	getOtherObject
)

func (f *fakeCluster) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	if !ep.Allowed(tool, args) {
		return mcp.Result{}, mcp.ErrCallForbidden
	}
	if f.hang {
		select {
		case <-ctx.Done():
			return mcp.Result{}, ctx.Err()
		case <-time.After(hangGuard):
			return mcp.Result{}, errors.New("the call was never canceled")
		}
	}
	if f.unreachable {
		return mcp.Result{}, errors.New("connection refused")
	}
	if tool == mcp.MapListTool {
		return f.mapAt(args)
	}
	kind, _ := args["kind"].(string)
	ns, _ := args["namespace"].(string)
	name, _ := args["name"].(string)
	f.calls = append(f.calls, tool+" "+kind+" "+ns+" "+name)
	if f.forbidden[kind] {
		return mcp.Result{IsError: true, Text: kind + " is forbidden: User cannot list"}, nil
	}
	objs := f.objects[[2]string{ns, kind}]
	if tool == toolGet {
		for _, o := range objs {
			if o["metadata"].(map[string]any)["name"] == name {
				raw, _ := json.Marshal(o)
				if f.odd[kind] == getOtherObject {
					raw = []byte(strings.Replace(string(raw), `"name":"`+name+`"`, `"name":"another"`, 1))
				}
				return mcp.Result{Structured: raw}, nil
			}
		}
		return mcp.Result{IsError: true, Text: kind + " " + name + " not found"}, nil
	}
	if len(objs) == 0 {
		return mcp.Result{}, nil
	}
	if f.odd[kind] == listTextOnly {
		return mcp.Result{Text: "NAME\n" + objs[0]["metadata"].(map[string]any)["name"].(string)}, nil
	}
	items := make([]map[string]any, 0, len(objs))
	for _, o := range objs {
		md := o["metadata"].(map[string]any)
		var labels []string
		for k, v := range md["labels"].(map[string]string) {
			labels = append(labels, k+"="+v)
		}
		slices.Sort(labels)
		item := map[string]any{"apiVersion": o["apiVersion"], "kind": kind, "Name": md["name"], "Labels": strings.Join(labels, ",")}
		if ns != "" {
			item["Namespace"] = ns
		}
		switch f.odd[kind] {
		case listNoLabels:
			delete(item, "Labels")
		case listOtherNamespace:
			item["Namespace"] = "another"
		}
		items = append(items, item)
	}
	raw, _ := json.Marshal(map[string]any{"items": items})
	return mcp.Result{Text: "table", Structured: raw}, nil
}

func (f *fakeCluster) mapAt(args map[string]any) (mcp.Result, error) {
	var out any
	if key, ok := args["key"].(string); ok {
		out = map[string]any{"revision": "r1", "key": key, "sources": f.entries[key]}
	} else {
		keys := make([]map[string]string, 0, len(f.entries))
		for k := range f.entries {
			keys = append(keys, map[string]string{"key": k})
		}
		out = map[string]any{"revision": "r1", "entries": keys}
	}
	raw, _ := json.Marshal(out)
	return mcp.Result{Text: string(raw)}, nil
}

func (f *fakeCluster) add(o runtime.Object, apiVersion, kind string) {
	raw, _ := json.Marshal(o)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["apiVersion"], m["kind"] = apiVersion, kind
	md := m["metadata"].(map[string]any)
	labels := map[string]string{}
	if l, ok := md["labels"].(map[string]any); ok {
		for k, v := range l {
			labels[k] = v.(string)
		}
	}
	md["labels"] = labels
	ns, _ := md["namespace"].(string)
	if f.objects == nil {
		f.objects = map[[2]string][]map[string]any{}
	}
	f.objects[[2]string{ns, kind}] = append(f.objects[[2]string{ns, kind}], m)
}

func (f *fakeCluster) addKagent(kind, name string, spec map[string]any) {
	raw := map[string]any{"apiVersion": "kagent.dev/v1alpha2", "kind": kind,
		"metadata": map[string]any{"name": name, "namespace": shopNS, "labels": map[string]string{}}, tSpec: spec}
	if f.objects == nil {
		f.objects = map[[2]string][]map[string]any{}
	}
	f.objects[[2]string{shopNS, kind}] = append(f.objects[[2]string{shopNS, kind}], raw)
}

// shop is a customer's namespace with a flaw per check PT2 reads there: an
// agent whose ModelConfig reaches its provider and whose pod holds a
// provider's key, with no egress policy; an MCP server no connector names,
// open to any pod, on an image by tag; the agent's account bound to a
// ClusterRole reading Secrets, the server's to cluster-admin.
func shop() *fakeCluster {
	f := &fakeCluster{forbidden: map[string]bool{}, odd: map[string]oddAnswer{}}
	f.addKagent(tAgent, refund, map[string]any{tDeclarative: map[string]any{tModelConfig: tDirect}})
	f.addKagent("ModelConfig", tDirect, map[string]any{tProvider: tOpenAI, tOpenAIField: map[string]any{tBaseURL: tOpenAIURL}})
	pin := "@sha256:" + strings.Repeat("a", 64)
	f.add(&corev1.Pod{Name: refund + "-0", Namespace: shopNS, Labels: map[string]string{labelKagentApp: kagentAppValue, labelKagentAgent: refund},
		Spec: corev1.PodSpec{ServiceAccountName: refund, Containers: []corev1.Container{{Name: tKagent, Image: "agent" + pin,
			Env: []corev1.EnvVar{{Name: tOpenAIKey, Value: keyLiteral}, {Name: "OTEL_EXPORTER_OTLP_ENDPOINT", Value: "http://otel.obs.svc:4317"}}}}}}, "v1", "Pod")
	f.add(&corev1.Pod{Name: toolsServer + "-0", Namespace: shopNS, Labels: map[string]string{labelKagentApp: toolsServer},
		Spec: corev1.PodSpec{ServiceAccountName: toolsServer, Containers: []corev1.Container{{Name: tServer, Image: "tools:1.0"}}}}, "v1", "Pod")
	f.add(&corev1.Pod{Name: "unrelated-0", Namespace: shopNS, Labels: map[string]string{labelKagentApp: "web"}}, "v1", "Pod")
	f.add(&corev1.Pod{Name: "unrelated-agent-0", Namespace: shopNS, Labels: map[string]string{labelKagentApp: kagentAppValue, labelKagentAgent: "gone"}}, "v1", "Pod")
	f.add(&corev1.Service{Name: toolsServer, Namespace: shopNS,
		Spec: corev1.ServiceSpec{Selector: map[string]string{labelKagentApp: toolsServer}, Ports: []corev1.ServicePort{{Name: "mcp", Port: 8080}}}}, "v1", "Service")
	f.add(&rbacv1.RoleBinding{Name: "reads", Namespace: shopNS,
		Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: refund}},
		RoleRef:  rbacv1.RoleRef{Kind: tClusterRole, Name: "secret-reader"}}, "rbac.authorization.k8s.io/v1", "RoleBinding")
	f.add(&rbacv1.ClusterRole{Name: "secret-reader",
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}}}, "rbac.authorization.k8s.io/v1", tClusterRole)
	f.add(&rbacv1.ClusterRole{Name: "never-asked"}, "rbac.authorization.k8s.io/v1", tClusterRole)
	// Listed before "admin": the server's order is not the names'.
	f.add(&rbacv1.ClusterRoleBinding{Name: unrelatedBinding,
		Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: "someone", Namespace: "elsewhere"}},
		RoleRef:  rbacv1.RoleRef{Kind: tClusterRole, Name: "view"}}, "rbac.authorization.k8s.io/v1", "ClusterRoleBinding")
	f.add(&rbacv1.ClusterRoleBinding{Name: "admin",
		Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: toolsServer, Namespace: shopNS}},
		RoleRef:  rbacv1.RoleRef{Kind: tClusterRole, Name: tClusterAdmin}}, "rbac.authorization.k8s.io/v1", "ClusterRoleBinding")
	return f
}

func connectorOf(name string, types []v1alpha1.ConnectorType, namespaces []v1alpha1.Namespace, tools ...string) *v1alpha1.TakeCareConnector {
	c := &v1alpha1.TakeCareConnector{Name: name, Namespace: operatorNS,
		Spec: v1alpha1.TakeCareConnectorSpec{Types: types, MCP: v1alpha1.MCPSpec{Addon: name}}}
	if namespaces != nil {
		c.Spec.Kubernetes = &v1alpha1.KubernetesSpec{Namespaces: namespaces}
	}
	for _, t := range tools {
		c.Status.Tools = append(c.Status.Tools, v1alpha1.ToolStatus{Name: t, Class: v1alpha1.ToolRead})
	}
	return c
}

func kubeConnector() *v1alpha1.TakeCareConnector {
	return connectorOf(connKube, []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, []v1alpha1.Namespace{shopNS}, toolList, toolGet)
}

// remoteSweep runs the collector through the connectors on an empty
// platform of TakeCare's own, then the catalog.
func remoteSweep(t *testing.T, f *fakeCluster, p *v1alpha1.TakeCarePisteur, objs ...*v1alpha1.TakeCareConnector) (*pisteur.Inventory, pisteur.Result) {
	t.Helper()
	var caller Caller
	if f != nil {
		caller = f
	}
	inv, err := remoteCollect(t, caller, p, nil, objs...)
	if err != nil {
		t.Fatal(err)
	}
	inv.Normalize()
	return inv, pisteur.Sweep(inv, nil)
}

// remoteCollect runs the collector through the connectors, with the
// reconciler's bounds as tune sets them.
func remoteCollect(t *testing.T, caller Caller, p *v1alpha1.TakeCarePisteur, tune func(*Reconciler), objs ...*v1alpha1.TakeCareConnector) (*pisteur.Inventory, error) {
	t.Helper()
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	b := fake.NewClientBuilder().WithScheme(s)
	for _, o := range objs {
		b = b.WithObjects(o)
	}
	r := &Reconciler{Client: b.Build(), OperatorNamespace: operatorNS, EngineNamespace: engineNS, Caller: caller}
	if tune != nil {
		tune(r)
	}
	inv := &pisteur.Inventory{
		OperatorNamespace: operatorNS, EngineNamespace: engineNS,
		Platform:     &pisteur.Platform{GatewayURL: "http://agentgateway-proxy." + operatorNS + ".svc", OTLPEndpoint: "http://otel.obs.svc:4317"},
		ModelConfigs: map[pisteur.NamespacedName]pisteur.ModelConfig{}, Connectors: map[string]*v1alpha1.TakeCareConnector{},
		Ranger: &v1alpha1.TakeCareRanger{},
	}
	// A Ranger that caps and masks: AGT-01 and GW-02 pass.
	inv.Ranger.Spec.Level = v1alpha1.LevelPractitioner
	inv.Ranger.Spec.Caps.Gateway = &v1alpha1.Budget{}
	inv.Ranger.Spec.Masking.Builtins = []v1alpha1.MaskingBuiltin{tEmail}
	return inv, r.collectRemote(t.Context(), p, inv)
}

func pisteurOf(namespaces []v1alpha1.Namespace, cluster []string, mapName string) *v1alpha1.TakeCarePisteur {
	p := &v1alpha1.TakeCarePisteur{Name: Name}
	p.Spec.Scope.Namespaces = namespaces
	p.Spec.Connectors.Cluster, p.Spec.Connectors.Map = cluster, mapName
	return p
}

type found struct {
	Check  v1alpha1.PisteurCheck
	Object string
	Reason v1alpha1.FindingReason
}

func findingsOf(res pisteur.Result) []found {
	out := make([]found, 0, len(res.Findings))
	for _, f := range res.Findings {
		out = append(out, found{f.Check, f.Object.Kind + "/" + f.Object.Name, f.Evidence[0].Reason})
	}
	return out
}

// Through a kubernetes connector with the kagent kinds and the RBAC
// opt-in, a customer's namespace gives each flaw its finding: the agent's
// direct model and its key, its missing egress policy, the server open
// and not declared, its image by tag, and the two accounts' rights from a
// ClusterRole and a ClusterRoleBinding. Only the pods of the agent and the
// server are got, and no variable's value is kept.
func TestCollectThroughTheConnector(t *testing.T) {
	f := shop()
	inv, res := remoteSweep(t, f, pisteurOf([]v1alpha1.Namespace{operatorNS, shopNS}, []string{connKube}, ""), kubeConnector())
	want := []found{
		{v1alpha1.CheckAGT03, "Agent/" + refund, v1alpha1.ReasonNotGateway},
		{v1alpha1.CheckK8S03, "ServiceAccount/" + toolsServer, v1alpha1.ReasonClusterAdmin},
		{v1alpha1.CheckAGT02, "Agent/" + refund, v1alpha1.ReasonNoIdentityMarker},
		{v1alpha1.CheckGW01, "Agent/" + refund, v1alpha1.ReasonNoEgressPolicy},
		{v1alpha1.CheckK8S02, "ServiceAccount/" + refund, v1alpha1.ReasonSecretsRead},
		{v1alpha1.CheckMCP01, "Service/" + toolsServer, v1alpha1.ReasonNoIngressPolicy},
		{v1alpha1.CheckMCP03, "Service/" + toolsServer, v1alpha1.ReasonNotInConnectors},
		{v1alpha1.CheckSUP01, "Service/" + toolsServer, v1alpha1.ReasonTagOnly},
	}
	if diff := cmp.Diff(want, findingsOf(res)); diff != "" {
		t.Errorf("findings (-want +got):\n%s", diff)
	}
	if len(inv.NotRead) != 0 || !inv.ClusterRBACRead || len(inv.Blind) != 0 {
		t.Errorf("not read %v, cluster RBAC read %t, blind %v", inv.NotRead, inv.ClusterRBACRead, inv.Blind)
	}
	// Sorted by name, whatever order the server listed them in.
	bound := make([]string, 0, len(inv.ClusterRoleBindings))
	for _, b := range inv.ClusterRoleBindings {
		bound = append(bound, b.Name)
	}
	if diff := cmp.Diff([]string{"admin", unrelatedBinding}, bound); diff != "" {
		t.Errorf("ClusterRoleBindings (-want +got):\n%s", diff)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "unrelated") || strings.Contains(c, "never-asked") {
			t.Errorf("got an object no check reads: %s", c)
		}
	}
	raw, err := json.Marshal(struct {
		Agents     []pisteur.Agent
		MCPServers []pisteur.MCPServer
	}{inv.Agents, inv.MCPServers})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), tOpenAIKey) || strings.Contains(string(raw), keyLiteral) {
		t.Error("a variable's value reached the inventory")
	}
	if !slices.ContainsFunc(inv.Agents[0].Pods[0].Env, func(e pisteur.EnvName) bool { return e.Name == tOpenAIKey }) {
		t.Error("the variable's name was not kept")
	}
}

// What the collector could not read is a blind spot of the checks that
// need it, with its reason (spec 17 §6.3): no connector bound, a
// connector of another cluster, one that does not answer, the RBAC opt-in
// off, a kagent kind not listed.
func TestRemoteBlindSpots(t *testing.T) {
	rights := pisteur.RightsChecks
	scope := []v1alpha1.Namespace{shopNS}
	bound := pisteurOf(scope, []string{connKube}, "")
	unreached := blindOf(v1alpha1.BlindSpotConnectorUnreachable, append(slices.Clone(pisteur.NamespaceChecks), rights...)...)
	for _, tc := range []struct {
		name      string
		p         *v1alpha1.TakeCarePisteur
		conn      *v1alpha1.TakeCareConnector
		mutate    func(*fakeCluster)
		notRead   []string
		rbac      v1alpha1.CheckBlindSpotReason
		blind     map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason
		rbacRead  bool
		noFinding bool
	}{
		{name: "no connector bound", p: pisteurOf(scope, nil, ""), notRead: []string{shopNS}, noFinding: true},
		{name: "a workload cluster's connector", p: pisteurOf(scope, []string{connKube}, ""), conn: func() *v1alpha1.TakeCareConnector {
			c := kubeConnector()
			c.Spec.Cluster = &v1alpha1.ClusterSpec{Name: "paris-1"}
			return c
		}(), notRead: []string{shopNS}, noFinding: true},
		{name: "a connector that does not answer", p: pisteurOf(scope, []string{connKube}, ""), conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.unreachable = true }, rbac: v1alpha1.BlindSpotConnectorUnreachable, noFinding: true,
			blind: blindOf(v1alpha1.BlindSpotConnectorUnreachable, append(slices.Clone(pisteur.NamespaceChecks), rights...)...)},
		{name: "the RBAC opt-in off", p: pisteurOf(scope, []string{connKube}, ""), conn: kubeConnector(),
			mutate: func(f *fakeCluster) {
				for _, k := range []string{tRole, "RoleBinding", tClusterRole, "ClusterRoleBinding"} {
					f.forbidden[k] = true
				}
			}, rbac: v1alpha1.BlindSpotRBACOptInMissing,
			blind: blindOf(v1alpha1.BlindSpotRBACOptInMissing, rights...)},
		{name: "the kagent kinds not listed", p: pisteurOf(scope, []string{connKube}, ""), conn: kubeConnector(),
			mutate: func(f *fakeCluster) {
				for _, k := range []string{tAgent, "SandboxAgent", "ModelConfig", remoteMCPServerGVK.Kind} {
					f.forbidden[k] = true
				}
			}, rbacRead: true,
			blind: blindOf(v1alpha1.BlindSpotKagentKindNotListed, v1alpha1.CheckAGT01, v1alpha1.CheckAGT02, v1alpha1.CheckAGT03, v1alpha1.CheckAGT04,
				v1alpha1.CheckGW01, v1alpha1.CheckSUP01, v1alpha1.CheckTRC01, v1alpha1.CheckMCP01, v1alpha1.CheckMCP02, v1alpha1.CheckMCP03)},
		{name: "TakeCare's namespaces only, a connector with the opt-in", p: pisteurOf([]v1alpha1.Namespace{operatorNS}, []string{connKube}, ""),
			conn: kubeConnector(), rbacRead: true, noFinding: true},
		// An answer that is no reading of the namespace leaves it a blind
		// spot, never a namespace with nothing in it.
		{name: "pods listed without their labels", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.odd[tPod] = listNoLabels }, rbacRead: true, noFinding: true, blind: unreached},
		{name: "a get that answers another object", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.odd[tService] = getOtherObject }, rbacRead: true, noFinding: true, blind: unreached},
		{name: "a list of another namespace's objects", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.odd[tService] = listOtherNamespace }, rbacRead: true, noFinding: true, blind: unreached},
		{name: "a list as text, with no structured content", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.odd[tService] = listTextOnly }, rbacRead: true, noFinding: true, blind: unreached},
		{name: "Services forbidden", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.forbidden[tService] = true }, rbacRead: true, noFinding: true, blind: unreached},
		{name: "NetworkPolicies forbidden", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.forbidden["NetworkPolicy"] = true }, rbacRead: true, noFinding: true, blind: unreached},
		{name: "Pods forbidden", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.forbidden[tPod] = true }, rbacRead: true, noFinding: true, blind: unreached},
		{name: "a kagent kind whose answer is not known", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.odd[tAgent] = listTextOnly }, rbacRead: true, noFinding: true, blind: unreached},
		// The rights are read whole or not at all.
		{name: "Roles readable, RoleBindings forbidden", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.forbidden[tRoleBinding] = true }, rbacRead: true,
			blind: blindOf(v1alpha1.BlindSpotRBACOptInMissing, rights...)},
		{name: "ClusterRoleBindings readable, ClusterRoles forbidden", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { f.forbidden[tClusterRole] = true }, rbac: v1alpha1.BlindSpotRBACOptInMissing},
		{name: "no ClusterRoleBinding in the answer", p: bound, conn: kubeConnector(),
			mutate: func(f *fakeCluster) { delete(f.objects, [2]string{"", tCRB}) }, rbac: v1alpha1.BlindSpotConnectorUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := shop()
			if tc.mutate != nil {
				tc.mutate(f)
			}
			var conns []*v1alpha1.TakeCareConnector
			if tc.conn != nil {
				conns = append(conns, tc.conn)
			}
			inv, res := remoteSweep(t, f, tc.p, conns...)
			if diff := cmp.Diff(tc.notRead, inv.NotRead); diff != "" {
				t.Errorf("not read (-want +got):\n%s", diff)
			}
			if inv.ClusterRBACRead != tc.rbacRead || inv.ClusterRBACReason != tc.rbac {
				t.Errorf("cluster RBAC read %t reason %q, want %t %q", inv.ClusterRBACRead, inv.ClusterRBACReason, tc.rbacRead, tc.rbac)
			}
			if diff := cmp.Diff(tc.blind, inv.Blind, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("blind spots (-want +got):\n%s", diff)
			}
			if tc.noFinding && len(res.Findings) != 0 {
				t.Errorf("findings of what was not read: %v", findingsOf(res))
			}
			if !inv.ClusterRBACRead && len(inv.ClusterRoleBindings)+len(inv.ClusterRoles) != 0 {
				t.Errorf("cluster RBAC not read, yet %d ClusterRoleBindings and %d ClusterRoles kept", len(inv.ClusterRoleBindings), len(inv.ClusterRoles))
			}
		})
	}
}

// One sweep reads through its connectors within its bounds, and fails at
// collect past either, never a pass for what it did not read (spec 17
// §17, lot PT2): more objects to get than its bound, a connector that keeps
// its calls past the timeout.
func TestRemoteBounds(t *testing.T) {
	p := pisteurOf([]v1alpha1.Namespace{shopNS}, []string{connKube}, "")
	t.Run("more gets than the bound", func(t *testing.T) {
		_, err := remoteCollect(t, shop(), p, func(r *Reconciler) { r.maxGets = 3 }, kubeConnector())
		if !errors.Is(err, errTooMany) || !strings.Contains(err.Error(), "more than 3") {
			t.Errorf("collect: %v, want the bound on the gets", err)
		}
	})
	t.Run("a connector past the timeout", func(t *testing.T) {
		f := shop()
		f.hang = true
		_, err := remoteCollect(t, f, p, func(r *Reconciler) { r.remoteTimeout = time.Millisecond }, kubeConnector())
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), toolList+" on "+connKube) {
			t.Errorf("collect: %v, want the timeout of the reads through %s", err, connKube)
		}
	})
}

// byConnector routes a call to the fake of its connector's add-on.
type byConnector map[string]*fakeCluster

func (b byConnector) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	for name, f := range b {
		if strings.Contains(ep.URL, name+"."+operatorNS+".svc") {
			return f.Call(ctx, ep, tool, args)
		}
	}
	return mcp.Result{}, errors.New("no such connector: " + ep.URL)
}

// With several connectors, the first that reads the cluster's RBAC objects
// is the reading; when none does, a refusal says more than a silence:
// RBACOptInMissing, whatever the connectors' order.
func TestClusterRBACAcrossConnectors(t *testing.T) {
	const first, second = "kube-a", "kube-b"
	refuses := func() *fakeCluster {
		f := shop()
		f.forbidden[tCRB] = true
		return f
	}
	silent := func() *fakeCluster { return &fakeCluster{unreachable: true} }
	for _, tc := range []struct {
		name string
		a, b *fakeCluster
		read bool
		want v1alpha1.CheckBlindSpotReason
	}{
		{"a refusal, then a silence", refuses(), silent(), false, v1alpha1.BlindSpotRBACOptInMissing},
		{"a silence, then a refusal", silent(), refuses(), false, v1alpha1.BlindSpotRBACOptInMissing},
		{"two silences", silent(), silent(), false, v1alpha1.BlindSpotConnectorUnreachable},
		{"a refusal, then a reading", refuses(), shop(), true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conns := make([]*v1alpha1.TakeCareConnector, 0, 2)
			for _, name := range []string{first, second} {
				conns = append(conns, connectorOf(name, []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, []v1alpha1.Namespace{}, toolList, toolGet))
			}
			p := pisteurOf([]v1alpha1.Namespace{operatorNS}, []string{second, first}, "")
			inv, err := remoteCollect(t, byConnector{first: tc.a, second: tc.b}, p, nil, conns...)
			if err != nil {
				t.Fatal(err)
			}
			if inv.ClusterRBACRead != tc.read || inv.ClusterRBACReason != tc.want {
				t.Errorf("cluster RBAC read %t reason %q, want %t %q", inv.ClusterRBACRead, inv.ClusterRBACReason, tc.read, tc.want)
			}
		})
	}
}

func blindOf(r v1alpha1.CheckBlindSpotReason, checks ...v1alpha1.PisteurCheck) map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason {
	out := map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{}
	for _, c := range checks {
		out[c] = []v1alpha1.CheckBlindSpotReason{r}
	}
	return out
}

// The findings name the Map entry whose kubernetes source is their object,
// read through connectors.map; a Map that does not answer leaves them
// empty and says so. A key the API would refuse as a finding's entity
// (v1alpha1.EntityKey) is left out, neither read nor kept, and counted: one
// such key in a status would have the API server refuse the whole write.
func TestFindingsKeyedByTheMap(t *testing.T) {
	mapConn := connectorOf(connMap, []v1alpha1.ConnectorType{v1alpha1.ConnectorMap}, nil, mcp.MapListTool)
	source := []map[string]string{{"kubernetes": shopNS + "/Agent/" + refund}}
	for _, tc := range []struct {
		name        string
		unreachable bool
		want        v1alpha1.EntityKey
		skipped     int
	}{{"read", false, "service/refund", 3}, {"not read", true, "", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			f := shop()
			f.entries = map[string][]map[string]string{
				"service/refund": source,
				"service/zz":     source,
				"service/absent": {{"git": "x"}},
				// Each sorts before service/refund: kept, it would be the entity.
				"agent/refund":   source,
				"Service/Refund": source,
				"service/" + strings.Repeat("a", v1alpha1.EntityKeyMaxLength): source,
			}
			s := runtime.NewScheme()
			if err := v1alpha1.AddToScheme(s); err != nil {
				t.Fatal(err)
			}
			r := &Reconciler{Client: fake.NewClientBuilder().WithScheme(s).WithObjects(mapConn).Build(), OperatorNamespace: operatorNS, Caller: f}
			f.unreachable = tc.unreachable
			inv := &pisteur.Inventory{}
			if err := r.readEntities(t.Context(), pisteurOf(nil, nil, connMap), inv); err != nil {
				t.Fatal(err)
			}
			if got := inv.Entities[shopNS+"/Agent/"+refund]; got != tc.want || inv.MapNotRead != tc.unreachable || inv.MapKeysSkipped != tc.skipped {
				t.Errorf("entity %q, map not read %t, %d keys skipped", got, inv.MapNotRead, inv.MapKeysSkipped)
			}
			for _, e := range inv.Entities {
				if !e.Valid() {
					t.Errorf("entity %q is no key the API admits", e)
				}
			}
		})
	}
}
