// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/demo/manifests"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// containerKagent is the path of an agent pod's kagent container.
const containerKagent = "spec.containers[kagent]"

// Spec 17 §13: the demo profile is a healthy platform. Its rendered
// NetworkPolicies, platform and Ranger, with the demo's Doc's agent as the
// operator renders it on kagent 0.10.7 (the dummy key kagent puts in the
// pod as OPENAI_API_KEY, the OTEL_* the controller copies in, the
// collector's rule of lot NP), give the Pisteur's agent and gateway checks
// no finding: none at all on the released chart, which carries the digests
// of TakeCare's own images, and SUP-01 on those images alone in the
// repository, where no digest exists yet.
func TestPisteurFindsNothingOnTheDemoProfile(t *testing.T) {
	// The released chart: the release writes each pushed image's digest
	// into images.digests before it packages the chart (docs/release.md).
	t.Run("the released chart, own images by digest", func(t *testing.T) {
		if gap := pisteurDemoGap(t, digestSets(t, releaseName)...); len(gap) != 0 {
			t.Errorf("SUP-01 on the demo profile with the release's digests: %v, want none", gap)
		}
	})
	// The repository's chart names TakeCare's own add-on images by its
	// version's tag: their digests exist only once a release has pushed
	// them. kagent's agents' image is pinned by digest. Any other image
	// named by tag fails here.
	t.Run("the repository's chart, own images by tag", func(t *testing.T) {
		version := chartAppVersion(t)
		addon := func(service, image string) string {
			return "Service/" + service + " spec.containers[server].image ghcr.io/agaetis-it/" + image + ":" + version
		}
		wantGap := []string{
			addon("takecare-addon-code", "takecare-agents-mcp-code"),
			addon("takecare-addon-code-propose", "takecare-agents-mcp-code"),
			addon("takecare-addon-corpus-deployments", "takecare-agents-mcp-corpus"),
			addon("takecare-addon-corpus-incidents", "takecare-agents-mcp-corpus"),
			addon("takecare-addon-corpus-runbooks", "takecare-agents-mcp-corpus"),
			addon("takecare-addon-corpus-support", "takecare-agents-mcp-corpus"),
			addon("takecare-addon-corpus-vendor", "takecare-agents-mcp-corpus"),
			addon("takecare-addon-history", "takecare-agents-mcp-history"),
			addon("takecare-addon-map", "takecare-agents-mcp-map"),
			addon("takecare-addon-report-log", "takecare-agents-mcp-report-slack"),
		}
		if diff := cmp.Diff(wantGap, pisteurDemoGap(t)); diff != "" {
			t.Errorf("SUP-01 on the demo profile (-want +got):\n%s", diff)
		}
	})
}

// pisteurDemoGap sweeps the demo profile rendered with extra arguments. It
// fails on any finding but SUP-01's and on any blind spot spec 17 §13 does
// not expect, and returns what SUP-01 reports: each object, container and
// image.
func pisteurDemoGap(t *testing.T, extra ...string) []string {
	t.Helper()
	objs := render(t, releaseName, append(profileArgs(profileDemo), extra...)...)
	from := func(o *unstructured.Unstructured, into any) {
		t.Helper()
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, into); err != nil {
			t.Fatal(err)
		}
	}
	var pl v1alpha1.TakeCarePlatform
	from(ofKind(objs, "TakeCarePlatform")[0], &pl)
	var rg v1alpha1.TakeCareRanger
	from(ofKind(objs, "TakeCareRanger")[0], &rg)
	// The chart renders no Doc: the demo applies its own, from the
	// manifests make demo-up and takecare training up apply.
	raw, err := manifests.FS.ReadFile("doc.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc v1alpha1.TakeCareDoc
	if err := sigsyaml.UnmarshalStrict(raw, &doc); err != nil {
		t.Fatal(err)
	}
	gw := pl.Spec.Gateway.GatewayRef.Name
	gatewayURL := "http://" + gw + "." + releaseNamespace + ".svc"
	inv := &pisteur.Inventory{
		OperatorNamespace: releaseNamespace, EngineNamespace: engineNamespace, DummyKeySecret: platform.DummyKeySecretName,
		Platform:     &pisteur.Platform{GatewayURL: gatewayURL, Gateway: gw, OTLPEndpoint: pl.Spec.Observability.OTLP.Endpoint},
		Ranger:       &rg,
		ModelConfigs: map[pisteur.NamespacedName]pisteur.ModelConfig{},
		Connectors:   map[string]*v1alpha1.TakeCareConnector{},
		AllowLists:   map[string][]string{},
		ServicePorts: map[string]map[int32]int32{},
	}
	for _, o := range ofKind(objs, "NetworkPolicy") {
		var np networkingv1.NetworkPolicy
		from(o, &np)
		if np.Namespace == "" {
			np.Namespace = releaseNamespace
		}
		inv.NetworkPolicies = append(inv.NetworkPolicies, np)
	}
	for _, o := range ofKind(objs, "Service") {
		var s corev1.Service
		from(o, &s)
		ports := map[int32]int32{}
		for _, p := range s.Spec.Ports {
			ports[p.Port] = p.TargetPort.IntVal
		}
		inv.ServicePorts[s.Name] = ports
	}
	agent := v1alpha1.DocAgentPrefix + doc.Name
	role := routes.Role{Kind: "doc", Name: doc.Name, Namespace: releaseNamespace}
	inv.ModelConfigs[pisteur.NamespacedName{Namespace: engineNamespace, Name: agent}] = pisteur.ModelConfig{
		Provider: "OpenAI", BaseURL: gatewayURL + routes.ModelPath(role, pl.Spec.Models[0].Name) + "/v1", Field: "spec.openAI.baseUrl",
		APIKeySecret: platform.DummyKeySecretName,
	}
	// Its routes' Bib policies as the operator declares them (ADR 0030):
	// its model and cluster routes admit its agent, its A2A route the
	// operator alone.
	inv.BibIssuer, inv.OperatorSubject = "https://kubernetes.default.svc.cluster.local", bib.Subject(releaseNamespace, "takecare-operator")
	bibRoute := func(name, kind string, subject string) pisteur.RoleRoute {
		return pisteur.RoleRoute{Name: name, Kind: kind, Bib: &pisteur.BibPolicy{
			Name: name + routes.BibSuffix, Targets: []string{name}, Mode: "Strict",
			Audiences: []string{bib.Audience}, Issuers: []string{inv.BibIssuer},
			Expressions: []string{bib.AgentExpression(inv.BibIssuer, []string{subject})},
		}}
	}
	docRoutes := make([]pisteur.RoleRoute, 0, 2+len(doc.Spec.Connectors.Cluster))
	docRoutes = append(docRoutes,
		bibRoute(routes.A2ARouteName(role), pisteur.RouteA2A, inv.OperatorSubject),
		bibRoute(routes.ModelRouteName(role, pl.Spec.Models[0].Name), pisteur.RouteModel, bib.Subject(engineNamespace, agent)))
	for _, c := range doc.Spec.Connectors.Cluster {
		docRoutes = append(docRoutes, bibRoute(routes.MCPRouteName(role, c), pisteur.RouteMCP, bib.Subject(engineNamespace, agent)))
	}
	inv.RoleRoutes = map[string][]pisteur.RoleRoute{(&pisteur.Role{Kind: role.Kind, Name: role.Name, Namespace: role.Namespace}).Key(): docRoutes}
	inv.Agents = []pisteur.Agent{{
		Ref:         v1alpha1.ObjectReference{Group: kagentGroup, Kind: "Agent", Namespace: engineNamespace, Name: agent},
		ModelConfig: agent,
		Role:        &pisteur.Role{Kind: "doc", Name: doc.Name, Namespace: releaseNamespace, Level: doc.Spec.Level},
		Pods: []pisteur.Pod{{Name: agent + "-1", Namespace: engineNamespace, ServiceAccount: agent, Labels: map[string]string{agentSelectorKey: agentLabel, "kagent": agent}, Env: []pisteur.EnvName{
			{Container: containerKagent, Name: "OPENAI_API_KEY", Secret: platform.DummyKeySecretName},
			{Container: containerKagent, Name: "OTEL_EXPORTER_OTLP_ENDPOINT"},
		}, Images: []pisteur.Image{{Container: containerKagent, Image: kagentAgentImage(t, objs)}}}},
	}}
	addMCPServers(t, inv, objs)
	if len(inv.MCPServers) == 0 || len(inv.RoleBindings) == 0 {
		t.Fatalf("no add-on read from the render: %d servers, %d bindings", len(inv.MCPServers), len(inv.RoleBindings))
	}
	for _, s := range inv.MCPServers {
		if len(s.Pods) == 0 {
			t.Errorf("the add-on %s has no pod: MCP-01, SUP-01 and the K8S checks would pass on nothing", s.Ref.Name)
		}
	}
	bindDemoPisteur(t, inv, objs)
	inv.Normalize()
	res := pisteur.Sweep(inv, nil)
	var gap []string
	for _, f := range res.Findings {
		if f.Check != v1alpha1.CheckSUP01 {
			t.Errorf("finding on the demo profile: %s %v on %s", f.Check, f.Evidence, f.Object.Name)
			continue
		}
		for _, e := range f.Evidence {
			gap = append(gap, f.Object.Kind+"/"+f.Object.Name+" "+e.Field+" "+imageAt(inv, e))
		}
	}
	for _, c := range res.Checks {
		want := demoBlindSpots[c.Check]
		if !slices.Equal(c.Reasons, want) {
			t.Errorf("%s on the demo profile: %s %v, want the blind spots %v", c.Check, c.State, c.Reasons, want)
		}
	}
	return gap
}

// bindDemoPisteur gives the inventory what the demo's own Pisteur reads
// beyond TakeCare's namespaces (demo/manifests/pisteur.yaml, spec 13
// §13.6.5): the scenery's namespace, through the demo's kubernetes
// connector, with the blind spots the collector takes from what the
// connector's ServiceAccount may not list there.
func bindDemoPisteur(t *testing.T, inv *pisteur.Inventory, objs []*unstructured.Unstructured) {
	t.Helper()
	raw, err := manifests.FS.ReadFile("pisteur.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var p v1alpha1.TakeCarePisteur
	if err := sigsyaml.UnmarshalStrict(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Spec.Level != v1alpha1.LevelApprentice || p.Spec.Suspend {
		t.Errorf("the demo's Pisteur is at %s, suspended %t, want Apprentice", p.Spec.Level, p.Spec.Suspend)
	}
	if m := inv.Connectors[p.Spec.Connectors.Map]; m == nil || !slices.Contains(m.Spec.Types, v1alpha1.ConnectorMap) {
		t.Errorf("the demo renders no map connector %q", p.Spec.Connectors.Map)
	}
	if len(p.Spec.Scope.Namespaces) == 0 || len(p.Spec.Connectors.Cluster) != 1 {
		t.Fatalf("the demo's Pisteur reads %v through %v, want the scenery's namespace through one connector", p.Spec.Scope.Namespaces, p.Spec.Connectors.Cluster)
	}
	c := inv.Connectors[p.Spec.Connectors.Cluster[0]]
	if c == nil || c.Spec.Kubernetes == nil {
		t.Fatalf("the demo renders no kubernetes connector %q", p.Spec.Connectors.Cluster[0])
	}
	for _, ns := range p.Spec.Scope.Namespaces {
		if !slices.Contains(c.Spec.Kubernetes.Namespaces, ns) {
			t.Errorf("the connector %s does not read %s", c.Name, ns)
			inv.NotRead = append(inv.NotRead, string(ns))
			continue
		}
		if !addonLists(t, objs, c.Name, string(ns), "", "services") {
			t.Fatalf("the Role of %s in %s lists no Service: its rules were not read", c.Name, ns)
		}
		if !addonLists(t, objs, c.Name, string(ns), kagentGroup, "agents") {
			inv.AddBlind(v1alpha1.BlindSpotKagentKindNotListed, pisteur.NamespaceChecks...)
		}
		if !addonLists(t, objs, c.Name, string(ns), rbacv1.GroupName, "roles") {
			inv.AddBlind(v1alpha1.BlindSpotRBACOptInMissing, pisteur.RightsChecks...)
			inv.ClusterRBACReason = v1alpha1.BlindSpotRBACOptInMissing
		}
	}
}

// addonLists says whether the rendered Role of a kubernetes add-on lets it
// list a resource in a namespace.
func addonLists(t *testing.T, objs []*unstructured.Unstructured, addon, ns, group, resource string) bool {
	t.Helper()
	for _, o := range ofKind(objs, "Role") {
		if o.GetNamespace() != ns || o.GetLabels()["takecare.agaetis.fr/addon"] != addon {
			continue
		}
		var r rbacv1.Role
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &r); err != nil {
			t.Fatal(err)
		}
		for _, rule := range r.Rules {
			if slices.Contains(rule.APIGroups, group) && slices.Contains(rule.Resources, resource) && slices.Contains(rule.Verbs, "list") {
				return true
			}
		}
	}
	return false
}

// demoBlindSpots are the blind spots the demo's Pisteur gives (spec 17 §13,
// spec 13 criterion 29): the engine's Services the operator does not list,
// the kagent kinds the demo's kubernetes connector does not list in the
// scenery's namespace, and the RBAC objects it reads with readRBAC only,
// which the demo leaves off.
var demoBlindSpots = func() map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason {
	kagent := []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotKagentKindNotListed}
	servers := []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotKagentKindNotListed}
	rights := []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotRBACOptInMissing}
	return map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{
		v1alpha1.CheckMCP01: servers, v1alpha1.CheckMCP02: kagent, v1alpha1.CheckMCP03: servers,
		v1alpha1.CheckAGT01: kagent, v1alpha1.CheckAGT02: kagent, v1alpha1.CheckAGT03: kagent, v1alpha1.CheckAGT04: kagent,
		v1alpha1.CheckGW01: kagent, v1alpha1.CheckSUP01: kagent, v1alpha1.CheckTRC01: kagent,
		v1alpha1.CheckK8S01: rights, v1alpha1.CheckK8S02: rights, v1alpha1.CheckK8S03: rights,
	}
}()

// kagentAgentImage is the image kagent's controller gives its agents, as
// the rendered kagent chart configures it (its controller's ConfigMap,
// helm/kagent/templates/controller-configmap.yaml at tag v0.10.7).
func kagentAgentImage(t *testing.T, objs []*unstructured.Unstructured) string {
	t.Helper()
	for _, o := range ofKind(objs, "ConfigMap") {
		data, _, _ := unstructured.NestedStringMap(o.Object, "data")
		if data["IMAGE_REPOSITORY"] == "" {
			continue
		}
		return kagentRegularAgentImage(data)
	}
	t.Fatal("no kagent controller ConfigMap with IMAGE_REPOSITORY in the render")
	return ""
}

// kagentRegularAgentImage is the image kagent v0.10.7 gives a regular
// agent, one without skills or code execution, as the Doc's is:
// IMAGE_REGISTRY/IMAGE_REPOSITORY:IMAGE_TAG, the tag as configured, with
// its digest when it holds one (resolveRuntimeImage in
// go/core/internal/controller/translator/agent/deployments.go).
// APP_FULL_IMAGE_DIGEST is the digest of the "-full" variant, another
// image: kagent never puts it on this one.
func kagentRegularAgentImage(data map[string]string) string {
	return data["IMAGE_REGISTRY"] + "/" + data["IMAGE_REPOSITORY"] + ":" + data["IMAGE_TAG"]
}

// The model of kagent's agent image keeps the "-full" variant's digest off
// the regular image: with it, a chart naming kagent's image by tag alone
// would look pinned, and SUP-01's gap on it would go unseen.
func TestKagentRegularAgentImage(t *testing.T) {
	const registry, repository, tag = "registry.example", "kagent-dev/kagent/app", "0.10.7"
	slim, full := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	for name, tc := range map[string]struct {
		tag, fullDigest, want string
	}{
		"a tag alone":           {tag: tag, want: registry + "/" + repository + ":" + tag},
		"a tag with its digest": {tag: tag + "@" + slim, want: registry + "/" + repository + ":" + tag + "@" + slim},
		"a tag alone and the full variant's digest": {tag: tag, fullDigest: full, want: registry + "/" + repository + ":" + tag},
		"a tag with its digest and the full variant's digest": {
			tag: tag + "@" + slim, fullDigest: full, want: registry + "/" + repository + ":" + tag + "@" + slim,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := kagentRegularAgentImage(map[string]string{
				"IMAGE_REGISTRY": registry, "IMAGE_REPOSITORY": repository, "IMAGE_TAG": tc.tag,
				"APP_FULL_IMAGE_DIGEST": tc.fullDigest,
			})
			if got != tc.want {
				t.Errorf("a regular agent's image: %s, want %s", got, tc.want)
			}
		})
	}
}

// imageAt is the image an evidence of SUP-01 names: its pod's container.
func imageAt(inv *pisteur.Inventory, e v1alpha1.FindingEvidence) string {
	var pods []pisteur.Pod
	for _, a := range inv.Agents {
		pods = append(pods, a.Pods...)
	}
	for _, s := range inv.MCPServers {
		pods = append(pods, s.Pods...)
	}
	for _, p := range pods {
		if p.Namespace != e.Ref.Namespace || p.Name != e.Ref.Name {
			continue
		}
		for _, img := range p.Images {
			if img.Container+".image" == e.Field {
				return img.Image
			}
		}
	}
	return "?"
}

// chartAppVersion is the takecare chart's appVersion, the tag its own
// images default to.
func chartAppVersion(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "charts", "takecare", "Chart.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		AppVersion string `json:"appVersion"`
	}
	if err := sigsyaml.Unmarshal(raw, &c); err != nil || c.AppVersion == "" {
		t.Fatalf("appVersion of the chart: %q, %v", c.AppVersion, err)
	}
	return c.AppVersion
}

// addMCPServers reads, as the operator's collector does, the add-ons of a
// render: their connectors, the Services those name with the pods their
// Deployments run, and the Roles and RoleBindings of TakeCare's namespaces.
func addMCPServers(t *testing.T, inv *pisteur.Inventory, objs []*unstructured.Unstructured) {
	t.Helper()
	from := func(o *unstructured.Unstructured, into any) {
		t.Helper()
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, into); err != nil {
			t.Fatal(err)
		}
	}
	ns := func(n string) string {
		if n == "" {
			return releaseNamespace
		}
		return n
	}
	for _, o := range ofKind(objs, "TakeCareConnector") {
		var c v1alpha1.TakeCareConnector
		from(o, &c)
		c.Namespace = ns(c.Namespace)
		inv.Connectors[c.Name] = &c
	}
	deployments := ofKind(objs, "Deployment")
	pods := make([]pisteur.Pod, 0, len(deployments))
	for _, o := range deployments {
		var d appsv1.Deployment
		from(o, &d)
		p := corev1.Pod{ObjectMeta: d.Spec.Template.ObjectMeta, Spec: d.Spec.Template.Spec}
		p.Name, p.Namespace = d.Name+"-1", ns(d.Namespace)
		pods = append(pods, pisteur.NewPod(&p))
	}
	named := pisteur.ConnectorServices(inv)
	for _, o := range ofKind(objs, "Service") {
		var s corev1.Service
		from(o, &s)
		if named[s.Name] == "" || ns(s.Namespace) != releaseNamespace {
			continue
		}
		server := pisteur.MCPServer{Ref: v1alpha1.ObjectReference{Kind: "Service", Namespace: releaseNamespace, Name: s.Name}, Connector: named[s.Name]}
		sel := labels.SelectorFromSet(s.Spec.Selector)
		for _, p := range pods {
			if p.Namespace == releaseNamespace && sel.Matches(labels.Set(p.Labels)) {
				server.Pods = append(server.Pods, p)
			}
		}
		inv.MCPServers = append(inv.MCPServers, server)
	}
	for _, o := range ofKind(objs, "Role") {
		var r rbacv1.Role
		from(o, &r)
		r.Namespace = ns(r.Namespace)
		inv.Roles = append(inv.Roles, r)
	}
	for _, o := range ofKind(objs, "RoleBinding") {
		var b rbacv1.RoleBinding
		from(o, &b)
		b.Namespace = ns(b.Namespace)
		inv.RoleBindings = append(inv.RoleBindings, b)
	}
}
