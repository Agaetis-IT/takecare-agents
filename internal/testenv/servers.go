// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// serverHash is the length of the render hash in a tool server's name
// (kagent0103.serverName: <agent>-<16 hex>-<connector>).
const serverHash = 16

// ToolServer is what a role's tool server name stands for, the hash of
// its render dropped: <agent>-<connector>. A name of another shape is
// returned as it is.
func ToolServer(agent, server string) string {
	rest, ok := strings.CutPrefix(server, agent+"-")
	if !ok || len(rest) <= serverHash+1 || rest[serverHash] != '-' {
		return server
	}
	if _, err := hex.DecodeString(rest[:serverHash]); err != nil {
		return server
	}
	return agent + "-" + rest[serverHash+1:]
}

// NamedToolServer is the tool server a kagent Agent names for a connector,
// empty when it names none: the one of its current render, where
// ToolServerName may find an earlier render's not pruned yet.
func NamedToolServer(agent *unstructured.Unstructured, connector string) string {
	tools, _, _ := unstructured.NestedSlice(agent.Object, "spec", "declarative", "tools")
	for _, item := range tools {
		m, _ := item.(map[string]any)
		ref, _ := m["mcpServer"].(map[string]any)
		name, _ := ref["name"].(string)
		if ToolServer(agent.GetName(), name) == agent.GetName()+"-"+connector {
			return name
		}
	}
	return ""
}

// ToolServerName is the name of the RemoteMCPServer the operator wrote
// for an agent's connector, read from the API server: the one that
// carries the agent's label and whose name stands for <agent>-<connector>. Empty when
// there is none.
func ToolServerName(ctx context.Context, t *testing.T, c client.Reader, namespace, agent, connector string) string {
	t.Helper()
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(schema.GroupVersionKind{Group: "kagent.dev", Version: "v1alpha2", Kind: "RemoteMCPServerList"})
	if err := c.List(ctx, list, client.InNamespace(namespace), client.MatchingLabels{"takecare.agaetis.fr/agent": agent}); err != nil {
		t.Fatalf("list the RemoteMCPServers of %s: %v", agent, err)
	}
	for _, s := range list.Items {
		if ToolServer(agent, s.GetName()) == agent+"-"+connector {
			return s.GetName()
		}
	}
	return ""
}
