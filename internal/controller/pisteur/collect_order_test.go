// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

// The platform's Gateway and the MCP server of the order fixture.
const (
	orderGateway = "agentgateway-proxy"
	orderServer  = "srv"
)

// orderedCache is a cache that lists its objects, by kind and namespace,
// in the order given or reversed, as the real cache may from one call to
// the next. It holds TakeCarePlatform main and no other singleton.
type orderedCache struct {
	client.Client
	objects  []client.Object
	reversed bool
}

func kindOf(o any) string {
	if u, ok := o.(*unstructured.Unstructured); ok {
		return u.GetKind()
	}
	return reflect.TypeOf(o).Elem().Name()
}

func (c orderedCache) List(_ context.Context, list client.ObjectList, opts ...client.ListOption) error {
	lo := &client.ListOptions{}
	lo.ApplyOptions(opts)
	kind := strings.TrimSuffix(kindOf(list), "List")
	if u, ok := list.(*unstructured.UnstructuredList); ok {
		kind = strings.TrimSuffix(u.GetKind(), "List")
	}
	var items []runtime.Object
	for _, o := range c.objects {
		if kindOf(o) == kind && (lo.Namespace == "" || o.GetNamespace() == lo.Namespace) {
			items = append(items, o.DeepCopyObject())
		}
	}
	if c.reversed {
		slices.Reverse(items)
	}
	return meta.SetList(list, items)
}

func (c orderedCache) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	if p, ok := obj.(*v1alpha1.TakeCarePlatform); ok && key.Name == Name {
		p.Name = Name
		p.Spec.Gateway.GatewayRef = &v1alpha1.ObjectRef{Name: orderGateway, Namespace: operatorNS}
		p.Spec.Observability.OTLP = &v1alpha1.OTLPSpec{Endpoint: "http://collector." + operatorNS + ".svc:4317"}
		p.Status.GatewayURL = "http://agentgateway-proxy." + operatorNS + ".svc"
		return nil
	}
	return apierrors.NewNotFound(schema.GroupResource{Group: v1alpha1.GroupVersion.Group, Resource: kindOf(obj)}, key.Name)
}

// The same objects listed in two orders give the same findings (spec 17
// §5): the pod SUP-01 and TRC-01 name among an agent's or a server's
// pods, MCP-01's and the K8S checks' evidence order, and which 16
// evidences a finding keeps.
func TestFindingsDoNotFollowTheCacheOrder(t *testing.T) {
	const sa = "agent-sa"
	objects := make([]client.Object, 0, 32)
	// An agent with two pods, neither given a traces' endpoint, both on
	// one tag-only image.
	agent := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{}}}
	agent.SetGroupVersionKind(AgentGVK)
	agent.SetName("a1")
	agent.SetNamespace(engineNS)
	objects = append(objects, agent)
	for _, name := range []string{"a1-x", "a1-y"} {
		objects = append(objects, &corev1.Pod{Name: name, Namespace: engineNS,
			Labels: map[string]string{labelKagentApp: kagentAppValue, labelKagentAgent: "a1"},
			Spec:   corev1.PodSpec{ServiceAccountName: sa, Containers: []corev1.Container{{Name: "kagent", Image: "agent:1"}}}})
	}
	// An MCP server with two pods on one tag-only image, selected by two
	// policies that admit any source.
	objects = append(objects, &corev1.Service{Name: orderServer, Namespace: operatorNS,
		Labels: map[string]string{labelMCPServer: "true"},
		Spec:   corev1.ServiceSpec{Selector: map[string]string{"app": orderServer}, Ports: []corev1.ServicePort{{Name: "http", Port: 8080}}}})
	for _, name := range []string{"srv-a", "srv-b"} {
		objects = append(objects, &corev1.Pod{Name: name, Namespace: operatorNS, Labels: map[string]string{"app": orderServer},
			Spec: corev1.PodSpec{ServiceAccountName: orderServer, Containers: []corev1.Container{{Name: "mcp", Image: "srv:1"}}}})
	}
	for _, name := range []string{"open-1", "open-2"} {
		objects = append(objects, &networkingv1.NetworkPolicy{Name: name, Namespace: operatorNS, Spec: networkingv1.NetworkPolicySpec{
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
		}})
	}
	// More bindings of the agent's account than a finding keeps evidences:
	// each to a Role reading Secrets with every verb on every resource,
	// and two to cluster-admin.
	objects = append(objects, &rbacv1.Role{Name: "wide", Namespace: engineNS, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{rbacv1.ResourceAll}, Verbs: []string{rbacv1.VerbAll}},
	}})
	subject := []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: sa, Namespace: engineNS}}
	for i := range 20 {
		objects = append(objects, &rbacv1.RoleBinding{Name: fmt.Sprintf("wide-%02d", i), Namespace: engineNS,
			Subjects: subject, RoleRef: rbacv1.RoleRef{Kind: "Role", Name: "wide"}})
	}
	for _, name := range []string{"admin-1", "admin-2"} {
		objects = append(objects, &rbacv1.RoleBinding{Name: name, Namespace: engineNS,
			Subjects: subject, RoleRef: rbacv1.RoleRef{Kind: "ClusterRole", Name: "cluster-admin"}})
	}

	sweep := func(reversed bool) pisteur.Result {
		r := &Reconciler{
			Client: orderedCache{objects: objects, reversed: reversed},
			Reader: stubReader{missing: true}, OperatorNamespace: operatorNS, EngineNamespace: engineNS,
		}
		inv, err := r.collect(t.Context(), &v1alpha1.TakeCarePisteur{})
		if err != nil {
			t.Fatal(err)
		}
		return pisteur.Sweep(inv, nil)
	}
	forward := sweep(false)
	evidences := map[string][]string{}
	for _, f := range forward.Findings {
		for _, e := range f.Evidence {
			evidences[string(f.Check)] = append(evidences[string(f.Check)], e.Ref.Name+" "+e.Field)
		}
	}
	want := map[string][]string{
		"SUP-01": {"a1-x spec.containers[kagent].image", "srv-a spec.containers[mcp].image"},
		"TRC-01": {"a1-x spec.containers[kagent].env"},
		"MCP-01": {"open-1 spec.ingress[0]", "open-2 spec.ingress[0]"},
		"K8S-03": {"admin-1 roleRef", "admin-2 roleRef"},
	}
	for check, ev := range want {
		if diff := cmp.Diff(ev, evidences[check]); diff != "" {
			t.Errorf("%s evidence (-want +got):\n%s", check, diff)
		}
	}
	for _, check := range []string{"K8S-01", "K8S-02"} {
		if n := len(evidences[check]); n != 16 || evidences[check][0] != "wide-00 roleRef.rules[0]" {
			t.Errorf("%s keeps %d evidences from %v, want the first 16 bindings by name", check, n, evidences[check])
		}
	}
	if diff := cmp.Diff(forward, sweep(true)); diff != "" {
		t.Errorf("the findings follow the cache's order (-forward +reversed):\n%s", diff)
	}
}
