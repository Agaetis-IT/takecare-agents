// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package pisteur is the controller of the Pisteur (spec 17): it sweeps
// the agent platform with the Apprentice catalog on a schedule and on
// changes, and reports its findings, blind spots and proposed Markers in
// its status and one ConfigMap. It reads; its one write outside its own
// status is that ConfigMap.
package pisteur

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/pause"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// The Pisteur's own kind, as for the Ranger (spec 17 §8).
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarepisteurs,verbs=get;list;watch
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarepisteurs/status,verbs=patch
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarepisteurs/finalizers,resourceNames=main,verbs=update

// What the checks read beyond what the operator already reads (spec 17
// §8): the agents' pods in the engine's namespace, their variables' values
// dropped by the cache's transform; the SandboxAgents there; the
// NetworkPolicies of the operator's namespace. The findings ConfigMap is
// rewritten by server-side apply, which needs patch, on its one name.
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch,namespace=kagent
// +kubebuilder:rbac:groups=kagent.dev,resources=sandboxagents,verbs=list,namespace=kagent
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=list;watch,namespace=takecare-system
// +kubebuilder:rbac:groups="",resources=configmaps,resourceNames=takecare-pisteur-findings,verbs=patch,namespace=takecare-system

// Name is the one Pisteur's name (the API refuses any other).
const Name = "main"

// Conditions of the Pisteur (spec 17 §7).
const (
	ConditionScheduleValid = "ScheduleValid"
	ConditionSwept         = "Swept"
	ConditionFindingsOpen  = "FindingsOpen"
)

// Reasons and events of the Pisteur.
const (
	ReasonSupported         = "Supported"
	ReasonNotImplemented    = "NotImplemented"
	ReasonNoModelNeeded     = "NoModelNeeded"
	ReasonSuspended         = "Suspended"
	ReasonScheduleValid     = "Valid"
	ReasonInvalidSchedule   = "InvalidSchedule"
	ReasonConnectorsReady   = "ConnectorsReady"
	ReasonConnectorNotReady = "ConnectorNotReady"
	ReasonSweepCompleted    = "SweepCompleted"
	ReasonSweepFailed       = "SweepFailed"
	ReasonSweepPending      = "SweepPending"
	ReasonHighFindings      = "HighFindings"
	ReasonNoHighFindings    = "NoHighFindings"
	ReasonNoBlindSpot       = "NoBlindSpot"
	ReasonLevelChanged      = "LevelChanged"

	EventFindingOpened    = "FindingOpened"
	EventFindingsOpened   = "FindingsOpened"
	EventFindingResolved  = "FindingResolved"
	EventFindingsResolved = "FindingsResolved"
)

// DefaultDebounce is how long a change waits before it triggers a sweep
// (spec 17 §3): changes within it share one sweep.
const DefaultDebounce = 60 * time.Second

// maxEvents is how many findings get an event of their own per sweep; the
// rest are said in one (spec 17 §7).
const maxEvents = 20

// conflictRetry is how soon a reconcile refused on a stale status runs again.
const conflictRetry = time.Second

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// Reconciler sweeps the platform for the Pisteur.
type Reconciler struct {
	client.Client
	// Reader reads what the cache does not hold: the findings ConfigMap
	// and the SandboxAgents.
	Reader   client.Reader
	Recorder recorder.EventRecorder
	// Caller reads through the Pisteur's cluster and map connectors (spec
	// 17 §5.3); with none, they are unreachable.
	Caller Caller
	// OperatorNamespace holds the findings ConfigMap and the add-ons;
	// EngineNamespace the engine's agents.
	OperatorNamespace string
	EngineNamespace   string
	// BibImage is the Bib sidecar's pinned image (the operator's
	// --bib-sidecar-image), which AGT-03 requires of an agent whose model
	// is on loopback (ADR 0030, decision 9).
	BibImage string
	// Bib gives the cluster's issuer and the operator's subject, which
	// AGT-02 compares the Bib policies of TakeCare's roles with (ADR 0030,
	// decision 9); with none, it reads their verdicts alone.
	Bib     *roleagent.Bib
	Metrics *Metrics
	// Tracer records each sweep's trace; none when nil.
	Tracer trace.Tracer
	// Now is time.Now when nil; tests inject a clock.
	Now func() time.Time
	// Debounce is DefaultDebounce when zero.
	Debounce time.Duration

	// remoteTimeout and maxGets bound what a sweep reads through its
	// connectors: the package's constants when zero; tests lower them.
	remoteTimeout time.Duration
	maxGets       int

	mu sync.Mutex
	// changedAt is when the first change since the last sweep was seen.
	changedAt time.Time
	// warned is the pause annotation's value already reported.
	warned string
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Reconciler) debounce() time.Duration {
	if r.Debounce > 0 {
		return r.Debounce
	}
	return DefaultDebounce
}

// changed records a change an object the sweep reads went through.
func (r *Reconciler) changed() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.changedAt.IsZero() {
		r.changedAt = r.now()
	}
}

// changeDue says whether a recorded change is due for a sweep now, and
// otherwise how long it still waits (zero when none is recorded). A due
// change is consumed.
func (r *Reconciler) changeDue(now time.Time) (bool, time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.changedAt.IsZero() {
		return false, 0
	}
	if wait := r.changedAt.Add(r.debounce()).Sub(now); wait > 0 {
		return false, wait
	}
	r.changedAt = time.Time{}
	return true, 0
}

// Reconcile sweeps when the Pisteur's spec changed, its schedule is due or
// a change waited out its debounce, then reports.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var p v1alpha1.TakeCarePisteur
	if err := r.Get(ctx, req.NamespacedName, &p); err != nil {
		if apierrors.IsNotFound(err) {
			r.Metrics.forget()
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	now := r.now()
	r.pauseIgnored(&p)
	before := p.DeepCopy()
	st := &status{generation: p.Generation}
	p.Status.Level = v1alpha1.LevelApprentice
	if lvl := p.Spec.Level; lvl != "" && lvl != v1alpha1.LevelApprentice {
		st.set(v1alpha1.ConditionLevelSupported, false, ReasonNotImplemented, string(lvl)+" is not implemented in this release: the Pisteur works as Apprentice")
	} else {
		st.set(v1alpha1.ConditionLevelSupported, true, ReasonSupported, "level Apprentice")
	}
	st.set(v1alpha1.ConditionModelResolved, true, ReasonNoModelNeeded, "the Apprentice's checks call no model")
	sched, err := cronParser.Parse(p.Spec.Schedule)
	switch {
	case strings.Contains(p.Spec.Schedule, "TZ="):
		sched = nil
		st.set(ConditionScheduleValid, false, ReasonInvalidSchedule, v1alpha1.MessageScheduleUTC)
	case err != nil:
		st.set(ConditionScheduleValid, false, ReasonInvalidSchedule, fmt.Sprintf("spec.schedule: %v", err))
	default:
		st.set(ConditionScheduleValid, true, ReasonScheduleValid, "the schedule runs in UTC")
	}
	notReady, err := r.connectorsNotReady(ctx, &p)
	if err != nil {
		return ctrl.Result{}, err
	}
	if len(notReady) > 0 {
		st.set(v1alpha1.ConditionConnectorsReady, false, ReasonConnectorNotReady, "not ready or missing: "+strings.Join(notReady, ", "))
	} else {
		st.set(v1alpha1.ConditionConnectorsReady, true, ReasonConnectorsReady, "every bound connector is ready")
	}
	if p.Spec.Suspend {
		st.set(v1alpha1.ConditionReady, false, ReasonSuspended, "spec.suspend is set: no sweep runs")
		return r.written(ctx, before, &p, st, nil, 0)
	}

	due, wait := r.changeDue(now)
	last := p.Status.LastSweep
	switch {
	case last == nil, p.Generation != p.Status.ObservedGeneration:
		due = true
	case sched != nil && !now.Before(sched.Next(last.StartedAt.UTC())):
		due = true
	}
	var sw *sweep
	if due {
		sw = r.sweep(ctx, &p, now)
		st.conditions = append(st.conditions, sw.conditions...)
	}
	if last = p.Status.LastSweep; sched != nil && last != nil {
		next := metav1.NewTime(sched.Next(last.StartedAt.UTC()))
		p.Status.NextSweepTime = &next
		if w := next.Sub(now); wait == 0 || w < wait {
			wait = w
		}
	} else {
		p.Status.NextSweepTime = nil
	}
	switch c := meta.FindStatusCondition(append(slices.Clone(st.conditions), p.Status.Conditions...), ConditionSwept); {
	case c == nil:
		st.set(v1alpha1.ConditionReady, false, ReasonSweepPending, "no sweep has completed yet")
	case c.Status != metav1.ConditionTrue:
		st.set(v1alpha1.ConditionReady, false, ReasonSweepFailed, c.Message)
	case len(notReady) > 0:
		st.set(v1alpha1.ConditionReady, false, ReasonConnectorNotReady, "not ready or missing: "+strings.Join(notReady, ", "))
	default:
		st.set(v1alpha1.ConditionReady, true, ReasonSweepCompleted, "the last sweep completed")
	}
	return r.written(ctx, before, &p, st, sw, wait)
}

// connectorsNotReady names the bound connectors missing or not Ready.
func (r *Reconciler) connectorsNotReady(ctx context.Context, p *v1alpha1.TakeCarePisteur) ([]string, error) {
	names := slices.Clone(p.Spec.Connectors.Cluster)
	if p.Spec.Connectors.Map != "" {
		names = append(names, p.Spec.Connectors.Map)
	}
	var out []string
	for _, n := range names {
		var c v1alpha1.TakeCareConnector
		switch err := r.Get(ctx, client.ObjectKey{Namespace: r.OperatorNamespace, Name: n}, &c); {
		case apierrors.IsNotFound(err):
			out = append(out, n)
		case err != nil:
			return nil, fmt.Errorf("get connector %s: %w", n, err)
		case !meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionReady):
			out = append(out, n)
		}
	}
	return out, nil
}

// written writes the status when it changed, then says what a person
// should see; a conflict on a stale status is retried without an error.
func (r *Reconciler) written(ctx context.Context, before, p *v1alpha1.TakeCarePisteur, st *status, sw *sweep, wait time.Duration) (ctrl.Result, error) {
	p.Status.ObservedGeneration = p.Generation
	for _, c := range st.conditions {
		meta.SetStatusCondition(&p.Status.Conditions, c)
	}
	if equality.Semantic.DeepEqual(before.Status, p.Status) {
		// Nothing changed: no write, and no transition to say.
		return ctrl.Result{RequeueAfter: wait}, nil
	}
	if err := r.Status().Patch(ctx, p, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		if apierrors.IsConflict(err) {
			if sw != nil {
				// The findings ConfigMap already holds this sweep's set:
				// its run again will not see these transitions, so they
				// are said now. The rest of its result is lost with the
				// write: run it again.
				r.findingEvents(p, sw)
				r.changed()
			}
			return ctrl.Result{RequeueAfter: conflictRetry}, nil
		}
		return ctrl.Result{}, fmt.Errorf("update status of the Pisteur: %w", err)
	}
	r.events(before, p, sw)
	return ctrl.Result{RequeueAfter: wait}, nil
}

// byline signs the Pisteur's events "nickname · Pisteur: " with a
// nickname (spec 06 §1).
func byline(p *v1alpha1.TakeCarePisteur) string {
	if who := p.Spec.DisplayName.Byline("Pisteur"); who != "Pisteur" {
		return who + ": "
	}
	return ""
}

// events says the transitions: findings opened and resolved, a sweep
// failing, a level change. Never one per reconcile.
func (r *Reconciler) events(before, p *v1alpha1.TakeCarePisteur, sw *sweep) {
	if r.Recorder == nil {
		return
	}
	by := byline(p)
	if was := before.Status.Level; was != "" && was != p.Status.Level {
		r.Recorder.Eventf(p, nil, corev1.EventTypeNormal, ReasonLevelChanged, "Reconcile", "%sthe Pisteur works at the %s level (was %s)", by, p.Status.Level, was)
	}
	if sw == nil {
		return
	}
	swept := meta.FindStatusCondition(p.Status.Conditions, ConditionSwept)
	old := meta.FindStatusCondition(before.Status.Conditions, ConditionSwept)
	if swept != nil && swept.Status == metav1.ConditionFalse && (old == nil || old.Status != metav1.ConditionFalse) {
		r.Recorder.Eventf(p, nil, corev1.EventTypeWarning, ReasonSweepFailed, "Sweep", "%s%s", by, swept.Message)
	}
	r.findingEvents(p, sw)
}

// findingEvents says the findings a sweep opened and resolved, as the
// findings ConfigMap recorded them: once, whether or not the status write
// that follows succeeds. client-go's events broadcaster folds events of the
// same type, action, reason, regarding and related object into one series
// whatever their note, so each finding's event carries its check as the
// action and its object as the related one: one event per finding (spec 17
// §7).
func (r *Reconciler) findingEvents(p *v1alpha1.TakeCarePisteur, sw *sweep) {
	if r.Recorder == nil {
		return
	}
	by := byline(p)
	for i, f := range sw.opened {
		if i == maxEvents {
			r.Recorder.Eventf(p, nil, corev1.EventTypeWarning, EventFindingsOpened, "Sweep", "%s%d more findings opened", by, len(sw.opened)-maxEvents)
			break
		}
		typ := corev1.EventTypeNormal
		if f.Severity.Rank() <= v1alpha1.SeverityHigh.Rank() {
			typ = corev1.EventTypeWarning
		}
		r.Recorder.Eventf(p, related(f.Object), typ, EventFindingOpened, string(f.Check), "%s%s %s %s on %s %s (%s)", by, f.Check, f.Severity, f.Family, f.Object.Kind, objectName(f.Object), f.ID)
	}
	for i, f := range sw.resolved {
		if i == maxEvents {
			r.Recorder.Eventf(p, nil, corev1.EventTypeNormal, EventFindingsResolved, "Sweep", "%s%d more findings resolved", by, len(sw.resolved)-maxEvents)
			break
		}
		r.Recorder.Eventf(p, related(f.Object), corev1.EventTypeNormal, EventFindingResolved, string(f.Check), "%s%s on %s %s resolved (%s)", by, f.Check, f.Object.Kind, objectName(f.Object), f.ID)
	}
}

// related is a finding's object as an event's related object. The API
// versions are the ones the Pisteur reads; a group it does not know keeps
// the group alone, which still tells findings apart.
func related(o v1alpha1.ObjectReference) *corev1.ObjectReference {
	version := map[string]string{
		"":                          "v1",
		"networking.k8s.io":         "v1",
		kagentGroup:                 kagentVersion,
		v1alpha1.GroupVersion.Group: v1alpha1.GroupVersion.Version,
		routes.PolicyGVK.Group:      routes.PolicyGVK.Version,
	}[o.Group]
	apiVersion := o.Group
	if version != "" {
		apiVersion = schema.GroupVersion{Group: o.Group, Version: version}.String()
	}
	return &corev1.ObjectReference{APIVersion: apiVersion, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name}
}

func objectName(o v1alpha1.ObjectReference) string {
	if o.Namespace == "" {
		return o.Name
	}
	return o.Namespace + "/" + o.Name
}

// pauseIgnored reports, once per value, a pause annotation on the
// Pisteur: a guardrail is never paused by a person (ADR 0023).
func (r *Reconciler) pauseIgnored(p *v1alpha1.TakeCarePisteur) {
	v, ok := p.Annotations[v1alpha1.AnnotationPausedUntil]
	r.mu.Lock()
	defer r.mu.Unlock()
	if !ok || v == r.warned {
		if !ok {
			r.warned = ""
		}
		return
	}
	r.warned = v
	if r.Recorder != nil {
		r.Recorder.Eventf(p, nil, corev1.EventTypeWarning, pause.EventPauseIgnored, "Pause", "the annotation %s is ignored: a guardrail is never paused by a person", v1alpha1.AnnotationPausedUntil)
	}
}

func (r *Reconciler) tracer() trace.Tracer {
	if r.Tracer != nil {
		return r.Tracer
	}
	return noop.NewTracerProvider().Tracer("")
}

type status struct {
	conditions []metav1.Condition
	generation int64
}

func (s *status) set(condType string, ok bool, reason, message string) {
	st := metav1.ConditionFalse
	if ok {
		st = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&s.conditions, metav1.Condition{Type: condType, Status: st, Reason: reason, Message: message, ObservedGeneration: s.generation})
}
