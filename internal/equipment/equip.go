// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// ListName is the one equipment list's name (spec 18 §3.1).
const ListName = "main"

// MessageNoList is the Equipped condition's message without a list: the
// filter is off (spec 18 §8).
const MessageNoList = "no equipment list: every bound connector and the shipped instructions equip the role"

// Read reads the equipment list through c (the operator's cache, or the
// API reader for a survey); nil when there is none. The operator only reads it (ADR 0019 point 2).
func Read(ctx context.Context, c client.Reader) (*v1alpha1.TakeCareEquipmentList, error) {
	var l v1alpha1.TakeCareEquipmentList
	if err := c.Get(ctx, client.ObjectKey{Name: ListName}, &l); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read the equipment list: %w", err)
	}
	return &l, nil
}

// Equip resolves a role's equipment against the list (spec 18 §5.1): its
// instruction set's digest and the connectors of namespace it would give
// its agent, read once each by name. A connector that does not exist is
// skipped: the role reports it as it does without a list.
func Equip(ctx context.Context, c client.Reader, role v1alpha1.EquipmentRole, instructions, namespace string, names []string) (Resolution, error) {
	l, err := Read(ctx, c)
	if err != nil || l == nil {
		return Resolution{}, err
	}
	var connectors []*v1alpha1.TakeCareConnector
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		var conn v1alpha1.TakeCareConnector
		if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &conn); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return Resolution{}, fmt.Errorf("get connector %s: %w", name, err)
		}
		connectors = append(connectors, &conn)
	}
	return List{List: l}.Resolve(role, instructions, connectors), nil
}

// Instructions is the refusal of the role's instructions, if any.
func (r Resolution) Instructions() (Refusal, bool) {
	i := slices.IndexFunc(r.Refusals, func(f Refusal) bool { return f.Piece == v1alpha1.PieceInstructions })
	if i < 0 {
		return Refusal{}, false
	}
	return r.Refusals[i], true
}

// LeftOutWhy is the phrase a role's conditions give for a connector left
// out, empty when it is not.
func (r Resolution) LeftOutWhy(connector string) string {
	if !r.LeftOut(connector) {
		return ""
	}
	i := slices.IndexFunc(r.Refusals, func(f Refusal) bool { return f.Piece == v1alpha1.PieceMCPServer && f.Connector == connector })
	return fmt.Sprintf("connector %s is left out by the equipment list (%s)", connector, r.Refusals[i].Reason)
}

// InstructionsMessage is the phrase of a role whose instructions the list
// does not hold, naming the digest needed.
func (r Resolution) InstructionsMessage() string {
	f, _ := r.Instructions()
	return fmt.Sprintf("not rendered: the equipment list does not list this operator's instruction set for the role (%s); the agent last rendered is left as it is and receives no run", f.Detail)
}

// Waiting is why a run of a role waits Queued while the equipment list does
// not hold the role's instructions (spec 18 §5.3), in the run's
// status.reason; empty when the role's Ready says nothing of it.
func Waiting(kind, name string, conds []metav1.Condition) string {
	ready := meta.FindStatusCondition(conds, v1alpha1.ConditionReady)
	if ready == nil || ready.Status == metav1.ConditionTrue || ready.Reason != v1alpha1.ReasonInstructionsNotListed {
		return ""
	}
	return fmt.Sprintf("%s: the %s %s waits for the equipment list to hold its instructions", v1alpha1.ReasonInstructionsNotListed, kind, name)
}

// Condition is a role's Equipped condition (spec 18 §5.5): True Equipped
// when nothing is refused or there is no list, True AuditWouldRefuse
// naming what Enforce would leave out, False EquipmentRefused naming what
// is left out. A report connector is never named: it is never left out.
func Condition(r Resolution, generation int64) metav1.Condition {
	c := metav1.Condition{Type: v1alpha1.ConditionEquipped, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonEquipped, ObservedGeneration: generation}
	msg := Message(r.Refusals)
	switch {
	case !r.Listed:
		c.Message = MessageNoList
	case msg == "":
		c.Message = "every piece the role is equipped with is listed (enforcement " + string(cmp.Or(r.Enforcement, v1alpha1.EnforcementAudit)) + ")"
	case r.Enforced():
		c.Status, c.Reason, c.Message = metav1.ConditionFalse, v1alpha1.ReasonEquipmentRefused, msg
	default:
		c.Reason, c.Message = v1alpha1.ReasonAuditWouldRefuse, msg
	}
	return c
}

// Recorder emits a role's events.
type Recorder interface {
	Eventf(regarding, related runtime.Object, eventtype, reason, action, note string, args ...any)
}

// Speaker says a role's Equipped transitions, each once, never at each
// reconcile (spec 18 §5.5): a Warning, EquipmentRefused or
// AuditWouldRefuse, when the pieces refused change; EquipmentAccepted when
// the last one is resolved. The status a reconcile starts from can be
// stale (the cache has not seen the previous reconcile's patch yet), so a
// transition read from it is said only when it is not what the Speaker
// said last for that object. After a restart the Speaker remembers
// nothing, and the status alone decides; a role recreated under the same
// name is a new object. The zero value is ready to use.
type Speaker struct {
	mu   sync.Mutex
	said map[types.NamespacedName]spoken
}

// spoken is what the Speaker said last of one object: "" for
// EquipmentAccepted.
type spoken struct {
	uid  types.UID
	said string
}

// Forget drops what the Speaker said of the role named key: its reconciler
// calls it when the role is not found, so that a deleted role leaves
// nothing behind.
func (s *Speaker) Forget(key types.NamespacedName) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.said, key)
}

// Say emits the event that the change from before to after calls for, if
// any, on o.
func (s *Speaker) Say(rec Recorder, o client.Object, before, after []metav1.Condition) {
	next := meta.FindStatusCondition(after, v1alpha1.ConditionEquipped)
	if rec == nil || next == nil {
		return
	}
	prev := meta.FindStatusCondition(before, v1alpha1.ConditionEquipped)
	wasRefused := prev != nil && refused(prev.Reason)
	var said string // "" says EquipmentAccepted
	switch {
	case refused(next.Reason) && (!wasRefused || prev.Reason != next.Reason || prev.Message != next.Message):
		said = next.Reason + ": " + next.Message
	case !refused(next.Reason) && wasRefused:
	default:
		return
	}
	key, now := client.ObjectKeyFromObject(o), spoken{uid: o.GetUID(), said: said}
	s.mu.Lock()
	if last, known := s.said[key]; known && last == now {
		s.mu.Unlock()
		return
	}
	if s.said == nil {
		s.said = map[types.NamespacedName]spoken{}
	}
	s.said[key] = now
	s.mu.Unlock()
	if said == "" {
		rec.Eventf(o, nil, corev1.EventTypeNormal, v1alpha1.ReasonEquipmentAccepted, "Reconcile", "%s", next.Message)
		return
	}
	rec.Eventf(o, nil, corev1.EventTypeWarning, next.Reason, "Reconcile", "%s", next.Message)
}

func refused(reason string) bool {
	return reason == v1alpha1.ReasonEquipmentRefused || reason == v1alpha1.ReasonAuditWouldRefuse
}
