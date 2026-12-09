// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// An MCP server of the operator's namespace that no connector names, no
// ingress policy guards, and whose image is named by tag, run as a
// ServiceAccount bound to cluster-admin and to a Role reading Secrets:
// MCP-01, MCP-03, SUP-01, K8S-02 and K8S-03, read under the operator's own
// Roles (spec 17 §5.1, §5.3, §5.5, §8). A RemoteMCPServer over http to an
// outside host: MCP-02 and MCP-03.
func TestRogueMCPServer(t *testing.T) {
	h := start(t)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		GuardrailCommonSpec: v1alpha1.GuardrailCommonSpec{Level: v1alpha1.LevelPractitioner},
		Masking:             v1alpha1.Masking{Builtins: []v1alpha1.MaskingBuiltin{"PhoneNumber"}},
		Caps:                v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: new(int32(60))}},
	}}))
	const (
		rogue        = "rogue-mcp"
		secretsRole  = "rogue-secrets"
		specDescribe = "description"
	)
	labels := map[string]string{"workload": rogue}
	h.must(h.c.Create(h.ctx, &corev1.Service{Name: rogue, Namespace: operatorNS,
		Spec: corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Name: portMCP, Port: 8080}}}}))
	h.must(h.c.Create(h.ctx, &corev1.Pod{Name: rogue + "-1", Namespace: operatorNS, Labels: labels,
		Spec: corev1.PodSpec{ServiceAccountName: rogue, Containers: []corev1.Container{{Name: "server", Image: "example.invalid/mcp:1.0"}}}}))
	h.must(h.c.Create(h.ctx, &rbacv1.Role{Name: secretsRole, Namespace: operatorNS,
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}}}))
	for name, ref := range map[string]rbacv1.RoleRef{
		secretsRole:   {APIGroup: rbacv1.GroupName, Kind: "Role", Name: secretsRole},
		"rogue-admin": {APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "cluster-admin"},
	} {
		h.must(h.c.Create(h.ctx, &rbacv1.RoleBinding{Name: name, Namespace: operatorNS, RoleRef: ref,
			Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: rogue, Namespace: operatorNS}}}))
	}
	remote := &unstructured.Unstructured{}
	remote.SetGroupVersionKind(remoteMCPServerGVK)
	remote.SetName("plain")
	remote.SetNamespace(engineNS)
	remote.Object["spec"] = map[string]any{specDescribe: "plain", "protocol": "STREAMABLE_HTTP", "url": "http://mcp.example.com/mcp"}
	h.must(h.c.Create(h.ctx, remote))
	h.pisteur(nil)
	p := h.sweptWith("K8S-02 SecretsRead", "K8S-03 ClusterAdmin", "MCP-01 NoIngressPolicy", "MCP-02 SchemeHTTP",
		"MCP-03 NotInConnectors", "MCP-03 NotInConnectors", "SUP-01 TagOnly")
	for _, c := range p.Status.Checks {
		if c.State == v1alpha1.CheckNotImplemented {
			t.Errorf("%s is NotImplemented", c.Check)
		}
	}
	i := slices.IndexFunc(p.Status.Checks, func(c v1alpha1.PisteurCheckStatus) bool { return c.Check == v1alpha1.CheckK8S03 })
	if c := p.Status.Checks[i]; c.State != v1alpha1.CheckFailed ||
		!slices.Equal(c.Reasons, []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorMissing}) {
		t.Errorf("K8S-03: %+v", c)
	}
}
