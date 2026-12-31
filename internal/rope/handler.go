// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"context"
	"errors"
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

// SendMessage serves a send: from an assistant, a lead-climber call, one
// turn (spec 16 §5.3); from a person, a turn of a full-mode conversation
// (§6.2, sendFull). The kind is the approved list's, never the client's.
func (h *handler) SendMessage(ctx context.Context, req *a2a.SendMessageRequest) (a2a.SendMessageResult, error) {
	c := callOf(ctx)
	m := req.Message
	if m == nil || m.ID == "" {
		return nil, errNoMessage
	}
	if c.caller.Kind == v1alpha1.CallerPerson {
		return h.sendFull(ctx, m)
	}
	if m.TaskID != "" || m.ContextID != "" {
		h.s.Metrics.Refuse(c.guide.Name, RefusedContextGiven)
		return nil, errContextGiven
	}
	return h.open(ctx, m, v1alpha1.ModeLeadClimber)
}

// open writes the record a message opens, a lead-climber call or a
// conversation's first turn, and waits for that turn, at most the Guide's
// waitSeconds, then returns its task as it stands; the caller reads it
// again with get. The record's name comes from the caller and the message
// id, so that a send retried with the same message finds its record: it
// gets the turn, or writes it when the first send stopped before it did.
func (h *handler) open(ctx context.Context, m *a2a.Message, mode v1alpha1.ConversationMode) (a2a.SendMessageResult, error) {
	c := callOf(ctx)
	g := c.guide
	turn := 0 // the lead climber's task is its record's
	if mode == v1alpha1.ModeFull {
		turn = 1
	}
	name, digest := Name(g.Name, c.caller.Name, m.ID), Digest(c.caller.Name, m.ID)
	conv, err := h.opened(ctx, h.s.Reader, name, digest, mode)
	if err != nil {
		return nil, err
	}
	if conv != nil && len(conv.Status.Turns) > 0 {
		return h.wait(ctx, conv, turn)
	}
	masked, reason, phrase, err := h.screen(ctx, text(m))
	if err != nil {
		return nil, err
	}
	if conv == nil && reason == "" {
		full, err := h.full(ctx, g)
		if err != nil {
			return nil, err
		}
		if full {
			if conv, err = h.opened(ctx, h.s.APIReader, name, digest, mode); err != nil {
				return nil, err
			}
			if conv == nil {
				return nil, h.queueFull(ctx)
			}
		}
	}
	// The record and its turn are two writes: a connection that drops
	// between them stops neither.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	if conv == nil {
		if conv, err = h.create(wctx, name, digest, mode); err != nil {
			return nil, err
		}
	}
	if len(conv.Status.Turns) == 0 {
		var n int
		if conv, n, err = h.next(wctx, conv, digest, masked, reason, phrase); err != nil {
			return h.notAdded(ctx, conv, err)
		}
		if mode == v1alpha1.ModeFull {
			turn = n
		}
	}
	return h.wait(ctx, conv, turn)
}

// writeTimeout bounds the writes that open a record.
const writeTimeout = 10 * time.Second

// opened reads the record a message opened, nil when there is none: its
// caller's own, never another caller's or another message's (errReused).
func (h *handler) opened(ctx context.Context, r client.Reader, name, digest string, mode v1alpha1.ConversationMode) (*v1alpha1.TakeCareConversation, error) {
	c := callOf(ctx)
	conv, found, err := h.get(ctx, r, name)
	if err != nil || !found {
		return nil, err
	}
	if !owns(conv, c.guide.Name, c.caller, mode) || conv.Labels[MessageLabel] != digest {
		return nil, errReused
	}
	if t := conv.Status.Turns; len(t) > 0 && t[0].MessageDigest != "" && t[0].MessageDigest != digest {
		// Its own turn was never written, and a next message took the first.
		return nil, errReused
	}
	return conv, nil
}

// screen masks a question for the record, or says why it is refused with
// no text kept (spec 16 §5.4, §9): empty, too long, a secret shape, or a
// customer's pattern that cannot run.
func (h *handler) screen(ctx context.Context, question string) (masked, reason, phrase string, err error) {
	masking, err := Masking(ctx, h.s.Reader)
	if err != nil {
		return "", "", "", internal(ctx, err, "read the Ranger or the conversations")
	}
	switch rule := masking.Refused(question); {
	case strings.TrimSpace(question) == "":
		return "", RefusedEmpty, PhraseEmpty, nil
	case len(question) > v1alpha1.MaxQuestionBytes:
		return "", RefusedTooLong, PhraseTooLong, nil
	case rule != "":
		return "", RefusedSecretShape, fmt.Sprintf(PhraseSecretShape, rule), nil
	}
	switch masked, err = masking.Mask(question); {
	case err != nil:
		return "", RefusedUnmaskable, PhraseUnmaskable, nil
	case len(masked) > v1alpha1.MaxQuestionBytes:
		// The masks are longer than what they hide: a question under the
		// bound as sent may pass it once masked, and the record could not
		// hold it. No text is kept.
		return "", RefusedTooLong, PhraseTooLong, nil
	}
	return masked, "", "", nil
}

// queueFull refuses a turn beyond the Guide's concurrency and queue: HTTP
// 429 with Retry-After, and no record.
func (h *handler) queueFull(ctx context.Context) error {
	c := callOf(ctx)
	c.tooMany = true
	h.s.Metrics.Refuse(c.guide.Name, RefusedQueueFull)
	return errQueueFull
}

// taskOf is the task of a record's turn: the record's own for a
// lead-climber call (turn 0), the turn's for a conversation.
func taskOf(conv *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide, turn int) *a2a.Task {
	if turn == 0 {
		return Task(conv, g)
	}
	return TurnTask(conv, g, turn)
}

// create writes the record a message opens, with no turn yet, or returns
// the one a concurrent send of the same message created.
func (h *handler) create(ctx context.Context, name, digest string, mode v1alpha1.ConversationMode) (*v1alpha1.TakeCareConversation, error) {
	c := callOf(ctx)
	g := c.guide
	channel := v1alpha1.ChannelRope
	if mode == v1alpha1.ModeFull {
		channel = v1alpha1.ChannelCLI // the takecare command, in 1.0 (spec 16 §3.2)
	}
	conv := &v1alpha1.TakeCareConversation{
		Name: name, Namespace: h.s.Namespace, Labels: map[string]string{v1alpha1.LabelRole: "guide", GuideLabel: g.Name, MessageLabel: digest},
		Spec: v1alpha1.TakeCareConversationSpec{Guide: g.Name, Mode: mode, Channel: channel, Caller: c.caller.Name, CallerDigest: callerDigest(c.caller), Level: g.Status.Level},
	}
	if err := h.s.Writer.Create(ctx, conv); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// A concurrent send of the same message: its record stands.
			existing, err := h.opened(ctx, h.s.APIReader, name, digest, mode)
			if err == nil && existing == nil {
				err = errReused // deleted since
			}
			return existing, err
		}
		return nil, internal(ctx, err, "create the conversation")
	}
	if conv.Spec.CallerDigest == "" {
		// conv is now what the API server stored: it dropped the field, its
		// CRD being older than the operator, and the record would be lost to
		// its own caller.
		if err := h.s.Writer.Delete(ctx, conv, client.Preconditions{UID: &conv.UID}); err != nil {
			log.FromContext(ctx).Error(err, "delete a conversation stored without its caller", "conversation", conv.Name)
		}
		return nil, internal(ctx, errOldCRD, "create the conversation")
	}
	return conv, nil
}

// errOldCRD is logged, never returned to a caller.
var errOldCRD = errors.New("the TakeCareConversation CRD has no spec.callerDigest: upgrade the takecare-crds chart")

// refusal is a question the endpoint refused: its counter's reason, the
// caller's phrase, and its turn's span.
type refusal struct {
	reason, phrase string
	span           trace.Span
}

func (r *refusal) traceID() string { return r.span.SpanContext().TraceID().String() }

// refusal opens the refused turn's own span (spec 16 §12), which refused
// ends once the turn is written: a span never ended is never exported, so
// a refusal that writes no turn has none. nil when the question is not
// refused.
func (h *handler) refusal(ctx context.Context, conv *v1alpha1.TakeCareConversation, reason, phrase string) *refusal {
	if reason == "" {
		return nil
	}
	_, span := StartTurn(ctx, h.s.tracer(), conv)
	span.SetAttributes(attribute.String(semconv.GuideOutcome, string(v1alpha1.TurnRefused)))
	return &refusal{reason: reason, phrase: phrase, span: span}
}

// refused ends the span of a refused turn, counts it and logs it, once it
// is written.
func (h *handler) refused(ctx context.Context, conv *v1alpha1.TakeCareConversation, r *refusal) {
	if r == nil {
		return
	}
	r.span.End()
	h.s.Metrics.Refuse(conv.Spec.Guide, r.reason)
	h.s.Metrics.Turn(conv.Spec.Guide, ModeLabel(conv), ChannelLabel(conv), string(v1alpha1.TurnRefused))
	log.FromContext(ctx).Info("a Rope call was refused", "conversation", conv.Name, "reason", r.reason, "traceID", r.traceID())
}

// addTurn appends a turn to a record's status: Queued with its masked
// question, or, refused, ended at once with no text. The record's run
// fields are the new turn's: a conversation's next turn starts afresh.
func addTurn(st *v1alpha1.TakeCareConversationStatus, author, digest string, now metav1.Time, masked string, r *refusal) {
	turn := v1alpha1.ConversationTurn{Time: now, Author: author, MessageDigest: digest, Question: masked}
	st.Phase, st.Reason, st.Outcome, st.TraceID = v1alpha1.RunQueued, "", "", ""
	st.StartedAt, st.CompletedAt, st.Engine, st.Degraded, st.Attempts = nil, nil, nil, nil, 0
	if r != nil {
		turn.Question, turn.Outcome, turn.TraceID = "", v1alpha1.TurnRefused, r.traceID()
		st.Phase, st.Reason, st.CompletedAt = v1alpha1.RunCompleted, r.phrase, &now
		st.Outcome, st.LastTurnTime, st.TraceID = v1alpha1.TurnRefused, &now, r.traceID()
	}
	st.Turns = append(st.Turns, turn)
	st.TurnCount = int32(len(st.Turns)) //nolint:gosec // at most v1alpha1.MaxTurns
}

// full says whether the Guide holds concurrency + queue turns not ended
// (spec 16 §5.5): a new call would wait beyond the queue.
func (h *handler) full(ctx context.Context, g *v1alpha1.TakeCareGuide) (bool, error) {
	n, err := Active(ctx, h.s.Reader, h.s.Namespace, g.Name)
	if err != nil {
		return false, internal(ctx, err, "count the Guide's conversations")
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

// wait reads the record until the turn ends (turn 0: the lead climber's
// one) or the Guide's waitSeconds pass, counted from the turn's question.
// A late read, with fewer turns than conv, is passed over.
func (h *handler) wait(ctx context.Context, conv *v1alpha1.TakeCareConversation, turn int) (a2a.SendMessageResult, error) {
	g := callOf(ctx).guide
	poll := h.s.Poll
	if poll <= 0 {
		poll = DefaultPoll
	}
	from := conv.CreationTimestamp.Time
	if turn > 0 && len(conv.Status.Turns) >= turn {
		from = conv.Status.Turns[turn-1].Time.Time
	}
	if from.IsZero() {
		from = h.s.now()
	}
	deadline := from.Add(time.Duration(g.Spec.Rope.WaitSeconds) * time.Second)
	for !turnEnded(conv, turn) && h.s.now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(poll):
		}
		switch latest, found, err := h.get(ctx, h.s.Reader, conv.Name); {
		case err != nil:
			return nil, err
		case found && latest.UID != conv.UID:
			return nil, a2a.ErrTaskNotFound
		case found && len(latest.Status.Turns) >= len(conv.Status.Turns):
			conv = latest
		}
	}
	return taskOf(conv, g, turn), nil
}

func (h *handler) get(ctx context.Context, r client.Reader, name string) (*v1alpha1.TakeCareConversation, bool, error) {
	var conv v1alpha1.TakeCareConversation
	switch err := r.Get(ctx, client.ObjectKey{Namespace: h.s.Namespace, Name: name}, &conv); {
	case apierrors.IsNotFound(err):
		return nil, false, nil
	case err != nil:
		return nil, false, internal(ctx, err, "read the conversation")
	}
	return &conv, true, nil
}

// find reads one of the caller's records of this Guide, at turn at least,
// nil when there is none. The cache may be late, and does not decide that:
// the API server is asked once before, whatever the cache lacks, so that a
// record of someone else's takes as many reads as an unknown name. A name the
// Guide gives no record is not looked for there. A call makes one such read
// at most, and the gateway bounds each caller's calls.
func (h *handler) find(ctx context.Context, name string, mode v1alpha1.ConversationMode, turn int) (*v1alpha1.TakeCareConversation, error) {
	c := callOf(ctx)
	for _, r := range []client.Reader{h.s.Reader, h.s.APIReader} {
		conv, found, err := h.get(ctx, r, name)
		if err != nil {
			return nil, err
		}
		if found && owns(conv, c.guide.Name, c.caller, mode) && turn <= max(len(conv.Status.Turns), 1) {
			return conv, nil
		}
		if !named(name, c.guide.Name) {
			break
		}
	}
	return nil, nil
}

// GetTask returns the caller's own task of this Guide, a lead-climber
// call's or a turn of its conversation; any other is not found (A2A 1.0
// §3.3.2: never reveal what the caller may not see).
func (h *handler) GetTask(ctx context.Context, req *a2a.GetTaskRequest) (*a2a.Task, error) {
	c := callOf(ctx)
	name, turn, ok := ParseTaskID(string(req.ID))
	if !ok {
		return nil, a2a.ErrTaskNotFound
	}
	// An assistant's tasks are lead-climber calls, a person's are turns.
	mode := v1alpha1.ModeLeadClimber
	if c.caller.Kind == v1alpha1.CallerPerson {
		mode = v1alpha1.ModeFull
	}
	if (turn > 0) != (mode == v1alpha1.ModeFull) {
		return nil, a2a.ErrTaskNotFound
	}
	conv, err := h.find(ctx, name, mode, turn)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, a2a.ErrTaskNotFound
	}
	return taskOf(conv, c.guide, turn), nil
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
