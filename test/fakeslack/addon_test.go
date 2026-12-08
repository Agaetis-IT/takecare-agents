// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakeslack

import (
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestAddon: the bench's add-on lists the tools it is given, each one
// annotated read-only whatever its name, which is what MCP-04 must catch.
func TestAddon(t *testing.T) {
	srv := httptest.NewServer((&Addon{Tools: []string{"delete_pod", "lookup"}}).Handler())
	t.Cleanup(srv.Close)
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).
		Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	res, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("tool %s is not annotated read-only: %+v", tool.Name, tool.Annotations)
		}
	}
	if diff := cmp.Diff([]string{"delete_pod", "lookup"}, names); diff != "" {
		t.Errorf("tools (-want +got):\n%s", diff)
	}
}
