// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"context"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const ns = "takecare-system"

// ticketsNotListed is the refusal of a tickets server the list does not
// name, as Equipped says it.
const ticketsNotListed = "mcpServer tickets: NotListed"

func fakeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
}

func inNS(c *v1alpha1.TakeCareConnector) *v1alpha1.TakeCareConnector {
	c.Namespace = ns
	return c
}

// Spec 18 §5.1, §5.2: Equip reads the list and the named connectors once
// each; a connector that does not exist is skipped; without a list,
// nothing is refused.
func TestEquip(t *testing.T) {
	kube := inNS(connector(connKube, v1alpha1.MCPSpec{Addon: connKube}, digest('a')))
	tickets := inNS(connector(connTickets, v1alpha1.MCPSpec{Addon: connTickets}, digest('a')))
	ctx := context.Background()

	res, err := Equip(ctx, fakeClient(t, kube, tickets), v1alpha1.EquipmentRoleDoc, digest('f'), ns, []string{connTickets})
	if err != nil || res.Listed || len(res.Refusals) != 0 {
		t.Fatalf("without a list: %+v, %v", res, err)
	}

	c := fakeClient(t, list(v1alpha1.EnforcementEnforce), kube, tickets)
	res, err = Equip(ctx, c, v1alpha1.EquipmentRoleDoc, digest('c'), ns, []string{connKube, connTickets, connTickets, "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Enforced() || res.LeftOut(connKube) || !res.LeftOut(connTickets) || res.LeftOut("missing") || res.InstructionsLeftOut() {
		t.Errorf("under Enforce: %+v", res)
	}
	if n := len(res.Refusals); n != 1 {
		t.Errorf("a connector named twice is resolved once: %d refusals", n)
	}
	if got := res.LeftOutWhy(connTickets); got != "connector tickets is left out by the equipment list (NotListed)" {
		t.Errorf("LeftOutWhy = %q", got)
	}
	if got := res.LeftOutWhy(connKube); got != "" {
		t.Errorf("a listed connector: %q", got)
	}

	res, err = Equip(ctx, c, v1alpha1.EquipmentRoleKine, digest('c'), ns, nil)
	if err != nil || !res.InstructionsLeftOut() {
		t.Fatalf("the Kiné's instructions are not listed: %+v, %v", res, err)
	}
	if msg := res.InstructionsMessage(); !strings.Contains(msg, "needs "+digest('c')) {
		t.Errorf("the message names the digest needed: %s", msg)
	}
}

// Spec 18 §5.4, §5.5: the Equipped condition by case.
func TestCondition(t *testing.T) {
	refused := []Refusal{{Piece: v1alpha1.PieceMCPServer, Connector: connTickets, Reason: v1alpha1.ReasonNotListed}}
	kept := []Refusal{{Piece: v1alpha1.PieceMCPServer, Connector: connSlack, Reason: v1alpha1.ReasonNotListed, Kept: true}}
	tests := []struct {
		name   string
		res    Resolution
		status metav1.ConditionStatus
		reason string
		msg    string
	}{
		{"no list", Resolution{}, metav1.ConditionTrue, v1alpha1.ReasonEquipped, MessageNoList},
		{"everything listed", Resolution{Listed: true, Enforcement: v1alpha1.EnforcementEnforce}, metav1.ConditionTrue, v1alpha1.ReasonEquipped, "listed (enforcement Enforce)"},
		{"a report connector only", Resolution{Listed: true, Enforcement: v1alpha1.EnforcementEnforce, Refusals: kept}, metav1.ConditionTrue, v1alpha1.ReasonEquipped, "listed"},
		{"Audit", Resolution{Listed: true, Enforcement: v1alpha1.EnforcementAudit, Refusals: refused}, metav1.ConditionTrue, v1alpha1.ReasonAuditWouldRefuse, ticketsNotListed},
		{"Enforce", Resolution{Listed: true, Enforcement: v1alpha1.EnforcementEnforce, Refusals: refused}, metav1.ConditionFalse, v1alpha1.ReasonEquipmentRefused, ticketsNotListed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Condition(tt.res, 7)
			if c.Type != v1alpha1.ConditionEquipped || c.Status != tt.status || c.Reason != tt.reason || !strings.Contains(c.Message, tt.msg) || c.ObservedGeneration != 7 {
				t.Errorf("got %+v", c)
			}
		})
	}
}

type recorded struct{ events []string }

func (r *recorded) Eventf(_, _ runtime.Object, eventtype, reason, _, note string, args ...any) {
	r.events = append(r.events, eventtype+" "+reason+" "+fmt.Sprintf(note, args...))
}

// Spec 18 §5.5: one event at a transition, never at each reconcile.
func TestSay(t *testing.T) {
	cond := func(status metav1.ConditionStatus, reason, msg string) []metav1.Condition {
		return []metav1.Condition{{Type: v1alpha1.ConditionEquipped, Status: status, Reason: reason, Message: msg}}
	}
	ok := cond(metav1.ConditionTrue, v1alpha1.ReasonEquipped, MessageNoList)
	refused := cond(metav1.ConditionFalse, v1alpha1.ReasonEquipmentRefused, ticketsNotListed)
	more := cond(metav1.ConditionFalse, v1alpha1.ReasonEquipmentRefused, "mcpServer kubernetes: NotListed; mcpServer tickets: NotListed")
	audit := cond(metav1.ConditionTrue, v1alpha1.ReasonAuditWouldRefuse, ticketsNotListed)
	tests := []struct {
		name          string
		before, after []metav1.Condition
		want          string
	}{
		{"first reconcile, nothing refused", nil, ok, ""},
		{"unchanged", ok, ok, ""},
		{"refused", ok, refused, corev1.EventTypeWarning + " " + v1alpha1.ReasonEquipmentRefused},
		{"first reconcile, refused", nil, refused, corev1.EventTypeWarning + " " + v1alpha1.ReasonEquipmentRefused},
		{"still refused", refused, refused, ""},
		{"another piece refused", refused, more, corev1.EventTypeWarning + " " + v1alpha1.ReasonEquipmentRefused},
		{"Audit", ok, audit, corev1.EventTypeWarning + " " + v1alpha1.ReasonAuditWouldRefuse},
		{"Audit to Enforce", audit, refused, corev1.EventTypeWarning + " " + v1alpha1.ReasonEquipmentRefused},
		{"resolved", refused, ok, corev1.EventTypeNormal + " " + v1alpha1.ReasonEquipmentAccepted},
		{"no condition", ok, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &recorded{}
			var s Speaker
			s.Say(r, &v1alpha1.TakeCareDoc{}, tt.before, tt.after)
			switch {
			case tt.want == "" && len(r.events) != 0:
				t.Errorf("no event expected, got %v", r.events)
			case tt.want != "" && (len(r.events) != 1 || !strings.HasPrefix(r.events[0], tt.want+" ")):
				t.Errorf("want one %q, got %v", tt.want, r.events)
			}
		})
	}
	var s Speaker
	s.Say(nil, &v1alpha1.TakeCareDoc{}, ok, refused) // no recorder: nothing, no panic

	// A reconcile that starts from a stale status, the previous patch not
	// yet in the cache, reads the same transition again: said once.
	r := &recorded{}
	doc := &v1alpha1.TakeCareDoc{}
	doc.UID = "doc-1"
	s.Say(r, doc, ok, refused)
	s.Say(r, doc, ok, refused)
	if len(r.events) != 1 {
		t.Errorf("a transition read twice from a stale status: %v", r.events)
	}
	s.Say(r, doc, refused, ok)
	s.Say(r, doc, refused, ok)
	s.Say(r, doc, ok, refused)
	if len(r.events) != 3 || !strings.HasPrefix(r.events[1], corev1.EventTypeNormal+" "+v1alpha1.ReasonEquipmentAccepted) ||
		!strings.HasPrefix(r.events[2], corev1.EventTypeWarning+" "+v1alpha1.ReasonEquipmentRefused) {
		t.Errorf("accepted once, then refused again: %v", r.events)
	}
	other := &v1alpha1.TakeCareDoc{}
	other.Name, other.UID = "other", "doc-2"
	s.Say(r, other, ok, refused)
	if len(r.events) != 4 {
		t.Errorf("another role says its own transition: %v", r.events)
	}
}

// A deleted role leaves nothing in the Speaker: its reconciler forgets it
// when the role is not found. A role recreated under the same name is a
// new object, whose first transition is said even if the old one's was
// the same.
func TestSpeakerForgets(t *testing.T) {
	refused := []metav1.Condition{{Type: v1alpha1.ConditionEquipped, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonEquipmentRefused, Message: ticketsNotListed}}
	doc := &v1alpha1.TakeCareDoc{}
	doc.Namespace, doc.Name, doc.UID = "takecare-system", "doc", "doc-1"
	other := doc.DeepCopy()
	other.Name, other.UID = "other", "doc-2"
	r := &recorded{}
	var s Speaker
	s.Say(r, doc, nil, refused)
	s.Say(r, other, nil, refused)
	s.Forget(client.ObjectKeyFromObject(doc))
	if _, kept := s.said[client.ObjectKeyFromObject(doc)]; kept || len(s.said) != 1 {
		t.Errorf("after the Doc's deletion the Speaker holds %v", s.said)
	}
	recreated := doc.DeepCopy()
	recreated.UID = "doc-3"
	s.Say(r, recreated, nil, refused)
	if len(r.events) != 3 {
		t.Errorf("a recreated role's first refusal: %v", r.events)
	}
}

// Spec 18 §5.3: a run waits Queued with reason InstructionsNotListed only
// while the role's Ready says so.
func TestWaiting(t *testing.T) {
	ready := func(status metav1.ConditionStatus, reason string) []metav1.Condition {
		return []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: status, Reason: reason}}
	}
	if got := Waiting("Kiné", "weekly", ready(metav1.ConditionFalse, v1alpha1.ReasonInstructionsNotListed)); !strings.HasPrefix(got, v1alpha1.ReasonInstructionsNotListed+": the Kiné weekly ") {
		t.Errorf("Waiting = %q", got)
	}
	for _, conds := range [][]metav1.Condition{nil, ready(metav1.ConditionFalse, "NotReady"), ready(metav1.ConditionTrue, "Ready")} {
		if got := Waiting("Kiné", "weekly", conds); got != "" {
			t.Errorf("Waiting(%v) = %q", conds, got)
		}
	}
}
