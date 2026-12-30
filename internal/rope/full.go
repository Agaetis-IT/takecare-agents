// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"context"
	"errors"
	"fmt"

	"github.com/a2aproject/a2a-go/v2/a2a"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The full mode's A2A errors (spec 16 §6.2): fixed, never a record's
// content. A context that is not one of the caller's conversations of
// this Guide reads as not found (A2A 1.0 §3.3.2).
var (
	errTaskGiven      = fmt.Errorf("%w: a conversation's message carries no taskId; its contextId names the conversation", a2a.ErrInvalidParams)
	errContextUnknown = fmt.Errorf("%w: no conversation of yours has this contextId", a2a.ErrTaskNotFound)
	errTurnRunning    = fmt.Errorf("%w: a turn of this conversation is running; send the next message once it has ended", a2a.ErrInvalidRequest)
)

// errEnded stops a turn's append when the conversation ended meanwhile.
var errEnded = errors.New("the conversation ended")

// sendFull serves a person's message (spec 16 §6.2): with no contextId, it
// opens a conversation, whose record's name it returns as the contextId;
// with the contextId of one of the person's open conversations of this
// Guide, it adds a turn, once the previous one has ended. A message the
// conversation already holds gets its turn's task and adds none, whatever
// happened since (§6.3). A message never carries a taskId: each turn is a
// task of its own.
func (h *handler) sendFull(ctx context.Context, m *a2a.Message) (a2a.SendMessageResult, error) {
	c := callOf(ctx)
	g := c.guide
	if m.TaskID != "" {
		h.s.Metrics.Refuse(g.Name, RefusedContextGiven)
		return nil, errTaskGiven
	}
	if m.ContextID == "" {
		return h.open(ctx, m, v1alpha1.ModeFull)
	}
	conv, err := h.conversation(ctx, m.ContextID)
	if err != nil {
		return nil, err
	}
	digest := Digest(c.caller.Name, m.ID)
	n := turnOf(conv, digest)
	if n == 0 && (!terminal(conv) || Ended(conv, g, h.s.now())) {
		if conv, n, err = h.live(ctx, conv, digest); err != nil {
			return nil, err
		}
	}
	if n > 0 {
		return h.wait(ctx, conv, n)
	}
	switch {
	case Ended(conv, g, h.s.now()):
		h.s.Metrics.Refuse(g.Name, RefusedEnded)
		return EndedTask(conv, endedReason(conv, g, h.s.now())), nil
	case !terminal(conv):
		h.s.Metrics.Refuse(g.Name, RefusedTurnRunning)
		return nil, errTurnRunning
	}
	masked, reason, phrase, err := h.screen(ctx, text(m))
	if err != nil {
		return nil, err
	}
	if reason == "" {
		full, err := h.full(ctx, g)
		if err != nil {
			return nil, err
		}
		if full {
			switch conv, n, err = h.live(ctx, conv, digest); {
			case err != nil:
				return nil, err
			case n > 0:
				return h.wait(ctx, conv, n)
			}
			return nil, h.queueFull(ctx)
		}
	}
	conv, n, err = h.next(ctx, conv, digest, masked, reason, phrase)
	if err != nil {
		return h.notAdded(ctx, conv, err)
	}
	return h.wait(ctx, conv, n)
}

// notAdded answers a message whose turn next did not add: a conversation
// that ended meanwhile, as it stands in conv, or next's own error.
func (h *handler) notAdded(ctx context.Context, conv *v1alpha1.TakeCareConversation, err error) (a2a.SendMessageResult, error) {
	g := callOf(ctx).guide
	switch {
	case errors.Is(err, errEnded):
		h.s.Metrics.Refuse(g.Name, RefusedEnded)
		return EndedTask(conv, endedReason(conv, g, h.s.now())), nil
	case errors.Is(err, errTurnRunning):
		h.s.Metrics.Refuse(g.Name, RefusedTurnRunning)
	}
	return nil, err
}

// conversation reads the record a contextId names: one of the caller's
// full-mode conversations of this Guide, else not found.
func (h *handler) conversation(ctx context.Context, contextID string) (*v1alpha1.TakeCareConversation, error) {
	c := callOf(ctx)
	name, turn, ok := ParseTaskID(contextID)
	if !ok || turn != 0 {
		h.s.Metrics.Refuse(c.guide.Name, RefusedContextUnknown)
		return nil, errContextUnknown
	}
	conv, err := h.find(ctx, name, v1alpha1.ModeFull, 0)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		h.s.Metrics.Refuse(c.guide.Name, RefusedContextUnknown)
		return nil, errContextUnknown
	}
	return conv, nil
}

// live reads a conversation again outside the cache, with the turn a
// message has in it: the cache may be late, and does not decide a refusal.
func (h *handler) live(ctx context.Context, conv *v1alpha1.TakeCareConversation, digest string) (*v1alpha1.TakeCareConversation, int, error) {
	cur, found, err := h.get(ctx, h.s.APIReader, conv.Name)
	switch {
	case err != nil:
		return nil, 0, err
	case !found || cur.UID != conv.UID:
		return nil, 0, errContextUnknown
	}
	return cur, turnOf(cur, digest), nil
}

// next appends the conversation's next turn, or the first turn of the
// record a message opened, under an optimistic lock, read outside the
// cache at each try: of two messages sent at once, one adds its turn and
// the other finds that turn running (spec 16 §6.3, one turn at a time), or
// finds its own turn when they are the same message. It returns the record
// as written and the message's turn, or the record as read when the
// conversation ended meanwhile (errEnded). An opening message whose record
// the operator ended before its turn was written adds none, and one whose
// place a next message took is refused (errReused).
func (h *handler) next(ctx context.Context, conv *v1alpha1.TakeCareConversation, digest, masked, reason, phrase string) (*v1alpha1.TakeCareConversation, int, error) {
	c := callOf(ctx)
	g := c.guide
	key := client.ObjectKeyFromObject(conv)
	var (
		cur v1alpha1.TakeCareConversation
		r   *refusal
		n   int
	)
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cur, r = v1alpha1.TakeCareConversation{}, nil
		if err := h.s.APIReader.Get(ctx, key, &cur); err != nil {
			return err
		}
		if cur.UID != conv.UID {
			return errContextUnknown
		}
		if n = turnOf(&cur, digest); n > 0 {
			return nil
		}
		unwritten := len(cur.Status.Turns) == 0 && cur.Labels[MessageLabel] == digest
		switch {
		case unwritten && terminal(&cur):
			n = 1
			return nil
		case unwritten:
		case cur.Labels[MessageLabel] == digest:
			return errReused // a next message took its place, the first
		case Ended(&cur, g, h.s.now()):
			return errEnded
		case !terminal(&cur):
			return errTurnRunning
		}
		before := cur.DeepCopy()
		r = h.refusal(ctx, &cur, reason, phrase)
		addTurn(&cur.Status, c.caller.Name, digest, metav1.NewTime(h.s.now()), masked, r)
		n = len(cur.Status.Turns)
		return h.s.Writer.Status().Patch(ctx, &cur, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})
	switch {
	case errors.Is(err, errEnded), errors.Is(err, errTurnRunning):
		return &cur, 0, err
	case errors.Is(err, errReused):
		return nil, 0, errReused
	case apierrors.IsNotFound(err), errors.Is(err, errContextUnknown):
		return nil, 0, errContextUnknown
	case err != nil:
		return nil, 0, internal(ctx, err, "record the question")
	}
	h.refused(ctx, &cur, r)
	return &cur, n, nil
}
