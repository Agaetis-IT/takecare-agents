// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package ranger is the controller of the Ranger (spec 09): it renders the
// TakeCareRanger's Markers as agentgateway policies on the platform's
// Gateway, by level, and says in the status what is enforced. It reads no
// request: the gateway does.
package ranger

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/pause"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// Name is the one Ranger's name (the API refuses any other).
const Name = "main"

// Conditions and reasons of the Ranger (spec 09 §5).
const (
	ConditionEnforcing = "Enforcing"

	ReasonReady            = "Ready"
	ReasonMarkersPending   = "MarkersPending"
	ReasonMarkerRefused    = "MarkerRefused"
	ReasonPlatformMissing  = "PlatformMissing"
	ReasonGatewayMissing   = "GatewayMissing"
	ReasonSuspended        = "Suspended"
	ReasonAuditOnly        = "AuditOnly"
	ReasonEnforcing        = "Enforcing"
	ReasonSupported        = "Supported"
	ReasonLevelChanged     = "LevelChanged"
	ReasonEnforcingChanged = "EnforcingChanged"
	// ReasonModelNotAllowed: a role's route to a model its kind may not
	// call is refused (spec 09 §4, allowed models).
	ReasonModelNotAllowed = "ModelNotAllowed"
	// ReasonA2AExclusionSkipped: Enforcing, but the budget per agent counts
	// on the roles' A2A routes too, their condition being past maxCondition
	// (spec 09 §4).
	ReasonA2AExclusionSkipped = "A2AExclusionSkipped"

	labelRanger = "takecare.agaetis.fr/ranger"
)

// alertsPeriod is how often the gateway's counters are read while the
// Markers enforce.
const alertsPeriod = time.Minute

var policyGVK = schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayPolicy"}

// +kubebuilder:rbac:groups=agentgateway.dev,resources=agentgatewaypolicies;agentgatewaybackends,verbs=get;list;watch;create;patch;delete,namespace=takecare-system

// Reconciler renders the Ranger's Markers.
type Reconciler struct {
	client.Client
	Recorder recorder.EventRecorder
	// OperatorNamespace holds the Gateway and the Ranger's policies.
	OperatorNamespace string
	// RopeGateway is the Rope's Gateway in that namespace, when the chart
	// creates it (rope.enabled, ADR 0027): the journal and the request
	// limit are rendered on it too (spec 16 §11). Empty: no Rope.
	RopeGateway string
	// Alerts reads the gateway's counters while the Markers enforce; nil
	// turns the alerts off.
	Alerts *Alerts

	mu sync.Mutex
	// warned is the pause annotation's value already reported, per
	// Ranger.
	warned map[types.UID]string
}

// Reconcile renders the Markers the Ranger's level calls for on the
// platform's Gateway, prunes the others, and reports what the gateway
// accepted.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var rg v1alpha1.TakeCareRanger
	if err := r.Get(ctx, req.NamespacedName, &rg); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	r.pauseIgnored(&rg)
	before := rg.DeepCopy()
	st := &status{generation: rg.Generation}
	lvl := level(&rg)
	st.set(v1alpha1.ConditionLevelSupported, true, ReasonSupported, "level "+string(lvl))

	switch {
	case rg.Spec.Suspend:
		for _, gvk := range []schema.GroupVersionKind{policyGVK, routes.BackendGVK} {
			if err := r.prune(ctx, gvk, nil); err != nil {
				return ctrl.Result{}, err
			}
		}
		st.set(v1alpha1.ConditionReady, false, ReasonSuspended, "spec.suspend is set: no Marker is rendered")
		st.set(ConditionEnforcing, false, ReasonSuspended, "spec.suspend is set: nothing is logged, masked, filtered or capped")
		r.alertsOff(st, ReasonSuspended, "spec.suspend is set: the gateway's counters are not read")
		return statusWritten(r.writeStatus(ctx, before, &rg, st))
	case lvl == v1alpha1.LevelApprentice:
		st.set(ConditionEnforcing, false, ReasonAuditOnly, "Apprentice: the guards audit, nothing is masked, refused or capped")
		r.alertsOff(st, ReasonAuditOnly, "Apprentice: nothing is masked, refused or limited, the gateway's counters are not read")
	default:
		st.set(ConditionEnforcing, true, ReasonEnforcing, "masking, filtering and caps are applied")
	}

	gateway, reason, msg, err := r.gateway(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}
	if gateway == "" {
		// The Markers already rendered stay: a guard is not lifted because
		// the platform is being changed.
		st.set(v1alpha1.ConditionReady, false, reason, msg)
		st.keepSkipped(&rg, lvl)
		st.markers = rg.Status.Markers
		return statusWritten(r.writeStatus(ctx, before, &rg, st))
	}

	owner := *metav1.NewControllerRef(&rg, v1alpha1.GroupVersion.WithKind("TakeCareRanger"))
	modelRoutes, err := r.modelRoutes(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}
	object := func(gvk schema.GroupVersionKind, name string, spec map[string]any) *unstructured.Unstructured {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(gvk)
		obj.SetName(name)
		obj.SetNamespace(r.OperatorNamespace)
		obj.SetLabels(map[string]string{"app.kubernetes.io/part-of": "takecare", labelRanger: rg.Name})
		obj.SetOwnerReferences([]metav1.OwnerReference{owner})
		obj.Object["spec"] = spec
		return obj
	}
	// The webhook guard's backend goes first: the guards reference it.
	backends := map[string]bool{}
	if spec, ok := webhook(&rg); ok {
		backends[backendWebhook] = true
		if err := apply.Strict(ctx, r.Client, object(routes.BackendGVK, backendWebhook, spec)); err != nil {
			return ctrl.Result{}, fmt.Errorf("apply backend %s: %w", backendWebhook, err)
		}
	}
	a2a, err := r.a2aRoutes(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}
	desired := render(&rg, gateway, modelRoutes, a2a)
	if a2aExclusionSkipped(&rg, a2a) {
		st.set(ConditionEnforcing, true, ReasonA2AExclusionSkipped, fmt.Sprintf(
			"masking, filtering and caps are applied; the budget per agent counts on the roles' A2A routes too: the condition naming the %d A2A routes is longer than the %d characters the gateway allows",
			len(a2a.names), maxCondition))
	}
	var pending, refused []string
	if r.RopeGateway != "" {
		switch found, err := r.gatewayExists(ctx, r.RopeGateway); {
		case err != nil:
			return ctrl.Result{}, err
		case found:
			desired = append(desired, renderRope(&rg, r.RopeGateway)...)
		default:
			// Its policies wait for it; any left from before are pruned.
			pending = append(pending, "Gateway "+r.RopeGateway+" (not created yet)")
		}
	}
	keep := map[string]bool{}
	for _, p := range desired {
		keep[p.name] = true
		obj := object(policyGVK, p.name, p.spec)
		if err := apply.Strict(ctx, r.Client, obj); err != nil {
			return ctrl.Result{}, fmt.Errorf("apply policy %s: %w", p.name, err)
		}
		st.markers = append(st.markers, p.markers...)
		switch accepted, message := acceptance(obj); {
		case accepted == nil:
			pending = append(pending, p.name)
		case !*accepted:
			refused = append(refused, fmt.Sprintf("%s: %s", p.name, message))
		}
	}
	if err := r.prune(ctx, policyGVK, keep); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.prune(ctx, routes.BackendGVK, backends); err != nil {
		return ctrl.Result{}, err
	}
	switch {
	case len(refused) > 0:
		st.set(v1alpha1.ConditionReady, false, ReasonMarkerRefused, "refused by the gateway: "+strings.Join(refused, "; "))
	case len(pending) > 0:
		st.set(v1alpha1.ConditionReady, false, ReasonMarkersPending, "not accepted by the gateway yet: "+strings.Join(pending, ", "))
	default:
		st.set(v1alpha1.ConditionReady, true, ReasonReady, fmt.Sprintf("%d Marker(s) accepted by the gateway", len(st.markers)))
	}
	if lvl == v1alpha1.LevelApprentice || r.Alerts == nil {
		return statusWritten(r.writeStatus(ctx, before, &rg, st))
	}
	r.readAlerts(ctx, &rg, st)
	res, err := statusWritten(r.writeStatus(ctx, before, &rg, st))
	if err == nil && res.RequeueAfter == 0 {
		// The counters move without any change to watch: read them again.
		res.RequeueAfter = r.Alerts.Period
		if res.RequeueAfter == 0 {
			res.RequeueAfter = alertsPeriod
		}
	}
	return res, err
}

// alertsOff says why the counters are not read, so that a True left by a
// higher level does not stay.
func (r *Reconciler) alertsOff(st *status, reason, message string) {
	if r.Alerts != nil {
		st.set(ConditionAlertsSource, false, reason, message)
	}
}

// readAlerts says, one Warning per kind, what the gateway masked, refused
// or limited since the last read; without a Prometheus to read, the
// condition says why and nothing else changes.
func (r *Reconciler) readAlerts(ctx context.Context, rg *v1alpha1.TakeCareRanger, st *status) {
	var p v1alpha1.TakeCarePlatform
	if err := r.Get(ctx, client.ObjectKey{Name: Name}, &p); err != nil || p.Spec.Observability.Metrics == nil || p.Spec.Observability.Metrics.PrometheusURL == "" {
		st.set(ConditionAlertsSource, false, ReasonPrometheusMissing, "the platform names no Prometheus (spec.observability.metrics.prometheusURL): the gateway's counters are not read")
		return
	}
	alerts, err := r.Alerts.read(ctx, r.Alerts.Source(p.Spec.Observability.Metrics.PrometheusURL))
	if err != nil {
		st.set(ConditionAlertsSource, false, ReasonPrometheusUnreachable, err.Error())
		return
	}
	st.set(ConditionAlertsSource, true, ReasonAlertsRead, "the gateway's counters are read from Prometheus"+usage.At(p.Spec.Observability.Metrics.PrometheusURL))
	// With a nickname, each alert is signed "nickname · Ranger" (concept
	// C21); the event's object stays the Ranger.
	by := ""
	if who := rg.Spec.DisplayName.Byline("Ranger"); who != "Ranger" {
		by = who + ": "
	}
	for _, a := range alerts {
		r.Recorder.Eventf(rg, nil, a.eventType, a.reason, "Reconcile", "%s%s", by, a.message)
	}
}

// gateway returns the platform's Gateway name, or why there is none. The
// Gateway must live in the operator namespace, as the platform requires.
func (r *Reconciler) gateway(ctx context.Context) (name, reason, message string, err error) {
	var p v1alpha1.TakeCarePlatform
	if err := r.Get(ctx, client.ObjectKey{Name: Name}, &p); err != nil {
		if apierrors.IsNotFound(err) {
			return "", ReasonPlatformMissing, "no TakeCarePlatform main", nil
		}
		return "", "", "", fmt.Errorf("get the platform: %w", err)
	}
	ref := p.Spec.Gateway.GatewayRef
	if ref == nil || ref.Name == "" || (ref.Namespace != "" && ref.Namespace != r.OperatorNamespace) {
		return "", ReasonGatewayMissing, "the platform names no Gateway in " + r.OperatorNamespace, nil
	}
	found, err := r.gatewayExists(ctx, ref.Name)
	switch {
	case err != nil:
		return "", "", "", err
	case !found:
		return "", ReasonGatewayMissing, fmt.Sprintf("Gateway %s/%s does not exist", r.OperatorNamespace, ref.Name), nil
	}
	return ref.Name, "", "", nil
}

// gatewayExists says whether a Gateway of that name is in the operator
// namespace.
func (r *Reconciler) gatewayExists(ctx context.Context, name string) (bool, error) {
	gw := &unstructured.Unstructured{}
	gw.SetGroupVersionKind(gatewayGVK)
	if err := r.Get(ctx, client.ObjectKey{Namespace: r.OperatorNamespace, Name: name}, gw); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("get Gateway %s: %w", name, err)
	}
	return true, nil
}

var gatewayGVK = schema.GroupVersionKind{Group: gatewayAPIGroup, Version: "v1", Kind: "Gateway"}

// acceptance reads the gateway's verdict on a policy: every ancestor must
// report both Accepted and Attached True; either False on any ancestor
// refuses it, with its reason; a condition missing or Unknown leaves it
// pending (nil), never read as enforced. The pair proves the plain
// failures only, not enforcement: a field can be dropped while both stay
// True (spec 09 §4).
func acceptance(obj *unstructured.Unstructured) (*bool, string) {
	ancestors, _, _ := unstructured.NestedSlice(obj.Object, "status", "ancestors")
	var messages []string
	complete := len(ancestors) > 0
	for _, a := range ancestors {
		seen := map[string]bool{}
		conditions, _, _ := unstructured.NestedSlice(a.(map[string]any), "conditions")
		for _, c := range conditions {
			cond, _ := c.(map[string]any)
			typ, _ := cond["type"].(string)
			if typ != "Accepted" && typ != "Attached" {
				continue
			}
			switch cond["status"] {
			case "True":
				seen[typ] = true
			case "False":
				seen[typ] = true
				messages = append(messages, strings.TrimSpace(fmt.Sprint(typ, " ", cond["reason"], " ", cond["message"])))
			}
			// Unknown, or anything else, leaves the condition unseen: pending.
		}
		complete = complete && seen["Accepted"] && seen["Attached"]
	}
	switch {
	case len(messages) > 0:
		refused := false
		return &refused, strings.Join(messages, "; ")
	case !complete:
		return nil, ""
	}
	ok := true
	return &ok, ""
}

// modelRoutes are the roles' routes to the platform's models, which the
// per-model Markers target (spec 01: one model route per role).
func (r *Reconciler) modelRoutes(ctx context.Context) ([]modelRoute, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(routes.HTTPRouteGVK.GroupVersion().WithKind(routes.HTTPRouteGVK.Kind + "List"))
	if err := r.List(ctx, list, client.InNamespace(r.OperatorNamespace), client.HasLabels{routes.ModelLabel}); err != nil {
		return nil, fmt.Errorf("list the model routes: %w", err)
	}
	var out []modelRoute
	for i := range list.Items {
		if kind, ok := roleKind(&list.Items[i]); ok {
			mr := modelRoute{name: list.Items[i].GetName(), kind: kind, model: list.Items[i].GetLabels()[routes.ModelLabel]}
			out = append(out, mr)
			if renamed, ok := renamedRoute(&list.Items[i], mr.model); ok {
				mr.name = renamed
				out = append(out, mr)
			}
		}
	}
	slices.SortFunc(out, func(a, b modelRoute) int { return strings.Compare(a.name, b.name) })
	return slices.CompactFunc(out, func(a, b modelRoute) bool { return a.name == b.name }), nil
}

// a2aRoutes are the roles' A2A routes, which the budget per agent leaves
// out (spec 16 §17.1): the routes a role controls whose name is its A2A
// route's (routes.IsA2ARoute), read from the same cache as the model
// routes.
func (r *Reconciler) a2aRoutes(ctx context.Context) (a2aRoutes, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(routes.HTTPRouteGVK.GroupVersion().WithKind(routes.HTTPRouteGVK.Kind + "List"))
	if err := r.List(ctx, list, client.InNamespace(r.OperatorNamespace), client.HasLabels{routes.RoleLabel}); err != nil {
		return a2aRoutes{}, fmt.Errorf("list the A2A routes: %w", err)
	}
	out := a2aRoutes{namespace: r.OperatorNamespace}
	for i := range list.Items {
		if isA2ARoute(&list.Items[i]) {
			out.names = append(out.names, list.Items[i].GetName())
		}
	}
	slices.Sort(out.names)
	return out, nil
}

// a2aExclusionSkipped says whether ranger-caps falls back to counting the
// budget per agent on the roles' A2A routes too (gatewayCaps): there is a
// budget per agent and an A2A route, but their condition does not fit in
// maxCondition.
func a2aExclusionSkipped(rg *v1alpha1.TakeCareRanger, a2a a2aRoutes) bool {
	if len(perAgent(rg)) == 0 || len(a2a.names) == 0 {
		return false
	}
	_, fits := a2a.condition()
	return !fits
}

// isA2ARoute says whether o is a role's A2A route: named as its role's,
// and controlled by a role resource.
func isA2ARoute(o client.Object) bool {
	if !routes.IsA2ARoute(o.GetName(), o.GetLabels()[routes.RoleLabel]) {
		return false
	}
	_, ok := roleKind(o)
	return ok
}

// renamedRoute is the name a route to a model of 0.8 takes in this
// release (routes.ModelRouteName), when o has its legacy name: its role's
// operator renders the new route after the Ranger's policies on it, which
// the role's operator copies first from the legacy route's (routes'
// carry-over). Rendering them here as well while the legacy route stands
// keeps them from being pruned before the new route reaches this cache.
// Removed at 1.0.0-rc.1, with the carry-over.
func renamedRoute(o *unstructured.Unstructured, model string) (string, bool) {
	kind, name, ok := strings.Cut(o.GetLabels()[routes.RoleLabel], ".")
	if !ok || model == "" {
		return "", false
	}
	r := routes.Role{Kind: kind, Name: name}
	if o.GetName() != routes.LegacyModelRouteName(r, model) {
		return "", false
	}
	return routes.ModelRouteName(r, model), true
}

// roleKind is the kind spec.models names for a model route: the kind of
// the role resource that controls it (routes.Role.Owner). Every role's
// routes carry it, so a new role kind needs no entry here.
func roleKind(o metav1.Object) (string, bool) {
	ref := metav1.GetControllerOfNoCopy(o)
	if ref == nil {
		return "", false
	}
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	if err != nil || gv.Group != v1alpha1.GroupVersion.Group {
		return "", false
	}
	return ref.Kind, true
}

// prune deletes the Ranger's objects of a kind not in keep (all with keep nil).
func (r *Reconciler) prune(ctx context.Context, gvk schema.GroupVersionKind, keep map[string]bool) error {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err := r.List(ctx, list, client.InNamespace(r.OperatorNamespace), client.HasLabels{labelRanger}); err != nil {
		return fmt.Errorf("list the Ranger's %s: %w", gvk.Kind, err)
	}
	for i := range list.Items {
		if keep[list.Items[i].GetName()] {
			continue
		}
		if err := r.Delete(ctx, &list.Items[i]); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete %s %s: %w", gvk.Kind, list.Items[i].GetName(), err)
		}
	}
	return nil
}

// conflictRetry is how soon a reconcile refused on a stale status runs again.
const conflictRetry = time.Second

// statusWritten ends a reconcile after the status write. A conflict is the
// expected retry of a reconcile started from a stale cache (writeStatus):
// it is re-queued without being logged as an error.
func statusWritten(err error) (ctrl.Result, error) {
	if apierrors.IsConflict(err) {
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	}
	return ctrl.Result{}, err
}

// writeStatus writes the status, then says the transitions a human should
// see: a level change, a Marker refused, Enforcing turning.
func (r *Reconciler) writeStatus(ctx context.Context, before, rg *v1alpha1.TakeCareRanger, st *status) error {
	rg.Status.ObservedGeneration = rg.Generation
	rg.Status.Markers = st.markers
	for _, c := range st.conditions {
		meta.SetStatusCondition(&rg.Status.Conditions, c)
	}
	// The events below are said once per transition only if the transition
	// is computed from the latest status: a reconcile started from a stale
	// cache (the Ranger's policies being deleted re-queue it before the
	// cache sees the first write) is refused here and runs again.
	if err := r.Status().Patch(ctx, rg, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("update status of the Ranger: %w", err)
	}
	if was := markersLevel(before.Status.Markers); was != "" && len(st.markers) > 0 && was != level(rg) {
		r.Recorder.Eventf(rg, nil, corev1.EventTypeNormal, ReasonLevelChanged, "Reconcile", "the Ranger works at the %s level (was %s)", level(rg), was)
	}
	ready := meta.FindStatusCondition(rg.Status.Conditions, v1alpha1.ConditionReady)
	old := meta.FindStatusCondition(before.Status.Conditions, v1alpha1.ConditionReady)
	if ready != nil && ready.Reason == ReasonMarkerRefused && (old == nil || old.Reason != ReasonMarkerRefused || old.Message != ready.Message) {
		r.Recorder.Eventf(rg, nil, corev1.EventTypeWarning, ReasonMarkerRefused, "Reconcile", "%s", ready.Message)
	}
	for _, m := range st.markers {
		if m.Name == "allowed-models" && !slices.ContainsFunc(before.Status.Markers, func(b v1alpha1.Marker) bool { return b.Policy == m.Policy }) {
			r.Recorder.Eventf(rg, nil, corev1.EventTypeWarning, ReasonModelNotAllowed, "Reconcile", "%s refuses every call: the role's kind may not call its model (spec.models)", m.Target)
		}
	}
	enforcing := meta.FindStatusCondition(rg.Status.Conditions, ConditionEnforcing)
	wasEnforcing := meta.FindStatusCondition(before.Status.Conditions, ConditionEnforcing)
	if enforcing != nil && wasEnforcing != nil && enforcing.Status != wasEnforcing.Status {
		r.Recorder.Eventf(rg, nil, corev1.EventTypeNormal, ReasonEnforcingChanged, "Reconcile", "Enforcing is %s: %s", enforcing.Status, enforcing.Message)
	}
	if enforcing != nil && enforcing.Reason == ReasonA2AExclusionSkipped && (wasEnforcing == nil || wasEnforcing.Reason != ReasonA2AExclusionSkipped) {
		r.Recorder.Eventf(rg, nil, corev1.EventTypeWarning, ReasonA2AExclusionSkipped, "Reconcile", "%s", enforcing.Message)
	}
	return nil
}

// markersLevel is the level the Markers were last rendered at.
func markersLevel(markers []v1alpha1.Marker) v1alpha1.Level {
	if len(markers) == 0 {
		return ""
	}
	return markers[0].Level
}

type status struct {
	conditions []metav1.Condition
	markers    []v1alpha1.Marker
	generation int64
}

// keepSkipped keeps Enforcing's A2AExclusionSkipped while nothing is
// rendered for want of a Gateway: ranger-caps stays in the fallback form it
// had, and the Gateway's return is no new transition.
func (s *status) keepSkipped(rg *v1alpha1.TakeCareRanger, lvl v1alpha1.Level) {
	was := meta.FindStatusCondition(rg.Status.Conditions, ConditionEnforcing)
	if was != nil && was.Reason == ReasonA2AExclusionSkipped && lvl != v1alpha1.LevelApprentice {
		s.set(ConditionEnforcing, true, was.Reason, was.Message)
	}
}

func (s *status) set(condType string, ok bool, reason, message string) {
	st := metav1.ConditionFalse
	if ok {
		st = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&s.conditions, metav1.Condition{Type: condType, Status: st, Reason: reason, Message: message, ObservedGeneration: s.generation})
}

// SetupWithManager watches the Ranger, its policies, and the platform (a
// Gateway change re-renders).
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	toMain := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{Name: Name}}
	})
	pol := &unstructured.Unstructured{}
	pol.SetGroupVersionKind(policyGVK)
	backend := &unstructured.Unstructured{}
	backend.SetGroupVersionKind(routes.BackendGVK)
	// The roles' model and A2A routes come and go with the roles: the
	// per-model Markers and ranger-caps' A2A condition follow them.
	route := &unstructured.Unstructured{}
	route.SetGroupVersionKind(routes.HTTPRouteGVK)
	modelRoute := predicate.NewPredicateFuncs(func(o client.Object) bool {
		return o.GetLabels()[routes.ModelLabel] != "" || isA2ARoute(o)
	})
	b := ctrl.NewControllerManagedBy(mgr)
	if r.RopeGateway != "" {
		// The Rope's Gateway may be created after the Ranger: its policies
		// follow it.
		gw := &unstructured.Unstructured{}
		gw.SetGroupVersionKind(gatewayGVK)
		rope := predicate.NewPredicateFuncs(func(o client.Object) bool {
			return o.GetName() == r.RopeGateway && o.GetNamespace() == r.OperatorNamespace
		})
		b = b.Watches(gw, toMain, builder.WithPredicates(rope, predicate.GenerationChangedPredicate{}))
	}
	return b.
		For(&v1alpha1.TakeCareRanger{}, builder.WithPredicates(predicate.Or(predicate.GenerationChangedPredicate{}, predicate.AnnotationChangedPredicate{}))).
		Owns(pol).
		Owns(backend).
		Watches(&v1alpha1.TakeCarePlatform{}, toMain, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(route, toMain, builder.WithPredicates(modelRoute, predicate.Or(predicate.GenerationChangedPredicate{}, predicate.LabelChangedPredicate{}))).
		Named("ranger").
		Complete(r)
}

// pauseIgnored reports, once per value, a pause annotation on the Ranger:
// a guardrail is never paused by a person (ADR 0023), and the chart's
// admission policy refuses the annotation; one set before the policy is
// ignored, and said.
func (r *Reconciler) pauseIgnored(rg *v1alpha1.TakeCareRanger) {
	v, ok := rg.Annotations[v1alpha1.AnnotationPausedUntil]
	r.mu.Lock()
	defer r.mu.Unlock()
	if !ok {
		delete(r.warned, rg.UID)
		return
	}
	if seen, done := r.warned[rg.UID]; done && seen == v {
		return
	}
	if r.warned == nil {
		r.warned = map[types.UID]string{}
	}
	r.warned[rg.UID] = v
	if r.Recorder != nil {
		r.Recorder.Eventf(rg, nil, corev1.EventTypeWarning, pause.EventPauseIgnored, "Pause", "the annotation %s is ignored: a guardrail is never paused by a person", v1alpha1.AnnotationPausedUntil)
	}
}
