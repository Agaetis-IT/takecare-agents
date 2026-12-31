// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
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
	PhraseRefused     = "refused: the question was not kept"
	PhraseEnded       = "this conversation has ended: start a new one"
)

// Name is a lead-climber call's record: the Guide, then a hash of the
// caller and the A2A message id, so that a send retried with the same
// message finds the same record (spec 16 §3.2). 6 + 48 + 1 + 8
// characters: a Guide's name is at most 48.
func Name(guide, caller, messageID string) string {
	sum := messageSum(caller, messageID)
	return "guide-" + guide + "-" + hex.EncodeToString(sum[:4])
}

// named says whether a name has the shape Name gives a Guide's records.
func named(name, guide string) bool {
	sum, ok := strings.CutPrefix(name, "guide-"+guide+"-")
	return ok && recordSum.MatchString(sum)
}

var recordSum = regexp.MustCompile(`^[0-9a-f]{8}$`)

// MessageLabel holds, on a lead-climber record, a longer digest of its
// caller and message id (Digest), set at create: two messages whose names
// collide on Name's 32 bits are told apart by it, so that a send never
// returns another message's task.
const MessageLabel = "takecare.agaetis.fr/message"

// Digest is the value of a record's MessageLabel and of a turn's
// messageDigest: 128 bits of the sum Name keeps 32 of, in 32 hex
// characters (a label value holds 63).
func Digest(caller, messageID string) string {
	sum := messageSum(caller, messageID)
	return hex.EncodeToString(sum[:16])
}

func messageSum(caller, messageID string) [sha256.Size]byte {
	return sha256.Sum256([]byte(caller + "\x00" + messageID))
}

// callerDigest is whose token a call carries, as a record keeps it
// (spec.callerDigest): the SHA-256 of its issuer, a zero byte and its
// subject. It goes in the record only: no log, event, span or status
// message holds it.
func callerDigest(c bib.Caller) string {
	sum := sha256.Sum256([]byte(c.Issuer.Issuer + "\x00" + c.Subject))
	return hex.EncodeToString(sum[:])
}

// owns says whether a record is this Guide's with this caller, in this
// mode: the approved list's entry name and the issuer and subject behind
// it, since a list may give the name to someone else (spec 16 §3.2). A
// record without the digest, written before the field, is nobody's.
func owns(c *v1alpha1.TakeCareConversation, guide string, caller bib.Caller, mode v1alpha1.ConversationMode) bool {
	return c.Spec.Guide == guide && c.Spec.Caller == caller.Name && c.Spec.CallerDigest == callerDigest(caller) && c.Spec.Mode == mode
}

// turnOf is the number, from 1, of the turn a message already has in a
// conversation, 0 for none: the message sent again gets that turn.
func turnOf(c *v1alpha1.TakeCareConversation, digest string) int {
	return 1 + slices.IndexFunc(c.Status.Turns, func(t v1alpha1.ConversationTurn) bool { return t.MessageDigest == digest })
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
// context are the record's name (a conversation's turns have theirs,
// TurnTask); a completed one holds one artifact, the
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
		t.Artifacts = []*a2a.Artifact{artifact(c, g, turn, max(int(c.Status.TurnCount), len(c.Status.Turns)), true)}
	default:
		phrase := c.Status.Reason
		if phrase == "" {
			phrase = PhraseFailed
		}
		status(a2a.TaskStateFailed, phrase)
	}
	return t
}

// artifact is a turn's one artifact: its masked answer and its data. The
// blind spots are the record's last turn's only (edge): its status says
// whether that answer rests on them.
func artifact(c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide, turn *v1alpha1.ConversationTurn, n int, edge bool) *a2a.Artifact {
	sources := make([]map[string]any, 0, len(turn.Sources))
	for _, s := range turn.Sources {
		sources = append(sources, map[string]any{"kind": s.Kind, "ref": s.Ref})
	}
	data := map[string]any{
		"sources": sources, "conversation": c.Name, "level": string(c.Spec.Level),
		"turn": n, "outcome": string(turn.Outcome),
	}
	if turn.Runbook != nil {
		data["runbook"] = map[string]any{"name": turn.Runbook.Name, "step": turn.Runbook.Step, "of": turn.Runbook.Of}
	}
	if d := c.Status.Degraded; edge && d != nil && d.Reason == EdgeReason && g != nil && len(g.Status.BlindSpots) > 0 {
		spots := make([]map[string]any, 0, len(g.Status.BlindSpots))
		for _, b := range g.Status.BlindSpots {
			spots = append(spots, map[string]any{"entity": string(b.Entity), "reason": string(b.Reason)})
		}
		data["blindSpots"] = spots
	}
	return &a2a.Artifact{ID: answerName, Name: answerName, Parts: a2a.ContentParts{a2a.NewTextPart(turn.Answer), a2a.NewDataPart(data)}}
}

// terminal says whether a record's last turn has ended: a conversation
// that ended has no turn running either.
func terminal(c *v1alpha1.TakeCareConversation) bool {
	switch c.Status.Phase {
	case v1alpha1.RunCompleted, v1alpha1.RunFailed, v1alpha1.ConversationEnded:
		return true
	}
	return false
}

// turnEnded says whether a record's turn has ended: turn 0 is a
// lead-climber call's one; a conversation's turn n has ended once a later
// one exists or the record's last turn has, or, its first turn never
// written, once the operator ended the record.
func turnEnded(c *v1alpha1.TakeCareConversation, n int) bool {
	if n == 0 || len(c.Status.Turns) == n || len(c.Status.Turns) == 0 {
		return terminal(c)
	}
	return len(c.Status.Turns) > n
}

// taskSep joins a conversation's name and a turn's number in the turn's
// task id: a record's name, a Guide's name included, holds no dot.
const taskSep = "."

// TaskID is the task id of a conversation's turn n (from 1): the record's
// name and the turn's number, so that the task survives an operator
// restart (spec 16 §5.3). It is also the A2A message id of the turn's run
// on the engine, by which a send whose answer was lost is found again in
// the conversation's context (§6.2).
func TaskID(conversation string, n int) string {
	return conversation + taskSep + strconv.Itoa(n)
}

// maxName is a record name's length: a Kubernetes label value's.
const maxName = 63

// ParseTaskID reads a task id: a lead-climber record's name (turn 0), or a
// conversation's name and a turn's number. ok is false for anything else.
func ParseTaskID(id string) (name string, turn int, ok bool) {
	name, n, full := strings.Cut(id, taskSep)
	if len(name) > maxName || !recordName.MatchString(name) {
		return "", 0, false
	}
	if !full {
		return name, 0, true
	}
	turn, err := strconv.Atoi(n)
	if err != nil || turn < 1 || turn > v1alpha1.MaxTurns || strconv.Itoa(turn) != n {
		return "", 0, false
	}
	return name, turn, true
}

var recordName = regexp.MustCompile(`^guide-[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// TurnTask is the A2A task of a conversation's turn n (spec 16 §6.2): its
// context is the record's name. A turn that ended with an answer, or with
// the Guide's own refusal, is completed with the lead climber's artifact;
// the Guide's question back is input-required, its text in the status
// message and the artifact; a question the endpoint refused is rejected
// with its fixed phrase; any other end is failed with a fixed phrase, a
// first turn the endpoint never wrote included.
func TurnTask(c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide, n int) *a2a.Task {
	t := &a2a.Task{ID: a2a.TaskID(TaskID(c.Name, n)), ContextID: c.Name}
	if n < 1 || n > max(len(c.Status.Turns), 1) {
		t.Status = a2a.TaskStatus{State: a2a.TaskStateUnspecified}
		return t
	}
	turn := &v1alpha1.ConversationTurn{Time: c.CreationTimestamp}
	if len(c.Status.Turns) > 0 {
		turn = &c.Status.Turns[n-1]
	}
	last := n >= len(c.Status.Turns)
	when := turn.Time.Time
	if last && c.Status.CompletedAt != nil {
		when = c.Status.CompletedAt.Time
	}
	status := func(state a2a.TaskState, phrase string) {
		t.Status = a2a.TaskStatus{State: state, Timestamp: new(when.UTC())}
		if phrase != "" {
			t.Status.Message = &a2a.Message{ID: string(t.ID) + "-status", Role: a2a.MessageRoleAgent, TaskID: t.ID, ContextID: c.Name, Parts: a2a.ContentParts{a2a.NewTextPart(phrase)}}
		}
	}
	// The record's reason is its last turn's.
	reason := func(fallback string) string {
		if last && c.Status.Reason != "" {
			return c.Status.Reason
		}
		return fallback
	}
	switch {
	case last && (c.Status.Phase == "" || c.Status.Phase == v1alpha1.RunQueued):
		status(a2a.TaskStateSubmitted, "")
	case last && c.Status.Phase == v1alpha1.RunRunning:
		status(a2a.TaskStateWorking, "")
	case turn.Outcome == v1alpha1.TurnRefused && turn.Question == "" && turn.Answer == "":
		// The endpoint refused the question: a fixed phrase, no text kept.
		status(a2a.TaskStateRejected, reason(PhraseRefused))
	case turn.Outcome == v1alpha1.TurnAnswered || turn.Outcome == v1alpha1.TurnRefused:
		status(a2a.TaskStateCompleted, "")
		t.Artifacts = []*a2a.Artifact{artifact(c, g, turn, n, last)}
	case turn.Outcome == v1alpha1.TurnAsked:
		// The Guide's question back ends the turn (spec 16 §6.2): the
		// person answers it in the conversation's next message.
		status(a2a.TaskStateInputRequired, turn.Answer)
		t.Artifacts = []*a2a.Artifact{artifact(c, g, turn, n, last)}
	default:
		status(a2a.TaskStateFailed, reason(PhraseFailed))
	}
	return t
}

// EndedTask answers a message sent into a conversation that has ended
// (spec 16 §6.3): a rejected task with the fixed phrase inviting a new
// conversation, its data part saying Ended and, when known, why as
// endCause: the Ended condition's reason (MaxTurns, StoredSize, Idle,
// GuideGone), like every other value the Rope gives. No turn is recorded
// for it.
func EndedTask(c *v1alpha1.TakeCareConversation, reason string) *a2a.Task {
	t := &a2a.Task{ID: a2a.TaskID(c.Name + taskSep + "ended"), ContextID: c.Name}
	t.Status = a2a.TaskStatus{State: a2a.TaskStateRejected, Message: &a2a.Message{
		ID: string(t.ID) + "-status", Role: a2a.MessageRoleAgent, TaskID: t.ID, ContextID: c.Name, Parts: a2a.ContentParts{a2a.NewTextPart(PhraseEnded)},
	}}
	data := map[string]any{
		"conversation": c.Name, "turn": len(c.Status.Turns), "outcome": string(v1alpha1.ConversationEnded), "level": string(c.Spec.Level),
	}
	if endMessage(reason) != "" {
		data["endCause"] = reason
	}
	t.Artifacts = []*a2a.Artifact{{ID: answerName, Name: answerName, Parts: a2a.ContentParts{a2a.NewDataPart(data)}}}
	return t
}

// Defaults of a conversation's bounds, as the CRD's (spec 16 §3.1).
const (
	DefaultMaxTurns  = 20
	DefaultIdleHours = 24
)

// MaxTurns is the Guide's turns per conversation, its default when unset.
func MaxTurns(g *v1alpha1.TakeCareGuide) int {
	n := int(g.Spec.Rope.Conversation.MaxTurns)
	if n <= 0 {
		n = DefaultMaxTurns
	}
	return min(n, v1alpha1.MaxTurns)
}

// IdleEnd is when a conversation with no turn running ends for want of a
// turn: its last turn's end plus the Guide's idleHours.
func IdleEnd(c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide) time.Time {
	h := int(g.Spec.Rope.Conversation.IdleHours)
	if h <= 0 {
		h = DefaultIdleHours
	}
	last := c.CreationTimestamp.Time
	switch {
	case c.Status.LastTurnTime != nil:
		last = c.Status.LastTurnTime.Time
	case c.Status.CompletedAt != nil:
		last = c.Status.CompletedAt.Time
	case len(c.Status.Turns) > 0:
		last = c.Status.Turns[len(c.Status.Turns)-1].Time.Time
	}
	return last.Add(time.Duration(h) * time.Hour)
}

// MaxStoredBytes bounds a conversation's stored turns (spec 16 §6.3):
// at 1 MiB a conversation ends, so that its record, with one more turn
// of the largest size the CRD allows, stays under the cluster store's
// default 1.5 MiB limit on an object; past it, the write of a turn's end
// would fail and the conversation would be stuck until its idle end.
const MaxStoredBytes = 1 << 20

// StoredBytes is the size of a conversation's turns, encoded as the API
// server stores them.
func StoredBytes(c *v1alpha1.TakeCareConversation) int {
	b, err := json.Marshal(c.Status.Turns)
	if err != nil {
		return MaxStoredBytes // cannot happen with these types; ends it
	}
	return len(b)
}

// Why a full-mode conversation has ended (spec 16 §6.3), as EndCause
// says it; EndGuideGone is the operator's, once the Guide is deleted.
const (
	EndPhase      = "ended"
	EndMaxTurns   = "max-turns"
	EndStoredSize = "stored-size"
	EndIdle       = "idle"
	EndGuideGone  = "guide-gone"
)

// EndReason is the Ended condition's reason of a cause EndCause or the
// operator gives (MaxTurns, StoredSize, Idle, GuideGone), and "" for a
// cause the record does not keep (EndPhase, "").
func EndReason(cause string) string {
	switch cause {
	case EndMaxTurns:
		return v1alpha1.ReasonEndMaxTurns
	case EndStoredSize:
		return v1alpha1.ReasonEndStoredSize
	case EndIdle:
		return v1alpha1.ReasonEndIdle
	case EndGuideGone:
		return v1alpha1.ReasonEndGuideGone
	}
	return ""
}

// endMessage is the Ended condition's message of a reason, with no
// content, and "" for a reason that is not one of the four.
func endMessage(reason string) string {
	switch reason {
	case v1alpha1.ReasonEndMaxTurns:
		return "the conversation reached its Guide's maxTurns"
	case v1alpha1.ReasonEndStoredSize:
		return "the conversation's stored turns reached their bound"
	case v1alpha1.ReasonEndIdle:
		return "the conversation had no turn for its Guide's idleHours"
	case v1alpha1.ReasonEndGuideGone:
		return "the conversation's Guide was deleted"
	}
	return ""
}

// EndCondition is the Ended condition that keeps a cause on the record,
// and false for a cause it does not keep.
func EndCondition(cause string, generation int64) (metav1.Condition, bool) {
	reason := EndReason(cause)
	if reason == "" {
		return metav1.Condition{}, false
	}
	return metav1.Condition{Type: v1alpha1.ConditionEnded, Status: metav1.ConditionTrue, Reason: reason,
		Message: endMessage(reason), ObservedGeneration: generation}, true
}

// RecordedEndReason is the reason an ended conversation's record keeps
// for its end, its Ended condition's, or "" when it keeps none (ended
// before the record kept it) or one that is not of the four.
func RecordedEndReason(c *v1alpha1.TakeCareConversation) string {
	cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionEnded)
	if cond == nil || cond.Status != metav1.ConditionTrue || endMessage(cond.Reason) == "" {
		return ""
	}
	return cond.Reason
}

// endedReason is why a conversation the endpoint finds ended has ended,
// as the Ended condition's reason: the one its record keeps once the
// operator wrote Ended, else the one of the cause the rule finds.
func endedReason(c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide, now time.Time) string {
	if cause := EndCause(c, g, now); cause != EndPhase {
		return EndReason(cause)
	}
	return RecordedEndReason(c)
}

// EndCause says why a full-mode conversation has ended, or "" while it is
// open: its phase says so, or, with no turn running, it holds the Guide's
// maxTurns turns, its stored turns reached MaxStoredBytes, or it had no
// turn for idleHours. A turn running never ends it.
func EndCause(c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide, now time.Time) string {
	switch c.Status.Phase {
	case v1alpha1.ConversationEnded:
		return EndPhase
	case v1alpha1.RunCompleted, v1alpha1.RunFailed:
		switch {
		case len(c.Status.Turns) >= MaxTurns(g):
			return EndMaxTurns
		case StoredBytes(c) >= MaxStoredBytes:
			return EndStoredSize
		case !now.Before(IdleEnd(c, g)):
			return EndIdle
		}
	}
	return ""
}

// Ended says whether a full-mode conversation has ended: EndCause names
// a cause.
func Ended(c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide, now time.Time) bool {
	return EndCause(c, g, now) != ""
}
