// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The connector says the node pools opt-in exactly when the add-on has the
// right (spec 19 §4.1): the takecare chart's own, and the one the workload
// cluster's chart prints for the administration cluster.
func TestConnectorSaysReadNodePools(t *testing.T) {
	for _, on := range []bool{false, true} {
		var set, setCluster []string
		if on {
			set = []string{flagSet, "addons.kubernetes.readNodePools=true"}
			setCluster = []string{flagSet, "cluster.readNodePools=true"}
		}
		var own v1alpha1.TakeCareConnector
		obj := byName(render(t, releaseName, append(profileArgs("demo"), set...)...), kindConnector, "kubernetes")
		if obj == nil {
			t.Fatal("no kubernetes connector")
		}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(obj.Object, &own, true); err != nil {
			t.Fatal(err)
		}
		if own.Spec.Kubernetes.ReadNodePools != on {
			t.Errorf("opt-in %t: the add-on's connector says %t", on, !on)
		}
		if got := notesConnector(t, clusterNotes(t, setCluster...)).Spec.Kubernetes.ReadNodePools; got != on {
			t.Errorf("opt-in %t: the notes' connector says %t", on, got)
		}
	}
}
