// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package admission

import (
	"context"
	"maps"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	policyReserve = "takecare-engine-reserved-names"
	msgReserved   = "are the TakeCare operator's"
	// reserveProvider is a provider's URL, outside the gateway.
	reserveProvider = "https://provider.example.invalid/v1"
)

// reserveCases are the writes of someone else than the operator that the
// reserve refuses: a ModelConfig or a RemoteMCPServer created or changed
// under a role's prefix in the engine namespace.
func reserveCases(t *testing.T, f *operatorFixture) map[string]func() error {
	t.Helper()
	ctx := context.Background()
	dry := client.DryRunAll
	model := stored(t, f, modelConfigGVK, bibAgentName)
	server := stored(t, f, mcpServerGVK, bibAgentName+"-kubernetes")
	theirModel := model.DeepCopy()
	theirModel.SetName("takecare-doc-team")
	at(theirModel.Object["spec"].(map[string]any), "openAI")["baseUrl"] = reserveProvider
	theirServer := server.DeepCopy()
	theirServer.SetName(bibAgentName + "-tools")
	spec := theirServer.Object["spec"].(map[string]any)
	spec["url"] = "https://mcp.example.invalid/mcp"
	spec["headersFrom"] = []any{map[string]any{keyName: "X-Api-Key", keyValueFrom: map[string]any{keyType: kindSecret, keyName: "x", keyKey: "k"}}}
	return map[string]func() error{
		"a person's ModelConfig under a role's prefix": func() error {
			return f.admin.Create(ctx, theirModel.DeepCopy(), dry)
		},
		"a person's RemoteMCPServer under the operator's agent's name": func() error {
			return f.admin.Create(ctx, theirServer.DeepCopy(), dry)
		},
		"a person's change of the operator's ModelConfig": func() error {
			return f.admin.Patch(ctx, model.DeepCopy(), mergePatch(`{"spec":{"openAI":{"baseUrl":"`+reserveProvider+`"}}}`), dry)
		},
		"a person's label on the operator's RemoteMCPServer": func() error {
			return f.admin.Patch(ctx, server.DeepCopy(), mergePatch(`{"metadata":{"labels":{"kagent.dev/discovery":"enabled"}}}`), dry)
		},
	}
}

// TestEngineReservedNames: in the engine namespace, the ModelConfigs and
// RemoteMCPServers named with a role's prefix are the operator's. Nobody
// else creates or changes one; the operator still writes its own, the
// same names elsewhere and other names stay free, and a deletion is
// allowed.
func TestEngineReservedNames(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	dry := client.DryRunAll
	renderOwn(t, f, bibAgentName, true)
	renderOwn(t, f, bibAgentName, true)
	for name, try := range reserveCases(t, f) {
		if err := refusedWith(try(), policyReserve, msgReserved); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	mc := stored(t, f, modelConfigGVK, bibAgentName)
	mc.SetName(personsModel)
	if err := f.admin.Create(ctx, mc, dry); err != nil {
		t.Errorf("a person's ModelConfig under another name: %v", err)
	}
	elsewhere := stored(t, f, modelConfigGVK, bibAgentName)
	elsewhere.SetNamespace(ns)
	if err := f.admin.Create(ctx, elsewhere, dry); err != nil {
		t.Errorf("a ModelConfig of a role's name in another namespace: %v", err)
	}
	gone := &unstructured.Unstructured{}
	gone.SetGroupVersionKind(mcpServerGVK)
	gone.SetNamespace(engineNS)
	gone.SetName(bibAgentName + "-kubernetes")
	if err := f.admin.Delete(ctx, gone, dry); err != nil {
		t.Errorf("a deletion of the operator's RemoteMCPServer: %v", err)
	}
}

// TestEngineReservedNamesMutant: with the reserve's one validation made
// true, the writes it refuses are admitted, so that a weakened clause fails
// a test.
func TestEngineReservedNamesMutant(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	renderOwn(t, f, bibAgentName, true)
	cases := reserveCases(t, f)
	original := &unstructured.Unstructured{}
	original.SetGroupVersionKind(vapGVK)
	if err := f.admin.Get(ctx, client.ObjectKey{Name: policyReserve}, original); err != nil {
		t.Fatal(err)
	}
	validations, _, _ := unstructured.NestedSlice(original.Object, "spec", "validations")
	if len(validations) != 1 {
		t.Fatalf("%s holds %d validations, want 1", policyReserve, len(validations))
	}
	weak := maps.Clone(validations[0].(map[string]any))
	weak["expression"] = "true"
	setValidations(t, f, policyReserve, []any{weak})
	for name, try := range cases {
		if err := poll(try); err != nil {
			t.Errorf("%s, with the reserve made true: %v", name, err)
		}
	}
	setValidations(t, f, policyReserve, validations)
	for name, try := range cases {
		eventually(t, "the reserve restored, "+name, func() error { return refusedWith(try(), policyReserve, msgReserved) })
	}
}
