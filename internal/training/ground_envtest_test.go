// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package training

import (
	"bytes"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/demo/manifests"
	"github.com/agaetis-it/takecare-agents/internal/demo/corpus"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// The real client, through its fence, on an API server: the Secrets and
// the forge's material (kept when current), every demo manifest, the
// reset, and the wait reporting what is not Ready.
func TestKubeGround(t *testing.T) {
	cfg := testenv.Start(t)
	ctx := t.Context()
	pollEvery = 50 * time.Millisecond
	t.Cleanup(func() { pollEvery = 5 * time.Second })
	g, err := NewGround(provenCluster(cfg))
	if err != nil {
		t.Fatal(err)
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	admin, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	key := []byte(testModelKey)
	if err := g.Secrets(ctx, key, now); err != nil {
		t.Fatalf("secrets: %v", err)
	}
	var model, tls corev1.Secret
	var ca corev1.ConfigMap
	get := func(name string, obj client.Object) {
		t.Helper()
		if err := admin.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: name}, obj); err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
	}
	get(ModelSecret, &model)
	get(ForgeTLS, &tls)
	get(DemoCA, &ca)
	if !bytes.Equal(model.Data["apiKey"], key) || tls.Type != corev1.SecretTypeTLS || !strings.Contains(ca.Data["ca.crt"], "BEGIN CERTIFICATE") {
		t.Errorf("model %v, tls type %s, ca %q", model.Data != nil, tls.Type, ca.Data["ca.crt"])
	}
	first := tls.Data[corev1.TLSCertKey]

	// Again, the material current: kept as it is.
	if err := g.Secrets(ctx, key, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	get(ForgeTLS, &tls)
	if !bytes.Equal(tls.Data[corev1.TLSCertKey], first) {
		t.Error("a current certificate was made again")
	}
	// A day before its end: made again.
	if err := g.Secrets(ctx, key, now.Add(forgeValidity-time.Hour)); err != nil {
		t.Fatal(err)
	}
	get(ForgeTLS, &tls)
	if bytes.Equal(tls.Data[corev1.TLSCertKey], first) {
		t.Error("an ending certificate was kept")
	}

	if err := applyAll(ctx, g); err != nil {
		t.Fatalf("apply the demo's manifests: %v", err)
	}
	entries, _ := manifests.FS.ReadDir(".")
	var docs v1alpha1.TakeCareDocList
	if err := admin.List(ctx, &docs, client.InNamespace(Namespace)); err != nil || len(docs.Items) != 1 || len(entries) < 4 {
		t.Errorf("docs %d, %v; manifests %d", len(docs.Items), err, len(entries))
	}
	if err := g.Apply(ctx, []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x, namespace: default}\n")); err == nil {
		t.Error("applied an object outside the demo's namespace")
	}

	// The wait names what is missing, and its own fence lets it read all it
	// waits for.
	err = g.WaitReady(ctx, 300*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "TakeCarePlatform main") || strings.Contains(err.Error(), "refused") {
		t.Errorf("wait: %v", err)
	}

	// The reset: done once the demo handled that very value.
	go func() {
		for ctx.Err() == nil {
			var demo v1alpha1.TakeCareDemo
			if admin.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: demoName}, &demo) == nil {
				if v := demo.Annotations[v1alpha1.AnnotationReset]; v != "" && demo.Status.LastHandled.Reset != v {
					demo.Status.LastHandled.Reset = v
					demo.Status.Phase = v1alpha1.DemoReady
					_ = admin.Status().Update(ctx, &demo)
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	if err := g.Reset(ctx, now, 10*time.Second); err != nil {
		t.Errorf("reset: %v", err)
	}

	checkIncident(t, g, admin, now)
}

// checkIncident: the scenario switch changes spec.scenario alone; the
// incident is started once the demo has handled that very value and set
// its window. The demo controller's part is played by the test.
func checkIncident(t *testing.T, g Ground, admin client.Client, now time.Time) {
	t.Helper()
	ctx := t.Context()
	if err := g.SwitchScenario(ctx, "bad-config-rollout"); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if d, err := g.Demo(ctx); err != nil || d.Spec.Scenario != "bad-config-rollout" || d.Spec.AppNamespace != testAppNS {
		t.Errorf("demo after the switch: %+v, %v", d, err)
	}
	if err := g.SwitchScenario(ctx, "nope"); err == nil {
		t.Error("the API took a scenario out of the enum")
	}
	go func() {
		for ctx.Err() == nil {
			var demo v1alpha1.TakeCareDemo
			if admin.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: demoName}, &demo) == nil {
				if v := demo.Annotations[v1alpha1.AnnotationIncident]; v != "" && demo.Status.LastHandled.Incident != v {
					at := metav1.Now()
					demo.Status.LastHandled.Incident = v
					demo.Status.IncidentStartedAt = &at
					demo.Status.ExpectedAlertWindow = &v1alpha1.TimeWindow{From: at, To: at}
					demo.Status.Phase = v1alpha1.DemoIncidentInProgress
					_ = admin.Status().Update(ctx, &demo)
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	d, err := g.StartIncident(ctx, now.Add(time.Minute), 10*time.Second)
	if err != nil {
		t.Fatalf("incident: %v", err)
	}
	if d.Status.LastHandled.Incident != d.Annotations[v1alpha1.AnnotationIncident] || d.Status.ExpectedAlertWindow == nil {
		t.Errorf("incident: %+v", d.Status)
	}
	// A second incident gets a value of its own, handled again.
	if _, err := g.StartIncident(ctx, now.Add(2*time.Minute), 10*time.Second); err != nil {
		t.Errorf("second incident: %v", err)
	}
	// up again during that incident: the scenario and the incident stay.
	before, err := g.Demo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyAll(ctx, g); err != nil {
		t.Fatalf("apply the demo's manifests again: %v", err)
	}
	if d, err := g.Demo(ctx); err != nil || d.Spec != before.Spec || d.Spec.Scenario != corpus.ScenarioBadConfigRollout ||
		d.Annotations[v1alpha1.AnnotationIncident] != before.Annotations[v1alpha1.AnnotationIncident] {
		t.Errorf("up again: %+v, %v; want %+v", d, err, before.Spec)
	}
}

// provenCluster is what the guard returns, for the test's API server: the
// guard's own tests are guard_test.go's. envtest ends its host with a slash,
// which the guard refuses in a kubeconfig. It has the guard's timeout,
// which client-go puts in every request's query, before the fences.
func provenCluster(cfg *rest.Config) *Cluster {
	c := rest.CopyConfig(cfg)
	c.Timeout = requestTimeout
	c.Host = strings.TrimSuffix(c.Host, "/")
	return &Cluster{rest: c}
}
