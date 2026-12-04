// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/a2aproject/a2a-go/v2/a2a"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/ranger"
)

// EdgeReason is status.degraded's reason when the answer rests on the
// edge of its Guide's ground: the artifact then names the Guide's blind
// spots (spec 16 §5.4).
const EdgeReason = "the answer rests on what the Guide cannot see"

// The fixed phrases a caller reads in a task's status (spec 16 §5.4): a
// rule's name, never the match, and never the engine's text (ADR 0006).
// The runner writes them in the record's reason; the endpoint returns them.
const (
	PhraseEmpty       = "refused: the question is empty"
	PhraseTooLong     = "refused: the question is longer than 4 KiB"
	PhraseSecretShape = "refused: the question carries a secret shape (%s); it is not kept"
	PhraseUnmaskable  = "refused: the question cannot be masked, so it is not kept"
	PhraseNotReady    = "the Guide is not ready to answer"
	PhraseFailed      = "the Guide's run failed"
	PhraseTimedOut    = "the Guide's run timed out"
	PhraseAsked       = "the Guide asked a question back, which a lead-climber call cannot answer"
)

// Name is a lead-climber call's record: the Guide, then a hash of the
// caller and the A2A message id, so that a send retried with the same
// message finds the same record (spec 16 §3.2). 6 + 48 + 1 + 8
// characters: a Guide's name is at most 48.
func Name(guide, caller, messageID string) string {
	sum := messageSum(caller, messageID)
	return "guide-" + guide + "-" + hex.EncodeToString(sum[:4])
}

// MessageLabel holds, on a lead-climber record, a longer digest of its
// caller and message id (Digest), set at create: two messages whose names
// collide on Name's 32 bits are told apart by it, so that a send never
// returns another message's task.
const MessageLabel = "takecare.agaetis.fr/message"

// Digest is the value of a record's MessageLabel: 128 bits of the sum
// Name keeps 32 of, in 32 hex characters (a label value holds 63).
func Digest(caller, messageID string) string {
	sum := messageSum(caller, messageID)
	return hex.EncodeToString(sum[:16])
}

func messageSum(caller, messageID string) [sha256.Size]byte {
	return sha256.Sum256([]byte(caller + "\x00" + messageID))
}

// sameMessage says whether a record found under a send's name is that
// send's own: the same Guide, caller and message digest.
func sameMessage(c *v1alpha1.TakeCareConversation, guide, caller, digest string) bool {
	return c.Spec.Guide == guide && c.Spec.Caller == caller && c.Labels[MessageLabel] == digest
}

// Masking reads the Ranger named main and builds the record's masking
// (spec 16 §9): at every level, the builtins always, the shipped shapes
// unless the Ranger turns them off, and the customer's own patterns. No
// Ranger: the builtins and the shipped shapes.
func Masking(ctx context.Context, c client.Reader) (*ranger.Text, error) {
	var r v1alpha1.TakeCareRanger
	switch err := c.Get(ctx, client.ObjectKey{Name: "main"}, &r); {
	case apierrors.IsNotFound(err):
		return ranger.NewText(nil, nil, nil, true), nil
	case err != nil:
		return nil, fmt.Errorf("get the Ranger: %w", err)
	}
	var mask, refuse, names []string
	for _, p := range r.Spec.Masking.Patterns {
		mask = append(mask, p.Regex)
	}
	for _, p := range r.Spec.Filtering.Patterns {
		refuse, names = append(refuse, p.Regex), append(names, p.Name)
	}
	shipped := r.Spec.Filtering.Shipped == nil || *r.Spec.Filtering.Shipped
	return ranger.NewText(mask, refuse, names, shipped), nil
}

// Task is the A2A task of a lead-climber record (spec 16 §5.4): its id and
// context are the record's name; a completed one holds one artifact, the
// masked answer and its data, and nothing else.
func Task(c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide) *a2a.Task {
	t := &a2a.Task{ID: a2a.TaskID(c.Name), ContextID: c.Name}
	var turn *v1alpha1.ConversationTurn
	if n := len(c.Status.Turns); n > 0 {
		turn = &c.Status.Turns[n-1]
	}
	when := c.CreationTimestamp.Time
	if c.Status.CompletedAt != nil {
		when = c.Status.CompletedAt.Time
	}
	status := func(state a2a.TaskState, phrase string) {
		t.Status = a2a.TaskStatus{State: state, Timestamp: new(when.UTC())}
		if phrase != "" {
			t.Status.Message = &a2a.Message{ID: c.Name + "-status", Role: a2a.MessageRoleAgent, TaskID: t.ID, ContextID: c.Name, Parts: a2a.ContentParts{a2a.NewTextPart(phrase)}}
		}
	}
	switch {
	case c.Status.Phase == "" || c.Status.Phase == v1alpha1.RunQueued:
		status(a2a.TaskStateSubmitted, "")
	case c.Status.Phase == v1alpha1.RunRunning:
		status(a2a.TaskStateWorking, "")
	case turn != nil && turn.Outcome == v1alpha1.TurnRefused && c.Status.Reason != "":
		// The endpoint refused the question: a fixed phrase, no text kept.
		status(a2a.TaskStateRejected, c.Status.Reason)
	case c.Status.Phase == v1alpha1.RunCompleted && turn != nil && (turn.Outcome == v1alpha1.TurnAnswered || turn.Outcome == v1alpha1.TurnRefused):
		// An answer, or the Guide's own refusal (a question outside its
		// ground, or one asking it to act): the artifact, its outcome said.
		status(a2a.TaskStateCompleted, "")
		t.Artifacts = []*a2a.Artifact{artifact(c, g, turn)}
	default:
		phrase := c.Status.Reason
		if phrase == "" {
			phrase = PhraseFailed
		}
		status(a2a.TaskStateFailed, phrase)
	}
	return t
}

func artifact(c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide, turn *v1alpha1.ConversationTurn) *a2a.Artifact {
	sources := make([]map[string]any, 0, len(turn.Sources))
	for _, s := range turn.Sources {
		sources = append(sources, map[string]any{"kind": s.Kind, "ref": s.Ref})
	}
	data := map[string]any{
		"sources": sources, "conversation": c.Name, "level": string(c.Spec.Level),
		"turn": max(int(c.Status.TurnCount), len(c.Status.Turns)), "outcome": string(turn.Outcome),
	}
	if turn.Runbook != nil {
		data["runbook"] = map[string]any{"name": turn.Runbook.Name, "step": turn.Runbook.Step, "of": turn.Runbook.Of}
	}
	if d := c.Status.Degraded; d != nil && d.Reason == EdgeReason && g != nil && len(g.Status.BlindSpots) > 0 {
		spots := make([]map[string]any, 0, len(g.Status.BlindSpots))
		for _, b := range g.Status.BlindSpots {
			spots = append(spots, map[string]any{"entity": string(b.Entity), "reason": string(b.Reason)})
		}
		data["blindSpots"] = spots
	}
	return &a2a.Artifact{ID: answerName, Name: answerName, Parts: a2a.ContentParts{a2a.NewTextPart(turn.Answer), a2a.NewDataPart(data)}}
}

// terminal says whether a record's turn has ended.
func terminal(c *v1alpha1.TakeCareConversation) bool {
	return c.Status.Phase == v1alpha1.RunCompleted || c.Status.Phase == v1alpha1.RunFailed
}
