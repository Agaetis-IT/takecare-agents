// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package platform

import (
	"context"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	crmHTTP   = "http://crm.example.internal:8080/mcp"
	headerKey = "token"
)

// The gap's rule, for a connector stored before the API required https
// with headersFrom (ADR 0037).
func TestCredentialInClear(t *testing.T) {
	creds := []v1alpha1.HeaderFrom{{Name: "Authorization", SecretKeyRef: v1alpha1.SecretKeyRef{Name: "crm-token", Key: headerKey}}}
	tests := []struct {
		name    string
		url     string
		headers []v1alpha1.HeaderFrom
		want    bool
	}{
		{"headers over http", crmHTTP, creds, true},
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

// The gap's detail, built from a connector stored before the API required
// https with headersFrom (the fake client skips the API's validation, as
// an object stored before the rule did): it names the connector, never the
// header or its Secret.
func TestCredentialInClearDetail(t *testing.T) {
	const ns = "takecare-system"
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	stored := &v1alpha1.TakeCareConnector{
		Name: "crm", Namespace: ns,
		Spec: v1alpha1.TakeCareConnectorSpec{
			Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorTickets},
			MCP: v1alpha1.MCPSpec{URL: crmHTTP, HeadersFrom: []v1alpha1.HeaderFrom{
				{Name: "X-Crm-Credential", SecretKeyRef: v1alpha1.SecretKeyRef{Name: "crm-credential-secret", Key: headerKey}},
			}},
		},
	}
	safe := &v1alpha1.TakeCareConnector{
		Name: "wiki", Namespace: ns,
		Spec: v1alpha1.TakeCareConnectorSpec{
			Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorTickets},
			MCP:   v1alpha1.MCPSpec{URL: "https://wiki.example.internal/mcp"},
		},
	}
	r := &Reconciler{
		Client:            fake.NewClientBuilder().WithScheme(scheme).WithObjects(stored, safe).Build(),
		OperatorNamespace: ns,
	}
	gaps := map[string]string{}
	if err := r.resourceGaps(context.Background(), func(id, detail string) { gaps[id] = detail }); err != nil {
		t.Fatal(err)
	}
	detail, ok := gaps[GapConnectorCredentialClear]
	if !ok {
		t.Fatalf("no %s gap: %v", GapConnectorCredentialClear, gaps)
	}
	if !strings.Contains(detail, "crm") || strings.Contains(detail, "wiki") {
		t.Errorf("the detail names the wrong connectors: %s", detail)
	}
	for _, leak := range []string{"X-Crm-Credential", "crm-credential-secret"} {
		if strings.Contains(detail, leak) {
			t.Errorf("the detail names %q: %s", leak, detail)
		}
	}
}
