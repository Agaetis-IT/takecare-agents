// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/uuid"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	mecanoagent "github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/mecano/collect"
	"github.com/agaetis-it/takecare-agents/internal/mecano/eos"
	"github.com/agaetis-it/takecare-agents/internal/pause"
	"github.com/agaetis-it/takecare-agents/internal/report"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// ProposeCanary sends the call the propose route's rule must refuse
// (mcp.Client.ProposeCanary).
type ProposeCanary interface {
	ProposeCanary(ctx context.Context, ep mcp.Endpoint) (mcp.CanaryVerdict, int)
}

// AgentGate says whether the engine runs the agent's current rendering:
// the engine has reconciled its latest generation and calls it Ready
// (kagent0103.Agents.AgentCurrent).
type AgentGate interface {
	AgentCurrent(ctx context.Context, namespace, name string) (engine.Readiness, error)
}

// The waits around a maintenance's send, each ended sooner by the
// engine's deadline (runs.EngineDeadline), which stays inside the
// maintenance's timeout and so inside the queuer's backstop.
const (
	// defaultAgentWait bounds the wait for the agent's current rendering
	// before the send: kagent rolls the agent's Deployment on a new
	// rendering, a level change for one.
	defaultAgentWait = 2 * time.Minute
	// defaultSendRetryWait is the wait before a send that got no answer
	// is looked up, and before the one new send of a run the engine took
	// no task for: the old pod of a rollout still terminating can be
	// routed to after the rollout is reported done.
	defaultSendRetryWait = 30 * time.Second
)

// Why a send did not happen, or got no task.
var (
	errAgentNotCurrent = errors.New("the engine does not run the agent's current rendering")
	errNoTask          = errors.New("the engine took no task")
	// errSendUnknown: a send got no answer and the engine could not say
	// whether it took the task; it is not sent again.
	errSendUnknown = errors.New("the send got no answer and the engine could not say whether it took the task")
)

// Runner runs the queued maintenances, one per Mécano at a time, oldest
// first (spec 12 §3, §9): a Mécano whose maintenance runs holds back only
// its own.
type Runner struct {
	Client client.Client
	// Reader reads a maintenance and its Mécano outside the cache.
	Reader client.Reader
	Queue  *runs.Queue
	// Runs runs the maintenance on the engine; EngineKind names the engine
	// in the maintenance's record.
	Runs            engine.Runs
	EngineKind      string
	EngineNamespace string
	Interval        time.Duration
	// Clock times the run (runs.WallClock when nil); it must agree with
	// Now, which dates the maintenance's start.
	Clock      runs.Clock
	Now        func() time.Time
	RunMetrics *runs.Metrics
	Tracer     trace.Tracer
	// Usage gives the platform's usage source, nil when it declares no
	// Prometheus; ScrapeWait is one scrape interval (spec 02 §5).
	Usage      func(p *v1alpha1.TakeCarePlatform) usage.Source
	ScrapeWait time.Duration
	// UsageMetrics count the usage the end writer records, once per run.
	UsageMetrics *usage.Metrics
	// GateRetry is how long the runner waits when every queued
	// maintenance is held back.
	GateRetry time.Duration
	// Caller reads the connectors through the Mécano's routes on the
	// gateway, for the collector (spec 12 §4); Canary proves the propose
	// route's rule (spec 12 §6.4). Recorder emits the warning when it is
	// not proven.
	Caller   collect.Caller
	Canary   ProposeCanary
	Recorder recorder.EventRecorder
	// Dataset is the end-of-support dataset; the embedded one when nil.
	Dataset *eos.Dataset
	// Poster posts a completed maintenance through its Mécano's report
	// connector (spec 12 §11); nil publishes nothing. Backoff is
	// report.Post's first wait (report.Backoff when zero), PublishTimeout
	// bounds one publication (publishTimeout when zero), After waits
	// (time.After when nil).
	Poster         report.Poster
	Backoff        time.Duration
	PublishTimeout time.Duration
	After          func(time.Duration) <-chan time.Time
	// Metrics counts the maintenances ended and holds the fleet's state
	// (spec 12 §15); nil counts nothing.
	Metrics *MaintenanceMetrics
	// Agents gates the send on the agent's current rendering; nil checks
	// nothing. AgentWait bounds that wait (defaultAgentWait when zero),
	// SendRetryWait the wait, after a send that got no answer, before its
	// task is looked up and, when the engine holds none, the send is made
	// once more (defaultSendRetryWait when zero).
	Agents        AgentGate
	AgentWait     time.Duration
	SendRetryWait time.Duration

	mu sync.Mutex
	// running holds each Mécano's running maintenance; held the
	// maintenances this runner runs, from admit to the run's end; resumed
	// turns true once resume is done.
	running map[types.NamespacedName]types.NamespacedName
	held    map[types.NamespacedName]bool
	resumed atomic.Bool
	freed   chan struct{}
	wg      sync.WaitGroup
	// publishing serializes each Mécano's publications.
	publishing publishLocks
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

// Start resumes what a stopped operator left Running, then runs
// maintenances until ctx ends.
func (w *Runner) Start(ctx context.Context) error {
	w.running, w.freed = map[types.NamespacedName]types.NamespacedName{}, make(chan struct{}, 1)
	if w.GateRetry <= 0 {
		w.GateRetry = 5 * time.Second
	}
	if w.Dataset == nil {
		ds, err := eos.Load()
		if err != nil {
			return fmt.Errorf("load the end-of-support dataset: %w", err)
		}
		w.Dataset = ds
	}
	defer w.wg.Wait()
	if maintenances, err := w.resume(ctx); err != nil {
		// Not retried: a maintenance left Running is ended by the backstop.
		log.FromContext(ctx).Error(err, "resume the maintenances left running")
	} else {
		w.Metrics.Seed(maintenances)
		w.resumePublish(ctx, maintenances)
	}
	w.resumed.Store(true)
	ownerOf := map[types.NamespacedName]types.NamespacedName{}
	blocked := map[types.NamespacedName]bool{}
	held := func(k types.NamespacedName) bool { return blocked[ownerOf[k]] }
	for {
		key, ok, err := w.Queue.NextExcept(ctx, held)
		if err != nil {
			return nil //nolint:nilerr // ctx ended: the manager stops
		}
		if ok {
			if owner, created, busy := w.admit(ctx, key); busy {
				ownerOf[key], blocked[owner] = owner, true
				// Its place kept, oldest first, and quietly: Added would
				// wake this loop at once to admit it again, without end.
				w.Queue.PutBack(key, created)
			} else {
				delete(ownerOf, key)
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-w.freed:
		case <-w.Queue.Added():
		case <-time.After(w.GateRetry):
		}
		clear(blocked)
	}
}

// resume puts back in the queue every maintenance a stopped operator left
// Running, its task and start kept: the run follows that task again, to
// the same deadline. It returns the maintenances it listed.
func (w *Runner) resume(ctx context.Context) ([]v1alpha1.TakeCareMaintenance, error) {
	var list v1alpha1.TakeCareMaintenanceList
	if err := w.Client.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list maintenances: %w", err)
	}
	for i := range list.Items {
		mt := &list.Items[i]
		if mt.Status.Phase != v1alpha1.RunRunning {
			continue
		}
		if _, err := w.patch(ctx, mt, requeueResumed); err != nil {
			return nil, fmt.Errorf("put maintenance %s back in the queue: %w", mt.Name, err)
		}
		w.Queue.Add(client.ObjectKeyFromObject(mt), mt.CreationTimestamp.Time)
	}
	return list.Items, nil
}

// admit starts a queued maintenance unless its Mécano already runs one;
// it returns that Mécano, the maintenance's creation and true when the
// maintenance must wait.
func (w *Runner) admit(ctx context.Context, key types.NamespacedName) (types.NamespacedName, time.Time, bool) {
	var mt v1alpha1.TakeCareMaintenance
	switch err := w.Reader.Get(ctx, key, &mt); {
	case apierrors.IsNotFound(err):
		return types.NamespacedName{}, time.Time{}, false
	case err != nil:
		log.FromContext(ctx).Error(err, "read a queued maintenance", "maintenance", key.Name)
		return types.NamespacedName{}, time.Time{}, true
	case mt.Status.Phase != v1alpha1.RunQueued:
		return types.NamespacedName{}, time.Time{}, false
	}
	created := mt.CreationTimestamp.Time
	owner := types.NamespacedName{Namespace: mt.Namespace, Name: mt.Spec.MecanoRef.Name}
	m, ok, retry := w.adopt(ctx, &mt, owner)
	if retry {
		return owner, created, true
	}
	if !ok {
		return types.NamespacedName{}, created, false
	}
	if ps := pause.Read(m.Annotations, m.Status.Pause, w.now()); ps.Honored() {
		// It waits Queued for the pause's end (ADR 0023).
		if _, err := w.patch(ctx, &mt, waitingFor(ps.Waiting("Mécano", owner.Name))); err != nil {
			log.FromContext(ctx).Error(err, "say why the maintenance waits", "maintenance", key.Name)
		}
		return owner, created, true
	}
	if why := equipment.Waiting("Mécano", m.Name, m.Status.Conditions); why != "" {
		// It waits Queued until the equipment list holds the Mécano's
		// instructions (spec 18 §5.3).
		if _, err := w.patch(ctx, &mt, waitingFor(why)); err != nil {
			log.FromContext(ctx).Error(err, "say why the maintenance waits", "maintenance", key.Name)
		}
		return owner, created, true
	}
	w.mu.Lock()
	busy, held := w.running[owner]
	if !held {
		w.running[owner] = key
		if w.held == nil {
			w.held = map[types.NamespacedName]bool{}
		}
		w.held[key] = true // before markRunning: never Running unheld while it runs
		w.wg.Go(func() {
			defer w.release(owner, key)
			w.run(ctx, &mt, m)
		})
	}
	w.mu.Unlock()
	if held {
		if _, err := w.patch(ctx, &mt, waitingFor(fmt.Sprintf("%s: the Mécano %s runs maintenance %s", ReasonMecanoBusy, owner.Name, busy.Name))); err != nil {
			log.FromContext(ctx).Error(err, "say why the maintenance waits", "maintenance", key.Name)
		}
	}
	return owner, created, held
}

// adopt checks a queued maintenance's Mécano: a maintenance whose Mécano
// does not exist or is being deleted ends Failed, naming it, never left
// Queued (spec 12 §3). A maintenance made by hand gets a controller
// reference to its Mécano, set once. It returns the Mécano when the
// maintenance may run, and retry when a read or a write failed.
func (w *Runner) adopt(ctx context.Context, mt *v1alpha1.TakeCareMaintenance, owner types.NamespacedName) (*v1alpha1.TakeCareMecano, bool, bool) {
	logger := log.FromContext(ctx).WithValues("maintenance", mt.Name, "mecano", owner.Name)
	var m v1alpha1.TakeCareMecano
	reason := ""
	switch err := w.Reader.Get(ctx, owner, &m); {
	case apierrors.IsNotFound(err):
		reason = fmt.Sprintf("the Mécano %s does not exist", owner.Name)
	case err != nil:
		logger.Error(err, "read the maintenance's Mécano")
		return nil, false, true
	case !m.DeletionTimestamp.IsZero():
		reason = fmt.Sprintf("the Mécano %s is being deleted", owner.Name)
	}
	if reason != "" {
		done := metav1.NewTime(w.now())
		failed, err := w.patch(ctx, mt, func(st *v1alpha1.TakeCareMaintenanceStatus) bool {
			if st.Phase != v1alpha1.RunQueued {
				return false
			}
			st.Phase, st.Reason, st.CompletedAt = v1alpha1.RunFailed, reason[:min(len(reason), maxReason)], &done
			sayUsage(&st.Conditions, nil, usageNotRun, mt.Generation)
			return true
		})
		if err != nil {
			logger.Error(err, "fail the maintenance")
			return nil, false, true
		}
		if failed {
			w.Metrics.End(mt, resultFailed)
		}
		return nil, false, false
	}
	if metav1.GetControllerOf(mt) == nil {
		before := mt.DeepCopy()
		mt.OwnerReferences = append(mt.OwnerReferences, *metav1.NewControllerRef(&m, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareMecano)))
		if err := w.Client.Patch(ctx, mt, client.MergeFrom(before)); err != nil {
			logger.Error(err, "set the maintenance's owner")
			return nil, false, true
		}
	}
	return &m, true, false
}

// Holds implements Holder: the maintenance runs here, or the leader's
// resume is not done, in which case it says true for every maintenance.
func (w *Runner) Holds(key types.NamespacedName) bool {
	if !w.resumed.Load() {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.held[key]
}

func (w *Runner) release(owner, key types.NamespacedName) {
	w.mu.Lock()
	delete(w.running, owner)
	delete(w.held, key)
	w.mu.Unlock()
	select {
	case w.freed <- struct{}{}:
	default:
	}
}

// run maintains once and writes the outcome; a stopped operator leaves
// the maintenance Running, with its task, for the next leader.
func (w *Runner) run(ctx context.Context, mt *v1alpha1.TakeCareMaintenance, m *v1alpha1.TakeCareMecano) {
	// The lower of the maintenance's level and the Mécano's, the level it
	// is published at: a maintenance made by hand at Practitioner on an
	// Apprentice Mécano runs as an Apprentice, with no plan and no pull
	// request (spec 12 §10). Expert runs as Practitioner.
	lvl := publicationLevel(mt, m)
	// Only this runner takes a Queued maintenance it holds; one ended
	// meanwhile by another writer gets no span of an empty run.
	var cur v1alpha1.TakeCareMaintenance
	if err := w.Reader.Get(ctx, client.ObjectKeyFromObject(mt), &cur); err != nil || cur.Status.Phase != v1alpha1.RunQueued {
		if err != nil {
			log.FromContext(ctx).Error(err, "read the maintenance to run", "maintenance", mt.Name)
		}
		return
	}
	ctx, span := w.tracer().Start(ctx, semconv.OperationInvokeAgent+" "+Kind, trace.WithAttributes(
		attribute.String(semconv.GenAIOperationName, semconv.OperationInvokeAgent),
		attribute.String(semconv.GenAIAgentName, Kind), attribute.String(semconv.GenAIAgentID, string(m.UID)),
		attribute.String(semconv.GenAIConversationID, mt.Name),
		attribute.String(semconv.Role, Kind), attribute.String(semconv.Level, string(lvl)),
		attribute.String(semconv.MaintenanceName, mt.Name), attribute.String(semconv.MaintenanceTrigger, string(mt.Spec.Trigger))))
	defer span.End()
	traceID := span.SpanContext().TraceID().String()
	logger := log.FromContext(ctx).WithValues("maintenance", mt.Name, "traceID", traceID)
	started := metav1.NewTime(w.now())
	marked, err := w.patch(ctx, mt, markRunning(started, traceID))
	if err != nil || !marked {
		if err != nil {
			logger.Error(err, "mark the maintenance running")
		}
		return
	}
	if err := w.recordLast(ctx, mt, started); err != nil {
		logger.Error(err, "record the Mécano's last maintenance")
	}
	if err := w.Reader.Get(ctx, client.ObjectKeyFromObject(mt), mt); err != nil {
		logger.Error(err, "read the maintenance")
		return
	}
	var proposals mecanoagent.ProposalCounts
	out, err := w.maintain(ctx, mt, m, lvl, &proposals)
	if ctx.Err() != nil {
		return // the operator is stopping: the next leader follows the task
	}
	if err != nil {
		logger.Error(err, "the maintenance failed", "reason", out.Reason)
	}
	if out.Phase == v1alpha1.RunFailed {
		span.SetStatus(codes.Error, out.Reason)
	} else if out.Counts != nil {
		span.SetAttributes(attribute.Int(semconv.MaintenanceFindings, int(out.Counts.Findings)),
			attribute.Int(semconv.MaintenancePullRequests, int(out.Counts.PullRequests)))
	}
	recorded, err := w.patch(ctx, mt, recordOutcome(out, metav1.NewTime(w.now()), traceID))
	if err != nil {
		logger.Error(err, "record the maintenance's outcome")
	}
	if !recorded {
		return // an end written meanwhile (the backstop) stands, and counted
	}
	w.Metrics.End(mt, resultOf(&out))
	w.Metrics.Propose(mt, proposals)
	w.UsageMetrics.Count(v1alpha1.KindTakeCareMecano, mt.Spec.MecanoRef.Name, out.Usage)
	if out.Phase == v1alpha1.RunCompleted {
		w.refusalChanged(ctx, mt, m, out.BlindSpots)
		ended := mt.DeepCopy()
		ended.Status = out
		w.Metrics.Record(ended)
		w.startPublish(ctx, client.ObjectKeyFromObject(mt), span.SpanContext())
	}
}

// refusalChanged emits the Mécano's warning event when a propose
// refusal's reason changed (spec 12 §6.3.3): a (repository, reason)
// refusal now that the Mécano's previous completed maintenance did not
// have, a repository refused for another reason or refused anew. A
// repository may carry several reasons: each pair counts on its own, and
// their order does not. Once per change, since the
// next maintenance compares with this one; the message names the reasons'
// codes only, never a repository: the maintenance's blind spots name it.
func (w *Runner) refusalChanged(ctx context.Context, mt *v1alpha1.TakeCareMaintenance, m *v1alpha1.TakeCareMecano, spots []v1alpha1.NotSeen) {
	if w.Recorder == nil {
		return
	}
	now := refusals(spots)
	if len(now) == 0 {
		return
	}
	last, err := w.lastCompleted(ctx, mt)
	if err != nil {
		log.FromContext(ctx).Error(err, "list maintenances to compare the propose refusals", "maintenance", mt.Name)
		return
	}
	var before map[refusal]bool
	if last != nil {
		before = refusals(last.Status.BlindSpots)
	}
	var changed []string
	for r := range now {
		if !before[r] {
			changed = append(changed, r.code)
		}
	}
	if len(changed) == 0 {
		return
	}
	slices.Sort(changed)
	changed = slices.Compact(changed)
	w.Recorder.Eventf(m, nil, corev1.EventTypeWarning, ReasonProposeRefusalChanged, "Maintenance",
		"the propose server's refusal changed: now %s; the Mécano's last maintenance names the repository in its blind spots", strings.Join(changed, ", "))
}

// lastCompleted is the Mécano's completed maintenance before mt, the one
// a change is told against; nil when there is none.
func (w *Runner) lastCompleted(ctx context.Context, mt *v1alpha1.TakeCareMaintenance) (*v1alpha1.TakeCareMaintenance, error) {
	var list v1alpha1.TakeCareMaintenanceList
	if err := w.Client.List(ctx, &list, client.InNamespace(mt.Namespace)); err != nil {
		return nil, fmt.Errorf("list maintenances: %w", err)
	}
	var last *v1alpha1.TakeCareMaintenance
	for i := range list.Items {
		o := &list.Items[i]
		if o.Name != mt.Name && o.Spec.MecanoRef.Name == mt.Spec.MecanoRef.Name && o.Status.Phase == v1alpha1.RunCompleted &&
			o.Status.CompletedAt != nil && (last == nil || o.Status.CompletedAt.After(last.Status.CompletedAt.Time)) {
			last = o
		}
	}
	return last, nil
}

// refusal is one refusal of the propose server: a repository and the
// reason's code.
type refusal struct{ repo, code string }

// refusals are the propose server's refusals among blind spots, as a set.
func refusals(spots []v1alpha1.NotSeen) map[refusal]bool {
	out := map[refusal]bool{}
	for _, s := range spots {
		if code, ok := mecanoagent.RefusalCode(s); ok {
			out[refusal{repo: s.Ref, code: code}] = true
		}
	}
	return out
}

// recordLast writes the Mécano's last maintenance started (spec 12 §2).
func (w *Runner) recordLast(ctx context.Context, mt *v1alpha1.TakeCareMaintenance, at metav1.Time) error {
	var m v1alpha1.TakeCareMecano
	if err := w.Reader.Get(ctx, client.ObjectKey{Namespace: mt.Namespace, Name: mt.Spec.MecanoRef.Name}, &m); err != nil {
		return client.IgnoreNotFound(err)
	}
	before := m.DeepCopy()
	m.Status.LastMaintenance, m.Status.LastMaintenanceTime = mt.Name, &at
	return client.IgnoreNotFound(w.Client.Status().Patch(ctx, &m, client.MergeFrom(before)))
}

// TaskFinder looks up the task a send opened, by the context it carried
// (engine.Run.ContextID), after a send whose answer was lost: the task's
// ID, "" when the engine holds none, an error when it cannot tell
// (kagent0103.Runs.FindTask).
type TaskFinder interface {
	FindTask(ctx context.Context, r engine.Run) (string, error)
}

// maxSends bounds the sends of one run that got no answer: the first and
// one more, never a third.
const maxSends = 2

// execute starts the maintenance's task, or follows the one recorded
// before a restart, to the deadline from the maintenance's start; a task
// the engine lost is started once more. A send recorded before a restart
// without its task is looked up first (resumeSend). A task that stopped
// for input, or failed, is canceled: the engine may still hold the agent.
func (w *Runner) execute(ctx context.Context, mt *v1alpha1.TakeCareMaintenance, run engine.Run, timeout time.Duration) (runs.Outcome, error) {
	ex := &runs.Executor{Engine: w.Runs, Role: Kind, Metrics: w.RunMetrics, Interval: w.Interval, Clock: w.Clock}
	deadline := runs.EngineDeadline(mt.Status.StartedAt.Time, timeout)
	record := func(ctx context.Context, taskID string) error {
		_, err := w.patch(ctx, mt, recordTask(w.EngineKind, run.Agent, taskID))
		return err
	}
	var out runs.Outcome
	var err error
	taskID, found := "", false
	if e := mt.Status.Engine; e != nil && e.TaskID != "" && e.Agent == run.Agent {
		taskID, found = e.TaskID, true
	} else if mt.Status.SendContextID != "" {
		if taskID, found, err = w.resumeSend(ctx, mt, run, record); err != nil {
			return runs.Outcome{}, err
		}
	}
	if found {
		out, err = ex.Follow(ctx, run, taskID, deadline)
	} else {
		if err := w.awaitAgent(ctx, run, deadline); err != nil {
			return runs.Outcome{}, err
		}
		out, err = w.send(ctx, mt, ex, run, deadline, record)
	}
	if err == nil && out.Outcome == engine.OutcomeLost && w.now().Before(deadline) {
		run.ContextID = string(uuid.NewUUID())
		if rerr := w.recordSend(ctx, mt, run.ContextID); rerr != nil {
			return out, rerr
		}
		out, err = ex.Execute(ctx, run, deadline, record)
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String(semconv.RunTaskID, out.TaskID), attribute.String(semconv.RunOutcome, out.Label()))
	if ctx.Err() == nil && !out.TimedOut && out.TaskID != "" && (err != nil || out.Outcome != engine.OutcomeCompleted) {
		cctx, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		_, _ = w.Runs.Cancel(cctx, run, out.TaskID)
		done()
	}
	return out, err
}

// resumeSend looks up the task of the send a stopped operator recorded
// without its task (status.sendContextID), before any new send, so that a
// restart never runs the agent twice: found, its task is recorded and
// followed; none, the maintenance is sent anew; a lookup that fails, or
// an engine that cannot look a task up, ends the run (errSendUnknown).
func (w *Runner) resumeSend(ctx context.Context, mt *v1alpha1.TakeCareMaintenance, run engine.Run, record runs.Recorder) (string, bool, error) {
	finder, ok := w.Runs.(TaskFinder)
	if !ok {
		return "", false, fmt.Errorf("%w: the engine cannot look the resumed send's task up", errSendUnknown)
	}
	run.ContextID = mt.Status.SendContextID
	taskID, err := finder.FindTask(ctx, run)
	switch {
	case ctx.Err() != nil:
		return "", false, ctx.Err()
	case err != nil:
		return "", false, fmt.Errorf("%w: the lookup of the resumed send's task failed: %w", errSendUnknown, err)
	case taskID == "":
		return "", false, nil
	}
	log.FromContext(ctx).Info("the send before the restart opened a task: followed, not sent again", "maintenance", mt.Name, "task", taskID)
	if err := record(ctx, taskID); err != nil {
		return "", false, fmt.Errorf("record task %s: %w", taskID, err)
	}
	return taskID, true, nil
}

// send sends the maintenance, each send in a context of its own, and
// follows its task. A send that got no answer may still have opened a task
// (a timeout after kagent took it, for one): after a bounded wait, the
// task is looked up by the send's context and followed when the engine
// holds it. Only when the engine says it holds none is the maintenance
// sent once more, within the deadline; when it cannot tell, the run ends
// (errSendUnknown) rather than risk a second run of the agent.
func (w *Runner) send(ctx context.Context, mt *v1alpha1.TakeCareMaintenance, ex *runs.Executor, run engine.Run, deadline time.Time, record runs.Recorder) (runs.Outcome, error) {
	logger := log.FromContext(ctx).WithValues("maintenance", mt.Name)
	finder, _ := w.Runs.(TaskFinder)
	for sent := 1; ; sent++ {
		run.ContextID = string(uuid.NewUUID())
		// Recorded before the send: a restart before its answer looks its
		// task up rather than send again.
		if err := w.recordSend(ctx, mt, run.ContextID); err != nil {
			return runs.Outcome{}, err
		}
		out, err := ex.Execute(ctx, run, deadline, record)
		if err == nil || out.TaskID != "" || ctx.Err() != nil {
			return out, err
		}
		// No answer: the engine may hold a task all the same. Its record
		// is read after the wait, which lets a slow engine store it.
		if !w.sleep(ctx, min(w.sendRetryWait(), deadline.Sub(w.now()))) {
			return out, err
		}
		if finder == nil {
			return out, fmt.Errorf("%w: the engine cannot look a task up: %w", errSendUnknown, err)
		}
		taskID, ferr := finder.FindTask(ctx, run)
		switch {
		case ctx.Err() != nil:
			return out, err
		case ferr != nil:
			return out, fmt.Errorf("%w: the lookup failed (%w) after the send failed: %w", errSendUnknown, ferr, err)
		case taskID != "":
			logger.Info("the send got no answer but the engine took its task: followed, not sent again", "task", taskID)
			if rerr := record(ctx, taskID); rerr != nil {
				return runs.Outcome{TaskID: taskID}, fmt.Errorf("record task %s: %w", taskID, rerr)
			}
			return ex.Follow(ctx, run, taskID, deadline)
		case sent >= maxSends:
			return out, fmt.Errorf("%w, %d times: %w", errNoTask, sent, err)
		case !w.now().Before(deadline):
			return out, fmt.Errorf("%w, and the deadline passed: %w", errNoTask, err)
		}
		// No task: the send reached no agent, an old pod on its way out
		// for one.
		logger.Info("the engine took no task for the maintenance: sent once more")
	}
}

// awaitAgent waits until the engine runs the agent's current rendering,
// at most AgentWait and never past the engine's deadline.
func (w *Runner) awaitAgent(ctx context.Context, run engine.Run, deadline time.Time) error {
	if w.Agents == nil {
		return nil
	}
	wait := w.AgentWait
	if wait <= 0 {
		wait = defaultAgentWait
	}
	limit := w.now().Add(wait)
	if deadline.Before(limit) {
		limit = deadline
	}
	interval := w.Interval
	if interval <= 0 {
		interval = runs.DefaultInterval
	}
	for {
		r, err := w.Agents.AgentCurrent(ctx, run.Namespace, run.Agent)
		if err == nil && r.Ready {
			return nil
		}
		left := limit.Sub(w.now())
		if left <= 0 {
			if err != nil {
				return fmt.Errorf("%w: %w", errAgentNotCurrent, err)
			}
			return fmt.Errorf("%w: %s", errAgentNotCurrent, r.Reason)
		}
		if !w.sleep(ctx, min(interval, left)) {
			return ctx.Err()
		}
	}
}

func (w *Runner) sendRetryWait() time.Duration {
	if w.SendRetryWait > 0 {
		return w.SendRetryWait
	}
	return defaultSendRetryWait
}

// sleep waits d on the runner's clock; false when ctx ended first.
func (w *Runner) sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	clock := w.Clock
	if clock == nil {
		clock = runs.WallClock
	}
	select {
	case <-ctx.Done():
		return false
	case <-clock.After(d):
		return true
	}
}

// sayUsage writes UsageAttributed: measured, or why not.
func sayUsage(conds *[]metav1.Condition, u *v1alpha1.Usage, unknown string, generation int64) {
	c := metav1.Condition{Type: v1alpha1.ConditionUsageAttributed, ObservedGeneration: generation,
		Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonMeasured, Message: "usage from the gateway's metrics"}
	if u == nil {
		c.Status, c.Reason, c.Message = metav1.ConditionFalse, v1alpha1.ReasonNotMeasured, unknown
	}
	meta.SetStatusCondition(conds, c)
}

func (w *Runner) patch(ctx context.Context, mt *v1alpha1.TakeCareMaintenance, change func(*v1alpha1.TakeCareMaintenanceStatus) bool) (bool, error) {
	return patchStatus(ctx, w.Client, w.Reader, client.ObjectKeyFromObject(mt), change)
}

// markRunning: the runner starts a Queued maintenance, its waiting reason
// cleared. A maintenance resumed with its task keeps its start: the
// deadline counts from it.
func markRunning(now metav1.Time, traceID string) func(*v1alpha1.TakeCareMaintenanceStatus) bool {
	return func(st *v1alpha1.TakeCareMaintenanceStatus) bool {
		if st.Phase != v1alpha1.RunQueued {
			return false
		}
		if st.StartedAt == nil || !resumed(st) {
			st.StartedAt = &now
		}
		st.Phase, st.Attempts, st.TraceID, st.Reason = v1alpha1.RunRunning, st.Attempts+1, traceID, ""
		return true
	}
}

// resumed says whether a maintenance carries a send from before a
// restart: its task, or the context of a send whose task is not known.
func resumed(st *v1alpha1.TakeCareMaintenanceStatus) bool {
	return st.Engine != nil && st.Engine.TaskID != "" || st.SendContextID != ""
}

// errNotRunning: the maintenance ended meanwhile (the backstop): nothing
// is sent for it.
var errNotRunning = errors.New("the maintenance no longer runs")

// recordSend writes the context of the send about to be made; no send
// without it.
func (w *Runner) recordSend(ctx context.Context, mt *v1alpha1.TakeCareMaintenance, contextID string) error {
	ok, err := w.patch(ctx, mt, recordSend(contextID))
	switch {
	case err != nil:
		return fmt.Errorf("record the send's context: %w", err)
	case !ok:
		return fmt.Errorf("record the send's context: %w", errNotRunning)
	}
	return nil
}

// recordSend records the context of the send about to be made, only while
// the maintenance runs.
func recordSend(contextID string) func(*v1alpha1.TakeCareMaintenanceStatus) bool {
	return func(st *v1alpha1.TakeCareMaintenanceStatus) bool {
		if st.Phase != v1alpha1.RunRunning {
			return false
		}
		st.SendContextID = contextID
		return true
	}
}

// recordTask records the maintenance's task, only while it runs.
func recordTask(kind, agent, taskID string) func(*v1alpha1.TakeCareMaintenanceStatus) bool {
	return func(st *v1alpha1.TakeCareMaintenanceStatus) bool {
		if st.Phase != v1alpha1.RunRunning {
			return false
		}
		st.Engine = &v1alpha1.EngineRun{Kind: kind, Agent: agent, TaskID: taskID}
		return true
	}
}

// recordOutcome: the runner ends a Running maintenance, its start,
// attempts and task kept; an end written meanwhile (the backstop) stands.
func recordOutcome(out v1alpha1.TakeCareMaintenanceStatus, done metav1.Time, traceID string) func(*v1alpha1.TakeCareMaintenanceStatus) bool {
	return func(st *v1alpha1.TakeCareMaintenanceStatus) bool {
		if st.Phase != v1alpha1.RunRunning {
			return false
		}
		next := out
		next.StartedAt, next.Attempts, next.CompletedAt, next.TraceID, next.Engine = st.StartedAt, st.Attempts, &done, traceID, st.Engine
		next.SendContextID = st.SendContextID
		*st = next
		return true
	}
}

// requeueResumed: at a leader's start, a maintenance left Running is
// Queued again, no half status kept but its task, its last send's context
// and its start, so that the run follows that task again, or looks up the
// task of that send before any new one.
func requeueResumed(st *v1alpha1.TakeCareMaintenanceStatus) bool {
	if st.Phase != v1alpha1.RunRunning {
		return false
	}
	next := v1alpha1.TakeCareMaintenanceStatus{Phase: v1alpha1.RunQueued, Attempts: st.Attempts}
	if resumed(st) {
		next.StartedAt, next.Engine, next.SendContextID = st.StartedAt, st.Engine, st.SendContextID
	}
	*st = next
	return true
}
