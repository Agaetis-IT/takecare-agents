// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	runbooksMCP  = "https://runbooks.shop.example.internal/mcp"
	addonKube    = "kubernetes"
	wantURLShape = "should match '^(https://"
	wantDigests  = "toolsDigests"
)

func equipmentDigest(c string) v1alpha1.EquipmentDigest {
	return v1alpha1.EquipmentDigest("sha256:" + strings.Repeat(c, 64))
}

// equipmentList is spec 18 §3.1's example.
func equipmentList(name string) *v1alpha1.TakeCareEquipmentList {
	l := &v1alpha1.TakeCareEquipmentList{
		Spec: v1alpha1.TakeCareEquipmentListSpec{
			MCPServers: []v1alpha1.EquipmentMCPServer{
				{Name: addonKube, Addon: addonKube, ToolsDigests: []v1alpha1.EquipmentDigest{equipmentDigest("a")}},
				{Name: "shop-runbooks", URL: runbooksMCP, ToolsDigests: []v1alpha1.EquipmentDigest{equipmentDigest("b")},
					Image: "registry.example.com/runbooks-mcp@sha256:" + strings.Repeat("7", 64)},
			},
			Instructions: []v1alpha1.EquipmentInstructions{
				{Role: v1alpha1.EquipmentRoleDoc, Digests: []v1alpha1.EquipmentDigest{equipmentDigest("c")}},
				{Role: v1alpha1.EquipmentRoleIntendant, Digests: []v1alpha1.EquipmentDigest{equipmentDigest("d")}},
			},
		},
	}
	l.Name = name
	return l
}

// Spec 18 §3.1 and §7.1: the equipment list's CEL and schema rules.
func TestEquipmentListValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCareEquipmentList)
		want   string
	}{
		{"spec 18's list", func(*v1alpha1.TakeCareEquipmentList) {}, ""},
		{"an empty list", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec = v1alpha1.TakeCareEquipmentListSpec{} }, ""},
		{"Enforce", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.Enforcement = v1alpha1.EnforcementEnforce }, ""},
		{"another enforcement", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.Enforcement = "Off" }, wantUnsupported},
		{"a name other than main", func(l *v1alpha1.TakeCareEquipmentList) { l.Name = "backup" }, "the equipment list is named main"},
		{"addon and url", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[0].URL = runbooksMCP }, "set exactly one of addon and url"},
		{"neither addon nor url", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[0].Addon = "" }, "set exactly one of addon and url"},
		{"an addon twice", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].URL, l.Spec.MCPServers[1].Addon = "", addonKube
		}, "an addon is listed once"},
		{"a url twice", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[0].Addon, l.Spec.MCPServers[0].URL = "", runbooksMCP
		}, "a url is listed once"},
		{"a name twice", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[1].Name = addonKube }, wantDuplicate},
		{"a name that is not a DNS label", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[0].Name = "Kube_1" }, "name"},
		{"an http URL outside the cluster", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].URL = "http://runbooks.shop.example.internal/mcp"
		}, wantURLShape},
		{"an http URL to a .svc host", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].URL = "http://runbooks.tools.svc.cluster.local:8080/mcp"
		}, ""},
		{"a URL with a query", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[1].URL = runbooksMCP + "?a=1" }, wantURLShape},
		{"a URL with a fragment", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[1].URL = runbooksMCP + "#x" }, wantURLShape},
		{"a URL with credentials", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].URL = "https://u:p@runbooks.shop.example.internal/mcp"
		}, wantURLShape},
		{"a malformed digest", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[0].ToolsDigests = []v1alpha1.EquipmentDigest{equipmentDigest("A")}
		}, wantDigests},
		{"no digest", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[0].ToolsDigests = nil }, wantDigests},
		{"five digests", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[0].ToolsDigests = []v1alpha1.EquipmentDigest{equipmentDigest("1"), equipmentDigest("2"), equipmentDigest("3"), equipmentDigest("4"), equipmentDigest("5")}
		}, wantDigests},
		{"a digest twice", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[0].ToolsDigests = []v1alpha1.EquipmentDigest{equipmentDigest("a"), equipmentDigest("a")}
		}, "a digest is listed once in its entry"},
		{"an image by tag", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].Image = "registry.example.com/runbooks-mcp:1.2"
		}, "image"},
		{"a role twice", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.Instructions[1].Role = v1alpha1.EquipmentRoleDoc
		}, wantDuplicate},
		{"another role", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.Instructions[1].Role = "Ranger" }, wantUnsupported},
		{"an instruction digest twice", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.Instructions[0].Digests = []v1alpha1.EquipmentDigest{equipmentDigest("c"), equipmentDigest("c")}
		}, "a digest is listed once in its entry"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := equipmentList("main")
			tt.mutate(l)
			checkError(t, create(t, l), tt.want)
		})
	}
}

// The enforcement defaults to Audit (spec 18 §5.4).
func TestEquipmentListDefaultsToAudit(t *testing.T) {
	l := equipmentList("main")
	if err := create(t, l); err != nil {
		t.Fatal(err)
	}
	if l.Spec.Enforcement != v1alpha1.EnforcementAudit {
		t.Errorf("enforcement %q, want Audit", l.Spec.Enforcement)
	}
}
