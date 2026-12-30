// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/uuid"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/pause"
	"github.com/agaetis-it/takecare-agents/internal/report"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

const defaultGateRetry = 5 * time.Second

// Why a run ends without an outcome to write.
var (
	// errGone stops the run of a review that was deleted.
	errGone = errors.New("the review was deleted while it ran")
	// errNotRunning: the review ended meanwhile (the backstop), or is gone.
	errNotRunning = errors.New("the review no longer runs")
	// errSuspended and errCoachUnread: no new send is made.
	errSuspended   = errors.New("the Coach is suspended")
	errCoachUnread = errors.New("the Coach could not be read before the send")
)

// Runner runs the queued peak reviews, one per Coach at a time (spec 19
// §9), and one collection at a time in the whole operator, whatever the
// Coach: the collector's bounds are the operator's memory. A review that
// waits for either stays Queued, its deadline not running.
type Runner struct {
	Client client.Client
	// Reader reads a review and its Coach outside the cache.
	Reader client.Reader
	Queue  *runs.Queue
	// Caller reads the cluster connectors through the Coach's routes on
	// the gateway: *mcp.Client itself, whose answers the collector can
	// weigh before it holds them.
	Caller collect.Caller
	// Canary proves the argument rule on the Coach's metrics route, whose
	// callers Bib checks; without it no review proves the route, and none
	// reads the series. RoutePoll is the pause between two looks at a route
	// that opens (defaultRoutePoll when zero).
	Canary    Canary
	Bib       *roleagent.Bib
	RoutePoll time.Duration

	// Runs runs the review on the engine; EngineKind names the engine in
	// the review's record.
	Runs            engine.Runs
	EngineKind      string
	EngineNamespace string
	Interval        time.Duration
	// Clock times the run (runs.WallClock when nil); it must agree with
	// Now, which dates the review's start.
	Clock      runs.Clock
	Now        func() time.Time
	RunMetrics *runs.Metrics
	// Usage gives the platform's usage source, nil when it declares no
	// Prometheus; ScrapeWait is one scrape interval. UsageMetrics count
	// what the outcomes record.
	Usage        func(p *v1alpha1.TakeCarePlatform) usage.Source
	ScrapeWait   time.Duration
	UsageMetrics *usage.Metrics
	// GateRetry is how long the runner waits when every queued review is
	// held back (defaultGateRetry when zero).
	GateRetry time.Duration
	// Agents gates the send on the agent's current rendering; nil checks
	// nothing. AgentWait bounds that wait, SendRetryWait the one after a
	// send that got no answer; the shared runs' defaults when zero.
	Agents        runs.AgentGate
	AgentWait     time.Duration
	SendRetryWait time.Duration

	// Poster posts the reviews through the Coach's report connector; nil
	// publishes nothing. Backoff is the first wait between two attempts
	// (report.Backoff when zero). Recorder says when a post failed.
	Poster     report.Poster
	Backoff    time.Duration
	Recorder   recorder.EventRecorder
	publishing report.Locks

	// Tracer and Metrics say what the reviews do; nil says nothing.
	Tracer  trace.Tracer
	Metrics *ReviewMetrics

	mu sync.Mutex
	// running holds each Coach's running review, held the reviews this
	// runner runs, from admit to the run's end. collecting is the one that
	// collects, or is about to; none when its name is empty.
	running    map[types.NamespacedName]types.NamespacedName
	held       map[types.NamespacedName]run
	collecting types.NamespacedName
	// strays are the Coaches whose engine may still finish a task that no
	// review records.
	strays map[types.NamespacedName]bool
	// ownerOf is the Coach of each review held back in the queue, until
	// another review takes its name.
	ownerOf map[types.NamespacedName]owned
	// left are the reviews resumed that wait with a task: Start's loop alone
	// uses it, without the lock.
	left    map[types.NamespacedName]*v1alpha1.TakeCarePeakReview
	resumed atomic.Bool
	freed   chan struct{}
	wg      sync.WaitGroup
}

// run is a review this runner runs, and the way to stop it.
type run struct {
	uid  types.UID
	stop context.CancelCauseFunc
}

// owned is the Coach of one review, whose name another may take later.
type owned struct {
	uid   types.UID
	coach types.NamespacedName
}

var _ Holder = (*Runner)(nil)

// NeedLeaderElection implements manager.LeaderElectionRunnable.
func (*Runner) NeedLeaderElection() bool { return true }

func (w *Runner) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// Start resumes what a stopped operator left Running, then runs reviews
// until ctx ends.
func (w *Runner) Start(ctx context.Context) error {
	w.mu.Lock()
	w.running, w.held = map[types.NamespacedName]types.NamespacedName{}, map[types.NamespacedName]run{}
	w.ownerOf = map[types.NamespacedName]owned{}
	w.mu.Unlock()
	w.left = map[types.NamespacedName]*v1alpha1.TakeCarePeakReview{}
	w.freed = make(chan struct{}, 1)
	retry := w.GateRetry
	if retry <= 0 {
		retry = defaultGateRetry
	}
	defer w.wg.Wait()
	if err := w.resume(ctx); err != nil {
		// Not retried: a review left Running is ended by the backstop.
		log.FromContext(ctx).Error(err, "resume the peak reviews left running")
	}
	w.resumed.Store(true)
	blocked := map[types.NamespacedName]bool{}
	held := func(k types.NamespacedName) bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return blocked[w.ownerOf[k].coach]
	}
	for {
		w.cancelStrays(ctx)
		key, ok, err := w.Queue.NextExcept(ctx, held)
		if err != nil {
			return nil //nolint:nilerr // ctx ended: the manager stops
		}
		if ok {
			if owner, place, why := w.admit(ctx, key); why != "" {
				blocked[owner] = true
				// Its place kept, and quietly: Added would wake this loop at
				// once to admit it again, without end. One that waits for its
				// own Coach takes no place from the other Coaches' reviews.
				if !strings.HasPrefix(why, ReasonWaitingForSlot+": ") || !w.Queue.PutBack(key, place) {
					w.Queue.Hold(key, place)
				}
			} else {
				w.forget(key)
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-w.freed:
		case <-w.Queue.Added():
		case <-time.After(retry):
		}
		clear(blocked)
		w.forgetGone()
	}
}

// forgetGone forgets the Coach of each review the queue holds no more. The
// queue is not asked under the lock: it calls held, which takes it.
func (w *Runner) forgetGone() {
	w.mu.Lock()
	keys := slices.Collect(maps.Keys(w.ownerOf))
	w.mu.Unlock()
	w.forget(slices.DeleteFunc(keys, w.Queue.Contains)...)
}

func (w *Runner) forget(keys ...types.NamespacedName) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, k := range keys {
		delete(w.ownerOf, k)
	}
}

// waits remembers the Coach of a review that waits.
func (w *Runner) waits(key types.NamespacedName, o owned) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ownerOf == nil {
		w.ownerOf = map[types.NamespacedName]owned{}
	}
	w.ownerOf[key] = o
}

// resume puts back in the queue every review a stopped operator left
// Running, its start, its facts and its task kept: the run goes on from
// there, to the same deadline, before any review of its Coach that never
// started. One that cannot be written is left to the backstop, and holds
// no other back. The ones it left Completed are published.
func (w *Runner) resume(ctx context.Context) error {
	var list v1alpha1.TakeCarePeakReviewList
	if err := w.Client.List(ctx, &list); err != nil {
		return fmt.Errorf("list peak reviews: %w", err)
	}
	w.resumePublish(ctx, list.Items)
	for i := range list.Items {
		rv := &list.Items[i]
		if rv.Status.Phase != v1alpha1.RunRunning {
			continue
		}
		ok, err := w.patch(ctx, rv, requeueResumed)
		switch {
		case apierrors.IsNotFound(err):
			// Deleted since the list was read.
		case err != nil:
			log.FromContext(ctx).Error(nil, "put a peak review left running back in the queue", "review", rv.Name, "class", classOf(err))
		case ok:
			w.keepTask(rv)
			w.Queue.Hold(client.ObjectKeyFromObject(rv), turn(rv))
		}
	}
	return nil
}

// admit starts a queued review, or says why it waits: its Coach is paused,
// waits for its equipment or its Bib, or has another review started; or
// another review collects, whatever its Coach. It returns the Coach, the
// review's place in the queue and why, empty when it does not wait. What it
// drops from the queue without running, the queuer looks at again within a
// minute, and ends when it is not one to run.
func (w *Runner) admit(ctx context.Context, key types.NamespacedName) (types.NamespacedName, time.Time, string) {
	none := types.NamespacedName{}
	logger := log.FromContext(ctx).WithValues("review", key.Name)
	var rv v1alpha1.TakeCarePeakReview
	if err := w.Reader.Get(ctx, key, &rv); err != nil {
		if !apierrors.IsNotFound(err) {
			logger.Error(err, "read a queued peak review")
		}
		return none, time.Time{}, ""
	}
	if left := w.left[key]; left != nil && left.UID != rv.UID {
		w.cancelStray(ctx, key, left) // another review took its name
	}
	owner := types.NamespacedName{Namespace: rv.Namespace, Name: rv.Spec.CoachRef.Name}
	var c v1alpha1.TakeCareCoach
	if err := w.Reader.Get(ctx, owner, &c); err != nil {
		if !apierrors.IsNotFound(err) {
			logger.Error(err, "read the review's Coach")
		}
		return none, time.Time{}, ""
	}
	if rv.Status.Phase != v1alpha1.RunQueued || !rv.DeletionTimestamp.IsZero() || !c.DeletionTimestamp.IsZero() || !controls(&c, &rv) {
		return none, time.Time{}, ""
	}
	why := ""
	if ps := pause.Read(c.Annotations, c.Status.Pause, w.now()); ps.Honored() {
		// Before any start: a review resumed or adopted meanwhile too (ADR
		// 0023).
		why = ps.Waiting("Coach", c.Name)
	} else if why = equipment.Waiting("Coach", c.Name, c.Status.Conditions); why == "" {
		why = bibWaiting(&c)
	}
	if why == "" {
		why = w.behind(ctx, &rv, &c)
	}
	if why == "" {
		why = w.start(ctx, owner, &rv, &c)
	}
	if why == "" {
		return none, time.Time{}, ""
	}
	w.waits(key, owned{uid: rv.UID, coach: owner})
	if _, err := w.patch(ctx, &rv, heldBack(why)); err != nil {
		logger.Error(err, "say why the review waits")
	}
	return owner, turn(&rv), why
}

// behind says which review of the Coach goes before one that never
// started: one that started and has not ended, whether it runs here or
// waits to be resumed.
func (w *Runner) behind(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) string {
	if rv.Status.StartedAt != nil {
		return ""
	}
	h, err := reviewsOf(ctx, w.Client, c)
	if err != nil {
		log.FromContext(ctx).Error(err, "read the Coach's other reviews")
		return fmt.Sprintf("%s: the other reviews of the Coach %s could not be read", ReasonCoachBusy, c.Name)
	}
	return h.busy(rv, c)
}

// start runs the review unless its Coach already runs one or, for a review
// whose facts are not collected yet, another one collects: it then says
// so.
func (w *Runner) start(ctx context.Context, owner types.NamespacedName, rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) string {
	key := client.ObjectKeyFromObject(rv)
	w.mu.Lock()
	defer w.mu.Unlock()
	if busy, ok := w.running[owner]; ok {
		return fmt.Sprintf("%s: the Coach %s runs review %s", ReasonCoachBusy, owner.Name, busy.Name)
	}
	if _, ok := w.held[key]; ok {
		return fmt.Sprintf("%s: an earlier review of this name is being stopped", ReasonCoachBusy)
	}
	if !collected(&rv.Status) {
		if w.collecting.Name != "" {
			return fmt.Sprintf("%s: review %s collects", ReasonWaitingForSlot, w.collecting.Name)
		}
		w.collecting = key
	}
	rctx, stop := context.WithCancelCause(ctx)
	// Before markRunning: never Running unheld while it runs.
	w.running[owner], w.held[key] = key, run{uid: rv.UID, stop: stop}
	delete(w.left, key) // its run cancels its task from here on
	w.wg.Go(func() {
		defer func() {
			w.collectionEnded(key)
			w.mu.Lock()
			delete(w.running, owner)
			delete(w.held, key)
			w.mu.Unlock()
			stop(nil)
			w.wake()
		}()
		if root, ok := w.run(rctx, rv, c); ok {
			// Under the operator's context: the run's own ends here.
			w.startPublish(ctx, key, root)
		}
	})
	return ""
}

// collectionEnded gives the one collection's place back.
func (w *Runner) collectionEnded(key types.NamespacedName) {
	w.mu.Lock()
	had := w.collecting == key
	if had {
		w.collecting = types.NamespacedName{}
	}
	w.mu.Unlock()
	if had {
		w.wake()
	}
}

func (w *Runner) wake() {
	select {
	case w.freed <- struct{}{}:
	default:
	}
}

// Holds implements Holder: the review runs here, or the leader's resume is
// not done, in which case it says true for every review.
func (w *Runner) Holds(key types.NamespacedName) bool {
	if !w.resumed.Load() {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.held[key]
	return ok
}

// Stop implements Holder. It forgets the Coach of the review that is gone
// too: another of its name, for another Coach, does not wait for that one.
func (w *Runner) Stop(key types.NamespacedName, but types.UID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if o, ok := w.ownerOf[key]; ok && o.uid != but {
		delete(w.ownerOf, key)
	}
	if r, ok := w.held[key]; ok && r.uid != but {
		r.stop(errGone)
	}
}

// bibWaiting says why a review waits for its Coach's Bib, empty when it
// may run: while EngineReady reads BibPending, the agent is rolling onto
// the render that carries its sidecar, and a review sent then meets a pod
// on its way out (ADR 0030, decision 8).
func bibWaiting(c *v1alpha1.TakeCareCoach) string {
	cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionEngineReady)
	if cond == nil || cond.Reason != v1alpha1.ReasonBibPending {
		return ""
	}
	return fmt.Sprintf("%s: the Coach %s waits for its agent's Bib to be in force: %s", v1alpha1.ReasonBibPending, c.Name, cond.Message)
}

// levelOf is the level a review runs at, the lower of its own and its
// Coach's effective one: a review recorded before its Coach went down runs
// at the Coach's, and one recorded lower stays there. An on-demand review
// that names none runs at its Coach's.
func levelOf(rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) v1alpha1.Level {
	own := level(c, &status{})
	if rv.Spec.Level == "" {
		return own
	}
	return lower(rv.Spec.Level, own)
}

// lower is the lower of two levels; one that is not known counts as
// Apprentice.
func lower(a, b v1alpha1.Level) v1alpha1.Level {
	levels := []v1alpha1.Level{v1alpha1.LevelApprentice, v1alpha1.LevelPractitioner, v1alpha1.LevelExpert}
	return levels[max(0, min(slices.Index(levels, a), slices.Index(levels, b)))]
}

// classOf names an error in the log without its text, which may quote the
// engine's answer or a server's: a closed set, and the API server's reasons.
func classOf(err error) string {
	var read *engine.ReadError
	switch {
	case errors.Is(err, errCoachUnread):
		return "CoachUnread"
	case errors.Is(err, runs.ErrAgentNotCurrent):
		return "AgentNotCurrent"
	case errors.Is(err, runs.ErrNoTask):
		return "NoTask"
	case errors.Is(err, runs.ErrSendUnknown):
		return "SendUnknown"
	case errors.Is(err, collect.ErrUnknownPeak):
		return "UnknownPeak"
	case errors.Is(err, collect.ErrConnectorName):
		return "ConnectorName"
	case errors.Is(err, context.DeadlineExceeded):
		return "Timeout"
	case errors.As(err, &read):
		return "Read " + read.Label()
	}
	if reason := apierrors.ReasonForError(err); reason != metav1.StatusReasonUnknown {
		return "API " + string(reason)
	}
	return "Other"
}

// run reviews once and writes the outcome. A stopped operator leaves the
// review Running, with its facts and its task, for the next leader; a
// review that was deleted ends Failed when a finalizer keeps it. It says
// whether it wrote a Completed one, which is to publish under the root span
// it gives.
func (w *Runner) run(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) (trace.SpanContext, bool) {
	lvl := levelOf(rv, c)
	ctx, span := w.startSpan(ctx, rv, c, lvl)
	defer span.End()
	none := trace.SpanContext{}
	logger := log.FromContext(ctx).WithValues("review", rv.Name, "coach", c.Name, "traceID", traceOf(span))
	ctx = log.IntoContext(ctx, logger)
	marked, err := w.patch(ctx, rv, markRunning(metav1.NewTime(w.now()), traceOf(span)))
	if err != nil || !marked {
		if err != nil {
			logger.Error(err, "mark the peak review running")
		}
		return none, false
	}
	out, err := w.review(ctx, rv, c, lvl)
	if errors.Is(context.Cause(ctx), errGone) {
		if sent(rv) {
			w.markStray(client.ObjectKeyFromObject(c))
		}
		// A bounded write: ctx has ended.
		wctx, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer done()
		ctx, out, err = wctx, notDone(errGone.Error(), usageNotRead, rv.Generation), nil
	}
	if ctx.Err() != nil || errors.Is(err, errNotRunning) {
		return none, false // the operator stops, or an end written meanwhile stands
	}
	if err != nil {
		// Never the error itself: it may quote the engine's or a server's
		// text.
		logger.Error(nil, "the peak review's run failed", "reason", out.Reason, "class", classOf(err))
	}
	recorded, err := w.patch(ctx, rv, ofAttempt(rv, recordOutcome(out, metav1.NewTime(w.now()))))
	if err != nil {
		if !apierrors.IsNotFound(err) {
			logger.Error(err, "record the peak review's outcome")
		}
		return none, false
	}
	if out.Phase != v1alpha1.RunCompleted {
		spanFailed(span, out.Reason)
	}
	if recorded {
		w.UsageMetrics.Count(v1alpha1.KindTakeCareCoach, c.Name, out.Usage)
		w.Metrics.End(rv, resultOf(&out))
	}
	return span.SpanContext(), recorded && out.Phase == v1alpha1.RunCompleted
}

// execute starts the review's task, or follows the one recorded before a
// restart, to the deadline from the review's start; a task the engine lost
// is started once more. A task that stopped for input or failed, or whose
// review is gone, is canceled: the engine may still hold the agent.
func (w *Runner) execute(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, r engine.Run, timeout time.Duration) (runs.Outcome, error) {
	ex := &runs.Executor{Engine: w.Runs, Role: Kind, Metrics: w.RunMetrics, Interval: w.Interval, Clock: w.Clock}
	deadline := runs.EngineDeadline(startedAt(rv), timeout)
	record := func(ctx context.Context, taskID string) error {
		return w.write(ctx, rv, recordTask(w.EngineKind, r.Agent, taskID))
	}
	out, err := w.follow(ctx, rv, ex, r, deadline, record)
	if err == nil && out.Outcome == engine.OutcomeLost && !out.TimedOut && w.now().Before(deadline) {
		r.ContextID = string(uuid.NewUUID())
		if err := w.beforeSend(ctx, rv, r.ContextID); err != nil {
			return out, err
		}
		out, err = ex.Execute(ctx, r, deadline, record)
	}
	gone := errors.Is(context.Cause(ctx), errGone)
	if ctx.Err() == nil && !out.TimedOut && (err != nil || out.Outcome != engine.OutcomeCompleted) || gone {
		cctx, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer done()
		task := out.TaskID
		if task == "" && gone {
			// Stopped before the send's answer was recorded.
			task, _, _ = w.sentBefore(cctx, rv, r)
		}
		if task != "" {
			_, _ = w.Runs.Cancel(cctx, r, task)
		}
	}
	return out, err
}

// follow follows the task of a send made before a restart, looked up by
// its context when it was not recorded, so that no restart runs the agent
// twice; with none, it waits for the agent's current rendering and sends
// the review, each send in a context of its own recorded before it.
func (w *Runner) follow(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, ex *runs.Executor, r engine.Run, deadline time.Time, record runs.Recorder) (runs.Outcome, error) {
	task, recorded, err := w.sentBefore(ctx, rv, r)
	if err != nil {
		return runs.Outcome{}, err
	}
	if task != "" {
		if !recorded {
			if err := record(ctx, task); err != nil {
				return runs.Outcome{TaskID: task}, err
			}
		}
		return ex.Follow(ctx, r, task, deadline)
	}
	if err := w.sendable(ctx, rv); err != nil {
		return runs.Outcome{}, err
	}
	await := runs.AgentAwait{Gate: w.Agents, Wait: w.AgentWait, Interval: w.Interval, Clock: w.Clock}
	if err := await.Await(ctx, r.Namespace, r.Agent, deadline); err != nil {
		return runs.Outcome{}, err
	}
	s := runs.Sender{
		Executor: ex, RetryWait: w.SendRetryWait,
		Record: func(ctx context.Context, contextID string) error { return w.beforeSend(ctx, rv, contextID) },
	}
	return s.Send(ctx, r, deadline, record)
}

// beforeSend checks that a new send may be made, then records its context.
func (w *Runner) beforeSend(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, contextID string) error {
	if err := w.sendable(ctx, rv); err != nil {
		return err
	}
	return w.write(ctx, rv, recordSend(contextID))
}

// sendable reads the Coach again: one suspended since the review was
// admitted, or while the operator was stopped, is sent nothing new. A task
// already sent is followed all the same.
func (w *Runner) sendable(ctx context.Context, rv *v1alpha1.TakeCarePeakReview) error {
	var c v1alpha1.TakeCareCoach
	if err := w.Reader.Get(ctx, types.NamespacedName{Namespace: rv.Namespace, Name: rv.Spec.CoachRef.Name}, &c); err != nil {
		return fmt.Errorf("%w: %w", errCoachUnread, err)
	}
	if c.Spec.Suspend {
		return errSuspended
	}
	return nil
}

// sentBefore is the task the review was sent as, and whether its status
// records it; none when it was never sent, or the engine holds none. An
// error is ErrSendUnknown: the engine cannot tell, and a new send could
// run the agent twice.
func (w *Runner) sentBefore(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, r engine.Run) (string, bool, error) {
	if e := rv.Status.Engine; e != nil && e.TaskID != "" && e.Agent == r.Agent {
		return e.TaskID, true, nil
	}
	if rv.Status.SendContextID == "" {
		return "", false, nil
	}
	finder, ok := w.Runs.(runs.TaskFinder)
	if !ok {
		return "", false, fmt.Errorf("%w: the engine cannot look the earlier send's task up", runs.ErrSendUnknown)
	}
	r.ContextID = rv.Status.SendContextID
	task, err := finder.FindTask(ctx, r)
	if err != nil {
		return "", false, fmt.Errorf("%w: the lookup of the earlier send's task failed: %w", runs.ErrSendUnknown, err)
	}
	return task, false, nil
}

// patch writes the status of the review, and what it wrote into rv.
func (w *Runner) patch(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, change func(*v1alpha1.TakeCarePeakReviewStatus) bool) (bool, error) {
	return patchStatus(ctx, w.Client, w.Reader, rv, func(st *v1alpha1.TakeCarePeakReviewStatus) bool {
		if !change(st) {
			return false
		}
		rv.Status = *st.DeepCopy()
		return true
	})
}

// ofAttempt is a change of the attempt rv holds only: one resumed since is
// another run's to write.
func ofAttempt(rv *v1alpha1.TakeCarePeakReview, change func(*v1alpha1.TakeCarePeakReviewStatus) bool) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	attempt := rv.Status.Attempts
	return func(st *v1alpha1.TakeCarePeakReviewStatus) bool { return st.Attempts == attempt && change(st) }
}

// write is a patch the run cannot go on without: errNotRunning when the
// review ended meanwhile, runs again or is gone.
func (w *Runner) write(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, change func(*v1alpha1.TakeCarePeakReviewStatus) bool) error {
	ok, err := w.patch(ctx, rv, ofAttempt(rv, change))
	if apierrors.IsNotFound(err) || err == nil && !ok {
		return errNotRunning
	}
	return err
}

// only reads objects of one UID: any other is not found.
type only struct {
	client.Reader
	uid types.UID
}

func (o only) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := o.Reader.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	if obj.GetUID() != o.uid {
		return apierrors.NewNotFound(v1alpha1.GroupVersion.WithResource("takecarepeakreviews").GroupResource(), key.Name)
	}
	return nil
}

// The runner's writers of a review's status, each for one phase.

// heldBack: why the runner does not start a Queued review yet, in place of
// any earlier reason.
func heldBack(reason string) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	reason = cut(reason, maxReason)
	return func(st *v1alpha1.TakeCarePeakReviewStatus) bool {
		if st.Phase != v1alpha1.RunQueued || st.Reason == reason {
			return false
		}
		st.Reason = reason
		return true
	}
}

// markRunning: the runner starts a Queued review. One resumed keeps its
// start: its deadlines count from it, and its default baselines were read
// at it. It keeps its trace too.
func markRunning(now metav1.Time, traceID string) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	return func(st *v1alpha1.TakeCarePeakReviewStatus) bool {
		if st.Phase != v1alpha1.RunQueued {
			return false
		}
		if st.StartedAt == nil {
			// As it is stored: what a baseline is read from must be what the
			// controller reads again.
			st.StartedAt = &metav1.Time{Time: now.Truncate(time.Second)}
		}
		st.Phase, st.Reason, st.Attempts = v1alpha1.RunRunning, "", st.Attempts+1
		st.TraceID = cmp.Or(st.TraceID, traceID)
		return true
	}
}

// requeueResumed: at a leader's start, a review left Running is Queued
// again, whatever it already holds kept.
func requeueResumed(st *v1alpha1.TakeCarePeakReviewStatus) bool {
	if st.Phase != v1alpha1.RunRunning {
		return false
	}
	st.Phase, st.Reason = v1alpha1.RunQueued, ""
	return true
}

// whileRunning is a change of a Running review only.
func whileRunning(change func(*v1alpha1.TakeCarePeakReviewStatus)) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	return func(st *v1alpha1.TakeCarePeakReviewStatus) bool {
		if st.Phase != v1alpha1.RunRunning {
			return false
		}
		change(st)
		return true
	}
}

// recordSend records the context of the send about to be made: a restart
// before its answer looks its task up rather than send again.
func recordSend(contextID string) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	return whileRunning(func(st *v1alpha1.TakeCarePeakReviewStatus) { st.SendContextID, st.Engine = contextID, nil })
}

// recordTask records the review's task.
func recordTask(kind, agent, taskID string) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	return whileRunning(func(st *v1alpha1.TakeCarePeakReviewStatus) {
		st.Engine = &v1alpha1.EngineRun{Kind: kind, Agent: agent, TaskID: taskID}
	})
}

// recordOutcome: the runner ends a Running review, its start, attempts,
// task, trace, metrics route's proof and past peak's record kept, or that it
// was refused, which its reason says too.
func recordOutcome(out v1alpha1.TakeCarePeakReviewStatus, done metav1.Time) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	return whileRunning(func(st *v1alpha1.TakeCarePeakReviewStatus) {
		next := *out.DeepCopy()
		next.StartedAt, next.Attempts, next.CompletedAt = st.StartedAt, st.Attempts, &done
		next.Engine, next.SendContextID, next.MetricsRoute = st.Engine, st.SendContextID, st.MetricsRoute
		next.TraceID, next.Record = st.TraceID, st.Record
		if refused := meta.FindStatusCondition(st.Conditions, recordKept); refused != nil {
			meta.SetStatusCondition(&next.Conditions, *refused)
		}
		next.Reason = sayRefused(next.Reason, st.Conditions)
		*st = next
	})
}

// sayRefused adds to the reason of a review's end that its record was
// refused, when its condition says so.
func sayRefused(reason string, conditions []metav1.Condition) string {
	refused := meta.FindStatusCondition(conditions, recordKept)
	if refused == nil {
		return reason
	}
	return cut(strings.TrimPrefix(reason+"; "+refused.Message, "; "), maxReason)
}
