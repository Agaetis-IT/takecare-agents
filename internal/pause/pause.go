// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package pause reads a person's temporary pause of a role (ADR 0023): the
// annotation takecare.agaetis.fr/paused-until on a TakeCareDoc,
// TakeCareIntendant, TakeCareKine, TakeCareMecano or TakeCareCoach. It
// decides whether
// the pause is honored, and what the role's Paused condition, status.pause
// and events say. The operator reads the annotation and never writes it.
package pause

import (
	"context"
	"regexp"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

const (
	// MaxDuration bounds a pause from the time the operator first saw it.
	MaxDuration = 24 * time.Hour
	// Tolerance is the margin given to the clocks of the person's client
	// and the operator.
	Tolerance = 5 * time.Minute
)

// Events written on the role, without a name: the operator does not know
// who set or removed the annotation.
const (
	EventPaused       = "Paused"
	EventPauseEnded   = "PauseEnded"
	EventPauseIgnored = "PauseIgnored"
)

// shape is the only form honored: RFC 3339 in UTC with the Z suffix and
// whole seconds, the form the admission policy checks for a person.
var shape = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)

// State is what the operator makes of a role's annotation.
type State struct {
	// Reason is one of the Paused condition's reasons.
	Reason string
	// Until is the annotation's time, zero when absent or unreadable.
	Until time.Time
	// Since is when the operator first saw that value.
	Since time.Time
}

// Honored says whether no new run may start.
func (s State) Honored() bool { return s.Reason == v1alpha1.ReasonPaused }

// Read evaluates the annotations of a role against the value it recorded
// in status.pause, at now. A value the status does not hold yet is first
// seen now: a worker that sees it before the role's controller recorded it
// counts from now too.
func Read(annotations map[string]string, recorded *v1alpha1.PauseStatus, now time.Time) State {
	value, ok := annotations[v1alpha1.AnnotationPausedUntil]
	if !ok {
		return State{Reason: v1alpha1.ReasonNotPaused}
	}
	if !shape.MatchString(value) {
		return State{Reason: v1alpha1.ReasonInvalidPause}
	}
	until, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return State{Reason: v1alpha1.ReasonInvalidPause}
	}
	since := now
	if recorded != nil && recorded.Until.Time.Equal(until) {
		since = recorded.Since.Time
	}
	s := State{Until: until, Since: since}
	switch {
	case until.After(since.Add(MaxDuration + Tolerance)):
		s.Reason = v1alpha1.ReasonPauseTooLong
	case !until.After(since):
		s.Reason = v1alpha1.ReasonPastPause
	case !now.Before(until):
		s.Reason = v1alpha1.ReasonPauseEnded
	default:
		s.Reason = v1alpha1.ReasonPaused
	}
	return s
}

// Status is what the role's status.pause holds for s: the readable value
// and when it was first seen, nil for none.
func (s State) Status() *v1alpha1.PauseStatus {
	if s.Until.IsZero() {
		return nil
	}
	return &v1alpha1.PauseStatus{Until: metav1.NewTime(s.Until.UTC()), Since: metav1.NewTime(s.Since.UTC())}
}

// Message is the Paused condition's message for s.
func (s State) Message() string {
	at := s.Until.UTC().Format(time.RFC3339)
	switch s.Reason {
	case v1alpha1.ReasonPaused:
		return "paused until " + at + ": no new run starts, a run already started ends"
	case v1alpha1.ReasonPauseEnded:
		return "the pause ended at " + at + "; the annotation " + v1alpha1.AnnotationPausedUntil + " stays until it is removed"
	case v1alpha1.ReasonInvalidPause:
		return "the annotation " + v1alpha1.AnnotationPausedUntil + " is ignored: not an RFC 3339 time in UTC with the Z suffix and whole seconds"
	case v1alpha1.ReasonPastPause:
		return "the annotation " + v1alpha1.AnnotationPausedUntil + " is ignored: " + at + " had passed when first seen"
	case v1alpha1.ReasonPauseTooLong:
		return "the annotation " + v1alpha1.AnnotationPausedUntil + " is ignored: " + at + " is more than 24h after it was first seen (" + s.Since.UTC().Format(time.RFC3339) + ")"
	}
	return "no pause annotation"
}

// Condition is the role's Paused condition for s. Its transition time is
// kept by meta.SetStatusCondition while the status does not change.
func (s State) Condition(generation int64, now time.Time) metav1.Condition {
	c := metav1.Condition{
		Type: v1alpha1.ConditionPaused, Status: metav1.ConditionFalse, Reason: s.Reason, Message: s.Message(),
		ObservedGeneration: generation, LastTransitionTime: metav1.NewTime(now),
	}
	if s.Honored() {
		c.Status = metav1.ConditionTrue
	}
	return c
}

// Event is the event a human should see when the role's Paused condition
// goes from prev to s: a pause that starts, ends or is ignored. ok is
// false when nothing changed.
func (s State) Event(prev *metav1.Condition) (eventType, reason, message string, ok bool) {
	if prev != nil && prev.Reason == s.Reason && prev.Message == s.Message() {
		return "", "", "", false
	}
	switch s.Reason {
	case v1alpha1.ReasonPaused:
		return corev1.EventTypeNormal, EventPaused, s.Message(), true
	case v1alpha1.ReasonPauseEnded:
		return corev1.EventTypeNormal, EventPauseEnded, s.Message(), true
	case v1alpha1.ReasonInvalidPause, v1alpha1.ReasonPastPause, v1alpha1.ReasonPauseTooLong:
		return corev1.EventTypeWarning, EventPauseIgnored, s.Message(), true
	}
	return "", "", "", false
}

// Wake is when the role's controller must look again: at the pause's end
// while it is honored, zero otherwise.
func (s State) Wake(now time.Time) time.Duration {
	if !s.Honored() {
		return 0
	}
	return max(s.Until.Sub(now), 0) + time.Second
}

// Waiting is the reason a Queued record of a paused role gives, in its
// status (ADR 0023): "Paused: the <role> <name> is paused until <t>".
func (s State) Waiting(role, name string) string {
	return v1alpha1.ReasonPaused + ": the " + role + " " + name + " is paused until " + s.Until.UTC().Format(time.RFC3339)
}

// Earliest returns the shorter wait of those above zero, zero for none.
func Earliest(a, b time.Duration) time.Duration {
	switch {
	case a <= 0:
		return max(b, 0)
	case b <= 0:
		return a
	}
	return min(a, b)
}

// Previous is a copy of the Paused condition among conds, nil for none:
// read before the status write replaces it.
func Previous(conds []metav1.Condition) *metav1.Condition {
	c := meta.FindStatusCondition(conds, v1alpha1.ConditionPaused)
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// Recorder is the part of an event recorder Say uses.
type Recorder interface {
	Eventf(regarding runtime.Object, related runtime.Object, eventtype, reason, action, note string, args ...any)
}

// Say writes on the role the event of a Paused condition that changed
// from prev to s, once the status that says it is written, and a span of
// its own (ADR 0023): the action, its value and the role, never a name.
func Say(ctx context.Context, r Recorder, role client.Object, kind string, s State, prev *metav1.Condition) {
	typ, reason, msg, ok := s.Event(prev)
	if !ok {
		return
	}
	if r != nil {
		r.Eventf(role, nil, typ, reason, "Pause", "%s", msg)
	}
	action, value := semconv.ActionPause, s.Until.UTC().Format(time.RFC3339)
	switch reason {
	case EventPauseEnded:
		action = semconv.ActionPauseEnd
	case EventPauseIgnored:
		action, value = semconv.ActionPauseIgnored, s.Reason
	}
	_, span := otel.Tracer(tracerName).Start(ctx, semconv.SpanHumanAction, trace.WithNewRoot(), trace.WithAttributes(
		attribute.String(semconv.HumanAction, action), attribute.String(semconv.HumanActionValue, value),
		attribute.String(semconv.HumanActionTarget, kind+"/"+role.GetName())))
	span.End()
}

// tracerName is the instrumentation scope of the pause's spans.
const tracerName = "github.com/agaetis-it/takecare-agents/internal/pause"
