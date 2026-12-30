// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package platform

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The OTLP endpoint's and the models' addresses are never shown as
// written: a password or a key in one stays there.
func TestThePlatformsAddressesAreNotShown(t *testing.T) {
	const (
		noPort  = "https://someone:hunter@otlp.example:99999999999999999999/v1?key=hunter"
		noHost  = "https://someone:hunter@/v1?key=hunter"
		noURL   = "https://someone:hunter@a b/?key=hunter"
		address = "https://someone:hunter@otlp.example:4318/v1?key=hunter"
	)
	said := map[string]string{}
	for _, raw := range []string{noPort, noHost, noURL} {
		if _, _, err := endpointHostPort(raw, "http"); err != nil {
			said["OTLP "+raw] = err.Error()
		}
		if _, err := modelBackendSpec(v1alpha1.ModelSpec{Name: "large", BaseURL: raw}); err != nil {
			said["model "+raw] = err.Error()
		}
	}
	if len(said) != 6 {
		t.Errorf("%d errors, want 6: %v", len(said), said)
	}
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	p := &v1alpha1.TakeCarePlatform{Name: "takecare"}
	p.Spec.Observability.OTLP = &v1alpha1.OTLPSpec{Endpoint: address, Protocol: "http"}
	st := &status{}
	r := &Reconciler{Client: fake.NewClientBuilder().WithScheme(scheme).Build()}
	if err := r.reconcileTracing(t.Context(), p, st, "takecare-system", "proxy"); err != nil {
		t.Fatal(err)
	}
	c, _ := st.get(v1alpha1.ConditionObservability)
	if c == nil || c.Message != "gateway traces exported over HTTP at https://otlp.example:4318/v1" {
		t.Errorf("condition %+v", c)
	}
	for of, text := range said {
		if strings.Contains(text, "hunter") || strings.Contains(text, "someone") {
			t.Errorf("%s: %q", of, text)
		}
	}
}
