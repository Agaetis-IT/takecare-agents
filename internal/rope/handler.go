// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// The A2A errors a caller reads: fixed, and never a record's content.
var (
	errContextGiven = fmt.Errorf("%w: a lead-climber call is one turn, its message carries no taskId and no contextId", a2a.ErrInvalidParams)
	errNoMessage    = fmt.Errorf("%w: the message and its messageId are required", a2a.ErrInvalidParams)
	errReused       = fmt.Errorf("%w: this messageId was already used", a2a.ErrInvalidParams)
	errQueueFull    = fmt.Errorf("%w: the Guide's queue is full, retry later", a2a.ErrServerError)
	errNotSupported = fmt.Errorf("%w: the Rope serves send and get only", a2a.ErrUnsupportedOperation)
)

// handler serves one checked call (callOf): send a message and get a
// task; every other operation is refused as unsupported (spec 16 §5.3).
type handler struct{ s *Server }

// SendMessage writes the call's record and waits for its turn, at most
// the Guide's waitSeconds, then returns the task as it stands; the caller
// reads it again with get.
func (h *handler) SendMessage(ctx context.Context, req *a2a.SendMessageRequest) (a2a.SendMessageResult, error) {
	c := callOf(ctx)
	g := c.guide
	m := req.Message
	if m == nil || m.ID == "" {
		return nil, errNoMessage
	}
	if m.TaskID != "" || m.ContextID != "" {
		h.s.Metrics.Refuse(g.Name, RefusedContextGiven)
		return nil, errContextGiven
	}
	name, digest := Name(g.Name, c.caller.Name, m.ID), Digest(c.caller.Name, m.ID)
	if conv, found, err := h.get(ctx, name); err != nil {
		return nil, err
	} else if found {
		// A send retried with the same message: its own record, never
		// another caller's or another message's.
		if !sameMessage(conv, g.Name, c.caller.Name, digest) {
			return nil, errReused
		}
		return h.wait(ctx, conv)
	}
	question := text(m)
	masking, err := Masking(ctx, h.s.Reader)
	if err != nil {
		return nil, internal(ctx, err, "read the Ranger or the conversations")
	}
	masked, reason, phrase := "", "", ""
	switch rule := masking.Refused(question); {
	case strings.TrimSpace(question) == "":
		reason, phrase = RefusedEmpty, PhraseEmpty
	case len(question) > v1alpha1.MaxQuestionBytes:
		reason, phrase = RefusedTooLong, PhraseTooLong
	case rule != "":
		reason, phrase = RefusedSecretShape, fmt.Sprintf(PhraseSecretShape, rule)
	default:
		switch masked, err = masking.Mask(question); {
		case err != nil:
			reason, phrase = RefusedUnmaskable, PhraseUnmaskable
		case len(masked) > v1alpha1.MaxQuestionBytes:
			// The masks are longer than what they hide: a question under
			// the bound as sent may pass it once masked, and the record
			// could not hold it. No text is kept.
			masked, reason, phrase = "", RefusedTooLong, PhraseTooLong
		}
	}
	if reason == "" {
		if full, err := h.full(ctx, g); err != nil {
			return nil, internal(ctx, err, "read the Ranger or the conversations")
		} else if full {
			c.tooMany = true
			h.s.Metrics.Refuse(g.Name, RefusedQueueFull)
			return nil, errQueueFull
		}
	}
	conv, err := h.create(ctx, name, digest, masked, reason, phrase)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		return Task(conv, g), nil
	}
	return h.wait(ctx, conv)
}

// create writes the record and its first turn: the masked question, or,
// for a refused one, no text and the turn's end at once (spec 16 §9).
func (h *handler) create(ctx context.Context, name, digest, masked, reason, phrase string) (*v1alpha1.TakeCareConversation, error) {
	c := callOf(ctx)
	g := c.guide
	conv := &v1alpha1.TakeCareConversation{
		Name: name, Namespace: h.s.Namespace, Labels: map[string]string{v1alpha1.LabelRole: "guide", GuideLabel: g.Name, MessageLabel: digest},
		Spec: v1alpha1.TakeCareConversationSpec{Guide: g.Name, Mode: v1alpha1.ModeLeadClimber, Channel: v1alpha1.ChannelRope, Caller: c.caller.Name, Level: g.Status.Level},
	}
	if err := h.s.Writer.Create(ctx, conv); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// A concurrent send of the same message: its record stands.
			existing, found, gerr := h.get(ctx, name)
			if gerr != nil || !found || !sameMessage(existing, g.Name, c.caller.Name, digest) {
				return nil, errReused
			}
			return existing, nil
		}
		return nil, internal(ctx, err, "create the conversation")
	}
	now := metav1.NewTime(h.s.now())
	before := conv.DeepCopy()
	turn := v1alpha1.ConversationTurn{Time: now, Author: c.caller.Name, Question: masked}
	conv.Status.Phase = v1alpha1.RunQueued
	if reason != "" {
		ctx, span := StartTurn(ctx, h.s.tracer(), conv)
		turn.Question, turn.Outcome, turn.TraceID = "", v1alpha1.TurnRefused, span.SpanContext().TraceID().String()
		span.SetAttributes(attribute.String(semconv.GuideOutcome, string(v1alpha1.TurnRefused)))
		span.End()
		conv.Status.Phase, conv.Status.Reason, conv.Status.CompletedAt = v1alpha1.RunCompleted, phrase, &now
		conv.Status.Outcome, conv.Status.LastTurnTime, conv.Status.TraceID = v1alpha1.TurnRefused, &now, turn.TraceID
		h.s.Metrics.Refuse(g.Name, reason)
		h.s.Metrics.Turn(g.Name, ModeLabel(conv), ChannelLabel(conv), string(v1alpha1.TurnRefused))
		log.FromContext(ctx).Info("a Rope call was refused", "conversation", conv.Name, "reason", reason, "traceID", turn.TraceID)
	}
	conv.Status.Turns, conv.Status.TurnCount = []v1alpha1.ConversationTurn{turn}, 1
	if err := h.s.Writer.Status().Patch(ctx, conv, client.MergeFrom(before)); err != nil {
		return nil, internal(ctx, err, "record the question")
	}
	return conv, nil
}

// full says whether the Guide holds concurrency + queue turns not ended
// (spec 16 §5.5): a new call would wait beyond the queue.
func (h *handler) full(ctx context.Context, g *v1alpha1.TakeCareGuide) (bool, error) {
	n, err := Active(ctx, h.s.Reader, h.s.Namespace, g.Name)
	if err != nil {
		return false, err
	}
	return n >= int(g.Spec.Rope.Concurrency)+int(g.Spec.Rope.QueueOrDefault()), nil
}

// Active counts a Guide's conversations whose turn has not ended.
func Active(ctx context.Context, c client.Reader, namespace, guide string) (int, error) {
	var list v1alpha1.TakeCareConversationList
	if err := c.List(ctx, &list, client.InNamespace(namespace), client.MatchingLabels{GuideLabel: guide}); err != nil {
		return 0, fmt.Errorf("list the conversations of %s: %w", guide, err)
	}
	n := 0
	for i := range list.Items {
		if list.Items[i].Spec.Guide == guide && !terminal(&list.Items[i]) {
			n++
		}
	}
	return n, nil
}

// wait reads the record until its turn ends or the Guide's waitSeconds
// pass, counted from the record's creation.
func (h *handler) wait(ctx context.Context, conv *v1alpha1.TakeCareConversation) (a2a.SendMessageResult, error) {
	g := callOf(ctx).guide
	poll := h.s.Poll
	if poll <= 0 {
		poll = DefaultPoll
	}
	deadline := conv.CreationTimestamp.Add(time.Duration(g.Spec.Rope.WaitSeconds) * time.Second)
	if conv.CreationTimestamp.IsZero() {
		deadline = h.s.now().Add(time.Duration(g.Spec.Rope.WaitSeconds) * time.Second)
	}
	for !terminal(conv) && h.s.now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(poll):
		}
		if latest, found, err := h.get(ctx, conv.Name); err != nil {
			return nil, err
		} else if found {
			conv = latest
		}
	}
	return Task(conv, g), nil
}

func (h *handler) get(ctx context.Context, name string) (*v1alpha1.TakeCareConversation, bool, error) {
	var conv v1alpha1.TakeCareConversation
	switch err := h.s.Reader.Get(ctx, client.ObjectKey{Namespace: h.s.Namespace, Name: name}, &conv); {
	case apierrors.IsNotFound(err):
		return nil, false, nil
	case err != nil:
		return nil, false, internal(ctx, err, "read the conversation")
	}
	return &conv, true, nil
}

// GetTask returns the caller's own task of this Guide; any other is not
// found (A2A 1.0 §3.3.2: never reveal what the caller may not see).
func (h *handler) GetTask(ctx context.Context, req *a2a.GetTaskRequest) (*a2a.Task, error) {
	c := callOf(ctx)
	conv, found, err := h.get(ctx, string(req.ID))
	if err != nil {
		return nil, err
	}
	if !found || conv.Spec.Guide != c.guide.Name || conv.Spec.Caller != c.caller.Name || conv.Spec.Mode != v1alpha1.ModeLeadClimber {
		return nil, a2a.ErrTaskNotFound
	}
	return Task(conv, c.guide), nil
}

// internal logs a failure of the operator's own and returns the bare
// internal error: the caller never reads the text of a Kubernetes error.
func internal(ctx context.Context, err error, what string) error {
	log.FromContext(ctx).Error(err, what)
	return a2a.ErrInternalError
}

// text joins the message's text parts; other parts are ignored.
func text(m *a2a.Message) string {
	var parts []string
	for _, p := range m.Parts {
		if p == nil {
			continue
		}
		if t, ok := p.Content.(a2a.Text); ok {
			parts = append(parts, string(t))
		}
	}
	return strings.Join(parts, "\n")
}

func (*handler) ListTasks(context.Context, *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	return nil, errNotSupported
}

func (*handler) CancelTask(context.Context, *a2a.CancelTaskRequest) (*a2a.Task, error) {
	return nil, errNotSupported
}

func (*handler) SubscribeToTask(context.Context, *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return refusedSeq
}

func (*handler) SendStreamingMessage(context.Context, *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return refusedSeq
}

func refusedSeq(yield func(a2a.Event, error) bool) { yield(nil, errNotSupported) }

func (*handler) GetTaskPushConfig(context.Context, *a2a.GetTaskPushConfigRequest) (*a2a.PushConfig, error) {
	return nil, a2a.ErrPushNotificationNotSupported
}

func (*handler) ListTaskPushConfigs(context.Context, *a2a.ListTaskPushConfigRequest) (*a2a.ListTaskPushConfigResponse, error) {
	return nil, a2a.ErrPushNotificationNotSupported
}

func (*handler) CreateTaskPushConfig(context.Context, *a2a.PushConfig) (*a2a.PushConfig, error) {
	return nil, a2a.ErrPushNotificationNotSupported
}

func (*handler) DeleteTaskPushConfig(context.Context, *a2a.DeleteTaskPushConfigRequest) error {
	return a2a.ErrPushNotificationNotSupported
}

func (*handler) GetExtendedAgentCard(context.Context, *a2a.GetExtendedAgentCardRequest) (*a2a.AgentCard, error) {
	return nil, a2a.ErrExtendedCardNotConfigured
}

// GuideLabel names a conversation's Guide, for the queue's count.
const GuideLabel = "takecare.agaetis.fr/guide"

// StartTurn starts a turn's root span (spec 16 §12): invoke_agent guide,
// the record's name as the conversation id, the caller's entry name.
func StartTurn(ctx context.Context, t trace.Tracer, conv *v1alpha1.TakeCareConversation) (context.Context, trace.Span) {
	return t.Start(ctx, semconv.OperationInvokeAgent+" guide", trace.WithAttributes(
		attribute.String(semconv.GenAIOperationName, semconv.OperationInvokeAgent),
		attribute.String(semconv.GenAIAgentName, "guide"),
		attribute.String(semconv.GenAIConversationID, conv.Name),
		attribute.String(semconv.Role, "guide"),
		attribute.String(semconv.Level, string(conv.Spec.Level)),
		attribute.String(semconv.GuideMode, ModeLabel(conv)),
		attribute.String(semconv.GuideChannel, ChannelLabel(conv)),
		attribute.String(semconv.Caller, conv.Spec.Caller)))
}

// ModeLabel and ChannelLabel are a conversation's mode and channel in
// telemetry: lead-climber or full, rope or cli.
func ModeLabel(conv *v1alpha1.TakeCareConversation) string {
	if conv.Spec.Mode == v1alpha1.ModeFull {
		return "full"
	}
	return "lead-climber"
}

// ChannelLabel is a conversation's channel in telemetry.
func ChannelLabel(conv *v1alpha1.TakeCareConversation) string {
	return strings.ToLower(string(conv.Spec.Channel))
}
