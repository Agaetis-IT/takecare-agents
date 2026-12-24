// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// An engine object is trusted as a role's only when its name and owner
// namespace match, and its role exists. Agents of the engine namespace
// carrying a role's labels with another owner namespace, none, the
// survey's naming a real role but not named after it, or named after a
// role that does not exist are not attested: the attestation, read from the
// operator's cache as the manager runs it, succeeds with no subject and no
// drift line for them.
func TestAttestLabelledAgents(t *testing.T) {
	t.Parallel()
	env := testenv.StartOperator(t)
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	admin, err := client.New(env.Admin, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	const coach, doc, peaks, foreign = "coach", "doc", "peaks", "elsewhere"
	longOwner := strings.Repeat("a", 63)
	c := &v1alpha1.TakeCareCoach{Name: peaks, Namespace: ns}
	c.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{shopNS}}
	c.Spec.Connectors.Cluster = []string{connCluster}
	c.Spec.Connectors.Metrics = connMetrics
	if err := admin.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	gvk := (&kagent0103.Agents{}).AgentTypes()[0]
	// agent is an engine Agent of role and owner, whose owner namespace
	// is ownerNS when not empty.
	agent := func(name, role, owner, ownerNS string) *unstructured.Unstructured {
		a := &unstructured.Unstructured{}
		a.SetGroupVersionKind(gvk)
		a.SetNamespace(engineNS)
		a.SetName(name)
		l := map[string]string{v1alpha1.LabelRole: role, ownerLabel: owner}
		if ownerNS != "" {
			l[ownerNSLabel] = ownerNS
		}
		a.SetLabels(l)
		const typeField = "type"
		a.Object["spec"] = map[string]any{typeField: "Declarative", "description": name, "declarative": map[string]any{"systemMessage": "s"}}
		return a
	}
	agents := []*unstructured.Unstructured{
		agent("foreign-coach", coach, peaks, foreign),
		agent("foreign-doc", doc, "d", foreign),
		agent("no-ns-coach", coach, peaks, ""),
		agent("no-ns-doc", doc, "d", ""),
		agent("unprefixed-coach", coach, peaks, ns),
		// Named as the role names its Agent, so that only the owner
		// namespace keeps them out: another namespace, or none.
		agent(v1alpha1.CoachAgentPrefix+peaks, coach, peaks, foreign),
		agent(v1alpha1.DocAgentPrefix+"ghost", doc, "ghost", foreign),
		agent(v1alpha1.DocAgentPrefix+"d", doc, "d", ""),
		// Named and carrying the labels of a role's agent, in the operator namespace, for a
		// role that does not exist: an owner of 63 characters, whose
		// role key no label may hold, and an owner with no role.
		agent(v1alpha1.IntendantAgentPrefix+longOwner, Kind, longOwner, ns),
		agent(v1alpha1.DocAgentPrefix+"gone", doc, "gone", ns),
	}
	// Under the engine reserve, an Agent named after a role is the
	// operator's or was there before the upgrade that brought the
	// reserve: those are planted with it unbound; the others anyone may
	// create.
	var reserved []client.Object
	for _, a := range agents {
		if strings.HasPrefix(a.GetName(), "takecare-") {
			reserved = append(reserved, a)
			continue
		}
		if err := admin.Create(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	testenv.PlantBeforeReserve(t, env, reserved...)
	mgr, err := ctrl.NewManager(env.Operator, ctrl.Options{
		Scheme: scheme, Cache: cachescope.Options(ns, engineNS, platform.OperatorNamespaceKinds()), Client: cachescope.ClientOptions(),
		Metrics: metricsserver.Options{BindAddress: "0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()
	f := &fixture{}
	withBib(t)(f)
	w := &Runner{Client: mgr.GetClient(), Bib: f.bib, EngineNamespace: engineNS, AgentKinds: (&kagent0103.Agents{}).AgentTypes()}
	eventuallyBib(t, "every agent in the cache", func() (bool, string) {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(schema.GroupVersionKind{Group: gvk.Group, Version: gvk.Version, Kind: gvk.Kind + "List"})
		if err := mgr.GetClient().List(ctx, list, client.InNamespace(engineNS)); err != nil {
			return false, err.Error()
		}
		return len(list.Items) == len(agents), fmt.Sprintf("%d agents", len(list.Items))
	})
	actx, acancel := context.WithTimeout(ctx, 30*time.Second)
	defer acancel()
	got, err := w.attest(actx, &v1alpha1.TakeCareIntendant{Name: "i", Namespace: ns}, "agentgateway-proxy")
	if err != nil {
		t.Fatalf("attest: %v", err)
	}
	if len(got.subjects) != 0 || len(got.drift) != 0 {
		t.Errorf("attested %v, drift %+v; want neither", got.subjects, got.drift)
	}
}
