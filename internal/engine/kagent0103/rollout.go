// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// rollout says whether kagent's Deployment of the agent runs its current
// template and nothing else, with every container the Agent adds to the
// pod (the Bib sidecar). kagent names the Deployment after the Agent, in
// its namespace (kagent v0.10.6, go/core/internal/controller/translator/
// agent/manifest_builder.go, objectMeta), and updates it before it writes
// the Agent's observedGeneration, so a live read made after that one shows
// the template of this generation or a later one.
func (g *Agents) rollout(ctx context.Context, agent *unstructured.Unstructured) (engine.Readiness, error) {
	var live client.Reader = g.Client
	if g.Live != nil {
		live = g.Live
	}
	key := client.ObjectKeyFromObject(agent)
	var dep appsv1.Deployment
	if err := live.Get(ctx, key, &dep); err != nil {
		if apierrors.IsNotFound(err) {
			return engine.Readiness{Reason: "AgentDeploymentMissing", Message: fmt.Sprintf("the Deployment of Agent %s does not exist", key)}, nil
		}
		if apierrors.IsForbidden(err) {
			// A Role rendered without ADR 0041's right: the rollout stays
			// pending, and the role's condition says why.
			return engine.Readiness{Reason: engine.ReasonAgentUnreadable, Message: fmt.Sprintf(
				"Agent %s: the operator cannot get Deployments in %s: it needs get on apps/deployments", key, key.Namespace)}, nil
		}
		return engine.Readiness{}, fmt.Errorf("get the Deployment of Agent %s: %w", key, err)
	}
	if why := unfinished(&dep); why != "" {
		return engine.Readiness{Reason: "AgentRolloutPending", Message: fmt.Sprintf("Agent %s: its Deployment is rolling out: %s", key, why)}, nil
	}
	if name := missingContainer(agent, dep.Spec.Template.Spec.Containers); name != "" {
		return engine.Readiness{Reason: "AgentContainerMissing", Message: fmt.Sprintf("Agent %s: its pod has no %s container yet", key, name)}, nil
	}
	return engine.Readiness{Ready: true, Reason: "AgentReady", Message: fmt.Sprintf("Agent %s is accepted, ready and rolled out", key)}, nil
}

// unfinished is why a Deployment's rollout is not finished, empty when it
// is: the test of `kubectl rollout status` (the generation observed, every
// replica updated, no old one left, every updated one available), and at
// least one replica. status.replicas counts the pods of every ReplicaSet,
// so it equals updatedReplicas only once no old ReplicaSet has a pod: the
// ReplicaSets need no read.
func unfinished(dep *appsv1.Deployment) string {
	want := int32(1) // the API server's default
	if dep.Spec.Replicas != nil {
		want = *dep.Spec.Replicas
	}
	s := dep.Status
	switch {
	case s.ObservedGeneration != dep.Generation:
		return fmt.Sprintf("generation %d observed, not the current %d", s.ObservedGeneration, dep.Generation)
	case want < 1:
		return "it is scaled to zero"
	case s.UpdatedReplicas != want:
		return fmt.Sprintf("%d of %d replicas updated", s.UpdatedReplicas, want)
	case s.Replicas != s.UpdatedReplicas:
		return fmt.Sprintf("%d old replicas left", s.Replicas-s.UpdatedReplicas)
	case s.AvailableReplicas != s.UpdatedReplicas:
		return fmt.Sprintf("%d of %d updated replicas available", s.AvailableReplicas, s.UpdatedReplicas)
	}
	return ""
}

// missingContainer is the first container the Agent adds to its pod
// (spec.declarative.deployment.extraContainers) that containers lacks.
func missingContainer(agent *unstructured.Unstructured, containers []corev1.Container) string {
	have := map[string]bool{}
	for i := range containers {
		have[containers[i].Name] = true
	}
	extra, _, _ := unstructured.NestedSlice(agent.Object, "spec", "declarative", "deployment", "extraContainers")
	for _, e := range extra {
		m, _ := e.(map[string]any)
		if name, _ := m[keyName].(string); !have[name] {
			return name
		}
	}
	return ""
}
