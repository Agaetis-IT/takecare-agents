// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package training

import (
	"net/http/httputil"
	"net/url"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/client-go/rest"

	"github.com/agaetis-it/takecare-agents/demo/manifests"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
	"github.com/agaetis-it/takecare-agents/internal/training/trainingtest"
)

// Check 4 on a real API server, behind a counting proxy that presents the
// training cluster's CA: without the TakeCareDemo, the guard refuses after
// that one read and sends nothing else; with it, the guard passes and its
// clients open through the same proxy.
func TestGuardRefusesClusterWithoutDemo(t *testing.T) {
	cfg := testenv.Start(t)
	ctx := t.Context()
	target, err := url.Parse(cfg.Host)
	if err != nil {
		t.Fatal(err)
	}
	transport, err := rest.TransportFor(cfg)
	if err != nil {
		t.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{Transport: transport, Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) }}
	r := newRigOn(t, trainingtest.NewAPI(t, proxy))
	r.install()
	read := []string{"GET " + trainingtest.DemoPath}

	_, err = r.tr.Guard(ctx)
	wantCheck(t, err, checkDemo, "has no TakeCareDemo demo in takecare-system: takecare training down, then takecare training up")
	if d := cmp.Diff(read, r.api.Requests()); d != "" {
		t.Errorf("requests (-want +got):\n%s", d)
	}

	admin, err := NewGround(provenCluster(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.Secrets(ctx, []byte(testModelKey), r.tr.Now()); err != nil { // makes the namespace
		t.Fatal(err)
	}
	demo, err := manifests.FS.ReadFile(manifests.Demo)
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.Apply(ctx, demo); err != nil {
		t.Fatal(err)
	}
	c, err := r.tr.Guard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(append(read, read...), r.api.Requests()); d != "" {
		t.Errorf("requests (-want +got):\n%s", d)
	}
	g, err := NewGround(c)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := g.Demo(ctx); err != nil || d.Name != demoKey.Name {
		t.Errorf("the ground on the guard's cluster: %v", err)
	}
}
