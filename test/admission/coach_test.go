// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package admission

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// coachAgent is a Coach's engine agent, named with the Coach's prefix.
const coachAgent = v1alpha1.CoachAgentPrefix + "x"

// TestCoachEngineNames: the operator's Agent of a Coach, with its
// ModelConfig, RemoteMCPServers and instructions, is admitted by the
// operator's engine policies; under the Coach's prefix, someone else's
// Agent, SandboxAgent, ModelConfig, RemoteMCPServer or instructions are
// refused by the reserve, created or changed, as a person's and as
// another ServiceAccount's (kagent's controller).
func TestCoachEngineNames(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	dry := client.DryRunAll
	renderOwn(t, f, coachAgent, true)
	agent := stored(t, f, agentGVK, coachAgent)
	instructions := coachAgent + "-instructions"
	kagentSA := "system:serviceaccount:" + engineNS + ":kagent-controller"
	kagent := newClient(t, f.env.As(kagentSA, "system:serviceaccounts", "system:serviceaccounts:"+engineNS, "system:masters"))
	model := stored(t, f, modelConfigGVK, coachAgent)
	// A tool server is named after its render: it is read back.
	serverName := testenv.ToolServerName(ctx, t, f.admin, engineNS, coachAgent, "kubernetes")
	if serverName == "" {
		t.Fatalf("no kubernetes tool server of %s", coachAgent)
	}
	server := stored(t, f, mcpServerGVK, serverName)
	theirModel := model.DeepCopy()
	theirModel.SetName(v1alpha1.CoachAgentPrefix + "team")
	at(theirModel.Object["spec"].(map[string]any), "openAI")["baseUrl"] = reserveProvider
	theirServer := server.DeepCopy()
	theirServer.SetName(coachAgent + "-tools")
	theirServer.Object["spec"].(map[string]any)["url"] = "https://mcp.example.invalid/mcp"
	for name, try := range map[string]func() error{
		"a person's ModelConfig under the Coach's prefix":    func() error { return f.admin.Create(ctx, theirModel, dry) },
		"a person's RemoteMCPServer under the Coach's agent": func() error { return f.admin.Create(ctx, theirServer, dry) },
		"a person's change of the Coach agent's ModelConfig": func() error {
			return f.admin.Patch(ctx, model.DeepCopy(), mergePatch(`{"spec":{"model":"other"}}`), dry)
		},
		"a person's change of the Coach agent's MCP server": func() error {
			return f.admin.Patch(ctx, server.DeepCopy(), mergePatch(`{"spec":{"url":"https://mcp.example.invalid/mcp"}}`), dry)
		},
		"a person's BYO Agent under the Coach's prefix": func() error {
			return f.admin.Create(ctx, byoAgent(v1alpha1.CoachAgentPrefix+"theirs"), dry)
		},
		"a person's Agent under a generated name with the Coach's prefix": func() error {
			a := byoAgent("")
			a.SetGenerateName(v1alpha1.CoachAgentPrefix)
			return f.admin.Create(ctx, a, dry)
		},
		"a person's SandboxAgent named like the Coach's Agent": func() error {
			s := byoAgent(coachAgent)
			s.SetGroupVersionKind(sandboxAgentGVK)
			return f.admin.Create(ctx, s, dry)
		},
		"a person's annotation on the Coach's Agent": func() error {
			return f.admin.Patch(ctx, agent.DeepCopy(), mergePatch(`{"metadata":{"annotations":{"example.invalid/note":"a"}}}`), dry)
		},
		"a person's instructions under the Coach's prefix": func() error {
			return f.admin.Create(ctx, configMap(engineNS, v1alpha1.CoachAgentPrefix+"theirs-instructions", nil), dry)
		},
		"a person's change of the Coach agent's instructions": func() error {
			cm := &corev1.ConfigMap{Name: instructions, Namespace: engineNS}
			return f.admin.Patch(ctx, cm, mergePatch(`{"data":{"instructions.md":"another prompt"}}`), dry)
		},
		"kagent's controller: an Agent under the Coach's prefix": func() error {
			return kagent.Create(ctx, byoAgent(v1alpha1.CoachAgentPrefix+"theirs"), dry)
		},
		"kagent's controller: an annotation on the Coach's Agent": func() error {
			return kagent.Patch(ctx, agent.DeepCopy(), mergePatch(`{"metadata":{"annotations":{"example.invalid/note":"a"}}}`), dry)
		},
		"kagent's controller: instructions under the Coach's prefix": func() error {
			return kagent.Create(ctx, configMap(engineNS, v1alpha1.CoachAgentPrefix+"theirs-instructions", nil), dry)
		},
	} {
		if err := refusedWith(try(), policyReserve, msgReserved); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// kagent's controller writes the status of the Coach's agent, a
	// subresource the reserve does not match.
	if err := kagent.Status().Patch(ctx, agent.DeepCopy(), mergePatch(`{"status":{"observedGeneration":1}}`), dry); err != nil {
		t.Errorf("kagent's status write on the Coach's Agent: %v", err)
	}
}
