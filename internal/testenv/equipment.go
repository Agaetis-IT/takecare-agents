// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
)

// Digests the equipment tests pin: the tool set every connector of a test
// serves, and an instruction set no operator carries.
const (
	PinnedTools = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	OtherSet    = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

// Pin writes a connector's tool-set digest (PinnedTools), as the connector
// controller does once both sessions of a round agree (spec 18 §3.2).
func Pin(t *testing.T, c client.Client, namespace string, names ...string) {
	t.Helper()
	for _, name := range names {
		var conn v1alpha1.TakeCareConnector
		if err := c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, &conn); err != nil {
			t.Fatal(err)
		}
		conn.Status.ToolsDigest = PinnedTools
		if err := c.Status().Update(context.Background(), &conn); err != nil {
			t.Fatal(err)
		}
	}
}

// EquipmentList creates or replaces the equipment list: the add-ons named
// pinned to PinnedTools, the role kind's instructions to the digest given.
func EquipmentList(t *testing.T, c client.Client, enforcement v1alpha1.EquipmentEnforcement, role v1alpha1.EquipmentRole, instructions string, addons ...string) {
	t.Helper()
	ctx := context.Background()
	l := &v1alpha1.TakeCareEquipmentList{}
	l.Name = equipment.ListName
	err := c.Get(ctx, client.ObjectKeyFromObject(l), l)
	exists := err == nil
	l.Spec = v1alpha1.TakeCareEquipmentListSpec{Enforcement: enforcement}
	for _, a := range addons {
		l.Spec.MCPServers = append(l.Spec.MCPServers, v1alpha1.EquipmentMCPServer{Name: a, Addon: a, ToolsDigests: []v1alpha1.EquipmentDigest{PinnedTools}})
	}
	l.Spec.Instructions = []v1alpha1.EquipmentInstructions{{Role: role, Digests: []v1alpha1.EquipmentDigest{v1alpha1.EquipmentDigest(instructions)}}}
	if exists {
		err = c.Update(ctx, l)
	} else {
		err = c.Create(ctx, l)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Equipped is a role's Equipped condition in one line: "<status> <reason>:
// <message>".
func Equipped(conds []metav1.Condition) string {
	c := meta.FindStatusCondition(conds, v1alpha1.ConditionEquipped)
	if c == nil {
		return "no Equipped condition"
	}
	return string(c.Status) + " " + c.Reason + ": " + c.Message
}
