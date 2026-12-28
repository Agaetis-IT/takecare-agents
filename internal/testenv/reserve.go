// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"strings"
	"testing"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// EngineReserve is the policy, and its binding, that reserves the role
// objects of the engine namespace to the operator
// (templates/operator/admission.yaml).
const EngineReserve = "takecare-engine-reserved-names"

// PlantBeforeReserve creates objs as the administrator with the engine
// reserve unbound, as they could exist before the upgrade that brought
// it, then binds the reserve again and waits until it refuses once more.
// Under the reserve, an object of the engine namespace named after a
// role is the operator's or was there before it: a test of what the
// operator trusts plants the latter this way, and never weakens the
// policy itself.
func PlantBeforeReserve(t *testing.T, env Env, objs ...client.Object) {
	t.Helper()
	ctx := context.Background()
	admin, err := client.New(env.Admin, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	b := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	if err := admin.Get(ctx, client.ObjectKey{Name: EngineReserve}, b); err != nil {
		t.Fatalf("read the engine reserve's binding: %v", err)
	}
	again := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{
		Name: b.Name, Labels: b.Labels,
		Spec: *b.Spec.DeepCopy(),
	}
	rebind := func() error { return client.IgnoreAlreadyExists(admin.Create(ctx, again.DeepCopy())) }
	// The probe is an instructions ConfigMap under a role's prefix: only
	// the reserve refuses it to the administrator.
	probe := func() error {
		cm := &corev1.ConfigMap{Name: "takecare-doc-probe-instructions", Namespace: EngineNamespace}
		return admin.Create(ctx, cm, client.DryRunAll)
	}
	var last error
	refused := func(context.Context) (bool, error) {
		last = probe()
		return last != nil && strings.Contains(last.Error(), EngineReserve), nil
	}
	// The reserve first applies: a probe let through because the API server
	// has not loaded the policy yet would pass for the binding's deletion,
	// and the objects planted next could then be refused.
	if err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, admissionTimeout, true, refused); err != nil {
		t.Fatalf("the engine reserve does not apply after %s: last answer %v", admissionTimeout, last)
	}
	if err := admin.Delete(ctx, b); err != nil {
		t.Fatalf("unbind the engine reserve: %v", err)
	}
	t.Cleanup(func() { _ = rebind() })
	if err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, admissionTimeout, true, func(context.Context) (bool, error) {
		last = probe()
		return last == nil, nil
	}); err != nil {
		t.Fatalf("the engine reserve still applies %s after its binding was deleted: last answer %v", admissionTimeout, last)
	}
	for _, o := range objs {
		if err := admin.Create(ctx, o); err != nil {
			t.Fatalf("plant %s/%s before the reserve: %v", o.GetNamespace(), o.GetName(), err)
		}
	}
	if err := rebind(); err != nil {
		t.Fatalf("bind the engine reserve again: %v", err)
	}
	if err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, admissionTimeout, true, refused); err != nil {
		t.Fatalf("the engine reserve does not apply again %s after its binding was created: last answer %v", admissionTimeout, last)
	}
}
