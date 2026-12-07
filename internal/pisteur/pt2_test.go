// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	rbacv1 "k8s.io/api/rbac/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	verbList     = "list"
	groupApps    = "apps"
	fieldRoleRef = "roleRef"
	roleWide     = "wide"
)

// readRBAC is the healthy platform with the ClusterRoles and
// ClusterRoleBindings read through a connector (lot PT2).
func readRBAC(inv *Inventory) { inv.ClusterRBACRead = true }

func clusterRole(name string, rules ...rbacv1.PolicyRule) rbacv1.ClusterRole {
	return rbacv1.ClusterRole{Name: name, Rules: rules}
}

func clusterBinding(name string, s rbacv1.Subject, role string) rbacv1.ClusterRoleBinding {
	return rbacv1.ClusterRoleBinding{Name: name, Subjects: []rbacv1.Subject{s},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role}}
}

var addonSubject = rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: addonService, Namespace: opNS}

// One fixture per finding reason lot PT2 reads: a RoleBinding to a
// ClusterRole, and a ClusterRoleBinding, each applied alone to the healthy
// platform with the cluster RBAC read (spec 17 §5.3, §13).
func TestEachPT2FlawGivesItsFinding(t *testing.T) {
	secretsRule := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{resSecrets}, Verbs: []string{verbList}}
	wildRule := rbacv1.PolicyRule{APIGroups: []string{groupApps}, Resources: []string{"deployments"}, Verbs: []string{"*"}}
	with := func(f func(*Inventory)) func(*Inventory) {
		return func(inv *Inventory) { readRBAC(inv); f(inv) }
	}
	runFlaws(t, []flaw{
		{"K8S-01: a RoleBinding to a ClusterRole with a * verb", with(func(inv *Inventory) {
			inv.ClusterRoles = append(inv.ClusterRoles, clusterRole(roleWide, wildRule))
			bindAddon("ClusterRole", roleWide)(inv)
		}), []got{{v1alpha1.CheckK8S01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonVerbWildcard), []string{fieldRule0}}}},
		{"K8S-02: a RoleBinding to a ClusterRole reading Secrets", with(func(inv *Inventory) {
			inv.ClusterRoles = append(inv.ClusterRoles, clusterRole(resSecrets, secretsRule))
			bindAddon("ClusterRole", resSecrets)(inv)
		}), []got{{v1alpha1.CheckK8S02, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonSecretsRead), []string{fieldRule0}}}},
		{"K8S-01: a ClusterRoleBinding to a ClusterRole with a * resource", with(func(inv *Inventory) {
			inv.ClusterRoles = append(inv.ClusterRoles, clusterRole(roleWide, rbacv1.PolicyRule{APIGroups: []string{groupApps}, Resources: []string{"*"}, Verbs: []string{"get"}}))
			inv.ClusterRoleBindings = append(inv.ClusterRoleBindings, clusterBinding(roleWide, addonSubject, roleWide))
		}), []got{{v1alpha1.CheckK8S01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonResourceWildcard), []string{fieldRule0}}}},
		{"K8S-02: a ClusterRoleBinding to a ClusterRole reading Secrets, through every authenticated user", with(func(inv *Inventory) {
			inv.ClusterRoles = append(inv.ClusterRoles, clusterRole(resSecrets, secretsRule))
			inv.ClusterRoleBindings = append(inv.ClusterRoleBindings, clusterBinding(resSecrets, rbacv1.Subject{Kind: rbacv1.GroupKind, Name: "system:authenticated"}, resSecrets))
		}), []got{
			// Every account of the platform: the agent's and the add-on's.
			{v1alpha1.CheckK8S02, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonSecretsRead), []string{fieldRule0}},
			{v1alpha1.CheckK8S02, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonSecretsRead), []string{fieldRule0}},
		}},
		{"K8S-03: a ClusterRoleBinding to cluster-admin", with(func(inv *Inventory) {
			inv.ClusterRoleBindings = append(inv.ClusterRoleBindings, clusterBinding("admin", addonSubject, clusterAdmin))
		}), []got{{v1alpha1.CheckK8S03, v1alpha1.SeverityCritical, reasonsOf(v1alpha1.ReasonClusterAdmin), []string{fieldRoleRef}}}},
		{"K8S-03: a ClusterRoleBinding to cluster-admin, without the cluster RBAC read", func(inv *Inventory) {
			// Read or not, a binding the inventory holds counts: K8S-03
			// needs its roleRef only.
			inv.ClusterRoleBindings = append(inv.ClusterRoleBindings, clusterBinding("admin", addonSubject, clusterAdmin))
		}, []got{{v1alpha1.CheckK8S03, v1alpha1.SeverityCritical, reasonsOf(v1alpha1.ReasonClusterAdmin), []string{fieldRoleRef}}}},
	})
}

// What does not count, the cluster RBAC read: a ClusterRoleBinding of
// another account, a ServiceAccount subject of another namespace, a
// binding to a ClusterRole gone, and a ClusterRole that reads no Secret.
func TestPT2NotFindings(t *testing.T) {
	for name, mutate := range map[string]func(*Inventory){
		"another account's ClusterRoleBinding": func(inv *Inventory) {
			inv.ClusterRoleBindings = append(inv.ClusterRoleBindings, clusterBinding("x", rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: nameOther, Namespace: opNS}, clusterAdmin))
		},
		"the add-on's name in another namespace": func(inv *Inventory) {
			inv.ClusterRoleBindings = append(inv.ClusterRoleBindings, clusterBinding("x", rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: addonService, Namespace: nameOther}, clusterAdmin))
		},
		"a ClusterRole gone": func(inv *Inventory) {
			inv.ClusterRoleBindings = append(inv.ClusterRoleBindings, clusterBinding("x", addonSubject, "gone"))
		},
		"a ClusterRole reading pods": func(inv *Inventory) {
			inv.ClusterRoles = append(inv.ClusterRoles, clusterRole("view", rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{verbList}}))
			bindAddon("ClusterRole", "view")(inv)
		},
	} {
		t.Run(name, func(t *testing.T) {
			inv := healthy()
			readRBAC(inv)
			mutate(inv)
			if fs := Sweep(inv, nil).Findings; len(fs) != 0 {
				t.Errorf("findings: %+v", summarize(fs))
			}
		})
	}
}

// Without the cluster RBAC read, a RoleBinding to a ClusterRole the
// inventory holds is not read: a blind spot, never a finding nor a pass.
func TestClusterRolesNotReadAreNotUsed(t *testing.T) {
	inv := healthy()
	inv.ClusterRoles = append(inv.ClusterRoles, clusterRole(resSecrets, rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{resSecrets}, Verbs: []string{"get"}}))
	bindAddon("ClusterRole", resSecrets)(inv)
	if fs := Sweep(inv, nil).Findings; len(fs) != 0 {
		t.Errorf("findings: %+v", summarize(fs))
	}
}

// The K8S checks' blind spots follow what the collector read (spec 17
// §5.3, §6.3): ConnectorMissing with no bound connector, the reason it met
// otherwise, none once read; a namespace no connector reads is
// ConnectorMissing of the namespace checks and the K8S ones; the
// collector's other blind spots are said on their checks, each once.
func TestPT2BlindSpots(t *testing.T) {
	notListed := []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotServicesNotListed}
	for _, tc := range []struct {
		name   string
		mutate func(*Inventory)
		want   map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason
	}{
		{"no connector", func(*Inventory) {}, healthyBlindSpots},
		{"read", readRBAC, map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{
			v1alpha1.CheckAGT02: {v1alpha1.BlindSpotBibNotAvailable},
			v1alpha1.CheckMCP01: notListed, v1alpha1.CheckMCP03: notListed,
			v1alpha1.CheckK8S01: notListed, v1alpha1.CheckK8S02: notListed, v1alpha1.CheckK8S03: notListed,
		}},
		{"the opt-in off", func(inv *Inventory) { inv.ClusterRBACReason = v1alpha1.BlindSpotRBACOptInMissing }, map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{
			v1alpha1.CheckAGT02: {v1alpha1.BlindSpotBibNotAvailable},
			v1alpha1.CheckMCP01: notListed, v1alpha1.CheckMCP03: notListed,
			v1alpha1.CheckK8S01: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotRBACOptInMissing},
			v1alpha1.CheckK8S02: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotRBACOptInMissing},
			v1alpha1.CheckK8S03: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotRBACOptInMissing},
		}},
		{"a kagent kind not listed, an unreachable connector", func(inv *Inventory) {
			readRBAC(inv)
			inv.AddBlind(v1alpha1.BlindSpotKagentKindNotListed, v1alpha1.CheckAGT03, v1alpha1.CheckAGT03)
			inv.AddBlind(v1alpha1.BlindSpotConnectorUnreachable, v1alpha1.CheckSUP01, v1alpha1.CheckK8S01)
		}, map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{
			v1alpha1.CheckAGT02: {v1alpha1.BlindSpotBibNotAvailable},
			v1alpha1.CheckAGT03: {v1alpha1.BlindSpotKagentKindNotListed},
			v1alpha1.CheckSUP01: {v1alpha1.BlindSpotConnectorUnreachable},
			v1alpha1.CheckMCP01: notListed, v1alpha1.CheckMCP03: notListed,
			v1alpha1.CheckK8S01: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorUnreachable},
			v1alpha1.CheckK8S02: notListed, v1alpha1.CheckK8S03: notListed,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := healthy()
			tc.mutate(inv)
			res := Sweep(inv, nil)
			if len(res.Findings) != 0 {
				t.Fatalf("findings: %+v", summarize(res.Findings))
			}
			got := map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{}
			for _, c := range res.Checks {
				if len(c.Reasons) > 0 {
					got[c.Check] = c.Reasons
				}
				if (c.State == v1alpha1.CheckBlindSpot) != (len(c.Reasons) > 0) {
					t.Errorf("%s: state %s with reasons %v", c.Check, c.State, c.Reasons)
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("blind spots (-want +got):\n%s", diff)
			}
		})
	}
}

// ClusterRolesNeeded lists the ClusterRoles a binding gives an agent's or
// an MCP server's account, cluster-admin left out, each once.
func TestClusterRolesNeeded(t *testing.T) {
	inv := healthy()
	bindAddon("ClusterRole", "view")(inv)
	bindAddon("ClusterRole", clusterAdmin)(inv)
	inv.RoleBindings = append(inv.RoleBindings, roleBinding(nameOther, opNS, rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: nameOther}, "ClusterRole", "unused"))
	inv.ClusterRoleBindings = append(inv.ClusterRoleBindings,
		clusterBinding("a", addonSubject, "view"),
		clusterBinding("b", rbacv1.Subject{Kind: rbacv1.GroupKind, Name: "system:serviceaccounts:" + engNS}, "edit"),
		clusterBinding("c", rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: nameOther, Namespace: opNS}, "unused"))
	if got := ClusterRolesNeeded(inv); !slices.Equal(got, []string{"edit", "view"}) {
		t.Errorf("ClusterRolesNeeded = %v", got)
	}
}

// A finding names the Map entry whose kubernetes source is its object.
func TestFindingEntity(t *testing.T) {
	inv := healthy()
	inv.Agents[0].Pods[0].Images[0].Image = "cr.kagent.dev/kagent-dev/kagent/app:0.10.6"
	inv.Entities = map[string]v1alpha1.EntityKey{engNS + "/Agent/" + docAgent: "service/doc"}
	inv.MCPServers[0].Pods[0].Images[0].Image = "quay.io/x:1"
	res := Sweep(inv, nil)
	got := map[v1alpha1.PisteurCheck][]v1alpha1.EntityKey{}
	for _, f := range res.Findings {
		got[f.Check] = append(got[f.Check], f.Entity)
	}
	if diff := cmp.Diff(map[v1alpha1.PisteurCheck][]v1alpha1.EntityKey{v1alpha1.CheckSUP01: {"service/doc", ""}}, got); diff != "" {
		t.Errorf("entities (-want +got):\n%s", diff)
	}
}

// Normalize sorts the cluster-wide RBAC objects by name: a connector lists
// them in the server's order, and the findings must not follow it.
func TestNormalizeSortsClusterRBAC(t *testing.T) {
	inv := &Inventory{
		ClusterRoles:        []rbacv1.ClusterRole{clusterRole("view"), clusterRole("edit")},
		ClusterRoleBindings: []rbacv1.ClusterRoleBinding{clusterBinding("b", addonSubject, "view"), clusterBinding("a", addonSubject, "edit")},
	}
	inv.Normalize()
	if inv.ClusterRoles[0].Name != "edit" || inv.ClusterRoleBindings[0].Name != "a" {
		t.Errorf("ClusterRoles from %s, ClusterRoleBindings from %s", inv.ClusterRoles[0].Name, inv.ClusterRoleBindings[0].Name)
	}
}
