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

// kindClusterRole is a roleRef's kind naming a ClusterRole.
const kindClusterRole = "ClusterRole"

// account is a ServiceAccount an agent's or an MCP server's pods run as.
type account struct{ namespace, name string }

// rightsChecks runs K8S-01 to K8S-03 on each ServiceAccount an agent's or
// an MCP server's pods run as: over the RoleBindings of its namespace, to a
// Role or a ClusterRole, and over the ClusterRoleBindings (spec 17 §5.3). A
// binding to cluster-admin gives K8S-03 by its roleRef; any other gives
// K8S-01 and K8S-02 the rules of its role, a ClusterRole's as stored (the
// aggregated ones included). ClusterRoles and ClusterRoleBindings are read
// through a kubernetes connector with the readRBAC opt-in; when they could
// not be, the sweep says it as a blind spot and nothing here reads them.
func rightsChecks(inv *Inventory) []v1alpha1.PisteurFinding {
	var out []v1alpha1.PisteurFinding
	for _, sa := range accounts(inv) {
		ref := v1alpha1.ObjectReference{Kind: "ServiceAccount", Namespace: sa.namespace, Name: sa.name}
		var wide, secrets, admin []v1alpha1.FindingEvidence
		grant := func(bref v1alpha1.ObjectReference, roleRef rbacv1.RoleRef, namespace string) {
			var rules []rbacv1.PolicyRule
			switch {
			case roleRef.Kind == kindClusterRole && roleRef.Name == clusterAdmin:
				admin = append(admin, v1alpha1.FindingEvidence{Ref: bref, Field: "roleRef", Reason: v1alpha1.ReasonClusterAdmin})
				return
			case roleRef.Kind == "Role":
				if role := findRole(inv, namespace, roleRef.Name); role != nil {
					rules = role.Rules
				}
			case roleRef.Kind == kindClusterRole && inv.ClusterRBACRead:
				if role := findClusterRole(inv, roleRef.Name); role != nil {
					rules = role.Rules
				}
			}
			for j, rule := range rules {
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
		for i := range inv.RoleBindings {
			rb := &inv.RoleBindings[i]
			if rb.Namespace == sa.namespace && covers(rb.Subjects, rb.Namespace, sa) {
				grant(v1alpha1.ObjectReference{Group: rbacv1.GroupName, Kind: "RoleBinding", Namespace: rb.Namespace, Name: rb.Name}, rb.RoleRef, rb.Namespace)
			}
		}
		for i := range inv.ClusterRoleBindings {
			crb := &inv.ClusterRoleBindings[i]
			if covers(crb.Subjects, "", sa) {
				grant(v1alpha1.ObjectReference{Group: rbacv1.GroupName, Kind: "ClusterRoleBinding", Name: crb.Name}, crb.RoleRef, "")
			}
		}
		out = appendIf(out, v1alpha1.CheckK8S01, ref, wide)
		out = appendIf(out, v1alpha1.CheckK8S02, ref, secrets)
		out = appendIf(out, v1alpha1.CheckK8S03, ref, admin)
	}
	return out
}

// ClusterRolesNeeded are the ClusterRoles, other than cluster-admin, that a
// RoleBinding or a ClusterRoleBinding of the inventory binds to an agent's
// or an MCP server's ServiceAccount: the ones whose rules K8S-01 and K8S-02
// read, each once, sorted.
func ClusterRolesNeeded(inv *Inventory) []string {
	var out []string
	add := func(subjects []rbacv1.Subject, ns string, ref rbacv1.RoleRef) {
		if ref.Kind != kindClusterRole || ref.Name == clusterAdmin || slices.Contains(out, ref.Name) {
			return
		}
		for _, sa := range accounts(inv) {
			if (ns == "" || ns == sa.namespace) && covers(subjects, ns, sa) {
				out = append(out, ref.Name)
				return
			}
		}
	}
	for i := range inv.RoleBindings {
		add(inv.RoleBindings[i].Subjects, inv.RoleBindings[i].Namespace, inv.RoleBindings[i].RoleRef)
	}
	for i := range inv.ClusterRoleBindings {
		add(inv.ClusterRoleBindings[i].Subjects, "", inv.ClusterRoleBindings[i].RoleRef)
	}
	slices.Sort(out)
	return out
}

func covers(subjects []rbacv1.Subject, bindingNS string, sa account) bool {
	return slices.ContainsFunc(subjects, func(s rbacv1.Subject) bool { return binds(s, bindingNS, sa) })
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

func findClusterRole(inv *Inventory, name string) *rbacv1.ClusterRole {
	for i := range inv.ClusterRoles {
		if inv.ClusterRoles[i].Name == name {
			return &inv.ClusterRoles[i]
		}
	}
	return nil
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
