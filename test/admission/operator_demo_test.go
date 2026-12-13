// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package admission

import (
	"context"
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/apply"
)

// demoApps is the demo's app namespace in values-demo.yaml, which the
// policies are rendered from.
const demoApps = "demo-apps"

// TestOperatorDemoScenery: with the demo, the operator writes orders-api's
// configuration in the demo's app namespace (spec 03), with the demo's
// label, and no other ConfigMap there.
func TestOperatorDemoScenery(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	if err := f.admin.Create(ctx, &corev1.Namespace{Name: demoApps}); err != nil {
		t.Fatal(err)
	}
	// The demo's Role grants orders-config by name; this test's operator
	// holds the release's Roles only, so the admin grants ConfigMaps there,
	// without names, for the policy alone to answer.
	grant(t, f, demoApps)
	demo := map[string]string{"takecare.agaetis.fr/demo": "demo", "app.kubernetes.io/part-of": "takecare-demo"}
	if err := apply.Strict(ctx, f.operator, applied(demoApps, "orders-config", demo)); err != nil {
		t.Errorf("the demo app's orders-config applied: %v", err)
	}
	cm := applied(demoApps, "orders-config", demo)
	cm.Data = map[string]string{"DB_HOST": "orders-db-primary"}
	if err := apply.Strict(ctx, f.operator, cm); err != nil {
		t.Errorf("the demo app's orders-config applied again: %v", err)
	}
	refused := map[string]func() error{
		"orders-config without the demo label": func() error {
			return f.operator.Create(ctx, configMap(demoApps, "orders-config-x", nil))
		},
		"another ConfigMap with the demo label": func() error {
			return f.operator.Create(ctx, configMap(demoApps, "other-config", demo))
		},
		"the demo label taken off orders-config": func() error {
			return f.operator.Patch(ctx, configMap(demoApps, "orders-config", nil), mergePatch(`{"metadata":{"labels":{"takecare.agaetis.fr/demo":null}}}`))
		},
		"orders-config in another namespace": func() error {
			return f.operator.Create(ctx, configMap(engineNS, "orders-config", demo))
		},
	}
	for name, try := range refused {
		if err := refusedBy(try(), policyCMs); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// grant gives the operator every write on the ConfigMaps of namespace, and
// waits until RBAC lets it get one: what is refused then is the policy's.
func grant(t *testing.T, f *operatorFixture, namespace string) {
	t.Helper()
	ctx := context.Background()
	role := &rbacv1.Role{
		Name: "test-configmaps", Namespace: namespace,
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get", "create", "patch", "update", "delete"}}},
	}
	rb := binding("test-configmaps", "Role", role.Name, rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "takecare-operator", Namespace: ns})
	rb.Namespace = namespace
	for _, obj := range []client.Object{role, rb} {
		if err := f.admin.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "RBAC grants the ConfigMaps of "+namespace, func() error {
		err := f.operator.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "none"}, &corev1.ConfigMap{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get: %w", err)
	})
}
