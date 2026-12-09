// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The pattern and the length the collector checks a Map's key with
// (v1alpha1.EntityKey.Valid) are the ones the generated CRD gives a
// finding's entity, and Valid refuses what the API server would: a key
// that passes one and not the other would have the status write refused.
func TestEntityKeyAgreesWithTheCRD(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "crd", "takecare.agaetis.fr_takecarepisteurs.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var tree any
	if err := yaml.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	seen := 0
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if e, ok := v["entity"].(map[string]any); ok && e["type"] == "string" {
				seen++
				if e["pattern"] != v1alpha1.EntityKeyPattern || e["maxLength"] != float64(v1alpha1.EntityKeyMaxLength) {
					t.Errorf("the CRD's entity: pattern %v, maxLength %v", e["pattern"], e["maxLength"])
				}
			}
			for _, x := range v {
				walk(x)
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(tree)
	if seen == 0 {
		t.Fatal("no entity field found in the Pisteur's CRD")
	}
	long := v1alpha1.EntityKey("service/" + strings.Repeat("a", v1alpha1.EntityKeyMaxLength))
	for key, want := range map[v1alpha1.EntityKey]bool{
		"service/billing": true, "runbook/billing.restart": true,
		"agent/refund": false, "Service/billing": false, "service/": false, "service/a\nb": false, "": false, long: false,
	} {
		if key.Valid() != want {
			t.Errorf("%q valid: %t, want %t", key, !want, want)
		}
	}
}
