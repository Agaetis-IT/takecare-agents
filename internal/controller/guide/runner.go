// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	guideagent "github.com/agaetis-it/takecare-agents/internal/guide"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/rope"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// Bounds of the queuer: how long a record the endpoint created may stay
// without its question before it is ended, and the grace past a turn's
// timeout before a Running one no runner holds is.
const (
	unwrittenGrace = 30 * time.Second
	queuedResync   = time.Minute
	backstopGrace  = 40 * time.Second
	defaultTimeout = 120 * time.Second
)

// Reasons of a turn the operator ended itself, without a run's end: fixed
// phrases, kept in the record's reason, which the caller reads as the
// failed task's phrase too (rope.Task). An abandoned run is thus told apart
// from an engine's failure (rope.PhraseFailed).
const (
	reasonUnwritten = "the endpoint did not record the question"
	reasonAbandoned = "the operator stopped during the run and did not record its end"
)

// Why a record's usage is not attributed (UsageAttributed=False): no turn
// reached the engine yet, or an earlier turn's usage is unknown, so the
// conversation's sum is.
const (
	usageNotRun   = "no turn of the conversation ran on the engine"
	usageMeasured = "usage from the engine's task, summed over the conversation's turns"
)

// QueueCapacity bounds the turns queued on the leader, every Guide's:
// each Guide's own bound is its concurrency and queue, which the endpoint
// holds (spec 16 §5.5), at most 8 + 50.
const QueueCapacity = 512

// Turns are what the queuer and the runner share: the run queue, and the
// turns a runner holds.
type Turns struct {
	Queue *runs.Queue

	mu      sync.Mutex
	held    map[types.NamespacedName]string // conversation → its Guide
	resumed bool
}

func (t *Turns) holds(key types.NamespacedName) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.held[key]
	return ok || !t.resumed
}

// Queuer puts the turns the endpoint recorded in the run queue, and ends
// the ones nobody will end: a record without its question, a Running one
// past its timeout that no runner holds. It ends a full-mode conversation
// at its Guide's maxTurns or after idleHours without a turn (spec 16
// §6.3). It runs on the leader, as every controller.
type Queuer struct {
	client.Client
	Reader  client.Reader
	Turns   *Turns
	Metrics *rope.Metrics
	Now     func() time.Time
}

func (q *Queuer) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

// Reconcile implements reconcile.Reconciler.
func (q *Queuer) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var c v1alpha1.TakeCareConversation
	if err := q.Get(ctx, req.NamespacedName, &c); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	defer q.depth(ctx, &c)
	switch c.Status.Phase {
	case "":
		left := c.CreationTimestamp.Add(unwrittenGrace).Sub(q.now())
		if left > 0 {
			return ctrl.Result{RequeueAfter: left}, nil
		}
		_, err := patchConversation(ctx, q.Client, q.Reader, &c, fail("", reasonUnwritten, metav1.NewTime(q.now()), c.Generation))
		return ctrl.Result{}, err
	case v1alpha1.RunQueued:
		q.Turns.Queue.Add(req.NamespacedName, c.CreationTimestamp.Time)
		return ctrl.Result{RequeueAfter: queuedResync}, nil
	case v1alpha1.RunRunning:
		return q.backstop(ctx, &c)
	case v1alpha1.RunCompleted, v1alpha1.RunFailed:
		if c.Spec.Mode == v1alpha1.ModeFull {
			return q.endConversation(ctx, &c)
		}
	}
	return ctrl.Result{}, nil
}

// endConversation writes Ended on a conversation whose last turn has
// ended once it reaches its Guide's maxTurns or idleHours, or its stored
// turns reach rope.MaxStoredBytes (1 MiB), and reads it again at its idle
// end otherwise. Its Guide gone, the conversation ends:
// no turn can follow. The same write keeps the cause on the record, as
// the Ended condition's reason. The end is final, and the cache may be
// behind the Guide: the API server's copy decides it.
func (q *Queuer) endConversation(ctx context.Context, c *v1alpha1.TakeCareConversation) (ctrl.Result, error) {
	var g v1alpha1.TakeCareGuide
	key := client.ObjectKey{Namespace: c.Namespace, Name: c.Spec.Guide}
	err := q.Get(ctx, key, &g)
	if apierrors.IsNotFound(err) || (err == nil && rope.Ended(c, &g, q.now())) {
		g = v1alpha1.TakeCareGuide{}
		err = q.Reader.Get(ctx, key, &g)
	}
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return ctrl.Result{}, err
	case !rope.Ended(c, &g, q.now()):
		return ctrl.Result{RequeueAfter: max(rope.IdleEnd(c, &g).Sub(q.now()), time.Second)}, nil
	}
	gone := err != nil
	cause := rope.EndGuideGone
	ended, err := patchConversation(ctx, q.Client, q.Reader, c, func(st *v1alpha1.TakeCareConversationStatus) bool {
		if st.Phase != v1alpha1.RunCompleted && st.Phase != v1alpha1.RunFailed {
			return false // a turn was added meanwhile, or it ended already
		}
		if !gone {
			cause = rope.EndCause(&v1alpha1.TakeCareConversation{ObjectMeta: c.ObjectMeta, Status: *st}, &g, q.now())
			if cause == "" {
				return false
			}
		}
		st.Phase = v1alpha1.ConversationEnded
		if cond, ok := rope.EndCondition(cause, c.Generation); ok {
			meta.SetStatusCondition(&st.Conditions, cond)
		}
		return true
	})
	if err == nil && ended {
		// The record's reason stays its last turn's, which its task reads:
		// why the conversation ended is its Ended condition, and is said
		// here, with no content.
		ctrl.LoggerFrom(ctx).Info("conversation ended", "conversation", c.Name, "guide", c.Spec.Guide, "cause", cause, "turns", len(c.Status.Turns))
	}
	return ctrl.Result{}, err
}

// backstop ends a Running turn past its timeout that no runner holds: a
// leader that stopped without writing its end.
func (q *Queuer) backstop(ctx context.Context, c *v1alpha1.TakeCareConversation) (ctrl.Result, error) {
	timeout := defaultTimeout
	var g v1alpha1.TakeCareGuide
	if err := q.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: c.Spec.Guide}, &g); err == nil && g.Spec.Rope.TimeoutSeconds > 0 {
		timeout = time.Duration(g.Spec.Rope.TimeoutSeconds) * time.Second
	}
	start := c.CreationTimestamp.Time
	if c.Status.StartedAt != nil {
		start = c.Status.StartedAt.Time
	}
	bound := start.Add(timeout + backstopGrace)
	if q.now().Before(bound) || q.Turns.holds(client.ObjectKeyFromObject(c)) {
		return ctrl.Result{RequeueAfter: max(bound.Sub(q.now()), 0) + backstopGrace}, nil
	}
	ended, err := patchConversation(ctx, q.Client, q.Reader, c, fail(v1alpha1.RunRunning, reasonAbandoned, metav1.NewTime(q.now()), c.Generation))
	if err == nil && ended {
		q.Metrics.Turn(c.Spec.Guide, rope.ModeLabel(c), rope.ChannelLabel(c), string(v1alpha1.TurnFailed))
	}
	return ctrl.Result{}, err
}

// depth sets the Guide's queue depth from its Queued records.
func (q *Queuer) depth(ctx context.Context, c *v1alpha1.TakeCareConversation) {
	var list v1alpha1.TakeCareConversationList
	if err := q.List(ctx, &list, client.InNamespace(c.Namespace), client.MatchingLabels{rope.GuideLabel: c.Spec.Guide}); err != nil {
		return
	}
	n := 0
	for i := range list.Items {
		if list.Items[i].Status.Phase == v1alpha1.RunQueued {
			n++
		}
	}
	q.Metrics.Depth(c.Spec.Guide, n)
}

// SetupWithManager registers the queuer.
func (q *Queuer) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).Named("takecareconversation").For(&v1alpha1.TakeCareConversation{}).Complete(q)
}

// Runner runs the queued turns, at most a Guide's concurrency at a time,
// oldest first: one turn is one engine run (spec 16 §5.1, §10).
type Runner struct {
	Client client.Client
	// Reader reads a turn and its Guide outside the cache, and lists the
	// turns to resume.
	Reader client.Reader
	// Namespace holds the conversations: the operator may list them there
	// only.
	Namespace       string
	Turns           *Turns
	Runs            engine.Runs
	EngineKind      string
	EngineNamespace string
	Interval        time.Duration
	Clock           runs.Clock
	Now             func() time.Time
	RunMetrics      *runs.Metrics
	Metrics         *rope.Metrics
	// UsageMetrics count each turn's usage once, where its end is written.
	UsageMetrics *usage.Metrics
	Tracer       trace.Tracer
	// GateRetry is how long the runner waits when every queued turn is
	// held back by its Guide's concurrency.
	GateRetry time.Duration
	// Agents gates a turn's send on the agent's current rendering: the
	// engine rolls the agent on a new rendering, and its old pod still
	// reports Ready on its way out. Nil checks nothing. AgentWait bounds
	// the wait (runs.DefaultAgentWait when zero), never past the turn's
	// engine deadline; a turn never sent fails PhraseNotReady.
	Agents    runs.AgentGate
	AgentWait time.Duration
	// SendRetryWait is the wait, after a send that got no answer, before
	// its task is looked up and, when the engine holds none, the turn is
	// sent once more (runs.DefaultSendRetryWait when zero).
	SendRetryWait time.Duration

	freed chan struct{}
	wg    sync.WaitGroup
}

// NeedLeaderElection implements manager.LeaderElectionRunnable.
func (*Runner) NeedLeaderElection() bool { return true }

func (w *Runner) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Runner) tracer() trace.Tracer {
	if w.Tracer != nil {
		return w.Tracer
	}
	return noop.NewTracerProvider().Tracer("")
}

// Start puts back what a stopped leader left Running, then runs turns
// until ctx ends.
func (w *Runner) Start(ctx context.Context) error {
	w.freed = make(chan struct{}, 1)
	if w.GateRetry <= 0 {
		w.GateRetry = 5 * time.Second
	}
	w.Turns.mu.Lock()
	w.Turns.held = map[types.NamespacedName]string{}
	w.Turns.mu.Unlock()
	defer w.wg.Wait()
	if err := w.resume(ctx); err != nil {
		log.FromContext(ctx).Error(err, "resume the turns left running") // the backstop ends them
	}
	w.Turns.mu.Lock()
	w.Turns.resumed = true
	w.Turns.mu.Unlock()
	busy := map[string]bool{}
	guideOf := map[types.NamespacedName]string{}
	held := func(k types.NamespacedName) bool { return busy[guideOf[k]] }
	for {
		key, ok, err := w.Turns.Queue.NextExcept(ctx, held)
		if err != nil {
			return nil //nolint:nilerr // ctx ended: the manager stops
		}
		if ok {
			if guide, created, wait := w.admit(ctx, key); wait {
				guideOf[key], busy[guide] = guide, true
				// Its place kept, oldest first, and quietly: Added would
				// wake this loop at once to admit it again, without end.
				w.Turns.Queue.PutBack(key, created)
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-w.freed:
		case <-w.Turns.Queue.Added():
		case <-time.After(w.GateRetry):
		}
		clear(busy)
	}
}

// resume puts the turns left Running back in the queue, their task kept:
// the run follows it again, to the same deadline. The API server lists
// them: the cache may still show Queued one a stopped leader ran. The
// cache's list is better than none when that one fails. A record that is
// gone, or cannot be written, does not hold the others back.
func (w *Runner) resume(ctx context.Context) error {
	var list v1alpha1.TakeCareConversationList
	if err := w.Reader.List(ctx, &list, client.InNamespace(w.Namespace)); err != nil {
		log.FromContext(ctx).Error(err, "list the turns to resume, the cache's instead")
		list = v1alpha1.TakeCareConversationList{}
		if err := w.Client.List(ctx, &list, client.InNamespace(w.Namespace)); err != nil {
			return fmt.Errorf("list the conversations: %w", err)
		}
	}
	for i := range list.Items {
		c := &list.Items[i]
		if c.Status.Phase != v1alpha1.RunRunning {
			continue
		}
		back, err := patchConversation(ctx, w.Client, w.Reader, c, func(st *v1alpha1.TakeCareConversationStatus) bool {
			if st.Phase != v1alpha1.RunRunning {
				return false
			}
			st.Phase = v1alpha1.RunQueued
			return true
		})
		switch {
		case back:
			w.Turns.Queue.Add(client.ObjectKeyFromObject(c), c.CreationTimestamp.Time)
		case client.IgnoreNotFound(err) != nil: // the backstop ends it
			log.FromContext(ctx).Error(err, "put a turn back in the queue", "conversation", c.Name)
		}
	}
	return nil
}

// admit starts a queued turn unless its Guide runs its concurrency
// already, or the conversation is held; it returns what the turn waits for
// (that Guide, or the conversation), its creation and true when it must
// wait.
func (w *Runner) admit(ctx context.Context, key types.NamespacedName) (string, time.Time, bool) {
	var c v1alpha1.TakeCareConversation
	switch err := w.Reader.Get(ctx, key, &c); {
	case apierrors.IsNotFound(err):
		return "", time.Time{}, false
	case err != nil:
		log.FromContext(ctx).Error(err, "read a queued turn", "conversation", key.Name)
		return "", time.Time{}, true
	case c.Status.Phase != v1alpha1.RunQueued:
		return "", time.Time{}, false
	}
	created := c.CreationTimestamp.Time
	var g v1alpha1.TakeCareGuide
	switch err := w.Reader.Get(ctx, types.NamespacedName{Namespace: c.Namespace, Name: c.Spec.Guide}, &g); {
	case apierrors.IsNotFound(err):
		w.end(ctx, &c, failed(rope.PhraseNotReady))
		return "", created, false
	case err != nil:
		log.FromContext(ctx).Error(err, "read a turn's Guide", "conversation", key.Name)
		return c.Spec.Guide, created, true
	}
	limit := max(int(g.Spec.Rope.Concurrency), 1)
	w.Turns.mu.Lock()
	if _, ok := w.Turns.held[key]; ok {
		// Being taken, or its last turn just ended: it alone waits for the
		// next look, under a name no Guide has.
		w.Turns.mu.Unlock()
		return key.String(), created, true
	}
	n := 0
	for _, held := range w.Turns.held {
		if held == g.Name {
			n++
		}
	}
	if n >= limit {
		w.Turns.mu.Unlock()
		return g.Name, created, true
	}
	w.Turns.held[key] = g.Name
	w.Turns.mu.Unlock()
	w.wg.Go(func() {
		defer w.release(key)
		w.run(ctx, &c, &g)
	})
	return g.Name, created, false
}

func (w *Runner) release(key types.NamespacedName) {
	w.Turns.mu.Lock()
	delete(w.Turns.held, key)
	w.Turns.mu.Unlock()
	select {
	case w.freed <- struct{}{}:
	default:
	}
}

// ending is a turn's end, before it is written.
type ending struct {
	outcome v1alpha1.TurnOutcome
	phrase  string
	answer  string
	sources []v1alpha1.ConversationSource
	runbook *v1alpha1.RunbookStep
	edge    bool
	dropped int
	// ran says the turn reached the engine: its usage is then the run's,
	// or unknown (why in unknown), never nothing.
	ran     bool
	usage   *engine.Usage
	unknown string
	pricing *v1alpha1.Pricing
}

func failed(phrase string) ending { return ending{outcome: v1alpha1.TurnFailed, phrase: phrase} }

// run runs one turn and writes its end; a stopped operator leaves it
// Running, with its task, for the next leader.
func (w *Runner) run(ctx context.Context, c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide) {
	if parent, ok := recordedParent(c.Status.TraceID); ok && c.Status.Attempts > 0 {
		// A turn a stopped leader started: its span joins the turn's
		// recorded trace, one trace per turn (spec 16 §12).
		ctx = trace.ContextWithRemoteSpanContext(ctx, parent)
	}
	ctx, span := rope.StartTurn(ctx, w.tracer(), c)
	defer span.End()
	traceID := span.SpanContext().TraceID().String()
	logger := log.FromContext(ctx).WithValues("conversation", c.Name, "traceID", traceID)
	started := metav1.NewTime(w.now())
	marked, err := patchConversation(ctx, w.Client, w.Reader, c, func(st *v1alpha1.TakeCareConversationStatus) bool {
		if st.Phase != v1alpha1.RunQueued {
			return false
		}
		st.Phase, st.TraceID, st.Attempts = v1alpha1.RunRunning, traceID, st.Attempts+1
		if st.StartedAt == nil {
			st.StartedAt = &started
		}
		if n := len(st.Turns); n > 0 {
			st.Turns[n-1].TraceID = traceID
		}
		return true
	})
	if err != nil || !marked {
		if err != nil {
			logger.Error(err, "mark the turn running")
		}
		return
	}
	var taken v1alpha1.TakeCareConversation
	if err := w.Reader.Get(ctx, client.ObjectKeyFromObject(c), &taken); err != nil {
		logger.Error(err, "read the turn")
		return
	}
	c.Status.Attempts++ // the attempt marked above
	if !sameTurn(c, &taken) {
		logger.Info("the turn is not run: its conversation moved on")
		return
	}
	c = &taken
	e := w.turn(ctx, c, g)
	if ctx.Err() != nil {
		return // the operator is stopping: the next leader follows the task
	}
	span.SetAttributes(attribute.String(semconv.GuideOutcome, string(e.outcome)), attribute.Int(semconv.GuideSources, len(e.sources)), attribute.Int(semconv.GuideDropped, e.dropped))
	if e.outcome == v1alpha1.TurnFailed {
		span.SetStatus(codes.Error, e.phrase)
	}
	if w.end(ctx, c, e) {
		logger.Info("the turn ended", "outcome", e.outcome)
	}
}

// recordedParent is the remote parent of a resumed turn's span: the
// recorded trace ID, and a span ID derived from it that stands for the
// lost root, as the Doc's resumed runs do.
func recordedParent(traceID string) (trace.SpanContext, bool) {
	tid, err := trace.TraceIDFromHex(traceID)
	if err != nil {
		return trace.SpanContext{}, false
	}
	sum := sha256.Sum256([]byte("root/" + traceID))
	var sid trace.SpanID
	copy(sid[:], sum[:8])
	return trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled, Remote: true}), true
}

// turn asks the Guide's agent and reads its answer: masked, cut, its
// sources checked against the run's tool calls (spec 16 §5.4, §9).
func (w *Runner) turn(ctx context.Context, c *v1alpha1.TakeCareConversation, g *v1alpha1.TakeCareGuide) (e ending) {
	logger := log.FromContext(ctx).WithValues("conversation", c.Name)
	if g.Spec.Suspend || !g.DeletionTimestamp.IsZero() || !meta.IsStatusConditionTrue(g.Status.Conditions, v1alpha1.ConditionEngineReady) || len(c.Status.Turns) == 0 {
		return failed(rope.PhraseNotReady)
	}
	p, err := platformOf(ctx, w.Client)
	if err != nil || p == nil || p.Status.GatewayURL == "" {
		return failed(rope.PhraseNotReady)
	}
	tools, err := w.readTools(ctx, g)
	if err != nil {
		logger.Error(err, "list the Guide's tools")
		return failed(rope.PhraseFailed)
	}
	n := len(c.Status.Turns)
	question := c.Status.Turns[n-1].Question
	run := engine.Run{
		Namespace: w.EngineNamespace, Agent: guideagent.AgentName(g), GatewayURL: p.Status.GatewayURL, A2ARoute: roleagent.A2ARoute(roleOf(g)),
		Message: guideagent.Message(question), ConversationID: c.Name, ToolResults: tools, ReadUsage: true,
	}
	if c.Spec.Mode == v1alpha1.ModeFull {
		// One engine context per conversation, the record's UID, which no
		// other record ever has: kagent keeps its session, the turns before
		// (spec 16 §6.2). The turn's message id is its task id, by which a
		// lost send is found again.
		run.Message, run.ContextID, run.MessageID, run.AskBack = guideagent.MessageFull(question), string(c.UID), rope.TaskID(c.Name, n), true
	}
	timeout := time.Duration(g.Spec.Rope.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	out, err := w.execute(ctx, c, run, timeout)
	if errors.Is(err, runs.ErrAgentNotCurrent) {
		// Never sent: the agent did not run, and used nothing.
		logger.Info("the turn was not sent", "reason", err.Error())
		return failed(rope.PhraseNotReady)
	}
	defer func() {
		// Whatever the turn's end, its run's usage goes with it.
		e.ran, e.pricing = true, pricingOf(p, g)
		e.usage, e.unknown = runUsage(out, err)
	}()
	switch {
	case ctx.Err() != nil:
		return ending{}
	case err != nil:
		logger.Error(err, "the run failed")
		return failed(rope.PhraseFailed)
	case out.TimedOut:
		return failed(rope.PhraseTimedOut)
	case out.Reason == engine.ReasonQuestionAsked:
		return failed(rope.PhraseAsked)
	case out.Outcome != engine.OutcomeCompleted && out.Outcome != engine.OutcomeAsked:
		return failed(rope.PhraseFailed)
	}
	masking, err := rope.Masking(ctx, w.Client)
	if err != nil {
		logger.Error(err, "read the Ranger's masking")
		return failed(rope.PhraseFailed)
	}
	if out.Outcome == engine.OutcomeAsked {
		// The Guide's question back ends a full-mode turn: kept masked,
		// like an answer (spec 16 §6.2, D7). It cites nothing.
		asked, err := masking.Mask(out.Text)
		if err != nil {
			return failed(rope.PhraseFailed)
		}
		return ending{outcome: v1alpha1.TurnAsked, answer: guideagent.Cut(asked)}
	}
	a := guideagent.Parse(out.Text)
	answer, err := masking.Mask(a.Text)
	if err != nil {
		return failed(rope.PhraseFailed) // no text is kept that could not be masked
	}
	var earlier []v1alpha1.ConversationSource
	for _, t := range c.Status.Turns[:n-1] {
		earlier = append(earlier, t.Sources...)
	}
	sources, dropped := guideagent.CheckIn(a.Sources, out.Calls, out.CallsUnread, earlier)
	sources, runbook, masked, err := guideagent.MaskCited(sources, a.Runbook, masking.Mask)
	if err != nil {
		return failed(rope.PhraseFailed) // nothing is cited that could not be masked
	}
	outcome, line := v1alpha1.TurnAnswered, guideagent.ReadsLine(out.Result)
	if a.Refused {
		outcome, line = v1alpha1.TurnRefused, "" // the Guide's own refusal: a completed turn
	}
	return ending{outcome: outcome, answer: guideagent.CutWith(answer, line), sources: sources, runbook: runbook, edge: a.Edge, dropped: dropped + masked}
}

// runUsage is a run's usage as the engine's task reported it, or why it
// is unknown.
func runUsage(out runs.Outcome, err error) (*engine.Usage, string) {
	switch {
	case err != nil:
		return nil, "the run's end was not read"
	case out.TimedOut:
		return nil, "the turn timed out: the engine may go on with its task"
	case out.Usage != nil:
		return out.Usage, ""
	case out.UsageUnread != "":
		return nil, out.UsageUnread
	}
	return nil, "the engine reported no usage"
}

// pricingOf is the pricing of the Guide's model, nil when it has none.
func pricingOf(p *v1alpha1.TakeCarePlatform, g *v1alpha1.TakeCareGuide) *v1alpha1.Pricing {
	name, _, _ := roleagent.Model(p, g.Spec.Model)
	for _, m := range p.Spec.Models {
		if m.Name == name && name != "" {
			return m.Pricing
		}
	}
	return nil
}

// attributeUsage adds a turn's usage to its record's (spec 16 §12): the
// conversation's sum of its turns, approximate when one of them is, with
// UsageAttributed. A turn whose usage is unknown makes the sum unknown,
// for this turn and the ones after it: never a smaller number. A turn
// that never reached the engine used nothing. It returns the turn's own
// priced usage, which the counters add once.
func attributeUsage(st *v1alpha1.TakeCareConversationStatus, e ending, generation int64) *v1alpha1.Usage {
	cond := meta.FindStatusCondition(st.Conditions, v1alpha1.ConditionUsageAttributed)
	set := func(status metav1.ConditionStatus, reason, message string) {
		meta.SetStatusCondition(&st.Conditions, metav1.Condition{Type: v1alpha1.ConditionUsageAttributed, Status: status, Reason: reason, Message: message, ObservedGeneration: generation})
	}
	if !e.ran {
		if cond == nil {
			set(metav1.ConditionFalse, v1alpha1.ReasonNotMeasured, usageNotRun)
		}
		return nil
	}
	var turn *v1alpha1.Usage
	unknown := e.unknown
	if e.usage != nil {
		u := e.usage
		rec, err := usage.Record(usage.Counters{ModelCalls: float64(u.ModelCalls), Input: float64(u.InputTokens), CacheRead: float64(u.CachedInputTokens), Output: float64(u.OutputTokens)}, e.pricing, false)
		if err != nil {
			unknown = "not priced: " + err.Error()
		} else {
			turn = &rec
		}
	}
	n := len(st.Turns)
	switch sumKnown := cond == nil || cond.Status == metav1.ConditionTrue || cond.Message == usageNotRun; {
	case turn == nil:
		st.Usage = nil
		set(metav1.ConditionFalse, v1alpha1.ReasonNotMeasured, fmt.Sprintf("turn %d: %s", n, unknown))
	case !sumKnown:
		st.Usage = nil // an earlier turn's usage is unknown: so is the sum
	default:
		sum, approximate := usage.Of(*turn), turn.Approximate
		if st.Usage != nil {
			sum, approximate = sum.Plus(usage.Of(*st.Usage)), approximate || st.Usage.Approximate
		}
		rec, err := usage.Record(sum, e.pricing, approximate)
		if err != nil { // priced once already: not reached
			st.Usage = nil
			set(metav1.ConditionFalse, v1alpha1.ReasonNotMeasured, fmt.Sprintf("turn %d: not priced: %s", n, err))
			return turn
		}
		st.Usage = &rec
		set(metav1.ConditionTrue, v1alpha1.ReasonMeasured, usageMeasured)
	}
	return turn
}

// execute starts the turn's task, or follows the one a stopped leader
// recorded. A turn not yet sent is sent only once the engine runs the
// agent's current rendering (runs.ErrAgentNotCurrent otherwise).
func (w *Runner) execute(ctx context.Context, c *v1alpha1.TakeCareConversation, run engine.Run, timeout time.Duration) (runs.Outcome, error) {
	ex := &runs.Executor{Engine: w.Runs, Role: guideagent.Kind, Metrics: w.RunMetrics, Interval: w.Interval, Clock: w.Clock}
	deadline := runs.EngineDeadline(c.Status.StartedAt.Time, timeout)
	if e := c.Status.Engine; e == nil || e.Agent != run.Agent {
		await := runs.AgentAwait{Gate: w.Agents, Wait: w.AgentWait, Interval: w.Interval, Clock: w.Clock}
		if err := await.Await(ctx, run.Namespace, run.Agent, deadline); err != nil {
			return runs.Outcome{}, err
		}
	}
	record := func(ctx context.Context, taskID string) error {
		recorded, err := patchConversation(ctx, w.Client, w.Reader, c, func(st *v1alpha1.TakeCareConversationStatus) bool {
			if st.Phase != v1alpha1.RunRunning {
				return false
			}
			st.Engine = &v1alpha1.EngineRun{Kind: w.EngineKind, Agent: run.Agent, TaskID: taskID}
			return true
		})
		if err != nil || recorded {
			return err
		}
		if w.followed(ctx, c, taskID) {
			log.FromContext(ctx).Info("another run of the turn follows its task: not canceled", "conversation", c.Name, "task", taskID)
			return nil
		}
		// Not sent, or its task canceled when the send answered with it
		// (runs.Executor). One found by a lookup is not canceled: it runs
		// to its end, unused.
		return errMoved
	}
	var out runs.Outcome
	var err error
	switch e := c.Status.Engine; {
	case e != nil && e.TaskID != "" && e.Agent == run.Agent:
		out, err = ex.Follow(ctx, run, e.TaskID, deadline)
	case run.MessageID != "":
		out, err = w.send(ctx, c, ex, run, deadline, record)
	default:
		// A lead-climber turn: a context of its own per send, by which a
		// send that got no answer is looked up (runs.Sender).
		ctx := log.IntoContext(ctx, log.FromContext(ctx).WithValues("conversation", c.Name))
		out, err = runs.Sender{Executor: ex, RetryWait: w.SendRetryWait, ResendNotSent: true}.Send(ctx, run, deadline, record)
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String(semconv.RunTaskID, out.TaskID), attribute.String(semconv.RunOutcome, out.Label()))
	return out, err
}

// followed says whether c's record, read fresh, already holds taskID: the
// next leader resumed the turn and found the task this run's send opened.
// Following it too writes nothing (sameTurn); canceling it would fail the
// turn of that leader.
func (w *Runner) followed(ctx context.Context, c *v1alpha1.TakeCareConversation, taskID string) bool {
	var cur v1alpha1.TakeCareConversation
	if taskID == "" || w.Reader.Get(ctx, client.ObjectKeyFromObject(c), &cur) != nil {
		return false
	}
	return cur.UID == c.UID && cur.Status.Engine != nil && cur.Status.Engine.TaskID == taskID
}

// TaskFinder looks up the task a send opened (runs.TaskFinder).
type TaskFinder = runs.TaskFinder

// send starts a full-mode turn's run, whose context holds the
// conversation's earlier tasks too. The send is recorded first, its task
// still unknown (status.engine without a task id): a send whose answer
// was lost, or one a stopped leader made, is found again by the context
// and the turn's message id rather than sent twice. A lookup that finds no
// task sends the turn once more, never a third time (runs.Sender); one
// that cannot tell ends the turn Failed.
func (w *Runner) send(ctx context.Context, c *v1alpha1.TakeCareConversation, ex *runs.Executor, run engine.Run, deadline time.Time, record runs.Recorder) (runs.Outcome, error) {
	finder, _ := w.Runs.(TaskFinder)
	find := func() (string, error) {
		if finder == nil {
			return "", errors.New("the engine cannot look a sent task up")
		}
		return runs.FindTask(ctx, finder, run)
	}
	if e := c.Status.Engine; e != nil && e.Agent == run.Agent {
		// Sent before a restart, its task not recorded.
		taskID, err := find()
		switch {
		case err != nil:
			return runs.Outcome{}, fmt.Errorf("look up the turn's task sent before a restart: %w", err)
		case taskID != "":
			if err := record(ctx, taskID); err != nil {
				return runs.Outcome{TaskID: taskID}, err
			}
			return ex.Follow(ctx, run, taskID, deadline)
		}
	} else if err := record(ctx, ""); err != nil {
		return runs.Outcome{}, err
	}
	// The conversation's context and the turn's message id tell this
	// send's task apart: a send that got no answer is looked up by them,
	// and sent once more only when the engine holds no task for it.
	ctx = log.IntoContext(ctx, log.FromContext(ctx).WithValues("conversation", c.Name))
	return runs.Sender{Executor: ex, RetryWait: w.SendRetryWait, ResendNotSent: true}.Send(ctx, run, deadline, record)
}

// readTools names the read tools the Guide's agent is given, whose calls
// the run returns for the source check: the allow-lists G3a renders, none
// of a connector the equipment list leaves out (spec 18 §5.3).
func (w *Runner) readTools(ctx context.Context, g *v1alpha1.TakeCareGuide) ([]string, error) {
	var tools []string
	names := make([]string, 0, len(g.Spec.Connectors))
	for _, ref := range g.Spec.Connectors {
		names = append(names, ref.Name)
	}
	res, err := equipment.Equip(ctx, w.Client, v1alpha1.EquipmentRoleGuide, instructions(), g.Namespace, names)
	if err != nil {
		return nil, err
	}
	for _, ref := range g.Spec.Connectors {
		if res.LeftOut(ref.Name) {
			continue
		}
		var c v1alpha1.TakeCareConnector
		switch err := w.Client.Get(ctx, client.ObjectKey{Namespace: g.Namespace, Name: ref.Name}, &c); {
		case apierrors.IsNotFound(err):
			continue
		case err != nil:
			return nil, fmt.Errorf("get connector %s: %w", ref.Name, err)
		}
		read, _ := roleagent.Tools(&c, g.Spec.ContentTools)
		tools = append(tools, read...)
	}
	return tools, nil
}

// end writes the turn's end: its outcome, its masked answer and its
// sources, never a tool's result, the instructions or the token (spec 16
// §9); the record's reason is a fixed phrase. Only a conversation still in
// c's phase, at its turn and attempt, is written: what moved on stands. It
// says whether it was written.
func (w *Runner) end(ctx context.Context, c *v1alpha1.TakeCareConversation, e ending) bool {
	done := metav1.NewTime(w.now())
	var turnUsage *v1alpha1.Usage
	ended, err := patchConversation(ctx, w.Client, w.Reader, c, func(st *v1alpha1.TakeCareConversationStatus) bool {
		if st.Phase != c.Status.Phase {
			return false
		}
		turnUsage = attributeUsage(st, e, c.Generation)
		st.Phase = v1alpha1.RunCompleted
		if e.outcome == v1alpha1.TurnFailed {
			st.Phase = v1alpha1.RunFailed
		}
		st.Reason, st.CompletedAt, st.LastTurnTime, st.Outcome = e.phrase, &done, &done, e.outcome
		if e.edge {
			st.Degraded = &v1alpha1.Degradation{Reason: rope.EdgeReason}
		}
		if n := len(st.Turns); n > 0 {
			t := &st.Turns[n-1]
			t.Answer, t.Sources, t.Runbook, t.Outcome = e.answer, e.sources, e.runbook, e.outcome
		}
		return true
	})
	if err != nil {
		log.FromContext(ctx).Error(err, "record the turn's end", "conversation", c.Name)
		return false
	}
	if ended {
		w.Metrics.Turn(c.Spec.Guide, rope.ModeLabel(c), rope.ChannelLabel(c), string(e.outcome))
		w.Metrics.Drop(c.Spec.Guide, e.dropped)
		w.UsageMetrics.Count(v1alpha1.KindTakeCareGuide, c.Spec.Guide, turnUsage)
	}
	return ended
}

// fail ends a turn that will not run, or whose run nobody will end, with
// its fixed reason, only while the record is in the phase that was decided
// on: a turn written, taken or ended meanwhile stands.
func fail(from v1alpha1.RunPhase, reason string, now metav1.Time, generation int64) func(*v1alpha1.TakeCareConversationStatus) bool {
	return func(st *v1alpha1.TakeCareConversationStatus) bool {
		if st.Phase != from || (reason == reasonUnwritten && len(st.Turns) > 0) {
			return false // moved on, or its question written meanwhile
		}
		st.Phase, st.CompletedAt, st.LastTurnTime, st.Outcome = v1alpha1.RunFailed, &now, &now, v1alpha1.TurnFailed
		st.Reason = reason
		if n := len(st.Turns); n > 0 {
			st.Turns[n-1].Outcome = v1alpha1.TurnFailed
		}
		// An abandoned turn's run may have used the model; an unwritten
		// one never ran.
		attributeUsage(st, ending{ran: reason == reasonAbandoned, unknown: "its end was not recorded"}, generation)
		return true
	}
}

// errMoved: the conversation is no longer at the turn a write was for;
// nothing was written, and what was written meanwhile stands.
var errMoved = errors.New("the conversation moved on meanwhile")

// sameTurn says whether two copies of a conversation are of one record, by
// its UID, at the same turn and the same attempt of it.
func sameTurn(a, b *v1alpha1.TakeCareConversation) bool {
	return a.UID == b.UID && len(a.Status.Turns) == len(b.Status.Turns) && a.Status.Attempts == b.Status.Attempts
}

// patchConversation changes a conversation's status, read fresh and
// written under an optimistic lock, only while the record is still at's, at
// its turn and attempt (sameTurn); it says whether the change applied.
func patchConversation(ctx context.Context, c client.Client, r client.Reader, at *v1alpha1.TakeCareConversation, change func(*v1alpha1.TakeCareConversationStatus) bool) (bool, error) {
	applied := false
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cur v1alpha1.TakeCareConversation
		if err := r.Get(ctx, client.ObjectKeyFromObject(at), &cur); err != nil {
			return err
		}
		before := cur.DeepCopy()
		if applied = sameTurn(at, &cur) && change(&cur.Status); !applied {
			return nil
		}
		cur.Status.ObservedGeneration = cur.Generation
		return c.Status().Patch(ctx, &cur, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})
	if err != nil {
		return false, fmt.Errorf("update conversation %s: %w", at.Name, err)
	}
	return applied, nil
}
