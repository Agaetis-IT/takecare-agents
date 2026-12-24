// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
)

const (
	ns       = "takecare-system"
	roleShop = "shop"
	connKube = "kubernetes"
)

func objectMeta(namespace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: namespace, Name: name}
}

func refused(enforce bool, refusals ...equipment.Refusal) metav1.Condition {
	c := metav1.Condition{Type: v1alpha1.ConditionEquipped, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonEquipmentRefused, Message: equipment.Message(refusals)}
	if !enforce {
		c.Status, c.Reason = metav1.ConditionTrue, v1alpha1.ReasonAuditWouldRefuse
	}
	return c
}

func server(connector, reason string) equipment.Refusal {
	return equipment.Refusal{Piece: v1alpha1.PieceMCPServer, Connector: connector, Reason: reason}
}

var instructions = equipment.Refusal{Piece: v1alpha1.PieceInstructions, Reason: v1alpha1.ReasonInstructionsNotListed, Detail: "needs sha256:" + strings.Repeat("f", 64)}

func objects() []client.Object {
	om := func(name string) metav1.ObjectMeta { return objectMeta(ns, name) }
	d := &v1alpha1.TakeCareDoc{ObjectMeta: om(roleShop)}
	d.Status.Conditions = []metav1.Condition{refused(true, instructions, server("runbooks", v1alpha1.ReasonNotListed), server(connKube, v1alpha1.ReasonDigestNotListed))}
	k := &v1alpha1.TakeCareKine{ObjectMeta: om(roleShop)}
	k.Status.Conditions = []metav1.Condition{refused(true, server("history", v1alpha1.ReasonNotDiscovered))}
	m := &v1alpha1.TakeCareMecano{ObjectMeta: om("fleet")}
	m.Status.Conditions = []metav1.Condition{refused(false, server("code", v1alpha1.ReasonNotPinnable))}
	g := &v1alpha1.TakeCareGuide{ObjectMeta: om("teams")}
	g.Status.Conditions = []metav1.Condition{refused(true, instructions)}
	in := &v1alpha1.TakeCareIntendant{ObjectMeta: om("survey")}
	in.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionEquipped, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonEquipped}}
	co := &v1alpha1.TakeCareCoach{ObjectMeta: om("peaks")}
	co.Status.Conditions = []metav1.Condition{refused(true, instructions, server("deployments", v1alpha1.ReasonNotListed))}
	other := &v1alpha1.TakeCareDoc{ObjectMeta: om("billing")}
	other.Status.Conditions = []metav1.Condition{refused(true, server("logs", v1alpha1.ReasonNotListed))}
	list := &v1alpha1.TakeCareEquipmentList{}
	list.Name, list.Generation = ListName, 3
	list.Spec.MCPServers = []v1alpha1.EquipmentMCPServer{{Name: connKube, Addon: connKube, ToolsDigests: []v1alpha1.EquipmentDigest{v1alpha1.EquipmentDigest("sha256:" + strings.Repeat("a", 64))}}}
	return []client.Object{d, k, m, g, in, co, other, list}
}

func newReconciler(t *testing.T, objs ...client.Object) (*Reconciler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithStatusSubresource(&v1alpha1.TakeCareEquipmentList{}).Build()
	g, err := NewRefusedGauge(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return &Reconciler{Client: c, OperatorNamespace: ns, Refused: g}, c
}

// Spec 18 §3.1 and §7.1: six role kinds with refused pieces make one
// status, sorted, the same over repeated reconciles; the gauge counts the
// roles per kind and piece.
func TestOneStatusFromEveryRole(t *testing.T) {
	r, c := newReconciler(t, objects()...)
	ctx := context.Background()
	var first v1alpha1.TakeCareEquipmentList
	for i := range 3 {
		if _, err := r.Reconcile(ctx, ctrl.Request{}); err != nil {
			t.Fatal(err)
		}
		var list v1alpha1.TakeCareEquipmentList
		if err := c.Get(ctx, client.ObjectKey{Name: ListName}, &list); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = list
			continue
		}
		if diff := cmp.Diff(first.Status, list.Status); diff != "" || list.ResourceVersion != first.ResourceVersion {
			t.Errorf("reconcile %d changed the status (-first +now):\n%s", i, diff)
		}
	}
	want := []v1alpha1.EquipmentRefusal{
		{Kind: KindCoach, Namespace: ns, Name: "peaks", Piece: v1alpha1.PieceInstructions, Reason: v1alpha1.ReasonInstructionsNotListed},
		{Kind: KindCoach, Namespace: ns, Name: "peaks", Piece: v1alpha1.PieceMCPServer, Connector: "deployments", Reason: v1alpha1.ReasonNotListed},
		{Kind: KindDoc, Namespace: ns, Name: "billing", Piece: v1alpha1.PieceMCPServer, Connector: "logs", Reason: v1alpha1.ReasonNotListed},
		{Kind: KindDoc, Namespace: ns, Name: roleShop, Piece: v1alpha1.PieceInstructions, Reason: v1alpha1.ReasonInstructionsNotListed},
		{Kind: KindDoc, Namespace: ns, Name: roleShop, Piece: v1alpha1.PieceMCPServer, Connector: connKube, Reason: v1alpha1.ReasonDigestNotListed},
		{Kind: KindDoc, Namespace: ns, Name: roleShop, Piece: v1alpha1.PieceMCPServer, Connector: "runbooks", Reason: v1alpha1.ReasonNotListed},
		{Kind: KindGuide, Namespace: ns, Name: "teams", Piece: v1alpha1.PieceInstructions, Reason: v1alpha1.ReasonInstructionsNotListed},
		{Kind: KindKine, Namespace: ns, Name: roleShop, Piece: v1alpha1.PieceMCPServer, Connector: "history", Reason: v1alpha1.ReasonNotDiscovered},
		{Kind: KindMecano, Namespace: ns, Name: "fleet", Piece: v1alpha1.PieceMCPServer, Connector: "code", Reason: v1alpha1.ReasonNotPinnable},
	}
	if diff := cmp.Diff(want, first.Status.Refusals); diff != "" {
		t.Errorf("refusals (-want +got):\n%s", diff)
	}
	if first.Status.Refused != 9 || first.Status.MCPServers != 1 || first.Status.Instructions != 0 || first.Status.ObservedGeneration != 3 {
		t.Errorf("counts: %+v", first.Status)
	}
	if !meta.IsStatusConditionTrue(first.Status.Conditions, v1alpha1.ConditionReady) {
		t.Errorf("Ready: %+v", first.Status.Conditions)
	}
	for _, g := range []struct {
		kind  string
		piece v1alpha1.EquipmentPiece
		want  float64
	}{
		{KindDoc, v1alpha1.PieceMCPServer, 2}, {KindDoc, v1alpha1.PieceInstructions, 1},
		{KindGuide, v1alpha1.PieceInstructions, 1}, {KindKine, v1alpha1.PieceMCPServer, 1},
		{KindMecano, v1alpha1.PieceMCPServer, 1}, {KindIntendant, v1alpha1.PieceMCPServer, 0},
		{KindCoach, v1alpha1.PieceMCPServer, 1}, {KindCoach, v1alpha1.PieceInstructions, 1},
	} {
		if got := testutil.ToFloat64(r.Refused.WithLabelValues(g.kind, string(g.piece))); got != g.want {
			t.Errorf("gauge %s/%s = %v, want %v", g.kind, g.piece, got, g.want)
		}
	}
}

// Past 20 pieces, the status keeps the first 20 and counts them all,
// those a role's message cut included.
func TestRefusalsAreBounded(t *testing.T) {
	for _, tc := range []struct {
		name       string
		pad        int
		wantListed int
	}{
		{"30 short names: the first 20", 0, v1alpha1.MaxEquipmentRefusals},
		{"30 long names: those the role's message holds", 40, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			many := make([]equipment.Refusal, 0, 30)
			for i := range 30 {
				many = append(many, server("c-"+strings.Repeat("x", tc.pad)+string(rune('a'+i%26))+string(rune('a'+i/26)), v1alpha1.ReasonNotListed))
			}
			d := &v1alpha1.TakeCareDoc{ObjectMeta: objectMeta(ns, roleShop)}
			d.Status.Conditions = []metav1.Condition{refused(true, many...)}
			if tc.wantListed < 0 {
				named, more, _ := equipment.ParseMessage(d.Status.Conditions[0].Message)
				if more == 0 || len(named) >= v1alpha1.MaxEquipmentRefusals {
					t.Fatalf("the message is not cut below 20: %d named, %d more", len(named), more)
				}
				tc.wantListed = len(named)
			}
			r, c := newReconciler(t, d, &v1alpha1.TakeCareEquipmentList{ObjectMeta: objectMeta("", ListName)})
			if _, err := r.Reconcile(context.Background(), ctrl.Request{}); err != nil {
				t.Fatal(err)
			}
			var list v1alpha1.TakeCareEquipmentList
			if err := c.Get(context.Background(), client.ObjectKey{Name: ListName}, &list); err != nil {
				t.Fatal(err)
			}
			if list.Status.Refused != 30 || len(list.Status.Refusals) != tc.wantListed {
				t.Errorf("refused %d, %d refusals listed, want 30 and %d", list.Status.Refused, len(list.Status.Refusals), tc.wantListed)
			}
		})
	}
}

// Without a list nothing is written and the gauge says nothing is
// refused; an invalid list is Ready False with the rule it breaks.
func TestNoListAndInvalidList(t *testing.T) {
	r, _ := newReconciler(t)
	if _, err := r.Reconcile(context.Background(), ctrl.Request{}); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(r.Refused.WithLabelValues(KindDoc, string(v1alpha1.PieceMCPServer))); got != 0 {
		t.Errorf("gauge without a list: %v", got)
	}
	bad := &v1alpha1.TakeCareEquipmentList{ObjectMeta: objectMeta("", ListName)}
	bad.Spec.MCPServers = []v1alpha1.EquipmentMCPServer{{Name: "a", Addon: "x", ToolsDigests: []v1alpha1.EquipmentDigest{"sha256:short"}}}
	r, c := newReconciler(t, bad)
	if _, err := r.Reconcile(context.Background(), ctrl.Request{}); err != nil {
		t.Fatal(err)
	}
	var list v1alpha1.TakeCareEquipmentList
	if err := c.Get(context.Background(), client.ObjectKey{Name: ListName}, &list); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(list.Status.Conditions, v1alpha1.ConditionReady)
	if cond == nil || cond.Reason != v1alpha1.ReasonListInvalid || !strings.Contains(cond.Message, "mcpServers a") {
		t.Errorf("Ready: %+v", cond)
	}
}
