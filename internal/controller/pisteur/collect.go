// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// The kagent kinds the collector reads in the engine's namespace, at
// v1alpha2 (kagent 0.10.7).
var (
	AgentGVK        = schema.GroupVersionKind{Group: kagentGroup, Version: kagentVersion, Kind: "Agent"}
	SandboxAgentGVK = schema.GroupVersionKind{Group: kagentGroup, Version: kagentVersion, Kind: "SandboxAgent"}
	modelConfigGVK  = schema.GroupVersionKind{Group: kagentGroup, Version: kagentVersion, Kind: "ModelConfig"}
)

const (
	kagentGroup   = "kagent.dev"
	kagentVersion = "v1alpha2"
)

// kagentDefaultModelConfig is the ModelConfig an agent naming none uses.
const kagentDefaultModelConfig = "default-model-config"

// kagent 0.10.7 labels every agent pod with these, the second carrying
// the agent's name (translator/agent/manifest_builder.go).
const (
	labelKagentApp   = "app"
	labelKagentAgent = "kagent"
	kagentAppValue   = "kagent"
)

// endpointFields are the provider's endpoint field of a ModelConfig, by
// provider (kagent 0.10.7's modelconfig_types.go); a provider not listed
// has none and is reached at its vendor's own address.
var endpointFields = map[string][]string{
	"OpenAI":      {"openAI", "baseUrl"},
	"Anthropic":   {"anthropic", "baseUrl"},
	"AzureOpenAI": {"azureOpenAI", "azureEndpoint"},
	"Ollama":      {"ollama", "host"},
}

// roleKind is what the collector knows of a role by its engine agents'
// role label: its kind, read for its level and act tools, and its agent
// prefix, with which the role names its Agent before its own name.
type roleKind struct {
	newObj      func() client.Object
	agentPrefix string
}

// roleKinds are the roles an engine agent's role label may name.
var roleKinds = map[string]roleKind{
	"doc":       {func() client.Object { return &v1alpha1.TakeCareDoc{} }, v1alpha1.DocAgentPrefix},
	"kine":      {func() client.Object { return &v1alpha1.TakeCareKine{} }, v1alpha1.KineAgentPrefix},
	"mecano":    {func() client.Object { return &v1alpha1.TakeCareMecano{} }, v1alpha1.MecanoAgentPrefix},
	"intendant": {func() client.Object { return &v1alpha1.TakeCareIntendant{} }, v1alpha1.IntendantAgentPrefix},
	"guide":     {func() client.Object { return &v1alpha1.TakeCareGuide{} }, v1alpha1.GuideAgentPrefix},
	"coach":     {func() client.Object { return &v1alpha1.TakeCareCoach{} }, v1alpha1.CoachAgentPrefix},
}

// collect reads what the checks need: TakeCare's two namespaces from the
// operator's cache, the scope's other namespaces, the cluster-wide RBAC
// objects and the Map through the Pisteur's connectors (collectRemote).
func (r *Reconciler) collect(ctx context.Context, p *v1alpha1.TakeCarePisteur) (*pisteur.Inventory, error) {
	inv := &pisteur.Inventory{
		OperatorNamespace: r.OperatorNamespace, EngineNamespace: r.EngineNamespace,
		DummyKeySecret: platform.DummyKeySecretName, BibImage: r.BibImage,
		ModelConfigs: map[pisteur.NamespacedName]pisteur.ModelConfig{},
		Connectors:   map[string]*v1alpha1.TakeCareConnector{},
		AllowLists:   map[string][]string{},
		ServicePorts: map[string]map[int32]int32{},
	}
	var pl v1alpha1.TakeCarePlatform
	switch err := r.Get(ctx, client.ObjectKey{Name: Name}, &pl); {
	case apierrors.IsNotFound(err):
	case err != nil:
		return nil, fmt.Errorf("get the platform: %w", err)
	default:
		inv.Platform = &pisteur.Platform{GatewayURL: pl.Status.GatewayURL}
		if ref := pl.Spec.Gateway.GatewayRef; ref != nil {
			inv.Platform.Gateway = ref.Name
		}
		if o := pl.Spec.Observability.OTLP; o != nil {
			inv.Platform.OTLPEndpoint = o.Endpoint
		}
	}
	var rg v1alpha1.TakeCareRanger
	switch err := r.Get(ctx, client.ObjectKey{Name: Name}, &rg); {
	case apierrors.IsNotFound(err):
	case err != nil:
		return nil, fmt.Errorf("get the Ranger: %w", err)
	default:
		inv.Ranger = &rg
	}
	if err := r.collectModelConfigs(ctx, inv); err != nil {
		return nil, err
	}
	if err := r.collectAgents(ctx, inv); err != nil {
		return nil, err
	}
	var connectors v1alpha1.TakeCareConnectorList
	if err := r.List(ctx, &connectors, client.InNamespace(r.OperatorNamespace)); err != nil {
		return nil, fmt.Errorf("list the connectors: %w", err)
	}
	for i := range connectors.Items {
		inv.Connectors[connectors.Items[i].Name] = &connectors.Items[i]
	}
	if err := r.collectAllowLists(ctx, inv); err != nil {
		return nil, err
	}
	if err := r.collectRoleRoutes(ctx, inv); err != nil {
		return nil, err
	}
	for _, ns := range []string{r.OperatorNamespace, r.EngineNamespace} {
		var nps networkingv1.NetworkPolicyList
		if err := r.List(ctx, &nps, client.InNamespace(ns)); err != nil {
			return nil, fmt.Errorf("list the NetworkPolicies of %s: %w", ns, err)
		}
		inv.NetworkPolicies = append(inv.NetworkPolicies, nps.Items...)
	}
	var services corev1.ServiceList
	if err := r.List(ctx, &services, client.InNamespace(r.OperatorNamespace)); err != nil {
		return nil, fmt.Errorf("list the Services of %s: %w", r.OperatorNamespace, err)
	}
	for _, s := range services.Items {
		ports := map[int32]int32{}
		for _, sp := range s.Spec.Ports {
			if sp.TargetPort.Type == 0 && sp.TargetPort.IntVal != 0 {
				ports[sp.Port] = sp.TargetPort.IntVal
			}
		}
		inv.ServicePorts[s.Name] = ports
	}
	if err := r.collectMCPServers(ctx, inv, services.Items); err != nil {
		return nil, err
	}
	if err := r.collectRBAC(ctx, inv); err != nil {
		return nil, err
	}
	if err := r.collectRemote(ctx, p, inv); err != nil {
		return nil, err
	}
	// The cache lists in no fixed order (it ranges over a map).
	inv.Normalize()
	return inv, nil
}

func (r *Reconciler) collectModelConfigs(ctx context.Context, inv *pisteur.Inventory) error {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(modelConfigGVK.GroupVersion().WithKind(modelConfigGVK.Kind + "List"))
	if err := r.List(ctx, list, client.InNamespace(r.EngineNamespace)); err != nil {
		return fmt.Errorf("list the ModelConfigs: %w", err)
	}
	for i := range list.Items {
		addModelConfig(inv, &list.Items[i])
	}
	return nil
}

// addModelConfig keeps what AGT-03 reads of a kagent ModelConfig: its
// provider, its endpoint and the name of its key's Secret.
func addModelConfig(inv *pisteur.Inventory, o *unstructured.Unstructured) {
	mc := pisteur.ModelConfig{}
	mc.Provider, _, _ = unstructured.NestedString(o.Object, "spec", "provider")
	mc.APIKeySecret, _, _ = unstructured.NestedString(o.Object, "spec", "apiKeySecret")
	if f, ok := endpointFields[mc.Provider]; ok {
		if v, _, _ := unstructured.NestedString(o.Object, append([]string{"spec"}, f...)...); v != "" {
			mc.BaseURL, mc.Field = v, "spec."+f[0]+"."+f[1]
		}
	}
	inv.ModelConfigs[pisteur.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName()}] = mc
}

func (r *Reconciler) collectAgents(ctx context.Context, inv *pisteur.Inventory) error {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(r.EngineNamespace), client.MatchingLabels{labelKagentApp: kagentAppValue}); err != nil {
		return fmt.Errorf("list the agents' pods: %w", err)
	}
	// Agents come from the cache; SandboxAgents straight from the API
	// server at each sweep: a cache entry for a kind whose CRD the engine
	// does not install would stop the operator at startup.
	for _, src := range []struct {
		gvk    schema.GroupVersionKind
		reader client.Reader
	}{{AgentGVK, r.Client}, {SandboxAgentGVK, r.Reader}} {
		gvk := src.gvk
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		switch err := src.reader.List(ctx, list, client.InNamespace(r.EngineNamespace)); {
		case meta.IsNoMatchError(err):
			continue
		case err != nil:
			return fmt.Errorf("list the %ss: %w", gvk.Kind, err)
		}
		for i := range list.Items {
			a, err := r.agent(ctx, &list.Items[i], gvk.Kind, pods.Items)
			if err != nil {
				return err
			}
			inv.Agents = append(inv.Agents, a)
		}
	}
	return nil
}

func (r *Reconciler) agent(ctx context.Context, o *unstructured.Unstructured, kind string, pods []corev1.Pod) (pisteur.Agent, error) {
	a := agentOf(o, kind, pods)
	if kind != AgentGVK.Kind {
		return a, nil
	}
	role, err := r.role(ctx, o.GetName(), o.GetLabels())
	a.Role = role
	return a, err
}

// agentOf is what the checks read of a kagent Agent or SandboxAgent: its
// ModelConfig, its tools and its pods, as kagent labels them.
func agentOf(o *unstructured.Unstructured, kind string, pods []corev1.Pod) pisteur.Agent {
	a := pisteur.Agent{Ref: v1alpha1.ObjectReference{Group: AgentGVK.Group, Kind: kind, Namespace: o.GetNamespace(), Name: o.GetName()}}
	a.ModelConfig, _, _ = unstructured.NestedString(o.Object, "spec", "declarative", "modelConfig")
	if a.ModelConfig == "" {
		a.ModelConfig = kagentDefaultModelConfig
	}
	tools, _, _ := unstructured.NestedSlice(o.Object, "spec", "declarative", "tools")
	for i, t := range tools {
		tm, _ := t.(map[string]any)
		server, _, _ := unstructured.NestedString(tm, "mcpServer", "name")
		names, _, _ := unstructured.NestedStringSlice(tm, "mcpServer", "toolNames")
		if server == "" {
			// An entry naming no tool server (an agent as a tool, or an
			// mcpServer without a name) gives the agent what the sweep
			// cannot place: kept with its type as its kind, named after
			// the agent it calls or its index, so that AGT-04 fails
			// closed on it.
			typ, _, _ := unstructured.NestedString(tm, "type")
			name, _, _ := unstructured.NestedString(tm, "agent", "name")
			if name == "" {
				name = "#" + strconv.Itoa(i)
			}
			a.Tools = append(a.Tools, pisteur.AgentTools{Server: name, Kind: typ})
		} else {
			t := pisteur.AgentTools{Server: server, Names: names}
			// The reference as written: AGT-04 places only a RemoteMCPServer
			// of the agent's namespace, by the URL of the one collected.
			t.Group, _, _ = unstructured.NestedString(tm, "mcpServer", "apiGroup")
			t.Kind, _, _ = unstructured.NestedString(tm, "mcpServer", "kind")
			t.Namespace, _, _ = unstructured.NestedString(tm, "mcpServer", "namespace")
			a.Tools = append(a.Tools, t)
		}
	}
	for i := range pods {
		if pods[i].Labels[labelKagentAgent] == o.GetName() {
			a.Pods = append(a.Pods, pisteur.NewPod(&pods[i]))
		}
	}
	a.Sidecar = sidecarOf(o)
	return a
}

// sidecarOf is the Bib sidecar an Agent declares (ADR 0030): its one
// extra container, named bib.SidecarName, with its image, command and
// arguments, which the checks judge; nil otherwise.
func sidecarOf(o *unstructured.Unstructured) *pisteur.Sidecar {
	extra, _, _ := unstructured.NestedSlice(o.Object, "spec", "declarative", "deployment", "extraContainers")
	if len(extra) != 1 {
		return nil
	}
	c, _ := extra[0].(map[string]any)
	if name, _, _ := unstructured.NestedString(c, "name"); name != bib.SidecarName {
		return nil
	}
	s := &pisteur.Sidecar{}
	s.Image, _, _ = unstructured.NestedString(c, "image")
	s.Command, _, _ = unstructured.NestedStringSlice(c, "command")
	s.Args, _, _ = unstructured.NestedStringSlice(c, "args")
	return s
}

// role is the TakeCare role an engine Agent's owner labels name, with the
// level it works at; nil for any other agent. An engine object is trusted
// as a role's only when its name and owner namespace match and its role
// exists: the owner namespace is the operator's, the Agent's name is the
// role's agent prefix and the owner's name, and that role is read there.
// An agent that wears a role's labels (a known role and an owner) without
// all three is not the role's agent: it gets the role its labels claim,
// Unverified, at the strictest level (no role is fetched for it in any
// other namespace). Any other agent is a third-party one, swept as such.
func (r *Reconciler) role(ctx context.Context, name string, l map[string]string) (*pisteur.Role, error) {
	kind := l[v1alpha1.LabelRole]
	rk, ok := roleKinds[kind]
	owner, ownerNS := l["takecare.agaetis.fr/owner"], l["takecare.agaetis.fr/owner-ns"]
	unverified := &pisteur.Role{Kind: kind, Name: owner, Namespace: ownerNS, Level: v1alpha1.LevelApprentice, Unverified: true}
	switch {
	case !ok || owner == "" || r.OperatorNamespace == "":
		return nil, nil
	case ownerNS != r.OperatorNamespace || name != rk.agentPrefix+owner || len(validation.IsDNS1123Subdomain(owner)) > 0:
		return unverified, nil
	}
	obj := rk.newObj()
	switch err := r.Get(ctx, client.ObjectKey{Namespace: r.OperatorNamespace, Name: owner}, obj); {
	case apierrors.IsNotFound(err):
		return unverified, nil
	case err != nil:
		return nil, fmt.Errorf("get the role of an engine agent: %w", err)
	}
	out := &pisteur.Role{Kind: l[v1alpha1.LabelRole], Name: obj.GetName(), Namespace: obj.GetNamespace()}
	switch o := obj.(type) {
	case *v1alpha1.TakeCareDoc:
		out.Level, out.ActTools = o.Status.Level, o.Spec.ActTools
	case *v1alpha1.TakeCareKine:
		out.Level = o.Status.Level
	case *v1alpha1.TakeCareMecano:
		out.Level = o.Status.Level
	case *v1alpha1.TakeCareIntendant:
		out.Level = o.Status.Level
	case *v1alpha1.TakeCareGuide:
		out.Level = o.Status.Level
	case *v1alpha1.TakeCareCoach:
		out.Level = o.Status.Level
		out.Beside, out.Alone = coach.OperatorRoutes(o)
	}
	if out.Level == "" {
		out.Level = v1alpha1.LevelApprentice
	}
	return out, nil
}

// collectAllowLists reads the MCP authorization policies the operator
// renders: their one expression, an allow-list as routes.Expression
// writes it, or nil when it is anything else.
func (r *Reconciler) collectAllowLists(ctx context.Context, inv *pisteur.Inventory) error {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(routes.PolicyGVK.GroupVersion().WithKind(routes.PolicyGVK.Kind + "List"))
	if err := r.List(ctx, list, client.InNamespace(r.OperatorNamespace), client.HasLabels{routes.RoleLabel}); err != nil {
		return fmt.Errorf("list the role policies: %w", err)
	}
	for _, o := range list.Items {
		exprs, found, _ := unstructured.NestedStringSlice(o.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
		if !found {
			continue
		}
		var tools []string
		if len(exprs) == 1 {
			tools = pisteur.ParseAllowList(exprs[0])
		}
		inv.AllowLists[o.GetName()] = tools
	}
	return nil
}

// collectRoleRoutes reads, for each role of TakeCare's agents, the routes
// the operator rendered for it and their Bib policies (<route>-bib): what
// AGT-02 compares with the cluster's issuer and the subjects each route
// admits (ADR 0030, decision 9).
func (r *Reconciler) collectRoleRoutes(ctx context.Context, inv *pisteur.Inventory) error {
	if r.Bib != nil {
		inv.OperatorSubject = r.Bib.Operator
		if r.Bib.Keys != nil {
			inv.BibIssuer = r.Bib.Keys().Issuer
		}
	}
	inv.RoleRoutes = map[string][]pisteur.RoleRoute{}
	for _, a := range inv.Agents {
		// A role's routes are read for a verified role only, in the
		// operator's namespace: an Unverified role has none read, in any
		// namespace, which AGT-02 reports on the agent's labels.
		if a.Role == nil || a.Role.Unverified || a.Role.Namespace != r.OperatorNamespace {
			continue
		}
		if _, done := inv.RoleRoutes[a.Role.Key()]; done {
			continue
		}
		rs, err := r.roleRoutes(ctx, routes.Role{Kind: a.Role.Kind, Name: a.Role.Name, Namespace: a.Role.Namespace})
		if err != nil {
			return err
		}
		inv.RoleRoutes[a.Role.Key()] = rs
	}
	return nil
}

func (r *Reconciler) roleRoutes(ctx context.Context, role routes.Role) ([]pisteur.RoleRoute, error) {
	if len(validation.IsValidLabelValue(role.Key())) > 0 {
		// No route bears a label no label may hold.
		return nil, nil
	}
	of := func(gvk schema.GroupVersionKind) (*unstructured.UnstructuredList, error) {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		if err := r.List(ctx, list, client.InNamespace(role.Namespace), client.MatchingLabels{routes.RoleLabel: role.Key()}); err != nil {
			return nil, fmt.Errorf("list the %ss of %s: %w", gvk.Kind, role.Key(), err)
		}
		return list, nil
	}
	httpRoutes, err := of(routes.HTTPRouteGVK)
	if err != nil {
		return nil, err
	}
	policies, err := of(routes.PolicyGVK)
	if err != nil {
		return nil, err
	}
	byName := map[string]*unstructured.Unstructured{}
	for i := range policies.Items {
		byName[policies.Items[i].GetName()] = &policies.Items[i]
	}
	out := make([]pisteur.RoleRoute, 0, len(httpRoutes.Items))
	for _, o := range httpRoutes.Items {
		rr := pisteur.RoleRoute{Name: o.GetName(), Kind: pisteur.RouteMCP}
		switch {
		case o.GetName() == routes.A2ARouteName(role):
			rr.Kind = pisteur.RouteA2A
		case o.GetLabels()[routes.ModelLabel] != "":
			rr.Kind = pisteur.RouteModel
		}
		if p := byName[o.GetName()+routes.BibSuffix]; p != nil {
			rr.Bib = bibPolicyOf(p)
		}
		out = append(out, rr)
	}
	slices.SortFunc(out, func(a, b pisteur.RoleRoute) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// bibPolicyOf reads a Bib policy as bib.AgentPolicy renders it: its
// targets, its JWT mode and its providers' issuers and audiences, its
// rule's expressions, and the gateway's verdict.
func bibPolicyOf(p *unstructured.Unstructured) *pisteur.BibPolicy {
	out := &pisteur.BibPolicy{Name: p.GetName()}
	out.Verdict, _ = roleagent.Verdict(p)
	targets, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetRefs")
	for _, t := range targets {
		if m, ok := t.(map[string]any); ok {
			kind, _ := m["kind"].(string)
			name, _ := m["name"].(string)
			if group, _ := m["group"].(string); kind != "HTTPRoute" || group != "gateway.networking.k8s.io" {
				name = kind + "/" + name
			}
			out.Targets = append(out.Targets, name)
		}
	}
	out.Mode, _, _ = unstructured.NestedString(p.Object, "spec", "traffic", "jwtAuthentication", "mode")
	providers, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "jwtAuthentication", "providers")
	for _, pr := range providers {
		if m, ok := pr.(map[string]any); ok {
			if iss, ok := m["issuer"].(string); ok {
				out.Issuers = append(out.Issuers, iss)
			}
			auds, _, _ := unstructured.NestedStringSlice(m, "audiences")
			out.Audiences = append(out.Audiences, auds...)
		}
	}
	// A rule that does not require its expressions admits more than
	// they say: it reads as no rule.
	if action, _, _ := unstructured.NestedString(p.Object, "spec", "traffic", "authorization", "action"); action == "Require" {
		out.Expressions, _, _ = unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	}
	return out
}
