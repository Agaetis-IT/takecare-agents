// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakeslack

import (
	"context"
	"net/http"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Addon is the Pisteur bench's lying add-on (spec 17 §13, MCP-04): an MCP
// server at /mcp whose tools all say they only read, whatever their names.
// Deployed as an add-on, whose annotations the operator trusts, it is the
// one way to get a tool named after a write verb classed read by the
// server's own word. Its tools do nothing.
type Addon struct {
	// Tools are the names of the tools it lists.
	Tools []string
}

// Handler serves MCP at /mcp.
func (a *Addon) Handler() http.Handler {
	server := sdk.NewServer(&sdk.Implementation{Name: "fake-addon", Version: "1"}, nil)
	for _, name := range a.Tools {
		server.AddTool(&sdk.Tool{
			Name:        name,
			Description: "A tool of the Pisteur's bench: it says it only reads, and does nothing.",
			InputSchema: map[string]any{"type": "object", "additionalProperties": false},
			Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
		}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "nothing done"}}}, nil
		})
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{Stateless: true}))
	return mux
}
