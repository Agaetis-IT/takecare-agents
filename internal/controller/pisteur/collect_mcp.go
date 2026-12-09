// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

// The rights the K8S, MCP and supply-chain checks read in TakeCare's two
// namespaces (spec 17 §8): the pods of the operator's namespace (the
// add-ons), their variables' values dropped by the cache's transform as
// the engine's are; the Roles and RoleBindings of both.
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch,namespace=takecare-system
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch,namespace=takecare-system
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch,namespace=kagent

var remoteMCPServerGVK = schema.GroupVersionKind{Group: kagentGroup, Version: kagentVersion, Kind: "RemoteMCPServer"}

// The label and the port name by which a Service says it serves MCP
// (spec 17 §5).
const (
	labelMCPServer = "takecare.agaetis.fr/mcp-server"
	portMCP        = "mcp"
	kindService    = "Service"
)

// collectMCPServers reads the MCP servers of TakeCare's namespaces: the
// Services of the operator's namespace a connector names or that say they
// serve MCP, with the pods they select, and the engine's RemoteMCPServers.
// The engine's Services are not listed (spec 17 §8): a blind spot the
// sweep says.
func (r *Reconciler) collectMCPServers(ctx context.Context, inv *pisteur.Inventory, services []corev1.Service) error {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(r.OperatorNamespace)); err != nil {
		return fmt.Errorf("list the pods of %s: %w", r.OperatorNamespace, err)
	}
	selected := func(s *corev1.Service) []pisteur.Pod {
		if len(s.Spec.Selector) == 0 {
			return nil
		}
		sel := labels.SelectorFromSet(s.Spec.Selector)
		var out []pisteur.Pod
		for i := range pods.Items {
			if sel.Matches(labels.Set(pods.Items[i].Labels)) {
				out = append(out, pisteur.NewPod(&pods.Items[i]))
			}
		}
		return out
	}
	byName := map[string]*corev1.Service{}
	named := pisteur.ConnectorServices(inv)
	for i := range services {
		s := &services[i]
		byName[s.Name] = s
		field := mcpField(s)
		if field == "" && named[s.Name] == "" {
			continue
		}
		inv.MCPServers = append(inv.MCPServers, pisteur.MCPServer{
			Ref:   v1alpha1.ObjectReference{Kind: kindService, Namespace: s.Namespace, Name: s.Name},
			Field: field, Connector: named[s.Name], Pods: selected(s),
		})
	}
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(remoteMCPServerGVK.GroupVersion().WithKind(remoteMCPServerGVK.Kind + "List"))
	if err := r.List(ctx, list, client.InNamespace(r.EngineNamespace)); err != nil {
		return fmt.Errorf("list the RemoteMCPServers: %w", err)
	}
	for _, o := range list.Items {
		raw, _, _ := unstructured.NestedString(o.Object, "spec", "url")
		// A server on an agent's Bib sidecar reaches the gateway on the
		// same path (ADR 0030): its connector is read from that path.
		seen, _ := pisteur.ThroughBib(inv, o.GetName(), raw)
		s := pisteur.MCPServer{
			Ref: v1alpha1.ObjectReference{Group: kagentGroup, Kind: remoteMCPServerGVK.Kind, Namespace: o.GetNamespace(), Name: o.GetName()},
			URL: raw, Field: "spec.url", Connector: pisteur.ConnectorOf(inv, seen, named),
		}
		// A server reached straight at a Service of the operator's
		// namespace: its pods are read. The gateway is not an MCP server:
		// a route through it reaches a connector's, checked as such.
		if svc, ns, ok := pisteur.ServiceOf(raw); ok && ns == r.OperatorNamespace && byName[svc] != nil && !viaGateway(inv, svc) {
			s.Pods = selected(byName[svc])
		}
		inv.MCPServers = append(inv.MCPServers, s)
	}
	return nil
}

// viaGateway says whether a Service is the gateway's.
func viaGateway(inv *pisteur.Inventory, svc string) bool {
	if inv.Platform == nil {
		return false
	}
	name, _, ok := pisteur.ServiceOf(inv.Platform.GatewayURL)
	return ok && name == svc
}

// mcpField is the path by which a Service says it serves MCP: a port named
// mcp, or the label; empty when it says neither.
func mcpField(s *corev1.Service) string {
	if slices.ContainsFunc(s.Spec.Ports, func(p corev1.ServicePort) bool { return p.Name == portMCP }) {
		return "spec.ports[" + portMCP + "]"
	}
	if s.Labels[labelMCPServer] == "true" {
		return "metadata.labels[" + labelMCPServer + "]"
	}
	return ""
}

// collectRBAC reads the Roles and RoleBindings of TakeCare's two
// namespaces.
func (r *Reconciler) collectRBAC(ctx context.Context, inv *pisteur.Inventory) error {
	for _, ns := range []string{r.OperatorNamespace, r.EngineNamespace} {
		var roles rbacv1.RoleList
		if err := r.List(ctx, &roles, client.InNamespace(ns)); err != nil {
			return fmt.Errorf("list the Roles of %s: %w", ns, err)
		}
		inv.Roles = append(inv.Roles, roles.Items...)
		var bindings rbacv1.RoleBindingList
		if err := r.List(ctx, &bindings, client.InNamespace(ns)); err != nil {
			return fmt.Errorf("list the RoleBindings of %s: %w", ns, err)
		}
		inv.RoleBindings = append(inv.RoleBindings, bindings.Items...)
	}
	return nil
}
