// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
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
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/callrule"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/pause"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Kind is the Coach's role kind on the gateway's routes.
const Kind = coachagent.Kind

// Finalizer removes the Coach's objects in the engine namespace, which
// cannot carry an owner reference to it (ADR 0001); its routes go first.
const Finalizer = "takecare.agaetis.fr/engine-objects"

// Condition reasons.
const (
	ReasonReady          = "Ready"
	ReasonNotReady       = "NotReady"
	ReasonSuspended      = "Suspended"
	ReasonSupported      = "Supported"
	ReasonNotImplemented = "NotImplemented"
	ReasonResolved       = "Resolved"
	ReasonLevelChanged   = "LevelChanged"
	// ReasonNotRendered (EngineReady): the Coach's agent is not in the
	// engine.
	ReasonNotRendered = "NotRendered"
)

const (
	requeueNotReady = 30 * time.Second
	// conflictRetry: a status write that met a newer Coach is made again
	// on a new read.
	conflictRetry = time.Second
	// maxWake bounds every requeue: what is further ahead is planned again
	// by then.
	maxWake = 24 * time.Hour
)

// Reconciler reconciles TakeCareCoaches: their conditions, their scope
// against the other Coaches', the validity of their peaks, their routes on
// the gateway and their agent in the engine (spec 19 §3.1, §9, §11), the
// triggers of their reviews (§7) and the floor of their future peaks (§8).
// The status's observedGeneration is written with the floor of that
// generation, never before it, so that a reader of the floor (the Nutri,
// spec 20 §8) knows when it is not known.
type Reconciler struct {
	// equipped says the Equipped transitions, each once (spec 18 §5.5).
	equipped equipment.Speaker
	client.Client
	// Reader reads the reviews outside the cache before one is created;
	// Client when nil.
	Reader            client.Reader
	Recorder          recorder.EventRecorder
	OperatorNamespace string
	EngineNamespace   string
	// Engine and Models are the engine's boundary: the Coach's agent and
	// its model configuration.
	Engine engine.Agents
	Models engine.Models
	// Bib renders the Bib of the Coach's agent (ADR 0030): its sidecar and
	// the policy on each of its model and MCP routes; nil renders none,
	// for the tests of other features. BibEvents wakes every Coach when
	// the cluster's issuer or keys change.
	Bib       *roleagent.Bib
	BibEvents <-chan event.TypedGenericEvent[struct{}]
	// Lookup places the scope's entities through the bound Map, for the
	// scope overlap; nil asks nothing.
	Lookup *coverage.Lookup
	// Now is time.Now when nil; tests inject a clock.
	Now func() time.Time
	// Metrics holds the findings and the peaks of each Coach; nil says
	// nothing.
	Metrics *ReviewMetrics

	mu sync.Mutex
	// said holds, per Coach and event reason, what an event last said: a
	// reconcile that reads a copy of the Coach the cache has not refreshed
	// yet does not say it twice.
	said map[string]string
	// peaks holds, per Coach, when each of its peaks was first seen as it
	// is declared (seen).
	peaks map[types.UID]sights
}

// say reports whether message is new for the Coach and the reason, and
// records it.
func (r *Reconciler) say(c *v1alpha1.TakeCareCoach, reason, message string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := string(c.UID) + "/" + reason
	if last, ok := r.said[key]; ok && last == message {
		return false
	}
	if r.said == nil {
		r.said = map[string]string{}
	}
	r.said[key] = message
	return true
}

// unsay forgets what was said for the Coach and the reason: said again
// later, it is an event again.
func (r *Reconciler) unsay(c *v1alpha1.TakeCareCoach, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.said, string(c.UID)+"/"+reason)
}

// unsayTaken forgets what was said of the names of the Coach's reviews.
func (r *Reconciler) unsayTaken(c *v1alpha1.TakeCareCoach) {
	r.mu.Lock()
	defer r.mu.Unlock()
	maps.DeleteFunc(r.said, func(key, _ string) bool {
		return strings.HasPrefix(key, string(c.UID)+"/"+ReasonReviewNameTaken+"/")
	})
}

// forget drops everything held for a Coach that goes.
func (r *Reconciler) forget(c *v1alpha1.TakeCareCoach) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.peaks, c.UID)
	maps.DeleteFunc(r.said, func(key, _ string) bool { return strings.HasPrefix(key, string(c.UID)+"/") })
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// nameRefused is the reason of a name the API refuses at creation, empty
// for a good one: too long, or holding a dot, which the engine's Service
// name cannot carry.
func nameRefused(name string) string {
	switch {
	case len(name) > v1alpha1.MaxCoachName:
		return v1alpha1.ReasonNameTooLong
	case strings.Contains(name, "."):
		return v1alpha1.ReasonNameInvalid
	}
	return ""
}

// Reconcile computes the Coach's state from its spec and what it depends
// on, applies it and reports it.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if req.Namespace != r.OperatorNamespace {
		// The Coaches live in the operator namespace only.
		return ctrl.Result{}, nil
	}
	var c v1alpha1.TakeCareCoach
	if err := r.Get(ctx, req.NamespacedName, &c); err != nil {
		if apierrors.IsNotFound(err) {
			r.equipped.Forget(req.NamespacedName)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !c.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.remove(ctx, &c)
	}
	now := r.now()
	st := &status{generation: c.Generation, now: now}
	st.level = level(&c, st)
	if reason := nameRefused(c.Name); reason != "" {
		// Stored before the API refused such names: its agent could never
		// be deployed, so nothing is rendered and no write fails in a loop.
		// Its name never changes: no requeue.
		for _, t := range []string{v1alpha1.ConditionEngineReady, v1alpha1.ConditionReady} {
			st.set(t, false, reason, v1alpha1.MessageCoachName)
		}
		return ctrl.Result{}, r.writeStatus(ctx, &c, st)
	}
	if controllerutil.AddFinalizer(&c, Finalizer) {
		if err := r.Update(ctx, &c); err != nil {
			return ctrl.Result{}, fmt.Errorf("add the finalizer to %s: %w", c.Name, err)
		}
	}
	st.pause = pause.Read(c.Annotations, c.Status.Pause, now)
	meta.SetStatusCondition(&st.conditions, st.pause.Condition(c.Generation, now))
	peaksWake := peaksValid(c.Spec.Peaks, now, st)
	// Neither an error here nor a review that could not be created keeps the
	// floor from being written: the error comes after. With one here the
	// Coach is not Ready, so no review is created and the due ones wait.
	requeue, failed := r.reconcileCoach(ctx, &c, st)
	var err error
	st.plan, err = r.plan(ctx, &c, st)
	if failed = errors.Join(failed, err); st.plan == nil {
		return ctrl.Result{}, failed
	}
	if err := r.writeStatus(ctx, &c, st); err != nil {
		if apierrors.IsConflict(err) && failed == nil {
			// The Coach changed since it was read: nothing was written.
			return ctrl.Result{RequeueAfter: conflictRetry}, nil
		}
		return ctrl.Result{}, errors.Join(failed, err)
	}
	if failed != nil {
		return ctrl.Result{}, failed
	}
	log.FromContext(ctx).V(1).Info("reconciled", "level", st.level, "ready", st.isTrue(v1alpha1.ConditionReady))
	return ctrl.Result{RequeueAfter: soonest(requeue, st.pause.Wake(now), peaksWake, st.plan.wake)}, nil
}

// soonest is the shortest of the waits above zero, at most maxWake, zero
// for none.
func soonest(waits ...time.Duration) time.Duration {
	out := time.Duration(0)
	for _, w := range waits {
		out = pause.Earliest(out, w)
	}
	return min(out, maxWake)
}

// level is the level the Coach works at: Apprentice only in 1.0 (spec 19
// §2), so a Practitioner or Expert Coach works as an Apprentice.
func level(c *v1alpha1.TakeCareCoach, st *status) v1alpha1.Level {
	switch c.Spec.Level {
	case "", v1alpha1.LevelApprentice:
		st.set(v1alpha1.ConditionLevelSupported, true, ReasonSupported, "the Coach works at the Apprentice level")
	default:
		st.set(v1alpha1.ConditionLevelSupported, false, ReasonNotImplemented, string(c.Spec.Level)+" is not implemented in 1.0: the Coach works at the Apprentice level")
	}
	return v1alpha1.LevelApprentice
}

// reconcileCoach evaluates everything but the level and the peaks, and
// renders the routes and the agent; it returns when to look again, zero
// for never.
func (r *Reconciler) reconcileCoach(ctx context.Context, c *v1alpha1.TakeCareCoach, st *status) (time.Duration, error) {
	role := roleOf(c)
	// Equipped says what the list makes of the Coach's spec at this
	// generation, whether or not it renders: under ScopeOverlap too.
	res, err := equipment.Equip(ctx, r.Client, v1alpha1.EquipmentRoleCoach, instructions(), c.Namespace, agentNames(c))
	if err != nil {
		return 0, err
	}
	meta.SetStatusCondition(&st.conditions, equipment.Condition(res, c.Generation))
	other, shared, err := r.overlap(ctx, c)
	if err != nil {
		return 0, err
	}
	if other != "" {
		msg := overlapMessage(other, shared)
		for _, t := range []string{v1alpha1.ConditionConnectorsReady, v1alpha1.ConditionModelResolved, v1alpha1.ConditionEngineReady, v1alpha1.ConditionReady} {
			st.set(t, false, v1alpha1.ReasonScopeOverlap, msg)
		}
		return 0, r.removeAll(ctx, c, role)
	}
	p, err := platformOf(ctx, r.Client)
	if err != nil {
		return 0, err
	}
	model, reason, message := roleagent.Model(p, c.Spec.Model)
	if model == "" {
		st.set(v1alpha1.ConditionModelResolved, false, reason, message)
	} else {
		st.set(v1alpha1.ConditionModelResolved, true, ReasonResolved, "model "+model)
	}
	b, err := r.connectors(ctx, c, res, st)
	if err != nil {
		return 0, err
	}
	var requeue time.Duration
	switch {
	case p == nil || p.Spec.Gateway.GatewayRef == nil || p.Status.GatewayURL == "":
		// What was rendered stays: a gateway that is not ready yet may pass
		// by itself.
		st.set(v1alpha1.ConditionEngineReady, false, ReasonNotRendered, "not rendered: the platform's gateway is not ready")
		requeue = requeueNotReady
	default:
		// The gateway's layer first, then the agent.
		if err := r.render(ctx, c, role, routes.Gateway{Name: p.Spec.Gateway.GatewayRef.Name}, b, model); err != nil {
			return 0, err
		}
		if res.InstructionsLeftOut() {
			// Not rendered: the agent last rendered stays as it is (spec 18
			// §5.3).
			st.set(v1alpha1.ConditionEngineReady, false, v1alpha1.ReasonInstructionsNotListed, res.InstructionsMessage())
			break
		}
		if requeue, err = r.renderAgent(ctx, c, p, role, b, model, st); err != nil {
			return 0, err
		}
	}
	st.ready(c.Spec.Suspend)
	if e := meta.FindStatusCondition(st.conditions, v1alpha1.ConditionEngineReady); !c.Spec.Suspend && e != nil && e.Reason == v1alpha1.ReasonInstructionsNotListed {
		st.set(v1alpha1.ConditionReady, false, v1alpha1.ReasonInstructionsNotListed, e.Message)
	}
	return requeue, nil
}

// render writes the Coach's routes on the gateway: one MCP route per
// connector given to its agent with its allow-list (its policy before
// it), the A2A route to its agent, and its model route once the model is
// resolved; it prunes the rest, routes before their policies. The metrics
// route is the collector's, under its argument rule (metricsRoute): the
// policy that admits the operator alone on it comes first, whatever the
// agent's state, so that a connector moved from one of the agent's slots
// admits the agent no more. The policy another route has already follows
// its connector's slot at once too. A route that fails to apply does not
// stop the others, the A2A and model routes or the prune: its previous
// objects are kept as they are, and the failures are returned together, so
// the Coach is reconciled again.
func (r *Reconciler) render(ctx context.Context, c *v1alpha1.TakeCareCoach, role routes.Role, gw routes.Gateway, b binding, model string) error {
	keep := map[string]bool{}
	var errs []error
	for _, m := range b.all() {
		keep[m.Connector] = true
		metrics, admitted := b.metricsRoute != nil && m.Connector == b.metricsRoute.Connector, false
		name := routes.MCPRouteName(role, m.Connector)
		var err error
		switch {
		case metrics:
			admitted, _, err = callrule.Admits(ctx, r.Client, role, m.Connector, collect.QueryTool)
			if err == nil && r.Bib != nil {
				err = r.Bib.Close(ctx, r.Client, role, name)
			}
		case r.Bib != nil:
			agent := bib.Subject(r.EngineNamespace, coachagent.AgentName(c))
			err = r.Bib.Renew(ctx, r.Client, role, bibRoutesOf(r.Bib, c, []string{name}, agent, nil)[0])
		}
		if err == nil {
			err = routes.EnsureMCP(ctx, r.Client, gw, role, m)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("route to connector %s: %w", m.Connector, err))
		} else if metrics {
			r.sayMetricsRoute(c, m.Connector, admitted, b.metricsState)
		}
	}
	if err := routes.EnsureA2A(ctx, r.Client, gw, role, r.Engine.Endpoint(r.EngineNamespace, coachagent.AgentName(c))); err != nil {
		errs = append(errs, err)
	}
	var models []string
	if model != "" {
		if err := routes.EnsureModel(ctx, r.Client, gw, role, model); err != nil {
			errs = append(errs, err)
		}
		models = []string{model}
	}
	errs = append(errs, routes.Prune(ctx, r.Client, role, keep, models, true))
	return errors.Join(errs...)
}

// remove deletes what the Coach has in the engine namespace and on the
// gateway, then lets it go.
func (r *Reconciler) remove(ctx context.Context, c *v1alpha1.TakeCareCoach) error {
	if !controllerutil.ContainsFinalizer(c, Finalizer) {
		return nil
	}
	if err := r.removeAll(ctx, c, roleOf(c)); err != nil {
		return err
	}
	r.forget(c)
	r.Metrics.Forget(c)
	controllerutil.RemoveFinalizer(c, Finalizer)
	if err := r.Update(ctx, c); err != nil {
		return fmt.Errorf("remove the finalizer of %s: %w", c.Name, err)
	}
	return nil
}

// removeAll deletes every object rendered for the Coach, in both
// namespaces: its routes first, then its agent and model configuration.
func (r *Reconciler) removeAll(ctx context.Context, c *v1alpha1.TakeCareCoach, role routes.Role) error {
	if err := routes.Prune(ctx, r.Client, role, nil, nil, false); err != nil {
		return err
	}
	return r.removeEngine(ctx, c)
}

// roleOf is the Coach's identity on the gateway's routes. Its routes
// carry a controller reference to it, blockOwnerDeletion set.
func roleOf(c *v1alpha1.TakeCareCoach) routes.Role {
	return routes.Role{
		Kind: Kind, Name: c.Name, Namespace: c.Namespace,
		Owner:  *metav1.NewControllerRef(c, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareCoach)),
		Labels: map[string]string{"app.kubernetes.io/part-of": "takecare", v1alpha1.LabelRole: Kind},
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

// writeStatus writes the status and the events a human should see: a
// level change, a scope overlap that starts, a floor too large. The floor
// and observedGeneration go in one write, on the version of the Coach they
// were computed from: another one is a conflict, so that no
// observedGeneration stands beside an older floor. A write refused as too
// large is made again without the floor's lines, each of their peaks
// FloorTooLarge: the stale floor never stays. RoleStatus's blind spots are
// never written: a Coach's blind spots are its reviews' (spec 19 §6.4).
func (r *Reconciler) writeStatus(ctx context.Context, c *v1alpha1.TakeCareCoach, st *status) error {
	before := c.DeepCopy()
	c.Status.Level = st.level
	prevPause := pause.Previous(c.Status.Conditions)
	if st.pause.Reason != "" {
		c.Status.Pause = st.pause.Status()
	}
	for _, cond := range st.conditions {
		meta.SetStatusCondition(&c.Status.Conditions, cond)
	}
	c.Status.RenderPendingSince = st.pendingSince
	st.plan.write(c)
	patch := client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
	err := r.Status().Patch(ctx, c, patch)
	if tooLarge(err) && st.plan != nil {
		if less, ok := st.plan.floor.refused(); ok {
			st.plan.floor = less
			st.plan.write(c)
			err = r.Status().Patch(ctx, c, patch)
		}
	}
	if err != nil {
		return fmt.Errorf("update status of %s: %w", c.Name, err)
	}
	if st.plan != nil {
		r.sayFloor(c, before.Status.FloorIncomplete, st.plan.floor)
	}
	pause.Say(ctx, r.Recorder, c, v1alpha1.KindTakeCareCoach, st.pause, prevPause)
	r.equipped.Say(r.Recorder, c, before.Status.Conditions, c.Status.Conditions)
	if previous := before.Status.Level; previous != "" && previous != st.level && r.say(c, ReasonLevelChanged, string(st.level)) {
		r.Recorder.Eventf(c, nil, corev1.EventTypeNormal, ReasonLevelChanged, "Reconcile", "the Coach works at the %s level (was %s)", st.level, previous)
	}
	ready := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonScopeOverlap {
		r.unsay(c, v1alpha1.ReasonScopeOverlap)
		return nil
	}
	if old := meta.FindStatusCondition(before.Status.Conditions, v1alpha1.ConditionReady); (old == nil || old.Reason != v1alpha1.ReasonScopeOverlap) && r.say(c, v1alpha1.ReasonScopeOverlap, ready.Message) {
		r.Recorder.Eventf(c, nil, corev1.EventTypeWarning, v1alpha1.ReasonScopeOverlap, "Reconcile", "%s", ready.Message)
	}
	return nil
}

// SetupWithManager watches the Coach, the other Coaches (their scopes
// decide ScopeOverlap), what its routes and agent are made of (connectors,
// the platform, the equipment list), what it renders, and its reviews.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	all := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		return r.coaches(ctx)
	})
	b := ctrl.NewControllerManagedBy(mgr).
		Named("takecarecoach").
		For(&v1alpha1.TakeCareCoach{}).
		Watches(&v1alpha1.TakeCareCoach{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1alpha1.TakeCareConnector{}, all, builder.WithPredicates(predicate.Or(predicate.GenerationChangedPredicate{}, statusChanged{}))).
		Watches(&v1alpha1.TakeCarePlatform{}, all, builder.WithPredicates(predicate.Or(predicate.GenerationChangedPredicate{}, statusChanged{}))).
		Watches(&v1alpha1.TakeCareEquipmentList{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		// Not Owns: a review made by hand has no owner until it is adopted.
		Watches(&v1alpha1.TakeCarePeakReview{}, handler.EnqueueRequestsFromMapFunc(coachOf))
	for _, gvk := range routes.Kinds() {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		b = b.Owns(u)
	}
	// The agent and its model configuration live in the engine namespace,
	// without an owner reference: their labels name the Coach.
	for _, gvk := range append(r.Engine.AgentTypes(), r.Models.OwnedTypes()...) {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		b = b.Watches(u, handler.EnqueueRequestsFromMapFunc(r.owner))
	}
	return roleagent.WatchKeys(b, r.BibEvents, r.coaches).Complete(r)
}

// owner is the Coach an engine object's labels name. An engine object is
// trusted as a Coach's only when its owner namespace is the operator's:
// the Coaches live there.
func (r *Reconciler) owner(_ context.Context, o client.Object) []reconcile.Request {
	l := o.GetLabels()
	if l[v1alpha1.LabelRole] != Kind || l["takecare.agaetis.fr/owner"] == "" || r.OperatorNamespace == "" ||
		l["takecare.agaetis.fr/owner-ns"] != r.OperatorNamespace {
		return nil
	}
	return []reconcile.Request{{Namespace: r.OperatorNamespace, Name: l["takecare.agaetis.fr/owner"]}}
}

// coachOf is the Coach a review names.
func coachOf(_ context.Context, o client.Object) []reconcile.Request {
	rv, ok := o.(*v1alpha1.TakeCarePeakReview)
	if !ok {
		return nil
	}
	return []reconcile.Request{{Namespace: rv.Namespace, Name: rv.Spec.CoachRef.Name}}
}

func (r *Reconciler) coaches(ctx context.Context) []reconcile.Request {
	var list v1alpha1.TakeCareCoachList
	if err := r.List(ctx, &list, client.InNamespace(r.OperatorNamespace)); err != nil {
		log.FromContext(ctx).Error(err, "list Coaches to enqueue")
		return nil
	}
	out := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return out
}

// statusChanged passes updates whose status changed (a connector's tools
// and readiness, a Map revision, the platform's gateway URL).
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

// status collects one reconciliation's verdicts before they are written.
type status struct {
	generation int64
	level      v1alpha1.Level
	conditions []metav1.Condition
	now        time.Time
	// pendingSince is since when a new rendering of the agent waits, nil
	// when none does.
	pendingSince *metav1.Time
	// pause is the person's pause as read in this reconcile (ADR 0023).
	pause pause.State
	// plan is the reviews to come and the floor; nil for a Coach whose
	// name is too long, which has neither.
	plan *planned
}

// MaxMessage bounds each condition's message the Coach writes, as the
// Equipped condition's (spec 18 §5.5): the stored Coach's size is measured
// with every condition at this bound (api/v1alpha1's size test).
const MaxMessage = equipment.MaxMessage

// clip cuts a message at MaxMessage bytes, on a character boundary, and
// says it was cut.
func clip(message string) string {
	if len(message) <= MaxMessage {
		return message
	}
	const more = " (cut)"
	return cut(message, MaxMessage-len(more)) + more
}

// cut is the start of s, at most n bytes, on a character boundary.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (s *status) set(condType string, ok bool, reason, message string) {
	c := metav1.Condition{Type: condType, Status: metav1.ConditionFalse, Reason: reason, Message: clip(message), ObservedGeneration: s.generation, LastTransitionTime: metav1.NewTime(s.now)}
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

// ready sets Ready: the cluster and metrics connectors bound, the model
// resolved and the agent in the engine. An optional connector that cannot
// be read, or a metrics connector that is not ready, degrades the reviews
// (a blind spot of each) without stopping them (spec 19 §3.1). An invalid
// peak leaves Ready as it is: PeaksValid names it, and the other peaks are
// still reviewed.
func (s *status) ready(suspended bool) {
	if suspended {
		s.set(v1alpha1.ConditionReady, false, ReasonSuspended, "spec.suspend is set: the Coach reviews nothing")
		return
	}
	for _, c := range []struct {
		ok   bool
		kind string
	}{
		{s.isTrue(v1alpha1.ConditionConnectorsReady) || s.reason(v1alpha1.ConditionConnectorsReady) == ReasonConnectorsDegraded, v1alpha1.ConditionConnectorsReady},
		{s.isTrue(v1alpha1.ConditionModelResolved), v1alpha1.ConditionModelResolved},
		{s.isTrue(v1alpha1.ConditionEngineReady), v1alpha1.ConditionEngineReady},
	} {
		if !c.ok {
			msg := c.kind + " is False"
			if found := meta.FindStatusCondition(s.conditions, c.kind); found != nil {
				msg = c.kind + ": " + found.Message
			}
			s.set(v1alpha1.ConditionReady, false, ReasonNotReady, msg)
			return
		}
	}
	s.set(v1alpha1.ConditionReady, true, ReasonReady, "the Coach's agent reviews through its routes on the gateway")
}
