// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package guide runs the Guide's controller (spec 16 §3.1, §10, §11): its
// conditions, its connectors and their coverage of its ground, its routes
// on the internal Gateway and its agent in the engine, the Rope's route on
// the Rope Gateway with the Bib's policy, and the retention of its
// conversations (§9); and the lead-climber turns the Rope's endpoint
// (internal/rope) records: the Queuer queues them, the Runner runs them
// (§5.1, §10).
package guide

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	guideagent "github.com/agaetis-it/takecare-agents/internal/guide"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Finalizer removes the Guide's objects in the engine namespace, which
// cannot carry an owner reference to it (ADR 0001).
const Finalizer = "takecare.agaetis.fr/engine-objects"

// Condition reasons.
const (
	ReasonReady          = "Ready"
	ReasonNotReady       = "NotReady"
	ReasonSuspended      = "Suspended"
	ReasonSupported      = "Supported"
	ReasonNotImplemented = "NotImplemented"
	ReasonResolved       = "Resolved"
	ReasonNotRendered    = "NotRendered"
	ReasonComplete       = "Complete"
)

const requeueNotReady = 30 * time.Second

// Reconciler reconciles TakeCareGuides. It answers no call: the Rope's
// endpoint does, and the Runner runs the turns.
type Reconciler struct {
	// equipped says the Equipped transitions, each once (spec 18 §5.5).
	equipped equipment.Speaker
	client.Client
	// Reader reads what the operator does not cache, the issuers' CA
	// ConfigMaps; the Client when nil.
	Reader            client.Reader
	OperatorNamespace string
	EngineNamespace   string
	Engine            engine.Agents
	Models            engine.Models
	// Bib renders the Bib of the Guide's agent (ADR 0030): its sidecar and
	// the policy on each of its model and MCP routes; nil renders none,
	// for the tests of other features. BibEvents wakes every Guide when
	// the cluster's issuer or keys change.
	Bib       *roleagent.Bib
	BibEvents <-chan event.TypedGenericEvent[struct{}]
	// Lookup places the scope's entities through a bound Map; nil asks
	// nothing, and the entities on a ground are blind spots.
	Lookup *coverage.Lookup
	// Rope is where the Rope's routes go; its Gateway empty without the
	// Rope (rope.enabled off).
	Rope Rope
	// Recorder emits the events a person should see.
	Recorder recorder.EventRecorder
	// Now is time.Now when nil.
	Now func() time.Time
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Reconcile computes the Guide's state from its spec and what it depends
// on, applies it and reports it.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var g v1alpha1.TakeCareGuide
	if err := r.Get(ctx, req.NamespacedName, &g); err != nil {
		if apierrors.IsNotFound(err) {
			r.equipped.Forget(req.NamespacedName)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !g.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.remove(ctx, &g)
	}
	st := &status{generation: g.Generation, now: r.now()}
	st.level = level(&g, st)
	if reason := nameRefused(g.Name); reason != "" {
		// Stored before the API refused such names: nothing is rendered.
		for _, c := range []string{v1alpha1.ConditionEngineReady, v1alpha1.ConditionRopeReady, v1alpha1.ConditionReady} {
			st.set(c, false, reason, v1alpha1.MessageGuideName)
		}
		return ctrl.Result{}, r.writeStatus(ctx, &g, st)
	}
	if controllerutil.AddFinalizer(&g, Finalizer) {
		if err := r.Update(ctx, &g); err != nil {
			return ctrl.Result{}, fmt.Errorf("add the finalizer to %s: %w", g.Name, err)
		}
	}
	requeue, err := r.reconcileGuide(ctx, &g, st)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.writeStatus(ctx, &g, st); err != nil {
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).V(1).Info("reconciled", "level", st.level, "ready", st.isTrue(v1alpha1.ConditionReady), "rope", st.isTrue(v1alpha1.ConditionRopeReady))
	return ctrl.Result{RequeueAfter: requeue}, nil
}

// nameRefused is the reason of a name the API refuses at creation, empty
// for a good one: too long, or holding a dot, which the engine's Service
// name and the Rope's path cannot carry.
func nameRefused(name string) string {
	switch {
	case len(name) > v1alpha1.MaxGuideName:
		return v1alpha1.ReasonNameTooLong
	case strings.Contains(name, "."):
		return v1alpha1.ReasonNameInvalid
	}
	return ""
}

// level is the level the Guide works at: Expert is not in 1.0 and works as
// Practitioner (spec 16 §4).
func level(g *v1alpha1.TakeCareGuide, st *status) v1alpha1.Level {
	switch g.Spec.Level {
	case v1alpha1.LevelExpert:
		st.set(v1alpha1.ConditionLevelSupported, false, ReasonNotImplemented, "Expert is not in 1.0: the Guide works at the Practitioner level")
		return v1alpha1.LevelPractitioner
	case "":
		st.set(v1alpha1.ConditionLevelSupported, true, ReasonSupported, "the Guide works at the Apprentice level")
		return v1alpha1.LevelApprentice
	}
	st.set(v1alpha1.ConditionLevelSupported, true, ReasonSupported, "the Guide works at the "+string(g.Spec.Level)+" level")
	return g.Spec.Level
}

// reconcileGuide renders the routes, the agent and the Rope; it returns
// when to look again, zero for never.
func (r *Reconciler) reconcileGuide(ctx context.Context, g *v1alpha1.TakeCareGuide, st *status) (time.Duration, error) {
	role := roleOf(g)
	p, err := platformOf(ctx, r.Client)
	if err != nil {
		return 0, err
	}
	model, reason, message := roleagent.Model(p, g.Spec.Model)
	if model == "" {
		st.set(v1alpha1.ConditionModelResolved, false, reason, message)
	} else {
		st.set(v1alpha1.ConditionModelResolved, true, ReasonResolved, "model "+model)
	}
	names := make([]string, 0, len(g.Spec.Connectors))
	for _, ref := range g.Spec.Connectors {
		names = append(names, ref.Name)
	}
	res, err := equipment.Equip(ctx, r.Client, v1alpha1.EquipmentRoleGuide, instructions(), g.Namespace, names)
	if err != nil {
		return 0, err
	}
	meta.SetStatusCondition(&st.conditions, equipment.Condition(res, g.Generation))
	b, err := r.connectors(ctx, g, res, st)
	if err != nil {
		return 0, err
	}
	var requeue time.Duration
	switch {
	case p == nil || p.Spec.Gateway.GatewayRef == nil || p.Status.GatewayURL == "":
		st.set(v1alpha1.ConditionEngineReady, false, ReasonNotRendered, "not rendered: the platform's gateway is not ready")
		requeue = requeueNotReady
	default:
		if err := r.render(ctx, g, role, routes.Gateway{Name: p.Spec.Gateway.GatewayRef.Name}, b, model); err != nil {
			return 0, err
		}
		if res.InstructionsLeftOut() {
			// Not rendered: the agent last rendered stays as it is; the
			// Rope still takes calls, and each turn ends Failed with the
			// not-ready phrase (spec 18 §5.3).
			st.set(v1alpha1.ConditionEngineReady, false, v1alpha1.ReasonInstructionsNotListed, res.InstructionsMessage())
			break
		}
		if requeue, err = r.renderAgent(ctx, g, p, role, b, model, st); err != nil {
			return 0, err
		}
	}
	ropeWait, err := r.rope(ctx, g, st)
	if err != nil {
		return 0, err
	}
	if requeue == 0 || (ropeWait > 0 && ropeWait < requeue) {
		requeue = ropeWait
	}
	st.ready(g.Spec.Suspend)
	return requeue, nil
}

// render writes the Guide's routes on the internal Gateway: one MCP route
// per connector given to the agent with its allow-list, the A2A route to
// its agent (the operator's only, spec 16 §5.1), and its model route; it
// prunes the rest. No route to another agent: the Guide calls nobody.
func (r *Reconciler) render(ctx context.Context, g *v1alpha1.TakeCareGuide, role routes.Role, gw routes.Gateway, b binding, model string) error {
	keep := map[string]bool{}
	for _, m := range b.routes {
		keep[m.Connector] = true
		if err := routes.EnsureMCP(ctx, r.Client, gw, role, m); err != nil {
			return err
		}
	}
	if err := routes.EnsureA2A(ctx, r.Client, gw, role, r.Engine.Endpoint(r.EngineNamespace, guideagent.AgentName(g))); err != nil {
		return err
	}
	var models []string
	if model != "" {
		if err := routes.EnsureModel(ctx, r.Client, gw, role, model); err != nil {
			return err
		}
		models = []string{model}
	}
	return routes.Prune(ctx, r.Client, role, keep, models, true)
}

// remove deletes what the Guide has on the gateways and in the engine
// namespace, then lets it go.
func (r *Reconciler) remove(ctx context.Context, g *v1alpha1.TakeCareGuide) error {
	if !controllerutil.ContainsFinalizer(g, Finalizer) {
		return nil
	}
	if err := r.removeRope(ctx, g); err != nil {
		return err
	}
	if err := routes.Prune(ctx, r.Client, roleOf(g), nil, nil, false); err != nil {
		return err
	}
	if err := r.removeEngine(ctx, g); err != nil {
		return err
	}
	controllerutil.RemoveFinalizer(g, Finalizer)
	if err := r.Update(ctx, g); err != nil {
		return fmt.Errorf("remove the finalizer of %s: %w", g.Name, err)
	}
	return nil
}

// roleOf is the Guide's identity on the gateway's routes.
func roleOf(g *v1alpha1.TakeCareGuide) routes.Role {
	return routes.Role{
		Kind: guideagent.Kind, Name: g.Name, Namespace: g.Namespace,
		Owner:  *metav1.NewControllerRef(g, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareGuide)),
		Labels: map[string]string{"app.kubernetes.io/part-of": "takecare", v1alpha1.LabelRole: guideagent.Kind},
	}
}

// platformOf returns the platform (cluster-scoped), nil when there is none.
func platformOf(ctx context.Context, c client.Reader) (*v1alpha1.TakeCarePlatform, error) {
	var list v1alpha1.TakeCarePlatformList
	if err := c.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list platforms: %w", err)
	}
	if len(list.Items) == 0 {
		return nil, nil
	}
	slices.SortFunc(list.Items, func(a, b v1alpha1.TakeCarePlatform) int { return strings.Compare(a.Name, b.Name) })
	return &list.Items[0], nil
}

// writeStatus patches the status, only when it changed.
func (r *Reconciler) writeStatus(ctx context.Context, g *v1alpha1.TakeCareGuide, st *status) error {
	before := g.DeepCopy()
	g.Status.ObservedGeneration = g.Generation
	g.Status.Level = st.level
	g.Status.BlindSpots = st.blindSpots
	g.Status.Callers = st.callers
	g.Status.Rope = nil
	if st.url != "" {
		g.Status.Rope = &v1alpha1.GuideRopeStatus{URL: st.url}
	}
	for _, c := range st.conditions {
		meta.SetStatusCondition(&g.Status.Conditions, c)
	}
	if fmt.Sprint(before.Status) == fmt.Sprint(g.Status) {
		return nil
	}
	if err := r.Status().Patch(ctx, g, client.MergeFrom(before)); err != nil {
		return fmt.Errorf("update status of %s: %w", g.Name, err)
	}
	r.equipped.Say(r.Recorder, g, before.Status.Conditions, g.Status.Conditions)
	return nil
}

// SetupWithManager watches the Guide, what its routes, agent and Rope are
// made of (connectors, the platform, the approved list, the Ranger), and
// what it renders.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	all := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		return r.guides(ctx)
	})
	changed := builder.WithPredicates(predicate.Or(predicate.GenerationChangedPredicate{}, statusChanged{}))
	b := ctrl.NewControllerManagedBy(mgr).
		Named("takecareguide").
		For(&v1alpha1.TakeCareGuide{}).
		Watches(&v1alpha1.TakeCareConnector{}, all, changed).
		Watches(&v1alpha1.TakeCarePlatform{}, all, changed).
		Watches(&v1alpha1.TakeCareApprovedList{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1alpha1.TakeCareEquipmentList{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1alpha1.TakeCareRanger{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{}))
	// A turn's end wakes its Guide: a rendering held back by it applies.
	b = b.Watches(&v1alpha1.TakeCareConversation{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
		c, ok := o.(*v1alpha1.TakeCareConversation)
		if !ok || c.Spec.Guide == "" {
			return nil
		}
		return []reconcile.Request{{Namespace: c.Namespace, Name: c.Spec.Guide}}
	}), builder.WithPredicates(turnEnded{}))
	for _, gvk := range routes.Kinds() {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		b = b.Owns(u)
	}
	for _, gvk := range append(r.Engine.AgentTypes(), r.Models.OwnedTypes()...) {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		b = b.Watches(u, roleagent.EnqueueOwner(guideagent.Kind, r.OperatorNamespace))
	}
	return roleagent.WatchKeys(b, r.BibEvents, r.guides).Complete(r)
}

func (r *Reconciler) guides(ctx context.Context) []reconcile.Request {
	var list v1alpha1.TakeCareGuideList
	if err := r.List(ctx, &list, client.InNamespace(r.OperatorNamespace)); err != nil {
		log.FromContext(ctx).Error(err, "list Guides to enqueue")
		return nil
	}
	out := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return out
}

// statusChanged passes updates whose status changed (a connector's tools
// and readiness, the platform's gateway URL).
type statusChanged struct{ predicate.Funcs }

func (statusChanged) Update(e event.UpdateEvent) bool {
	switch a := e.ObjectOld.(type) {
	case *v1alpha1.TakeCareConnector:
		b, ok := e.ObjectNew.(*v1alpha1.TakeCareConnector)
		return ok && fmt.Sprint(a.Status) != fmt.Sprint(b.Status)
	case *v1alpha1.TakeCarePlatform:
		b, ok := e.ObjectNew.(*v1alpha1.TakeCarePlatform)
		return ok && fmt.Sprint(a.Status) != fmt.Sprint(b.Status)
	}
	return false
}

// turnEnded passes the updates that end a conversation's turn: Queued or
// Running before, neither after. A record's creation or deletion wakes
// nothing.
type turnEnded struct{ predicate.Funcs }

func (turnEnded) Create(event.CreateEvent) bool   { return false }
func (turnEnded) Delete(event.DeleteEvent) bool   { return false }
func (turnEnded) Generic(event.GenericEvent) bool { return false }

func (turnEnded) Update(e event.UpdateEvent) bool {
	a, ok := e.ObjectOld.(*v1alpha1.TakeCareConversation)
	b, okNew := e.ObjectNew.(*v1alpha1.TakeCareConversation)
	inFlight := func(p v1alpha1.RunPhase) bool { return p == v1alpha1.RunQueued || p == v1alpha1.RunRunning }
	return ok && okNew && inFlight(a.Status.Phase) && !inFlight(b.Status.Phase)
}

// status collects one reconciliation's verdicts before they are written.
type status struct {
	generation int64
	now        time.Time
	level      v1alpha1.Level
	conditions []metav1.Condition
	blindSpots []v1alpha1.BlindSpot
	callers    []v1alpha1.GuideCallerStatus
	url        string
}

func (s *status) set(condType string, ok bool, reason, message string) {
	c := metav1.Condition{Type: condType, Status: metav1.ConditionFalse, Reason: reason, Message: message, ObservedGeneration: s.generation, LastTransitionTime: metav1.NewTime(s.now)}
	if ok {
		c.Status = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&s.conditions, c)
}

func (s *status) isTrue(condType string) bool {
	return meta.IsStatusConditionTrue(s.conditions, condType)
}

func (s *status) reason(condType string) string {
	if c := meta.FindStatusCondition(s.conditions, condType); c != nil {
		return c.Reason
	}
	return ""
}

// ready sets Ready: connectors usable, model resolved, agent in the engine
// and the Rope ready. Blind spots degrade without stopping the Guide.
func (s *status) ready(suspended bool) {
	if suspended {
		s.set(v1alpha1.ConditionReady, false, ReasonSuspended, "spec.suspend is set: the Guide answers nothing")
		return
	}
	for _, c := range []string{v1alpha1.ConditionConnectorsReady, v1alpha1.ConditionModelResolved, v1alpha1.ConditionEngineReady, v1alpha1.ConditionRopeReady} {
		if !s.isTrue(c) {
			msg := c + " is False"
			if found := meta.FindStatusCondition(s.conditions, c); found != nil {
				msg = c + ": " + found.Message
			}
			s.set(v1alpha1.ConditionReady, false, ReasonNotReady, msg)
			return
		}
	}
	s.set(v1alpha1.ConditionReady, true, ReasonReady, "the Guide's agent answers through its routes, behind the Rope")
}
