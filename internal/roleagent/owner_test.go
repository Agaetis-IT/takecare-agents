// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleagent

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// ownerProbe records the requests a role's watch of its engine objects
// makes, and the reads of them that fail.
type ownerProbe struct {
	client.Client
	mu       sync.Mutex
	requests []reconcile.Request
	failed   []error
}

func (p *ownerProbe) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	err := client.IgnoreNotFound(p.Get(ctx, req.NamespacedName, &v1alpha1.TakeCareKine{}))
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, req)
	if err != nil {
		p.failed = append(p.failed, err)
	}
	return reconcile.Result{}, err
}

func (p *ownerProbe) seen() ([]reconcile.Request, []error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests), slices.Clone(p.failed)
}

// An engine object whose owner labels name a role's resource in another
// namespace than the operator's wakes nothing: the operator's cache serves
// its own namespace only, and the read of that request would fail at every
// retry. One naming the operator's namespace wakes its role.
func TestEnqueueOwnerInTheOperatorsNamespace(t *testing.T) {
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
	ns, engineNS := testenv.OperatorNamespace, testenv.EngineNamespace
	skip := true
	mgr, err := ctrl.NewManager(env.Operator, ctrl.Options{
		Scheme: scheme, Cache: cachescope.Options(ns, engineNS, platform.OperatorNamespaceKinds()), Client: cachescope.ClientOptions(),
		Metrics: metricsserver.Options{BindAddress: "0"}, Controller: config.Controller{SkipNameValidation: &skip},
	})
	if err != nil {
		t.Fatal(err)
	}
	probe := &ownerProbe{Client: mgr.GetClient()}
	model := (&kagent0103.Models{}).OwnedTypes()[0]
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(model)
	if err := ctrl.NewControllerManagedBy(mgr).Named("owner-probe").For(&v1alpha1.TakeCareKine{}).
		Watches(u, EnqueueOwner("kine", ns)).Complete(probe); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = mgr.Start(ctx) }()

	create := func(name, role, owner, ownerNS string) {
		t.Helper()
		m := &unstructured.Unstructured{}
		m.SetGroupVersionKind(model)
		m.SetNamespace(engineNS)
		m.SetName(name)
		m.SetLabels(map[string]string{v1alpha1.LabelRole: role, ownerLabel: owner, ownerNSLabel: ownerNS})
		m.Object["spec"] = map[string]any{"provider": "OpenAI", "model": "m"}
		if err := admin.Create(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	// Created first, so that its event is handled before the next one's.
	create("probe-elsewhere", "kine", "theirs", "elsewhere")
	create("probe-no-namespace", "kine", "nowhere", "")
	create("probe-other-role", "guide", "other", ns)
	create("probe-own", "kine", "ours", ns)
	want := reconcile.Request{NamespacedName: client.ObjectKey{Namespace: ns, Name: "ours"}}
	deadline := time.Now().Add(30 * time.Second)
	for {
		requests, failed := probe.seen()
		if slices.Contains(requests, want) {
			for _, r := range requests {
				if r != want {
					t.Errorf("an unexpected request %v", r)
				}
			}
			if len(failed) != 0 {
				t.Errorf("reads failed: %v", failed)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no request for %v within 30s; requests %v, failed reads %v", want, requests, failed)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
