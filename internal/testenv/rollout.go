// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// kagentName is kagent's selector label and its agent container's name.
const kagentName = "kagent"

// Rollout is a state of the Deployment kagent creates for an Agent.
type Rollout struct {
	// Extra gives the pod template the Agent's extraContainers.
	Extra bool
	// Finished is set once the new pod alone is left, available; unset,
	// the previous pod is available beside the new one, which is not
	// (kagent's maxUnavailable 0, maxSurge 1).
	Finished bool
}

// SetRollout writes the agent's Deployment in the state r, as kagent v0.10.6
// and the Deployment controller would: named after the Agent, in its
// namespace. envtest runs neither.
func SetRollout(ctx context.Context, t *testing.T, c client.Client, agent *unstructured.Unstructured, r Rollout) {
	t.Helper()
	labels := map[string]string{"app": kagentName, kagentName: agent.GetName()}
	containers := []corev1.Container{{Name: kagentName, Image: "example.invalid/kagent:test"}}
	if r.Extra {
		extra, _, _ := unstructured.NestedSlice(agent.Object, "spec", "declarative", "deployment", "extraContainers")
		for _, e := range extra {
			name, _ := e.(map[string]any)["name"].(string)
			containers = append(containers, corev1.Container{Name: name, Image: "example.invalid/extra:test"})
		}
	}
	dep := &appsv1.Deployment{
		Name: agent.GetName(), Namespace: agent.GetNamespace(),
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{Labels: labels},
		},
	}
	dep.Spec.Template.Spec.Containers = containers
	if err := c.Create(ctx, dep); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			t.Fatal(err)
		}
		if err := Update(ctx, c, dep, func(d *appsv1.Deployment) { d.Spec.Template.Spec.Containers = containers }); err != nil {
			t.Fatal(err)
		}
	}
	if err := UpdateStatus(ctx, c, dep, func(d *appsv1.Deployment) {
		d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: 2, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
		if r.Finished {
			d.Status.Replicas = 1
		}
	}); err != nil {
		t.Fatal(err)
	}
}
