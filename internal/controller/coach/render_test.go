// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"errors"
	"slices"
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

// A route the API server refuses does not stop the others, the A2A and
// model routes or the prune; the failure is still returned, naming the
// connector, so the Coach is reconciled again.
func TestRenderKeepsGoing(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := &v1alpha1.TakeCareCoach{Name: "coach", Namespace: ns}
	role := roleOf(c)
	refused := errors.New("refused by the API server")
	var applied []string
	listed := 0
	cl := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{
		Patch: func(_ context.Context, _ client.WithWatch, obj client.Object, _ client.Patch, _ ...client.PatchOption) error {
			if obj.GetName() == routes.MCPPolicyName(role, connK8s) {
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
	r := &Reconciler{Client: cl, Engine: &kagent0103.Agents{Client: cl}, EngineNamespace: engineNS}
	b := binding{routes: []routes.MCP{
		{Connector: connK8s, Backend: "mcp-" + connK8s, Tools: []string{"pods_list"}},
		{Connector: connDep, Backend: "mcp-" + connDep, Tools: []string{"list_deployments"}},
	}}
	err := r.render(context.Background(), c, role, routes.Gateway{Name: "gw"}, b, "default")
	if !errors.Is(err, refused) || !strings.Contains(err.Error(), "connector "+connK8s) {
		t.Errorf("err %v, want the refusal naming connector %s", err, connK8s)
	}
	for _, want := range []string{routes.MCPPolicyName(role, connDep), routes.A2ARouteName(role), routes.ModelRouteName(role, "default")} {
		if !slices.Contains(applied, want) {
			t.Errorf("%s not applied after the failing route: %v", want, applied)
		}
	}
	if listed == 0 {
		t.Error("the prune did not run after the failing route")
	}
}
