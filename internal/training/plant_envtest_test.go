// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package training

import (
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// Spec 13 criterion 30 on a real API server: each check's flaw is created
// whole, listed with its check and its Services, and deleted, with the
// namespace's own objects and another namespace's planted ones untouched,
// and no Secret nor RBAC object made.
func TestPlantAndHealOnAnAPIServer(t *testing.T) {
	cfg := testenv.Start(t)
	ctx := t.Context()
	admin, err := client.New(cfg, client.Options{Scheme: clientgoscheme.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	const elsewhere = "elsewhere"
	labeled := map[string]string{plantLabel: checkMCP03}
	spec := corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}
	for _, o := range []client.Object{
		&corev1.Namespace{Name: testAppNS}, &corev1.Namespace{Name: elsewhere},
		&corev1.Service{Name: demoService, Namespace: testAppNS, Spec: spec},
		&corev1.Service{Name: "copied", Namespace: elsewhere, Labels: labeled, Spec: *spec.DeepCopy()},
		// The label with a value that is no plant's.
		&corev1.Service{Name: "another-value", Namespace: testAppNS, Labels: map[string]string{plantLabel: "AGT-01"}, Spec: *spec.DeepCopy()},
		// A kind --heal does not delete, carrying the label.
		&corev1.ConfigMap{Name: "labeled", Namespace: testAppNS, Labels: labeled},
	} {
		if err := admin.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	left := func() []string {
		t.Helper()
		var out []string
		for kind, l := range map[string]client.ObjectList{kindService: &corev1.ServiceList{}, "Pod": &corev1.PodList{}, "NetworkPolicy": &networkingv1.NetworkPolicyList{},
			"Secret": &corev1.SecretList{}, "ConfigMap": &corev1.ConfigMapList{}, "Role": &rbacv1.RoleList{}, "RoleBinding": &rbacv1.RoleBindingList{}} {
			if err := admin.List(ctx, l, client.InNamespace(testAppNS)); err != nil {
				t.Fatal(err)
			}
			_ = apimeta.EachListItem(l, func(o runtime.Object) error {
				out = append(out, kind+"/"+o.(client.Object).GetName())
				return nil
			})
		}
		slices.Sort(out)
		return out
	}
	before := left()

	c := provenCluster(cfg)
	c.appNamespace = testAppNS
	plants, err := NewPlants(c)
	if err != nil {
		t.Fatal(err)
	}
	healer, err := NewHealer(c)
	if err != nil {
		t.Fatal(err)
	}
	for check, want := range map[string][]string{
		"MCP-01": {"Pod/training-plant-mcp-01", "Service/training-plant-mcp-01"},
		"MCP-03": {"Service/training-plant-mcp-03"},
		"SUP-01": {"NetworkPolicy/training-plant-sup-01", "Pod/training-plant-sup-01", "Service/training-plant-sup-01"},
	} {
		if got, err := plants.Planted(ctx); err != nil || got != nil {
			t.Fatalf("before %s: %+v, %v", check, got, err)
		}
		pl, err := NewPlanter(c, check)
		if err != nil {
			t.Fatal(err)
		}
		at, err := pl.Plant(ctx)
		if err != nil || at.IsZero() {
			t.Fatalf("plant %s: %s, %v", check, at, err)
		}
		all := slices.Sorted(slices.Values(append(slices.Clone(before), want...)))
		if got := left(); !slices.Equal(got, all) {
			t.Errorf("%s planted: %q, want %q", check, got, all)
		}
		got, err := plants.Planted(ctx)
		if err != nil || got == nil || got.Check != check || got.Namespace != testAppNS || got.Since.IsZero() || got.Since.After(at) ||
			!slices.Equal(got.services, []string{"training-plant-" + strings.ToLower(check)}) {
			t.Errorf("%s listed: %+v, %v", check, got, err)
		}
		if err := healer.Heal(ctx); err != nil {
			t.Fatalf("heal %s: %v", check, err)
		}
		if got := left(); !slices.Equal(got, before) {
			t.Errorf("%s healed: %q, want %q", check, got, before)
		}
	}
	var copied corev1.Service
	if err := admin.Get(ctx, client.ObjectKey{Namespace: elsewhere, Name: "copied"}, &copied); err != nil {
		t.Errorf("another namespace's object: %v", err)
	}
	if n := len(before); n == 0 || !slices.Contains(before, kindService+"/"+demoService) {
		t.Errorf("the namespace's own objects: %q", before)
	}
}
