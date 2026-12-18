// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package admission

import (
	"context"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// coachAgent is a Coach's engine agent, named with the Coach's prefix.
const coachAgent = v1alpha1.CoachAgentPrefix + "x"

// TestCoachEngineNames: the operator's Agent of a Coach, with its
// ModelConfig and RemoteMCPServers, is admitted by the operator's engine
// policies; under the Coach's prefix, someone else's ModelConfig or
// RemoteMCPServer is refused by the reserve, created or changed.
func TestCoachEngineNames(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	dry := client.DryRunAll
	renderOwn(t, f, coachAgent, true)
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
	} {
		if err := refusedWith(try(), policyReserve, msgReserved); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
