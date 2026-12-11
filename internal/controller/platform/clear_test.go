// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package platform

import (
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The gap's rule, for a connector stored before the API required https
// with headersFrom (ADR 0037).
func TestCredentialInClear(t *testing.T) {
	creds := []v1alpha1.HeaderFrom{{Name: "Authorization", SecretKeyRef: v1alpha1.SecretKeyRef{Name: "crm-token", Key: "token"}}}
	tests := []struct {
		name    string
		url     string
		headers []v1alpha1.HeaderFrom
		want    bool
	}{
		{"headers over http", "http://crm.example.internal:8080/mcp", creds, true},
		{"headers over https", "https://crm.example.internal/mcp", creds, false},
		{"http without headers", "http://open.example.internal/mcp", nil, false},
		{"an add-on", "", nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &v1alpha1.TakeCareConnector{Spec: v1alpha1.TakeCareConnectorSpec{MCP: v1alpha1.MCPSpec{URL: tc.url, HeadersFrom: tc.headers}}}
			if got := credentialInClear(c); got != tc.want {
				t.Errorf("credentialInClear = %v, want %v", got, tc.want)
			}
		})
	}
}
