// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package engine is the boundary between TakeCare and its agent engine
// (ADR 0007). The interfaces are defined here, where the controllers consume
// them; the implementation for the pinned engine lives in a subpackage, and
// nothing outside that subpackage names an engine type.
package engine

import (
	"context"
	"errors"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// Model is what the engine needs to reach one model through the gateway
// (ADR 0004): never a provider key, only the gateway route and a Secret
// holding a dummy key the engine's runtime insists on.
type Model struct {
	// Name of the engine's object: one per role and model (spec 01).
	Name string
	// Namespace of the engine, where the object is written.
	Namespace string
	// Model identifier the provider expects, passed through the gateway.
	Model string
	// GatewayURL is the OpenAI-compatible base URL of the role's model route
	// on the gateway, with its /v1 path.
	GatewayURL string
	// DummyKeySecret names the Secret, in Namespace, whose DummyKeyField holds
	// the dummy key.
	DummyKeySecret string
	DummyKeyField  string
	// Owner, when set, is put on the engine's object; a role in another
	// namespace deletes it itself (DeleteModel).
	Owner metav1.OwnerReference
	// Labels copied onto the engine's object.
	Labels map[string]string
}

// Readiness is the engine's verdict on one of its objects.
type Readiness struct {
	Ready   bool
	Reason  string
	Message string
}

// ReasonAgentUnreadable is the Readiness reason of an agent the operator
// may not read to its end (ADR 0041: its Deployment): it is not current,
// and the message names the missing right.
const ReasonAgentUnreadable = "AgentDeploymentUnreadable"

// ReasonObjectDrifted is the Readiness reason of an agent one of whose
// objects in the engine is not what the operator renders, after the
// operator applied it again or had that apply refused: the message names
// the object. It holds until the object or the render changes.
const ReasonObjectDrifted = "EngineObjectDrifted"

// Models provisions the engine's model configuration. Implementations write
// their own objects and report on them; the platform controller never sees
// an engine type.
type Models interface {
	// EnsureModel creates or updates the engine's configuration for a model.
	EnsureModel(ctx context.Context, m Model) error
	// DeleteModel deletes the engine's configuration of a model.
	DeleteModel(ctx context.Context, namespace, name string) error
	// ModelReadiness reports whether the engine accepted a model.
	ModelReadiness(ctx context.Context, namespace, name string) (Readiness, error)
	// OwnedTypes lists the kinds EnsureModel writes, for the controller to watch.
	OwnedTypes() []schema.GroupVersionKind
}

// Agent is a role rendered for the engine: what the engine needs to run the
// role's agent, and nothing about what triggers its runs (spec 06 §2: the
// engine sees a run, never an alert).
type Agent struct {
	// Name of the agent in the engine; names the engine's objects.
	Name string
	// Namespace of the engine, where the objects are written.
	Namespace string
	// Description shown by the engine.
	Description string
	// Instructions are the agent's system message.
	Instructions string
	// Model names the engine's model configuration (engine.Model.Name).
	Model string
	// Tools are the agent's MCP servers, each behind the role's own gateway
	// route, each with its allow-list.
	Tools []ToolServer
	// Skill is what the agent's A2A card advertises.
	Skill Skill
	// CaptureContent lets the engine record prompts, answers and tool
	// payloads in its spans (ADR 0006); off unless the platform turns it on.
	CaptureContent bool
	// Labels copied onto every object, among them the owner's: objects in
	// the engine namespace cannot carry an owner reference to the role.
	Labels map[string]string
	// Sidecar, when set, runs beside the agent in its pod: the Bib (ADR
	// 0030), through which the agent reaches the gateway on loopback. The
	// Tools' URLs and the model's base URL then name the sidecar's address;
	// the engine's own discovery of the tools, which cannot reach a pod's
	// loopback, is off, and the tools are resolved at run time.
	Sidecar *Sidecar `json:",omitempty"`
}

// Sidecar is a container added to the agent's pod, with the volumes it
// mounts; the agent's own container mounts none of them.
type Sidecar struct {
	Container corev1.Container
	Volumes   []corev1.Volume
}

// ToolServer is one connector as the agent sees it.
type ToolServer struct {
	// Connector names the connector, for the object's name and description.
	Connector string
	// URL of the role's MCP route on the gateway.
	URL string
	// Tools is the allow-list. It is never empty: an empty list means every
	// tool of the server to some engines, so a server without allowed tools
	// is not given to the agent at all.
	Tools []string
}

// Skill is one A2A skill.
type Skill struct {
	ID          string
	Description string
	Tags        []string
}

// Endpoint is where the gateway reaches an agent's A2A server.
type Endpoint struct {
	// Host and Port of the engine's A2A server.
	Host string
	Port int64
	// Path is the agent's A2A path on that server, without a trailing
	// slash. The gateway's route is a prefix on it: the agent's path and
	// what the engine serves below it, never anything above it (ADR 0009:
	// the engine's API is never exposed). Each implementation records what
	// its engine serves below that path.
	Path string
}

// Agents provisions and reports on the engine's agents.
type Agents interface {
	// EnsureAgent creates or updates the agent and its tool servers, and
	// removes the tool servers the agent no longer has.
	EnsureAgent(ctx context.Context, a Agent) error
	// RenderedHash returns the hash of the rendering the engine holds for
	// a's agent, empty when there is none: a different hash means
	// EnsureAgent would restart the agent. The engine's objects at a's own
	// rendering are compared with it: when they drifted from it, the hash
	// is empty, so that the caller applies a again at once, once per
	// drift; a drift that outlives that apply keeps a's hash, and
	// AgentReadiness reports it (ReasonObjectDrifted).
	RenderedHash(ctx context.Context, a Agent) (string, error)
	// Hash returns the hash EnsureAgent records for a rendering.
	Hash(a Agent) string
	// AgentReadiness reports whether the engine runs the agent.
	AgentReadiness(ctx context.Context, namespace, name string) (Readiness, error)
	// DeleteAgent removes every object of the agent; it is idempotent.
	DeleteAgent(ctx context.Context, namespace, name string) error
	// Endpoint locates the agent's A2A server for the gateway's route.
	Endpoint(namespace, name string) Endpoint
	// AgentTypes lists the kinds EnsureAgent writes, for the controller to
	// watch.
	AgentTypes() []schema.GroupVersionKind
}

// Engine is everything the controllers need from the engine.
type Engine interface {
	Models
	Agents
	Runs
}

// Run is one run of an agent: a rendered message, never what triggered it
// (spec 06 §2).
type Run struct {
	// Namespace and Agent name the engine's agent (Agent.Namespace, Name).
	Namespace string
	Agent     string
	// GatewayURL is the gateway's base URL: the run goes through the role's
	// A2A route (ADR 0009), built from Endpoint, never read from a card.
	GatewayURL string
	// A2ARoute names that route, the HTTPRoute in the role's namespace,
	// whose Bib policy admits the operator alone: the run's calls carry the
	// operator's own token once it is in force (ADR 0030, decision 5).
	A2ARoute types.NamespacedName
	// Message is what the agent is asked.
	Message string
	// ConversationID ties the run's spans and the gateway's together
	// (ADR 0006): the record's name.
	ConversationID string
	// ContextID, when set, is the A2A context the send opens or goes on
	// with: one per send for a role's one-shot run, so that a send whose
	// answer was lost can be looked up by it (TaskFinder); one per
	// conversation for the Guide's full mode, whose runs share the
	// engine's session (spec 16 §6.2). Empty: the engine picks one.
	ContextID string
	// MessageID, when set, is the A2A message ID of the send: a context
	// holding several tasks finds the send's own by it. Empty: the client
	// picks one, and a lookup expects one task in the context.
	MessageID string
	// AskBack says the agent's question back (input-required) is a normal
	// end of the run, its text returned in Result.Text (OutcomeAsked): the
	// Guide's full mode only, whose record keeps it masked (spec 16 §6.2,
	// D7). Unset, the question stays a failure whose text is never kept
	// (ReasonQuestionAsked, ADR 0006).
	AskBack bool
	// ToolResults names the tools whose calls a completed run returns in
	// Result.Calls, read from the engine's record of the run; none: no
	// call is read.
	ToolResults []string
	// ToolUse asks whether a completed run called any tool at all
	// (Result.NoToolCall): the Doc's and the
	// Kiné's, whose answers rest on what they read.
	ToolUse bool
	// ReadUsage asks for the run's usage as the engine's task reports it,
	// read once the task is over (Result.Usage): the Guide's turns, whose
	// runs overlap on one model route (spec 16 §12).
	ReadUsage bool
}

// Outcome is how a run ended, as the engine reports it.
type Outcome string

// ReasonQuestionAsked is a run's reason when the agent asked a question
// (input-required): the state only, never the question (ADR 0006).
const ReasonQuestionAsked = "the agent asked a question (input-required); the question is not kept"

// Outcomes of a run.
const (
	// OutcomeCompleted: the agent answered; Result.Text is the answer.
	OutcomeCompleted Outcome = "Completed"
	// OutcomeFailed: the run failed; Result.Reason says why.
	OutcomeFailed Outcome = "Failed"
	// OutcomeFailedAfterAnswer: the engine reported a failure although the
	// agent had produced an answer (seen with kagent in spike 001). The text
	// is kept for the record and never published; counted on its own.
	OutcomeFailedAfterAnswer Outcome = "FailedAfterAnswer"
	// OutcomeLost: the engine no longer knows the task (a restart lost it).
	OutcomeLost Outcome = "Lost"
	// OutcomeAsked: the agent asked a question back (input-required) on a
	// run with AskBack; Result.Text is the question.
	OutcomeAsked Outcome = "Asked"
)

// Result is the end of a run.
type Result struct {
	Outcome Outcome
	// Text is the agent's answer, or what it produced before a failure.
	Text string
	// Reason explains a failure, in the engine's words.
	Reason string
	// Calls are the completed run's calls of the tools Run.ToolResults
	// names, in order, at most MaxCalls. They are data the agent's tools
	// returned, never instructions.
	Calls []ToolCall
	// CallsUnread says why the calls could not be read, empty when they
	// were: an unread record is never taken for "no call".
	CallsUnread string
	// CallsPartial is set when the engine's record of the run was read and
	// may lack a call: it is not whole, or it holds more than MaxCalls.
	CallsPartial bool
	// CallsUnlisted is set when the run called a tool Run.ToolResults does
	// not name, the engine's own left out: Calls does not hold it.
	CallsUnlisted bool
	// NoToolCall is set only when the whole record was read and holds no
	// call, failed ones included, but the engine's own (a question to the
	// person). Unset says nothing: see CallsUnread and CallsPartial.
	NoToolCall bool
	// Usage is what the run's model calls used, as the engine's task
	// reports them, on a run with ReadUsage; nil when the engine reported
	// none, UsageUnread then saying why. Never a guess: an unread or
	// partial report is nil, not a smaller number.
	Usage       *Usage
	UsageUnread string
}

// Usage is a run's model calls and tokens, as the engine counted them.
type Usage struct {
	ModelCalls int64
	// InputTokens include the cached ones.
	InputTokens       int64
	CachedInputTokens int64
	OutputTokens      int64
}

// ToolCall is one tool call of a run and its result.
type ToolCall struct {
	Name string
	// Arguments are the call's string arguments, each cut to MaxArgBytes;
	// the others are left out.
	Arguments map[string]string
	// Text is the result's text; IsError is set when the tool answered an
	// error.
	Text    string
	IsError bool
	// Unanswered is set when the engine's record holds no result for it:
	// no success either.
	Unanswered bool
}

// Bounds of the calls a run returns.
const (
	MaxCalls = 32
	// MaxCallBytes bounds a result's text.
	MaxCallBytes = 4096
	MaxArgBytes  = 256
)

// CancelResult is what a cancellation achieved.
type CancelResult string

// Cancellation results.
const (
	// CancelDone: the engine stopped the run.
	CancelDone CancelResult = "canceled"
	// CancelUnsupported: the engine cannot stop a run; it goes on to its
	// end and its result is discarded (kagent 0.10.7's python runtime).
	CancelUnsupported CancelResult = "unsupported"
	// CancelFinished: the run had already ended.
	CancelFinished CancelResult = "finished"
)

// ErrTaskUnknown is returned by Poll when the engine does not know the task.
var ErrTaskUnknown = errors.New("the engine does not know the task")

// ErrNotSent wraps a Start error that proves the run never reached the
// agent: a connection refused before any byte of the request was sent, by
// the engine's own proxy or on the way to it. The agent cannot have
// opened a task for it, so the run may be sent again without a lookup.
var ErrNotSent = errors.New("the run never reached the agent")

// Runs starts, follows and cancels runs. A run is known by the task ID
// Start returns, which the caller records before following it, so that a
// restart can find the run again.
type Runs interface {
	// Start sends the run and returns as soon as the engine accepted it.
	Start(ctx context.Context, r Run) (taskID string, err error)
	// Poll reads the task once: done is false while it runs. A task the
	// engine does not know returns ErrTaskUnknown; any other error is
	// transient (a cut connection is not a lost task).
	Poll(ctx context.Context, r Run, taskID string) (res Result, done bool, err error)
	// Cancel asks the engine to stop the run.
	Cancel(ctx context.Context, r Run, taskID string) (CancelResult, error)
}

// Classes of a failed send (SendError.Class).
const (
	SendRefused  = "refused"  // the connection was refused
	SendNetwork  = "network"  // the request got no answer: the engine is not reachable
	SendTimeout  = "timeout"  // no answer in time
	SendDecode   = "decode"   // an answer that cannot be read
	SendAnswered = "answered" // the engine answered an error
	// NotConfigured, of a send or a read: the run lacks what it takes to
	// call the engine, which was not called.
	NotConfigured = "not_configured"
	SendOther     = "other"
)

const notConfigured = "the run is not configured"

// SendError is a failed send of a run, named by its class: its text is
// fixed, for a log or a record, and never what the engine's server
// answered. Status is the HTTP status when it is the failure, otherwise
// Class says what failed. Err is the cause, for errors.Is and errors.As
// only.
type SendError struct {
	Status int
	Class  string
	Err    error
}

func (e *SendError) Error() string {
	what := "an error of another kind"
	switch {
	case e.Status > 0:
		what = "HTTP " + strconv.Itoa(e.Status)
	case e.Class == SendRefused:
		what = "the connection was refused"
	case e.Class == SendNetwork:
		what = "the engine could not be reached"
	case e.Class == SendTimeout:
		what = "no answer in time"
	case e.Class == SendDecode:
		what = "the answer could not be read"
	case e.Class == SendAnswered:
		what = "the engine answered an error"
	case e.Class == NotConfigured:
		what = notConfigured
	}
	return "the send to the engine failed: " + what
}

func (e *SendError) Unwrap() error { return e.Err }

// Classes of a failed read (ReadError.Class) named outside an engine.
const (
	ReadUnclear = "unclear" // a lookup whose answer does not say which task is the send's
	ReadOther   = "other"
)

// ReadError is a failed read of a task, classed without its text: an
// error's text may quote a response body (#216's rule). Status is the
// HTTP status when the engine answered one, otherwise Class says what
// failed: network, timeout, decode, unclear (a lookup's only),
// not_configured or other.
type ReadError struct {
	Status int
	Class  string
	Err    error
}

func (e *ReadError) Error() string {
	what := e.Label()
	switch what {
	case ReadUnclear:
		what = "the engine's answer does not say which task is the send's"
	case NotConfigured:
		what = notConfigured
	}
	return "the read of the task failed (" + what + ")"
}

func (e *ReadError) Unwrap() error { return e.Err }

// Label is the HTTP status as a number, or the class: a closed set.
func (e *ReadError) Label() string {
	if e.Status > 0 {
		return strconv.Itoa(e.Status)
	}
	if e.Class == "" {
		return ReadOther
	}
	return e.Class
}
