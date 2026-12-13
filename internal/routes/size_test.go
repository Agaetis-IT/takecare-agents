// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package routes

import (
	"context"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// MaxExpressionLength is the gateway CRD's own bound, as the API server
// holding the pinned CRDs applies it: a route's argument rule whose whole
// expression is exactly that long is applied and stored as written, one
// character more is refused (the check bites), and the policy keeps the
// rule applied before.
func TestCallsExpressionAtTheCRDBound(t *testing.T) {
	ctx := context.Background()
	raw, r := intendantRole(t)
	gw := Gateway{Name: gatewayName}
	const conn = "code-propose"
	// rule pads a tool name so that CallsExpression(rule) is n characters.
	rule := func(n int) string {
		head, tail := `!has(mcp.tool) || mcp.tool.name in ["`, `"]`
		return head + strings.Repeat("a", n-len(CallsExpression(head+tail))) + tail
	}
	stored := func() string {
		p := &unstructured.Unstructured{}
		p.SetGroupVersionKind(PolicyGVK)
		if err := raw.Get(ctx, client.ObjectKey{Namespace: ns, Name: CallsPolicyName(r, conn)}, p); err != nil {
			t.Fatal(err)
		}
		exprs, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
		if len(exprs) != 1 {
			t.Fatalf("%d expressions stored, want 1", len(exprs))
		}
		return exprs[0]
	}
	largest := rule(MaxExpressionLength)
	if n := len(CallsExpression(largest)); n != MaxExpressionLength {
		t.Fatalf("the largest rule is %d characters, want %d", n, MaxExpressionLength)
	}
	m := MCP{Connector: conn, Backend: "mcp-" + conn, Tools: []string{"propose_change"}, CallRule: largest}
	if err := EnsureMCP(ctx, raw, gw, r, m); err != nil {
		t.Fatalf("a rule of %d characters is refused: %v", MaxExpressionLength, err)
	}
	if got := stored(); got != CallsExpression(largest) {
		t.Errorf("the stored rule is %d characters, not the one applied", len(got))
	}
	m.CallRule = rule(MaxExpressionLength + 1)
	err := EnsureMCP(ctx, raw, gw, r, m)
	if !apierrors.IsInvalid(err) {
		t.Fatalf("a rule of %d characters: err %v, want Invalid from the CRD's bound", MaxExpressionLength+1, err)
	}
	if got := stored(); got != CallsExpression(largest) {
		t.Errorf("the refused rule replaced the stored one (%d characters)", len(got))
	}
}
