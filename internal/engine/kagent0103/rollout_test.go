// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"context"
	"errors"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// A rollout is finished as `kubectl rollout status` reads it: each clause
// alone keeps it pending.
func TestUnfinished(t *testing.T) {
	two, zero := int32(2), int32(0)
	done := appsv1.DeploymentStatus{ObservedGeneration: 3, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}
	for _, tt := range []struct {
		name     string
		replicas *int32
		status   func(*appsv1.DeploymentStatus)
		want     string
	}{
		{name: "finished", want: ""},
		{name: "a new template not observed", status: func(s *appsv1.DeploymentStatus) { s.ObservedGeneration = 2 }, want: "generation 2 observed"},
		{name: "no new pod yet, the old one available", status: func(s *appsv1.DeploymentStatus) { s.UpdatedReplicas = 0 }, want: "0 of 1 replicas updated"},
		{name: "the old pod available beside the new one", status: func(s *appsv1.DeploymentStatus) { s.Replicas = 2 }, want: "1 old replicas left"},
		{name: "both pods available", status: func(s *appsv1.DeploymentStatus) { s.Replicas, s.AvailableReplicas = 2, 2 }, want: "1 old replicas left"},
		{name: "the new pod alone, not available", status: func(s *appsv1.DeploymentStatus) { s.AvailableReplicas = 0 }, want: "0 of 1 updated replicas available"},
		{name: "one of two replicas", replicas: &two, want: "1 of 2 replicas updated"},
		{name: "scaled to zero", replicas: &zero, status: func(s *appsv1.DeploymentStatus) { *s = appsv1.DeploymentStatus{ObservedGeneration: 3} }, want: "scaled to zero"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dep := &appsv1.Deployment{Generation: 3, Spec: appsv1.DeploymentSpec{Replicas: tt.replicas}, Status: done}
			if tt.status != nil {
				tt.status(&dep.Status)
			}
			got := unfinished(dep)
			if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
				t.Errorf("unfinished = %q, want %q", got, tt.want)
			}
		})
	}
}

// forbiddenReader refuses every read, as the API server does for an
// operator whose Role lacks get on apps/deployments.
type forbiddenReader struct{ client.Reader }

func (forbiddenReader) Get(_ context.Context, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
	return apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, key.Name, errors.New("no rule"))
}

// A refused read keeps the rollout pending with a reason that names the
// missing right, rather than an error that leaves the role's condition
// at its last value.
func TestRolloutForbidden(t *testing.T) {
	agent := &unstructured.Unstructured{Object: map[string]any{}}
	agent.SetNamespace("kagent")
	agent.SetName("takecare-doc-main")
	g := &Agents{Live: forbiddenReader{}}
	r, err := g.rollout(context.Background(), agent)
	if err != nil {
		t.Fatalf("rollout: %v", err)
	}
	if r.Ready || r.Reason != engine.ReasonAgentUnreadable {
		t.Errorf("readiness = %+v, want not ready, AgentDeploymentUnreadable", r)
	}
	if want := "cannot get Deployments in kagent: it needs get on apps/deployments"; !strings.Contains(r.Message, want) {
		t.Errorf("message = %q, want it to contain %q", r.Message, want)
	}
}

func TestMissingContainer(t *testing.T) {
	agent := func(extra ...any) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{}}
		if err := unstructured.SetNestedSlice(u.Object, extra, "spec", "declarative", "deployment", "extraContainers"); err != nil {
			t.Fatal(err)
		}
		return u
	}
	const sidecar = "takecare-bib"
	with, without := []corev1.Container{{Name: Kind}, {Name: sidecar}}, []corev1.Container{{Name: Kind}}
	if got := missingContainer(agent(map[string]any{keyName: sidecar}), without); got != sidecar {
		t.Errorf("a pod without the sidecar: %q", got)
	}
	if got := missingContainer(agent(map[string]any{keyName: sidecar}), with); got != "" {
		t.Errorf("a pod with the sidecar: %q", got)
	}
	if got := missingContainer(agent(), without); got != "" {
		t.Errorf("an agent without a sidecar: %q", got)
	}
}
