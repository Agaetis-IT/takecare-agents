// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package equipment reports the equipment list as the operator reads it
// (spec 18 §3.1, §5.5): whether it holds its rules, its counts, and what
// the roles' Equipped conditions say was left out, or would be under
// Audit. It is the list's status's one writer: the role controllers never
// write it, so that the aggregate does not flap between them. The
// customer's GitOps writes the list; the operator only reads it.
package equipment

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// ListName is the one equipment list's name.
const ListName = equipment.ListName

// The operator reads the list and writes its status, nothing else. The
// roles are read with the rights their own controllers hold.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareequipmentlists,verbs=get;list;watch
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareequipmentlists/status,verbs=patch

// Reconciler writes the equipment list's status and the refused gauge.
type Reconciler struct {
	client.Client
	// OperatorNamespace holds the roles.
	OperatorNamespace string
	Refused           *prometheus.GaugeVec
}

// role is a role resource as the reconciler reads it.
type role struct {
	kind, namespace, name string
	conditions            []metav1.Condition
}

// Reconcile reads the roles' Equipped conditions and the list, and
// reports them. Without a list, the gauge says nothing is refused and
// nothing is written.
func (r *Reconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	roles, err := r.roles(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}
	agg := aggregate(roles)
	r.gauge(agg.byKind)
	var list v1alpha1.TakeCareEquipmentList
	if err := r.Get(ctx, client.ObjectKey{Name: ListName}, &list); err != nil {
		if apierrors.IsNotFound(err) {
			log.FromContext(ctx).V(1).Info("no equipment list: every bound connector and the shipped instructions equip the roles")
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("read the equipment list: %w", err)
	}
	before := list.DeepCopy()
	report(&list, agg)
	// SetStatusCondition keeps the transition time of a status that did
	// not change: an unchanged list compares equal.
	if equality.Semantic.DeepEqual(before.Status, list.Status) {
		return ctrl.Result{}, nil
	}
	if err := r.Status().Patch(ctx, &list, client.MergeFrom(before)); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("report equipment list %s: %w", list.Name, err)
	}
	return ctrl.Result{}, nil
}

// roles lists the six role kinds of the operator namespace.
func (r *Reconciler) roles(ctx context.Context) ([]role, error) {
	var out []role
	in := client.InNamespace(r.OperatorNamespace)
	var docs v1alpha1.TakeCareDocList
	var kines v1alpha1.TakeCareKineList
	var mecanos v1alpha1.TakeCareMecanoList
	var guides v1alpha1.TakeCareGuideList
	var intendants v1alpha1.TakeCareIntendantList
	var coaches v1alpha1.TakeCareCoachList
	for _, l := range []client.ObjectList{&docs, &kines, &mecanos, &guides, &intendants, &coaches} {
		if err := r.List(ctx, l, in); err != nil {
			return nil, fmt.Errorf("list the roles: %w", err)
		}
	}
	add := func(kind string, o metav1.Object, st v1alpha1.RoleStatus) {
		out = append(out, role{kind: kind, namespace: o.GetNamespace(), name: o.GetName(), conditions: st.Conditions})
	}
	for i := range docs.Items {
		add(KindDoc, &docs.Items[i], docs.Items[i].Status.RoleStatus)
	}
	for i := range kines.Items {
		add(KindKine, &kines.Items[i], kines.Items[i].Status.RoleStatus)
	}
	for i := range mecanos.Items {
		add(KindMecano, &mecanos.Items[i], mecanos.Items[i].Status.RoleStatus)
	}
	for i := range guides.Items {
		add(KindGuide, &guides.Items[i], guides.Items[i].Status.RoleStatus)
	}
	for i := range intendants.Items {
		add(KindIntendant, &intendants.Items[i], intendants.Items[i].Status.RoleStatus)
	}
	for i := range coaches.Items {
		add(KindCoach, &coaches.Items[i], coaches.Items[i].Status.RoleStatus)
	}
	return out, nil
}

// The role kinds, as the refusals and the gauge name them.
const (
	KindDoc       = "TakeCareDoc"
	KindKine      = "TakeCareKine"
	KindMecano    = "TakeCareMecano"
	KindGuide     = "TakeCareGuide"
	KindIntendant = "TakeCareIntendant"
	KindCoach     = "TakeCareCoach"
)

var kinds = []string{KindDoc, KindKine, KindMecano, KindGuide, KindIntendant, KindCoach}

var pieces = []v1alpha1.EquipmentPiece{v1alpha1.PieceMCPServer, v1alpha1.PieceInstructions}

// aggregated is what the roles' Equipped conditions say together.
type aggregated struct {
	// refused counts every piece left out, or that would be.
	refused int
	// refusals are the pieces named, sorted.
	refusals []v1alpha1.EquipmentRefusal
	// byKind counts the roles with a piece of each kind refused.
	byKind map[string]map[v1alpha1.EquipmentPiece]int
}

// aggregate reads each role's Equipped condition: False
// (EquipmentRefused) or True with AuditWouldRefuse names its pieces in
// equipment.Message's form.
func aggregate(roles []role) aggregated {
	agg := aggregated{byKind: map[string]map[v1alpha1.EquipmentPiece]int{}}
	for _, k := range kinds {
		agg.byKind[k] = map[v1alpha1.EquipmentPiece]int{}
	}
	for _, ro := range roles {
		c := meta.FindStatusCondition(ro.conditions, v1alpha1.ConditionEquipped)
		if c == nil || (c.Reason != v1alpha1.ReasonEquipmentRefused && c.Reason != v1alpha1.ReasonAuditWouldRefuse) {
			continue
		}
		named, more, err := equipment.ParseMessage(c.Message)
		if err != nil {
			more = 0
		}
		agg.refused += len(named) + more
		seen := map[v1alpha1.EquipmentPiece]bool{}
		for _, p := range named {
			agg.refusals = append(agg.refusals, v1alpha1.EquipmentRefusal{
				Kind: ro.kind, Namespace: ro.namespace, Name: ro.name, Piece: p.Piece, Connector: p.Connector, Reason: p.Reason,
			})
			if !seen[p.Piece] {
				seen[p.Piece] = true
				agg.byKind[ro.kind][p.Piece]++
			}
		}
	}
	slices.SortFunc(agg.refusals, func(a, b v1alpha1.EquipmentRefusal) int {
		return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name),
			strings.Compare(string(a.Piece), string(b.Piece)), strings.Compare(a.Connector, b.Connector))
	})
	return agg
}

// report sets the list's status from its spec and the roles' refusals:
// Ready, the counts, the refusals and the generation read.
func report(list *v1alpha1.TakeCareEquipmentList, agg aggregated) {
	cond := metav1.Condition{Type: v1alpha1.ConditionReady, ObservedGeneration: list.Generation}
	if err := equipment.Validate(list); err != nil {
		cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, v1alpha1.ReasonListInvalid, err.Error()
	} else {
		cond.Status, cond.Reason = metav1.ConditionTrue, v1alpha1.ReasonListAccepted
		cond.Message = fmt.Sprintf("%d MCP servers and %d role kinds' instructions listed, enforcement %s",
			len(list.Spec.MCPServers), len(list.Spec.Instructions), cmp.Or(list.Spec.Enforcement, v1alpha1.EnforcementAudit))
	}
	meta.SetStatusCondition(&list.Status.Conditions, cond)
	list.Status.ObservedGeneration = list.Generation
	list.Status.MCPServers = count(len(list.Spec.MCPServers))
	list.Status.Instructions = count(len(list.Spec.Instructions))
	list.Status.Refused = count(agg.refused)
	list.Status.Refusals = agg.refusals[:min(len(agg.refusals), v1alpha1.MaxEquipmentRefusals)]
	if len(list.Status.Refusals) == 0 {
		list.Status.Refusals = nil
	}
}

// count is n as a status count: the API server bounds the lists far
// below int32.
func count(n int) int32 {
	return int32(min(n, math.MaxInt32)) //nolint:gosec // bounded by min
}

// gauge sets every kind and piece, zero included, so that a series
// resolved goes to zero rather than vanishing.
func (r *Reconciler) gauge(byKind map[string]map[v1alpha1.EquipmentPiece]int) {
	if r.Refused == nil {
		return
	}
	for _, k := range kinds {
		for _, p := range pieces {
			r.Refused.WithLabelValues(k, string(p)).Set(float64(byKind[k][p]))
		}
	}
}

// NewRefusedGauge registers takecare_equipment_refused, or returns the
// one already registered.
func NewRefusedGauge(reg prometheus.Registerer) (*prometheus.GaugeVec, error) {
	g := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: semconv.MetricEquipmentRefused,
		Help: "Roles, per kind and piece (mcpServer, instructions), with a piece the equipment list left out, or would under Audit."},
		[]string{"kind", "piece"})
	err := reg.Register(g)
	if err == nil {
		return g, nil
	}
	if already, ok := errors.AsType[prometheus.AlreadyRegisteredError](err); ok {
		if existing, ok := already.ExistingCollector.(*prometheus.GaugeVec); ok {
			return existing, nil
		}
	}
	return nil, fmt.Errorf("register %s: %w", semconv.MetricEquipmentRefused, err)
}

// equippedChanged passes a role's creation, deletion, and an update that
// changed its Equipped condition: nothing else of a role moves the list's
// status.
var equippedChanged = predicate.Funcs{
	UpdateFunc: func(e event.UpdateEvent) bool {
		return !equality.Semantic.DeepEqual(equipped(e.ObjectOld), equipped(e.ObjectNew))
	},
}

func equipped(o client.Object) *metav1.Condition {
	var conds []metav1.Condition
	switch x := o.(type) {
	case *v1alpha1.TakeCareDoc:
		conds = x.Status.Conditions
	case *v1alpha1.TakeCareKine:
		conds = x.Status.Conditions
	case *v1alpha1.TakeCareMecano:
		conds = x.Status.Conditions
	case *v1alpha1.TakeCareGuide:
		conds = x.Status.Conditions
	case *v1alpha1.TakeCareIntendant:
		conds = x.Status.Conditions
	case *v1alpha1.TakeCareCoach:
		conds = x.Status.Conditions
	}
	c := meta.FindStatusCondition(conds, v1alpha1.ConditionEquipped)
	if c == nil {
		return nil
	}
	// The transition time alone is no change.
	return &metav1.Condition{Status: c.Status, Reason: c.Reason, Message: c.Message}
}

// SetupWithManager registers the controller: the list's spec, and the
// roles' Equipped conditions, each reconciling the one list.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	toList := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{Name: ListName}}
	})
	inOperatorNS := predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetNamespace() == r.OperatorNamespace })
	b := ctrl.NewControllerManagedBy(mgr).
		Named("equipment").
		For(&v1alpha1.TakeCareEquipmentList{}, builder.WithPredicates(predicate.GenerationChangedPredicate{}))
	for _, o := range []client.Object{&v1alpha1.TakeCareDoc{}, &v1alpha1.TakeCareKine{}, &v1alpha1.TakeCareMecano{}, &v1alpha1.TakeCareGuide{}, &v1alpha1.TakeCareIntendant{}, &v1alpha1.TakeCareCoach{}} {
		b = b.Watches(o, toList, builder.WithPredicates(inOperatorNS, equippedChanged))
	}
	return b.Complete(r)
}
