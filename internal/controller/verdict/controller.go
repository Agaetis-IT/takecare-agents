// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package verdict links a person's TakeCareVerdict to the run it judges
// (ADR 0023): once, it records in the verdict's status whether the target
// exists and has ended, its UID and its trace, writes an event on the
// target and a span, and later deletes the verdicts past their retention.
// The operator never creates a verdict.
package verdict

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// The operator reads and links verdicts and deletes them past their
// retention; it never creates or changes one's spec.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareverdicts,verbs=get;list;watch;delete,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareverdicts/status,verbs=patch,namespace=takecare-system

// EventVerdictRecorded is written on the judged run, with the value and
// the actor, never the note.
const EventVerdictRecorded = "VerdictRecorded"

// Reconciler records each verdict's link to its target, once.
type Reconciler struct {
	client.Client
	// Reader reads the target again outside the cache before a verdict is
	// refused; SetupWithManager sets the manager's API reader when nil.
	Reader   client.Reader
	Recorder recorder.EventRecorder
	// Tracer is the global provider's when nil.
	Tracer trace.Tracer
}

func (r *Reconciler) tracer() trace.Tracer {
	if r.Tracer == nil {
		return otel.Tracer("github.com/agaetis-it/takecare-agents/internal/controller/verdict")
	}
	return r.Tracer
}

// target is what a verdict judges, as the verdict needs it.
type target struct {
	obj     client.Object
	traceID string
	ended   bool
}

// Reconcile links a verdict once: a verdict whose Recorded condition is
// set is never looked at again, whatever its target became.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var v v1alpha1.TakeCareVerdict
	if err := r.Get(ctx, req.NamespacedName, &v); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if meta.FindStatusCondition(v.Status.Conditions, v1alpha1.ConditionRecorded) != nil {
		return ctrl.Result{}, nil
	}
	t, err := readTarget(ctx, r.Client, &v)
	if err == nil && (t == nil || !t.ended) {
		// A refusal is final, and the cache may be behind a run that has
		// just ended: the API server's copy decides.
		t, err = readTarget(ctx, r.Reader, &v)
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	ref := string(v.Spec.TargetRef.Kind) + "/" + v.Spec.TargetRef.Name
	cond := metav1.Condition{Type: v1alpha1.ConditionRecorded, ObservedGeneration: v.Generation, LastTransitionTime: metav1.Now()}
	before := v.DeepCopy()
	switch {
	case t == nil:
		cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, v1alpha1.ReasonTargetNotFound, ref+" does not exist: the verdict counts for nothing"
	case !t.ended:
		cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, v1alpha1.ReasonTargetNotEnded, ref+" had not ended: the verdict counts for nothing"
	default:
		cond.Status, cond.Reason, cond.Message = metav1.ConditionTrue, v1alpha1.ReasonRecorded, "the verdict on "+ref+" counts"
		v.Status.TargetUID, v.Status.TraceID = t.obj.GetUID(), t.traceID
	}
	v.Status.ObservedGeneration = v.Generation
	meta.SetStatusCondition(&v.Status.Conditions, cond)
	// The lock makes the link once: a second reconcile of the same
	// verdict meets a conflict and reads the condition back.
	if err := r.Status().Patch(ctx, &v, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		switch {
		case apierrors.IsNotFound(err):
			return ctrl.Result{}, nil
		case apierrors.IsConflict(err):
			// Changed meanwhile: read it again, its condition decides.
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, fmt.Errorf("record verdict %s: %w", v.Name, err)
	}
	if cond.Status != metav1.ConditionTrue {
		return ctrl.Result{}, nil
	}
	if r.Recorder != nil {
		r.Recorder.Eventf(t.obj, nil, corev1.EventTypeNormal, EventVerdictRecorded, "Verdict", "verdict %s by %s (%s)", v.Spec.Value, v.Spec.Actor, v.Name)
	}
	r.span(ctx, &v, ref)
	log.FromContext(ctx).V(1).Info("verdict recorded", "verdict", v.Name, "target", ref, "traceID", v.Status.TraceID)
	return ctrl.Result{}, nil
}

// span records the verdict as a span of its own, linked to the judged
// run's trace (a run keeps its trace ID, not its root span's ID). The
// actor is not a trace attribute: traces leave the cluster.
func (r *Reconciler) span(ctx context.Context, v *v1alpha1.TakeCareVerdict, ref string) {
	attrs := []attribute.KeyValue{
		attribute.String(semconv.HumanAction, semconv.ActionVerdict),
		attribute.String(semconv.HumanActionValue, string(v.Spec.Value)),
		attribute.String(semconv.HumanActionTarget, ref),
	}
	opts := []trace.SpanStartOption{trace.WithNewRoot()}
	if id, err := trace.TraceIDFromHex(v.Status.TraceID); err == nil {
		attrs = append(attrs, attribute.String(semconv.HumanActionTargetTrace, v.Status.TraceID))
		opts = append(opts, trace.WithLinks(trace.Link{
			SpanContext: trace.NewSpanContext(trace.SpanContextConfig{TraceID: id}),
			Attributes:  []attribute.KeyValue{attribute.String(semconv.HumanActionTargetTrace, v.Status.TraceID)},
		}))
	}
	if v.Spec.Note != "" && r.captureContent(ctx) {
		attrs = append(attrs, attribute.String(semconv.HumanActionNote, v.Spec.Note))
	}
	_, span := r.tracer().Start(ctx, semconv.SpanHumanAction, append(opts, trace.WithAttributes(attrs...))...)
	span.End()
}

// captureContent says whether the platform records message content
// (ADR 0006); false when there is no platform or it cannot be read.
func (r *Reconciler) captureContent(ctx context.Context) bool {
	var list v1alpha1.TakeCarePlatformList
	if err := r.List(ctx, &list); err != nil || len(list.Items) == 0 {
		return false
	}
	slices.SortFunc(list.Items, func(a, b v1alpha1.TakeCarePlatform) int { return strings.Compare(a.Name, b.Name) })
	return list.Items[0].Spec.Observability.CaptureContent
}

// readTarget reads the verdict's target in its namespace through c; nil
// when it does not exist.
func readTarget(ctx context.Context, c client.Reader, v *v1alpha1.TakeCareVerdict) (*target, error) {
	key := client.ObjectKey{Namespace: v.Namespace, Name: v.Spec.TargetRef.Name}
	var t target
	var run *v1alpha1.RunStatus
	switch v.Spec.TargetRef.Kind {
	case v1alpha1.VerdictOnInvestigation:
		o := &v1alpha1.TakeCareInvestigation{}
		t.obj, run = o, &o.Status.RunStatus
	case v1alpha1.VerdictOnReview:
		o := &v1alpha1.TakeCareReview{}
		t.obj, run = o, &o.Status.RunStatus
	case v1alpha1.VerdictOnMaintenance:
		o := &v1alpha1.TakeCareMaintenance{}
		t.obj, run = o, &o.Status.RunStatus
	case v1alpha1.VerdictOnPeakReview:
		o := &v1alpha1.TakeCarePeakReview{}
		t.obj, run = o, &o.Status.RunStatus
	default:
		// No kind of the CRD's enum comes here: one it gains later judges
		// nothing until it has its case above.
		return nil, nil
	}
	if err := c.Get(ctx, key, t.obj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s %s: %w", v.Spec.TargetRef.Kind, key.Name, err)
	}
	t.traceID = run.TraceID
	switch run.Phase {
	case v1alpha1.RunCompleted, v1alpha1.RunFailed, v1alpha1.RunDropped, v1alpha1.PhaseTimedOut:
		t.ended = true
	}
	return &t, nil
}

// SetupWithManager registers the controller.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Reader == nil {
		r.Reader = mgr.GetAPIReader()
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("verdict").
		For(&v1alpha1.TakeCareVerdict{}).
		Complete(r)
}
