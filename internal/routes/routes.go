// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package routes renders a role's routes on the gateway: one MCP route per
// bound connector, with the authorization policy that is the role's tool
// allow-list at the gateway (ADR 0008), and the A2A route to the role's
// agent (ADR 0009). The route is the role's identity at the gateway. It is
// shared by every agent role; nothing here knows the Doc.
package routes

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// Kinds written by this package, all in the operator namespace.
var (
	HTTPRouteGVK = schema.GroupVersionKind{Group: gatewayAPIGroup, Version: "v1", Kind: "HTTPRoute"}
	PolicyGVK    = schema.GroupVersionKind{Group: agentgatewayGroup, Version: "v1alpha1", Kind: "AgentgatewayPolicy"}
	BackendGVK   = schema.GroupVersionKind{Group: agentgatewayGroup, Version: "v1alpha1", Kind: backendKind}
)

const (
	gatewayAPIGroup   = "gateway.networking.k8s.io"
	agentgatewayGroup = "agentgateway.dev"
	backendKind       = "AgentgatewayBackend"
	keyGroup          = "group"
	keyKind           = "kind"
	keyName           = "name"
)

// RoleLabel marks every object rendered for one role, for pruning and
// deletion; its value is Role.Key().
const RoleLabel = "takecare.agaetis.fr/role-instance"

// ModelLabel names the platform model a role's model route leads to, so
// that the Ranger finds the routes its per-model Markers target (spec 09).
const ModelLabel = "takecare.agaetis.fr/model"

// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=list;watch;create;patch;delete,namespace=takecare-system
// +kubebuilder:rbac:groups=agentgateway.dev,resources=agentgatewaypolicies;agentgatewaybackends,verbs=get;list;watch;create;patch;delete,namespace=takecare-system

// ListenerName is the Gateway listener every route attaches to (the
// chart's, spec 01).
const ListenerName = "http"

// Gateway is the Gateway the routes attach to, in the operator namespace,
// on its listener ListenerName.
type Gateway struct {
	Name string
}

// Role identifies one role resource and owns its routes.
type Role struct {
	// Kind is the role's short name in paths, for example "doc".
	Kind string
	// Name and Namespace of the role resource.
	Name      string
	Namespace string
	// Owner is the role resource: routes live in its namespace, so they
	// carry an owner reference.
	Owner  metav1.OwnerReference
	Labels map[string]string
}

// Key is the value of RoleLabel.
func (r Role) Key() string { return r.Kind + "." + r.Name }

// MCPPath is the role's route to one connector, as spec 05 names it. It
// holds the role's key, kind and name: the route is the role's identity at
// the gateway (ADR 0008), so roles of different kinds and the same name
// never share a path, whose routes would conflict.
func MCPPath(r Role, connector string) string {
	return fmt.Sprintf("/mcp/%s/%s/%s", r.Namespace, r.Key(), connector)
}

// MCP is the role's route to one connector.
type MCP struct {
	Connector string
	// Backend names the connector's AgentgatewayBackend (spec 05).
	Backend string
	// Tools is the allow-list: the only tools the gateway lets the role call.
	Tools []string
	// CallRule, when set, is a CEL expression every request on the route
	// must satisfy, in a route-level authorization policy of its own: the
	// one place agentgateway shows a call's arguments (mcp.tool.arguments
	// on tools/call), which MCP authorization never sees. It must hold on
	// requests without a tool (initialize, tools/list), which have no
	// mcp.tool. It is rendered behind MCPRequest.
	CallRule string
	// CallNamespaces are the namespaces the call rules rendered on the
	// route since its last proof admit, this one's included: what the next
	// proof must show refused, once taken out of the scope (spec 19 §11).
	// Written on the rule's policy, in the same apply as the rule, as
	// CallNamespacesAnnotation. Not a part of the rule.
	CallNamespaces []string
}

// CallNamespacesAnnotation holds MCP.CallNamespaces on the call rule's
// policy, joined by commas. An annotation leaves the policy's generation as
// it is, so the gateway's verdict on the rule stands when a proof resets
// it.
const CallNamespacesAnnotation = "takecare.agaetis.fr/call-rule-namespaces"

// MCPRequest is what a route-level rule requires before its own body: a
// request the gateway read as MCP JSON-RPC, or one of the two methods the
// MCP client sends that carry no call: GET (the session's standalone
// stream) and DELETE (its close). agentgateway sets the mcp variable only
// on an MCP JSON-RPC POST (CEL variables reference, 1.6.x: "The request
// is an MCP JSON-RPC POST request"; not "for /sse, well-known OAuth
// metadata, or client registration requests"), and mcp.methodName is
// always set then. An MCP route matches its exact path (spec 05), so no
// path below it reaches this rule any more; the guard stays as defense in
// depth, and for a customer's own Gateway: without it, a POST where mcp is
// not set would pass a rule written as !has(mcp.tool) || .... Observed on
// v1.6.0, where the docs are silent: a JSON-RPC batch is not read as MCP
// (refused), and of the paths below a prefix route only
// /client-registration leaves mcp unset. The chart smoke checks the paths
// below the route (404 from the gateway) and PUT and PATCH (refused by the
// rule) at every gateway bump.
const MCPRequest = `(request.method in ["GET", "DELETE"] || has(mcp.methodName))`

// CallsExpression is the route-level expression of a CallRule: the rule,
// on MCP requests only.
func CallsExpression(rule string) string { return MCPRequest + " && (" + rule + ")" }

// MaxExpressionLength is the AgentgatewayPolicy CRD's bound on one
// matchExpressions item (agentgateway v1.7.0: maxLength 16384, counted
// in characters). A route's whole CallsExpression is one item: a longer
// one is refused by the API server, so a caller never sends it.
const MaxExpressionLength = 16384

// CallsPolicyName names the route-level policy of a route's CallRule.
func CallsPolicyName(r Role, connector string) string { return mcpName(r, connector) + "-calls" }

// MCPPolicyName names the policy that holds the allow-list of a role's
// route to a connector (its MCP authorization).
func MCPPolicyName(r Role, connector string) string { return mcpName(r, connector) }

// Names of the generated objects (spec 05): role-<kind>-<role>-a2a,
// role-<kind>-<role>-mcp-<connector> and role-<kind>-<role>-model-<model>,
// where each free name is written as <length>-<name>. A role's kind is a
// constant without "-"; the length says where a name ends, so that no
// name, whatever "-" it holds, reads as another role's, another
// connector's or a suffix: a Doc x with a connector y-mcp-z and a Doc
// x-mcp-y with a connector z get two routes, and a connector named c-calls
// or c-bib never takes the argument rule or the Bib policy of connector c.
func mcpName(r Role, connector string) string { return roleName(r) + "-mcp-" + sized(connector) }
func a2aName(r Role) string                   { return roleName(r) + "-a2a" }
func modelName(r Role, model string) string   { return roleName(r) + "-model-" + sized(model) }

func roleName(r Role) string { return "role-" + r.Kind + "-" + sized(r.Name) }

// sized writes a name after its length in characters.
func sized(name string) string { return strconv.Itoa(len(name)) + "-" + name }

// ModelPath is the role's route to one of the platform's models (spec 01):
// its own path, so that a policy can cap or allow a role's model calls.
// The engine's OpenAI client appends /v1/chat/completions below it.
func ModelPath(r Role, model string) string {
	return fmt.Sprintf("/roles/%s/%s/models/%s", r.Namespace, r.Key(), model)
}

// legacyModelPath is the path of 0.8 and before, without the namespace:
// the route matches it too until 1.0.0-rc.1, so that an agent still
// running its previous render reaches its model during its roll.
func legacyModelPath(r Role, model string) string {
	return fmt.Sprintf("/roles/%s/models/%s", r.Key(), model)
}

// A2ARouteName names a role's A2A route, which its Bib policy targets.
func A2ARouteName(r Role) string { return a2aName(r) }

// IsA2ARoute says whether a route named name, of the role whose RoleLabel
// value is key, is that role's A2A route: its name in this release or the
// one of 0.8, which stands until the carry-over prunes it (legacy.go,
// removed at 1.0.0-rc.1). The Ranger lists them by name (spec 16 §17.1).
func IsA2ARoute(name, key string) bool {
	kind, role, ok := strings.Cut(key, ".")
	if !ok || kind == "" || role == "" {
		return false
	}
	r := Role{Kind: kind, Name: role}
	return name == a2aName(r) || name == legacyA2AName(r)
}

// ModelRoute is the role's route to a model as the gateway's metrics name
// it: "<namespace>/<HTTPRoute>".
func ModelRoute(r Role, model string) string { return r.Namespace + "/" + modelName(r, model) }

// ModelBackend names the platform's backend of a model (spec 01).
func ModelBackend(model string) string { return "model-" + model }

// Expression is the gateway's authorization rule for an allow-list: one
// expression per policy, action Require (spike 001 report §13). An empty
// list allows nothing.
func Expression(tools []string) string {
	if len(tools) == 0 {
		return "false"
	}
	quoted := make([]string, len(tools))
	for i, t := range tools {
		quoted[i] = strconv.Quote(t)
	}
	return "mcp.tool.name in [" + strings.Join(quoted, ", ") + "]"
}

func (r Role) object(gvk schema.GroupVersionKind, name string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	obj.SetName(name)
	obj.SetNamespace(r.Namespace)
	labels := map[string]string{RoleLabel: r.Key(), "app.kubernetes.io/managed-by": apply.FieldOwner}
	maps.Copy(labels, r.Labels)
	obj.SetLabels(labels)
	obj.SetOwnerReferences([]metav1.OwnerReference{r.Owner})
	return obj
}

func (g Gateway) parentRefs() []any {
	return []any{map[string]any{keyGroup: gatewayAPIGroup, keyKind: "Gateway", keyName: g.Name, "sectionName": ListenerName}}
}

// EnsureMCP writes the route and its policies. The policies are written
// before the route: a route never exists without its allow-list. The
// argument rule is applied before the allow-list and deleted after it, so
// an allow-list that admits a tool the rule constrains (get_rules, spec 10
// §8) is never live without the rule, whichever of the two changes.
func EnsureMCP(ctx context.Context, c client.Client, g Gateway, r Role, m MCP) error {
	name := mcpName(r, m.Connector)
	// One field per policy per target: the call rule is a traffic policy of
	// its own on the route, removed when the route no longer carries one.
	calls := r.object(PolicyGVK, CallsPolicyName(r, m.Connector))
	if m.CallRule != "" {
		if len(m.CallNamespaces) > 0 {
			calls.SetAnnotations(map[string]string{CallNamespacesAnnotation: strings.Join(m.CallNamespaces, ",")})
		}
		calls.Object["spec"] = map[string]any{
			"targetRefs": []any{map[string]any{keyGroup: gatewayAPIGroup, keyKind: HTTPRouteGVK.Kind, keyName: name}},
			"traffic": map[string]any{"authorization": map[string]any{
				"action": "Require",
				"policy": map[string]any{"matchExpressions": []any{CallsExpression(m.CallRule)}},
			}},
		}
		if err := apply.Strict(ctx, c, calls); err != nil {
			return fmt.Errorf("apply policy %s: %w", calls.GetName(), err)
		}
	}
	policy := r.object(PolicyGVK, name)
	policy.Object["spec"] = map[string]any{
		"targetRefs": []any{map[string]any{keyGroup: gatewayAPIGroup, keyKind: HTTPRouteGVK.Kind, keyName: name}},
		"backend": map[string]any{"mcp": map[string]any{"authorization": map[string]any{
			"action": "Require",
			"policy": map[string]any{"matchExpressions": []any{Expression(m.Tools)}},
		}}},
	}
	if err := apply.Strict(ctx, c, policy); err != nil {
		return fmt.Errorf("apply policy %s: %w", name, err)
	}
	if m.CallRule == "" {
		if err := c.Delete(ctx, calls); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete policy %s: %w", calls.GetName(), err)
		}
	}
	if err := carryOver(ctx, c, r, legacyMCPName(r, m.Connector), name); err != nil {
		return err
	}
	route := r.object(HTTPRouteGVK, name)
	// Exact: every MCP client of ours uses the route's URL as rendered,
	// with POST, GET and DELETE on that one path (spec 05).
	route.Object["spec"] = g.routeSpec(MCPPath(r, m.Connector), pathExact, m.Backend)
	if err := apply.Strict(ctx, c, route); err != nil {
		return fmt.Errorf("apply route %s: %w", name, err)
	}
	return nil
}

// EnsureA2A writes the backend to the engine's A2A server and the route to
// the role's agent. The route is a PathPrefix on the agent's path, which
// Gateway API matches segment by segment: it covers the agent's path and
// what the engine serves below it (the A2A endpoint and the agent card,
// served under /.well-known/), never anything above it nor a sibling agent
// whose name starts the same. There is no rewrite: the engine's API (agent
// creation included) stays out of reach (ADR 0009), and the path seen by
// the engine is the one it serves (spike 001 report §5.2).
func EnsureA2A(ctx context.Context, c client.Client, g Gateway, r Role, ep engine.Endpoint) error {
	name := a2aName(r)
	backend := r.object(BackendGVK, name)
	backend.Object["spec"] = map[string]any{"a2a": map[string]any{"host": ep.Host, "port": ep.Port}}
	if err := apply.Strict(ctx, c, backend); err != nil {
		return fmt.Errorf("apply backend %s: %w", name, err)
	}
	if err := carryOver(ctx, c, r, legacyA2AName(r), name); err != nil {
		return err
	}
	route := r.object(HTTPRouteGVK, name)
	route.Object["spec"] = g.routeSpec(ep.Path, pathPrefix, name)
	if err := apply.Strict(ctx, c, route); err != nil {
		return fmt.Errorf("apply route %s: %w", name, err)
	}
	return nil
}

// EnsureModel writes the role's route to a model's backend, which the
// platform renders: the backend holds the provider key (ADR 0004), the
// route only says which role calls it.
func EnsureModel(ctx context.Context, c client.Client, g Gateway, r Role, model string) error {
	name := modelName(r, model)
	if err := carryOver(ctx, c, r, legacyModelName(r, model), name); err != nil {
		return err
	}
	route := r.object(HTTPRouteGVK, name)
	labels := route.GetLabels()
	labels[ModelLabel] = model
	route.SetLabels(labels)
	spec := g.routeSpec(ModelPath(r, model), pathPrefix, ModelBackend(model))
	// The carry-over's second match (removed at 1.0.0-rc.1 with legacy.go):
	// the same rule, so the same Bib policy and Ranger caps, on both paths.
	rule := spec["rules"].([]any)[0].(map[string]any)
	rule["matches"] = append(rule["matches"].([]any), map[string]any{"path": map[string]any{"type": pathPrefix, "value": legacyModelPath(r, model)}})
	route.Object["spec"] = spec
	if err := apply.Strict(ctx, c, route); err != nil {
		return fmt.Errorf("apply route %s: %w", name, err)
	}
	return nil
}

// The path match types of our routes: an MCP route's clients use its exact
// URL; an A2A route serves the agent card below it, a model route the
// provider's API paths below it.
const (
	pathExact  = "Exact"
	pathPrefix = "PathPrefix"
)

// routeSpec is an HTTPRoute's spec on the gateway: one path, matched as
// match says, to one agentgateway backend.
func (g Gateway) routeSpec(path, match, backend string) map[string]any {
	return map[string]any{
		"parentRefs": g.parentRefs(),
		"rules": []any{map[string]any{
			"matches":     []any{map[string]any{"path": map[string]any{"type": match, "value": path}}},
			"backendRefs": []any{map[string]any{keyGroup: agentgatewayGroup, keyKind: backendKind, keyName: backend}},
		}},
	}
}

// Prune deletes the role's MCP routes and policies whose connector is not in
// keep and its model routes whose model is not in models; with keep and
// models nil and a2a false it deletes every object of the role. Routes go
// first, so that a route never stands without its policies or its backend:
// no window serves a route without its allow-list or argument rule.
func Prune(ctx context.Context, c client.Client, r Role, keep map[string]bool, models []string, a2a bool) error {
	wanted := map[string]bool{}
	for connector := range keep {
		name := mcpName(r, connector)
		wanted[name], wanted[CallsPolicyName(r, connector)], wanted[name+BibSuffix] = true, true, true
	}
	for _, m := range models {
		wanted[modelName(r, m)], wanted[modelName(r, m)+BibSuffix] = true, true
	}
	if a2a {
		wanted[a2aName(r)], wanted[a2aName(r)+BibSuffix] = true, true
	}
	for _, gvk := range []schema.GroupVersionKind{HTTPRouteGVK, PolicyGVK, BackendGVK} {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		if err := c.List(ctx, list, client.InNamespace(r.Namespace), client.MatchingLabels{RoleLabel: r.Key()}); err != nil {
			return fmt.Errorf("list %s of %s: %w", gvk.Kind, r.Key(), err)
		}
		for i := range list.Items {
			if wanted[list.Items[i].GetName()] {
				continue
			}
			if err := c.Delete(ctx, &list.Items[i]); client.IgnoreNotFound(err) != nil {
				return fmt.Errorf("delete %s %s: %w", gvk.Kind, list.Items[i].GetName(), err)
			}
		}
	}
	return nil
}

// BibSuffix names a route's Bib policy after the route (bib.PolicySuffix,
// ADR 0030): Prune keeps it while its route is kept, and removes it only
// with its route.
const BibSuffix = "-bib"

// MCPRouteName and ModelRouteName name a role's HTTPRoutes, which its Bib
// policies target.
func MCPRouteName(r Role, connector string) string { return mcpName(r, connector) }

// ModelRouteName names a role's route to a model.
func ModelRouteName(r Role, model string) string { return modelName(r, model) }

// NamePrefix starts the name of each of a role's objects: "mcp-",
// "model-" or "a2a" follows it.
func NamePrefix(r Role) string { return roleName(r) + "-" }

// ApplyBib applies a route's Bib policy with the role's labels and owner,
// like the route's other policies.
func ApplyBib(ctx context.Context, c client.Client, r Role, policy *unstructured.Unstructured) error {
	obj := r.object(PolicyGVK, policy.GetName())
	obj.Object["spec"] = policy.Object["spec"]
	if err := apply.Strict(ctx, c, obj); err != nil {
		return fmt.Errorf("apply policy %s: %w", obj.GetName(), err)
	}
	return nil
}

// Kinds lists the kinds this package writes, for the manager's cache.
func Kinds() []schema.GroupVersionKind {
	return []schema.GroupVersionKind{HTTPRouteGVK, PolicyGVK, BackendGVK}
}
