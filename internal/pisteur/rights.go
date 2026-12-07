// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"cmp"
	"fmt"
	"slices"

	rbacv1 "k8s.io/api/rbac/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// clusterAdmin is the ClusterRole K8S-03 looks for by roleRef.
const clusterAdmin = "cluster-admin"

// account is a ServiceAccount an agent's or an MCP server's pods run as.
type account struct{ namespace, name string }

// rightsChecks runs K8S-01 to K8S-03 on each ServiceAccount an agent's or
// an MCP server's pods run as, over the RoleBindings of its namespace:
// a binding to a Role gives K8S-01 and K8S-02 its rules, a binding to
// cluster-admin gives K8S-03. A binding to any other ClusterRole, and every
// ClusterRoleBinding, are not read before lot PT2: a blind spot, said by
// the sweep (spec 17 §5.3).
func rightsChecks(inv *Inventory) []v1alpha1.PisteurFinding {
	var out []v1alpha1.PisteurFinding
	for _, sa := range accounts(inv) {
		ref := v1alpha1.ObjectReference{Kind: "ServiceAccount", Namespace: sa.namespace, Name: sa.name}
		var wide, secrets, admin []v1alpha1.FindingEvidence
		for i := range inv.RoleBindings {
			rb := &inv.RoleBindings[i]
			if rb.Namespace != sa.namespace || !slices.ContainsFunc(rb.Subjects, func(s rbacv1.Subject) bool { return binds(s, rb.Namespace, sa) }) {
				continue
			}
			bref := v1alpha1.ObjectReference{Group: rbacv1.GroupName, Kind: "RoleBinding", Namespace: rb.Namespace, Name: rb.Name}
			switch {
			case rb.RoleRef.Kind == "ClusterRole" && rb.RoleRef.Name == clusterAdmin:
				admin = append(admin, v1alpha1.FindingEvidence{Ref: bref, Field: "roleRef", Reason: v1alpha1.ReasonClusterAdmin})
			case rb.RoleRef.Kind == "Role":
				role := findRole(inv, rb.Namespace, rb.RoleRef.Name)
				if role == nil {
					continue
				}
				for j, rule := range role.Rules {
					field := fmt.Sprintf("roleRef.rules[%d]", j)
					if slices.Contains(rule.Verbs, rbacv1.VerbAll) {
						wide = append(wide, v1alpha1.FindingEvidence{Ref: bref, Field: field, Reason: v1alpha1.ReasonVerbWildcard})
					}
					if slices.Contains(rule.Resources, rbacv1.ResourceAll) {
						wide = append(wide, v1alpha1.FindingEvidence{Ref: bref, Field: field, Reason: v1alpha1.ReasonResourceWildcard})
					}
					if readsSecrets(rule) {
						secrets = append(secrets, v1alpha1.FindingEvidence{Ref: bref, Field: field, Reason: v1alpha1.ReasonSecretsRead})
					}
				}
			}
		}
		out = appendIf(out, v1alpha1.CheckK8S01, ref, wide)
		out = appendIf(out, v1alpha1.CheckK8S02, ref, secrets)
		out = appendIf(out, v1alpha1.CheckK8S03, ref, admin)
	}
	return out
}

// accounts are the ServiceAccounts the agents' and the MCP servers' pods
// run as, each once, sorted.
func accounts(inv *Inventory) []account {
	var out []account
	add := func(pods []Pod) {
		for _, p := range pods {
			name := p.ServiceAccount
			if name == "" {
				name = "default"
			}
			if a := (account{p.Namespace, name}); !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	for i := range inv.Agents {
		add(inv.Agents[i].Pods)
	}
	for i := range inv.MCPServers {
		add(inv.MCPServers[i].Pods)
	}
	slices.SortFunc(out, func(a, b account) int {
		return cmp.Or(cmp.Compare(a.namespace, b.namespace), cmp.Compare(a.name, b.name))
	})
	return out
}

// binds says whether a binding's subject covers a ServiceAccount, as the
// API server's RBAC authorizer reads it: the account itself (its namespace
// the binding's when the subject names none), its user name, or a group
// every ServiceAccount, those of its namespace, or every authenticated
// user belongs to.
func binds(s rbacv1.Subject, bindingNS string, sa account) bool {
	switch s.Kind {
	case rbacv1.ServiceAccountKind:
		ns := cmp.Or(s.Namespace, bindingNS)
		return s.Name == sa.name && ns == sa.namespace
	case rbacv1.UserKind:
		return s.Name == "system:serviceaccount:"+sa.namespace+":"+sa.name
	case rbacv1.GroupKind:
		return s.Name == "system:serviceaccounts" || s.Name == "system:serviceaccounts:"+sa.namespace || s.Name == "system:authenticated"
	}
	return false
}

func findRole(inv *Inventory, namespace, name string) *rbacv1.Role {
	for i := range inv.Roles {
		if inv.Roles[i].Namespace == namespace && inv.Roles[i].Name == name {
			return &inv.Roles[i]
		}
	}
	return nil
}

// readsSecrets is K8S-02's rule: get, list or watch (or every verb) on
// secrets (or every resource), in the core group or every group, with or
// without resourceNames.
func readsSecrets(r rbacv1.PolicyRule) bool {
	group := slices.Contains(r.APIGroups, "") || slices.Contains(r.APIGroups, rbacv1.APIGroupAll)
	resource := slices.Contains(r.Resources, "secrets") || slices.Contains(r.Resources, rbacv1.ResourceAll)
	verb := slices.ContainsFunc(r.Verbs, func(v string) bool {
		return v == "get" || v == "list" || v == "watch" || v == rbacv1.VerbAll
	})
	return group && resource && verb
}
