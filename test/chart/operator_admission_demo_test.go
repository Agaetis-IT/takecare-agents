// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"testing"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// configMapsPolicy bounds the operator's ConfigMaps.
const configMapsPolicy = "takecare-operator-configmaps"

// The policy on the operator's ConfigMaps admits orders-api's
// configuration in the demo's app namespace with the demo only: the
// namespace is empty in the prod profile, so that no namespace matches.
func TestOperatorAdmissionScenery(t *testing.T) {
	for profile, want := range map[string]string{profileProd: "''", profileDemo: "'" + demoAppsNS + "'"} {
		t.Run(profile, func(t *testing.T) {
			args := profileArgs(profile)
			if profile == profileProd {
				args = append(args, prodSets...)
			}
			got := "absent"
			for _, o := range ofKind(render(t, releaseName, args...), kindVAP) {
				if o.GetName() != configMapsPolicy {
					continue
				}
				var p admissionv1.ValidatingAdmissionPolicy
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &p); err != nil {
					t.Fatal(err)
				}
				for _, v := range p.Spec.Variables {
					if v.Name == "scenery" {
						got = v.Expression
					}
				}
			}
			if got != want {
				t.Errorf("scenery: %q, want %q", got, want)
			}
		})
	}
}
