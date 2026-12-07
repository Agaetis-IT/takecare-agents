// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// maxConfigMapData bounds the findings ConfigMap's data, under the 1 MiB
// of an object with room for its metadata.
const maxConfigMapData = 900 << 10

// errForeign is a ConfigMap of the findings' name the Pisteur does not
// own: the operator never touches it.
var errForeign = errors.New("a ConfigMap of that name is not the Pisteur's")

// sweep is what one sweep changed: its conditions and the findings it
// opened and resolved, for the events.
type sweep struct {
	conditions []metav1.Condition
	opened     []v1alpha1.PisteurFinding
	resolved   []v1alpha1.PisteurFinding
}

// sweep runs the catalog, records the full set in the findings
// ConfigMap and the listed part in the status. A step that fails leaves
// the last completed sweep's findings in place and says which step.
func (r *Reconciler) sweep(ctx context.Context, p *v1alpha1.TakeCarePisteur, now time.Time) *sweep {
	ctx, span := r.tracer().Start(ctx, "pisteur sweep", trace.WithAttributes(
		attribute.String(semconv.Role, "pisteur"), attribute.String(semconv.Level, string(v1alpha1.LevelApprentice))))
	defer span.End()
	started := metav1.NewTime(now)
	traceID := ""
	if sc := span.SpanContext(); sc.HasTraceID() {
		traceID = sc.TraceID().String()
	}
	out := &sweep{}
	fail := func(step string, err error) *sweep {
		span.SetStatus(codes.Error, step)
		span.SetAttributes(attribute.String(semconv.PisteurOutcome, string(v1alpha1.SweepFailed)))
		p.Status.LastSweep = &v1alpha1.PisteurSweep{StartedAt: started, Outcome: v1alpha1.SweepFailed, TraceID: traceID}
		out.conditions = []metav1.Condition{{Type: ConditionSwept, Status: metav1.ConditionFalse, Reason: ReasonSweepFailed,
			Message: fmt.Sprintf("the sweep failed at %s: %v", step, err), ObservedGeneration: p.Generation}}
		r.Metrics.sweep(v1alpha1.SweepFailed, r.now().Sub(now).Seconds())
		// Nothing was recorded: no transition to say.
		out.opened, out.resolved = nil, nil
		return out
	}
	inv, err := r.collect(ctx, p)
	if err != nil {
		return fail("collect", err)
	}
	res := pisteur.Sweep(inv, p.Spec.Checks.Disabled)
	for _, c := range res.Checks {
		_, cs := r.tracer().Start(ctx, "check "+string(c.Check), trace.WithAttributes(
			attribute.String(semconv.PisteurCheck, string(c.Check)), attribute.String(semconv.PisteurCheckState, string(c.State)),
			attribute.Int(semconv.PisteurCheckCount, int(c.Count))))
		cs.End()
	}
	prev, err := r.previous(ctx, p)
	if err != nil {
		return fail("read the findings ConfigMap", err)
	}
	for i := range res.Findings {
		f := &res.Findings[i]
		f.FirstSeen, f.LastSeen = metav1.NewTime(now), metav1.NewTime(now)
		if old, ok := prev[f.ID]; ok {
			f.FirstSeen = old.FirstSeen
		} else {
			out.opened = append(out.opened, *f)
		}
	}
	for id, old := range prev {
		if !slices.ContainsFunc(res.Findings, func(f v1alpha1.PisteurFinding) bool { return f.ID == id }) {
			out.resolved = append(out.resolved, old)
		}
	}
	pisteur.Sort(out.resolved)
	if err := r.record(ctx, p, res.Findings); err != nil {
		return fail("write the findings ConfigMap", err)
	}

	floor := p.Spec.Checks.SeverityFloor
	if floor == "" {
		floor = v1alpha1.SeverityLow
	}
	listed := slices.DeleteFunc(slices.Clone(res.Findings), func(f v1alpha1.PisteurFinding) bool { return f.Severity.Rank() > floor.Rank() })
	if len(listed) > v1alpha1.MaxPisteurFindings {
		listed = listed[:v1alpha1.MaxPisteurFindings]
	}
	counts := pisteur.Counts(res.Findings)
	p.Status.Findings, p.Status.Counts, p.Status.Checks, p.Status.ProposedMarkers = listed, counts, res.Checks, res.Markers
	p.Status.FindingsConfigMap = v1alpha1.PisteurFindingsConfigMap
	done := metav1.NewTime(r.now())
	p.Status.LastSweep = &v1alpha1.PisteurSweep{StartedAt: started, CompletedAt: &done, Outcome: v1alpha1.SweepCompleted, TraceID: traceID}

	var countAttrs []string
	high := 0
	for _, c := range counts {
		countAttrs = append(countAttrs, fmt.Sprintf("%s/%s=%d", c.Family, c.Severity, c.Open))
		if c.Severity.Rank() <= v1alpha1.SeverityHigh.Rank() {
			high += int(c.Open)
		}
	}
	span.SetAttributes(attribute.String(semconv.PisteurOutcome, string(v1alpha1.SweepCompleted)),
		attribute.Int(semconv.PisteurOpen, len(res.Findings)), attribute.StringSlice(semconv.PisteurCounts, countAttrs))
	cond := func(t string, ok bool, reason, msg string) {
		s := metav1.ConditionFalse
		if ok {
			s = metav1.ConditionTrue
		}
		out.conditions = append(out.conditions, metav1.Condition{Type: t, Status: s, Reason: reason, Message: msg, ObservedGeneration: p.Generation})
	}
	cond(ConditionSwept, true, ReasonSweepCompleted, fmt.Sprintf("swept at %s: %d open findings", done.UTC().Format(time.RFC3339), len(res.Findings)))
	if high > 0 {
		cond(ConditionFindingsOpen, true, ReasonHighFindings, fmt.Sprintf("%d findings at High or above: %s", high, strings.Join(countAttrs, ", ")))
	} else {
		cond(ConditionFindingsOpen, false, ReasonNoHighFindings, "no finding at High or above")
	}
	var blind []string
	for _, c := range res.Checks {
		if c.State == v1alpha1.CheckBlindSpot || len(c.Reasons) > 0 {
			rs := make([]string, len(c.Reasons))
			for i, reason := range c.Reasons {
				rs[i] = string(reason)
			}
			blind = append(blind, string(c.Check)+": "+strings.Join(rs, ", "))
		}
	}
	if len(inv.NotRead) > 0 {
		blind = append(blind, "namespaces no bound connector reads: "+strings.Join(inv.NotRead, ", "))
	}
	if inv.MapNotRead {
		blind = append(blind, "the Map could not be read: the findings carry no entity")
	}
	if inv.MapKeysSkipped > 0 {
		blind = append(blind, fmt.Sprintf("keys of the Map that are no entity key: %d; the findings of their objects carry no entity", inv.MapKeysSkipped))
	}
	if len(blind) > 0 {
		cond(v1alpha1.ConditionDegraded, true, v1alpha1.ReasonBlindSpots, strings.Join(blind, "; "))
	} else {
		cond(v1alpha1.ConditionDegraded, false, ReasonNoBlindSpot, "every check read what it needs")
	}
	for _, f := range out.resolved {
		r.Metrics.resolved(f)
	}
	r.Metrics.record(res.Findings, res.Checks)
	r.Metrics.sweep(v1alpha1.SweepCompleted, done.Sub(now).Seconds())
	return out
}

// previous are the open findings the last completed sweep recorded, by
// id: from the ConfigMap, else from the status.
func (r *Reconciler) previous(ctx context.Context, p *v1alpha1.TakeCarePisteur) (map[string]v1alpha1.PisteurFinding, error) {
	out := map[string]v1alpha1.PisteurFinding{}
	for _, f := range p.Status.Findings {
		out[f.ID] = f
	}
	var cm corev1.ConfigMap
	switch err := r.Reader.Get(ctx, client.ObjectKey{Namespace: r.OperatorNamespace, Name: v1alpha1.PisteurFindingsConfigMap}, &cm); {
	case apierrors.IsNotFound(err):
		return out, nil
	case err != nil:
		return nil, fmt.Errorf("get the ConfigMap: %w", err)
	case !owned(&cm, p):
		return nil, errForeign
	}
	for id, raw := range cm.Data {
		var f v1alpha1.PisteurFinding
		if err := yaml.Unmarshal([]byte(raw), &f); err == nil && f.ID == id {
			out[id] = f
		}
	}
	return out, nil
}

// record writes the full set into the findings ConfigMap, owned by the
// Pisteur: created, then rewritten, by server-side apply, so that a reader
// never sees it empty between two calls (spec 17 §8). Findings past
// the data's bound are left out, the least severe first.
func (r *Reconciler) record(ctx context.Context, p *v1alpha1.TakeCarePisteur, fs []v1alpha1.PisteurFinding) error {
	data := map[string]string{}
	size := 0
	for _, f := range fs {
		b, err := yaml.Marshal(f)
		if err != nil {
			return fmt.Errorf("marshal finding %s: %w", f.ID, err)
		}
		if size+len(f.ID)+len(b) > maxConfigMapData {
			break
		}
		data[f.ID], size = string(b), size+len(f.ID)+len(b)
	}
	cm := &corev1.ConfigMap{
		APIVersion: "v1", Kind: "ConfigMap",
		Name: v1alpha1.PisteurFindingsConfigMap, Namespace: r.OperatorNamespace,
		Labels:          map[string]string{"app.kubernetes.io/managed-by": apply.FieldOwner, "app.kubernetes.io/part-of": "takecare"},
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(p, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCarePisteur))},
		Data:            data,
	}
	var cur corev1.ConfigMap
	switch err := r.Reader.Get(ctx, client.ObjectKeyFromObject(cm), &cur); {
	case apierrors.IsNotFound(err):
	case err != nil:
		return fmt.Errorf("get the ConfigMap: %w", err)
	case !owned(&cur, p):
		return errForeign
	}
	// Created by the same apply that rewrites it: a key written by a
	// create would belong to another operation of the field manager, and
	// the next apply would never remove it.
	return apply.Strict(ctx, r.Client, cm)
}

func owned(cm *corev1.ConfigMap, p *v1alpha1.TakeCarePisteur) bool {
	ref := metav1.GetControllerOfNoCopy(cm)
	return ref != nil && ref.Kind == v1alpha1.KindTakeCarePisteur && ref.UID == p.UID
}
