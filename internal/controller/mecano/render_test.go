// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// A route the API server refuses does not stop the others: red before,
// render returned at the first failing route, so the A2A route, the model
// route and the prune were skipped at every reconcile. The failure is
// still returned, naming the connector, so the Mécano is reconciled again.
func TestRenderKeepsGoing(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	m := &v1alpha1.TakeCareMecano{Name: mecanoName, Namespace: ns}
	role := RoleOf(m)
	refused := errors.New("refused by the API server")
	var applied []string
	listed := 0
	c := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{
		Patch: func(_ context.Context, _ client.WithWatch, obj client.Object, _ client.Patch, _ ...client.PatchOption) error {
			if obj.GetName() == routes.CallsPolicyName(role, connPropose) {
				return refused
			}
			applied = append(applied, obj.GetName())
			return nil
		},
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			listed++
			return nil
		},
	})
	r := &Reconciler{Client: c, Engine: &kagent0103.Agents{Client: c}, EngineNamespace: engineNS}
	b := binding{routes: []routes.MCP{
		{Connector: connPropose, Backend: "mcp-" + connPropose, CallRule: "true"},
		{Connector: connCode, Backend: "mcp-" + connCode, Tools: []string{"files_list"}},
	}}
	err := r.render(context.Background(), m, role, routes.Gateway{Name: "gw"}, b, "default")
	if !errors.Is(err, refused) || !strings.Contains(err.Error(), "connector "+connPropose) {
		t.Errorf("err %v, want the refusal naming connector %s", err, connPropose)
	}
	for _, want := range []string{
		routes.MCPPolicyName(role, connCode), // the next MCP route
		"role-mecano-" + strconv.Itoa(len(mecanoName)) + "-" + mecanoName + "-a2a",
		routes.ModelRouteName(role, "default"),
	} {
		if !slices.Contains(applied, want) {
			t.Errorf("%s not applied after the failing route: %v", want, applied)
		}
	}
	if listed == 0 {
		t.Error("the prune did not run after the failing route")
	}
}
