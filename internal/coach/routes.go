// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// OperatorRoutes names the Coach's MCP routes the operator calls with its
// own token (spec 19 §11): beside the agent, those of the connectors bound
// as cluster, which its collector reads; alone, the metrics connector's. A
// connector has one route per Coach, so one bound as cluster and in another
// slot admits the operator too. Every other MCP route is the agent's alone.
func OperatorRoutes(c *v1alpha1.TakeCareCoach) (beside map[string]bool, alone string) {
	role := routes.Role{Kind: Kind, Name: c.Name}
	beside = make(map[string]bool, len(c.Spec.Connectors.Cluster))
	for _, name := range c.Spec.Connectors.Cluster {
		beside[routes.MCPRouteName(role, name)] = true
	}
	alone = routes.MCPRouteName(role, c.Spec.Connectors.Metrics)
	delete(beside, alone)
	return beside, alone
}
