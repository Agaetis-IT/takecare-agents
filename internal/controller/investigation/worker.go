// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/doc"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/pause"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// Reasons an investigation fails or times out. Each opens the record's
// reason, the engine's words follow.
const (
	ReasonEngineFailed            = "EngineFailed"
	ReasonEngineFailedAfterAnswer = "EngineFailedAfterAnswer"
	ReasonTaskLost                = "TaskLost"
	ReasonNoToolCalled            = "NoToolCalled"
	ReasonTimedOut                = "TimedOut"
	ReasonStartFailed             = "StartFailed"
	ReasonDocMissing              = "DocMissing"
)

// Defaults of the Doc's investigation settings (CRD defaults).
const (
	defaultTimeout = 300 * time.Second
	// maxAttempts: a lost task, or one whose agent called no tool, is
	// started again once (spec 02 §2).
	maxAttempts = 2
	// noToolCalled is why such a run fails.
	noToolCalled = ReasonNoToolCalled + ": the agent answered without calling any tool"
	// defaultGateRetry is how long a record waits when its Doc cannot run.
	defaultGateRetry = 10 * time.Second
)

// Rights the worker adds to the controller's: the Doc's status, for its last
// investigation, and its connectors, for a run's degradation.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecaredocs/status,verbs=patch,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareconnectors,verbs=get;list;watch,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareplatforms,verbs=get;list;watch

// Worker runs the Doc's queued investigations on the engine (spec 02 §2):
// the second and third steps of spec 06 §2, the record making a run and the
// engine running it. It holds the leader's queue, at most the Doc's
// maxConcurrent runs at once, and starts a run only for a Doc that is not
// suspended, Ready and EngineReady; otherwise the record waits Queued, as
// long as it takes, without failing.
//
// The queue is served oldest first, skipping the records of a Doc that
// cannot run in this pass (not runnable, or at maxConcurrent): a blocked
// Doc holds only its own records, in their order. The worker waits (a
// freed slot or GateRetry) only when every queued record is held back; the
// blocked Docs are forgotten when a slot frees and after each wait.
type Worker struct {
	Client client.Client
	// Reader reads a record before the worker patches it, outside the
	// cache (the manager's API reader): a cached copy may not hold the
	// worker's own last write yet. It also reads again a Doc the cache does
	// not hold, and lists the records to resume. Client when nil.
	Reader client.Reader
	// Namespace holds the records: the operator may list them there only.
	Namespace string
	Recorder  recorder.EventRecorder
	Queue     *runs.Queue
	Executor  *runs.Executor
	Tracer    trace.Tracer
	// EngineKind names the engine in the records (EngineRun.Kind).
	EngineKind      string
	EngineNamespace string
	// Phases counts phases reached (takecare_investigations_total).
	Phases *prometheus.CounterVec
	// Confidences counts the confidence of completed answers
	// (takecare_investigations_confidence_total).
	Confidences *prometheus.CounterVec
	// Clock is runs.WallClock when nil.
	Clock runs.Clock
	// GateRetry is how long a record waits when its Doc cannot run.
	GateRetry time.Duration
	// Accounting measures a run's usage and publishes its diagnosis.
	Accounting Accounting
	// Agents gates a new run's send on the agent's current rendering: the
	// engine rolls the agent on a new rendering, and its old pod still
	// reports Ready on its way out. Nil checks nothing. AgentWait bounds
	// the wait (runs.DefaultAgentWait when zero), never past the record's
	// engine deadline; a run never sent fails StartFailed.
	Agents    runs.AgentGate
	AgentWait time.Duration
	// SendRetryWait is the wait, after a send that got no answer, before
	// its task is looked up and, when the engine holds none, the run is
	// sent once more (runs.DefaultSendRetryWait when zero). A run whose
	// sends got no task fails StartFailed, saying so.
	SendRetryWait time.Duration

	wg      sync.WaitGroup
	mu      sync.Mutex
	running map[types.NamespacedName]int // runs in flight, per Doc
	// inFlightRecords holds the records being run: the reconciler may put
	// a record back in the queue while it is still Queued (a status patch
	// of the intake reconciles it), and a record must never run twice.
	inFlightRecords map[types.NamespacedName]bool
	freed           chan struct{}
	// resumed turns true once Start's resume is done (Holds).
	resumed atomic.Bool
	// finishing takes a record Finish hands over, under mu; nil unless
	// Start runs.
	finishing func(types.NamespacedName)
	// posted holds the publications made whose record was not written: taken
	// again, one is recorded and not posted again. Forget removes one.
	posted map[types.NamespacedName]posting
	// docOf remembers the Doc of the records put back because their Doc
	// was blocked; the admission loop alone reads and writes it.
	docOf map[types.NamespacedName]types.NamespacedName
}

// NeedLeaderElection implements manager.LeaderElectionRunnable: the queue
// and the runs are the leader's.
func (*Worker) NeedLeaderElection() bool { return true }

func (w *Worker) clock() runs.Clock {
	if w.Clock == nil {
		return runs.WallClock
	}
	return w.Clock
}

// Start implements manager.Runnable. It resumes the runs a previous leader
// left Running, then takes records from the queue until ctx ends, and waits
// for its runs to stop.
func (w *Worker) Start(ctx context.Context) error {
	w.mu.Lock() // the reconciler may ask InFlight already
	w.running = map[types.NamespacedName]int{}
	w.inFlightRecords = map[types.NamespacedName]bool{}
	w.mu.Unlock()
	w.freed = make(chan struct{}, 1)
	w.docOf = map[types.NamespacedName]types.NamespacedName{}
	if w.GateRetry <= 0 {
		w.GateRetry = defaultGateRetry
	}
	w.mu.Lock()
	w.finishing = func(key types.NamespacedName) {
		w.finishEndedLocked(ctx, run{key: key, resumed: true, unaccounted: v1alpha1.MessageEndNotRecorded})
	}
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.finishing = nil // nothing is added to wg once it is waited for
		w.mu.Unlock()
		w.wg.Wait()
	}()
	if err := w.resume(ctx); err != nil {
		log.FromContext(ctx).Error(err, "resume the running investigations")
	}
	w.resumed.Store(true)
	blocked := map[types.NamespacedName]bool{}
	held := func(k types.NamespacedName) bool {
		d, ok := w.docOf[k]
		return ok && blocked[d]
	}
	for {
		select {
		case <-w.freed:
			clear(blocked)
		default:
		}
		key, ok, err := w.Queue.NextExcept(ctx, held)
		if err != nil {
			return nil //nolint:nilerr // ctx ended: the manager stops
		}
		if ok {
			docKey, wait := w.admit(ctx, key)
			if !wait {
				continue
			}
			if docKey != (types.NamespacedName{}) {
				blocked[docKey] = true
				continue
			}
		}
		// The records this pass put back signaled the queue: only an
		// addition from now on may be a record that can run.
		select {
		case <-w.Queue.Added():
		default:
		}
		select {
		case <-ctx.Done():
			return nil
		case <-w.freed:
		case <-w.Queue.Added():
		case <-w.clock().After(w.GateRetry):
		}
		clear(blocked)
		maps.DeleteFunc(w.docOf, func(k, _ types.NamespacedName) bool { return !w.Queue.Contains(k) })
	}
}

// run is one investigation being driven.
type run struct {
	key     types.NamespacedName
	docKey  types.NamespacedName
	resumed bool
	// unaccounted is why an ended record without its usage has none.
	unaccounted string
}

// still says whether a record is as inv, the one the run took: Running at
// that attempt when resumed, Queued otherwise.
func (r run) still(inv *v1alpha1.TakeCareInvestigation) func(*v1alpha1.TakeCareInvestigation) bool {
	if r.resumed {
		return runningAt(inv.Status.Attempts)
	}
	return in(v1alpha1.PhaseQueued)
}

// admit reads the record and its Doc again and starts the run, or puts the
// record back in the queue; it returns true when the record was put back,
// with its Doc when that Doc is blocked, without one when the caller should
// wait before taking any record (a read error).
func (w *Worker) admit(ctx context.Context, key types.NamespacedName) (types.NamespacedName, bool) {
	logger := log.FromContext(ctx).WithValues("investigation", key.Name)
	delete(w.docOf, key)
	none := types.NamespacedName{}
	if w.InFlight(key) {
		return none, false // already being run: the queue held a stale copy
	}
	var inv v1alpha1.TakeCareInvestigation
	if err := w.Client.Get(ctx, key, &inv); err != nil {
		if apierrors.IsNotFound(err) {
			return none, false
		}
		// A transient read error must not take the record out of the
		// queue: nothing else would put it back before a resync.
		logger.Error(err, "read the investigation")
		w.Queue.Add(key, time.Time{})
		return none, true
	}
	if inv.Status.Phase != v1alpha1.PhaseQueued {
		return none, false
	}
	d, err := w.doc(ctx, &inv)
	if err != nil {
		logger.Error(err, "read the Doc")
		w.Queue.Add(key, inv.CreationTimestamp.Time)
		return none, true
	}
	if d == nil {
		w.failIn(ctx, in(v1alpha1.PhaseQueued), &inv, nil, v1alpha1.PhaseFailed, ReasonDocMissing, "the Doc "+inv.Spec.RoleRef.Name+" no longer exists", "", usageUnknown(usageNeverReachedEngine))
		return none, false
	}
	docKey := client.ObjectKeyFromObject(d)
	if ps := pause.Read(d.Annotations, d.Status.Pause, w.clock().Now()); ps.Honored() {
		// Queued before the pause: it waits for the pause's end (ADR 0023).
		w.Queue.Add(key, inv.CreationTimestamp.Time)
		w.docOf[key] = docKey
		w.waiting(ctx, &inv, ps.Waiting("Doc", d.Name))
		return docKey, true
	}
	if n := w.inFlight(docKey); !runnable(d) || n >= maxConcurrent(d) {
		w.Queue.Add(key, inv.CreationTimestamp.Time)
		w.docOf[key] = docKey
		w.waiting(ctx, &inv, waitingReason(d, n))
		return docKey, true
	}
	w.startRun(ctx, run{key: key, docKey: docKey})
	return none, false
}

// maxReason bounds a record's reason, as the surveys' (a Doc's condition
// message, quoted in a waiting reason, may be long).
const maxReason = 256

// Why a Queued record waits (spec 02 §2), in status.reason.
const (
	ReasonDocNotRunnable = "DocNotRunnable"
	ReasonWaitingForSlot = "WaitingForSlot"
)

// waitingReason says why a record of d waits, its Doc's own words quoted,
// never the alert's.
func waitingReason(d *v1alpha1.TakeCareDoc, running int) string {
	var why string
	ready := meta.FindStatusCondition(d.Status.Conditions, v1alpha1.ConditionReady)
	engineReady := meta.FindStatusCondition(d.Status.Conditions, v1alpha1.ConditionEngineReady)
	switch {
	case d.Spec.Suspend:
		why = fmt.Sprintf("%s: the Doc %s is suspended", ReasonDocNotRunnable, d.Name)
	case equipment.Waiting("Doc", d.Name, d.Status.Conditions) != "":
		// Its agent is not rendered until the equipment list holds its
		// instructions' digest (spec 18 §5.3).
		why = equipment.Waiting("Doc", d.Name, d.Status.Conditions)
	case ready == nil || ready.Status != metav1.ConditionTrue:
		why = fmt.Sprintf("%s: the Doc %s is not Ready (%s)", ReasonDocNotRunnable, d.Name, conditionWords(ready))
	case engineReady == nil || engineReady.Status != metav1.ConditionTrue:
		why = fmt.Sprintf("%s: the Doc %s's agent does not answer (EngineReady %s)", ReasonDocNotRunnable, d.Name, conditionWords(engineReady))
	default:
		why = fmt.Sprintf("%s: the Doc %s runs %d investigation(s), its maxConcurrent", ReasonWaitingForSlot, d.Name, running)
	}
	return cut(why, maxReason)
}

func conditionWords(c *metav1.Condition) string {
	if c == nil {
		return "no condition yet"
	}
	if c.Message == "" {
		return c.Reason
	}
	return c.Reason + ": " + c.Message
}

// cut bounds s to n bytes without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// waiting writes why a Queued record waits, only when it changed: the gate
// retries every GateRetry. markRunning clears it, an end replaces it.
func (w *Worker) waiting(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, why string) {
	if inv.Status.Reason == why {
		return
	}
	if _, err := w.patchIf(ctx, inv, in(v1alpha1.PhaseQueued), func(i *v1alpha1.TakeCareInvestigation) {
		i.Status.Reason = why
	}); err != nil && !errors.Is(err, errMoved) {
		log.FromContext(ctx).Error(err, "record why the investigation waits", "investigation", inv.Name)
	}
}

// runnable: the Doc handles nothing while suspended, and runs nothing while
// its agent does not answer (spec 02, TakeCareDoc status).
func runnable(d *v1alpha1.TakeCareDoc) bool {
	return !d.Spec.Suspend &&
		meta.IsStatusConditionTrue(d.Status.Conditions, v1alpha1.ConditionReady) &&
		meta.IsStatusConditionTrue(d.Status.Conditions, v1alpha1.ConditionEngineReady)
}

func maxConcurrent(d *v1alpha1.TakeCareDoc) int {
	if d.Spec.Investigation.MaxConcurrent > 0 {
		return int(d.Spec.Investigation.MaxConcurrent)
	}
	return 1
}

func timeout(d *v1alpha1.TakeCareDoc) time.Duration {
	if d.Spec.Investigation.Timeout != nil && d.Spec.Investigation.Timeout.Duration > 0 {
		return d.Spec.Investigation.Timeout.Duration
	}
	return defaultTimeout
}

func (w *Worker) inFlight(docKey types.NamespacedName) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.running[docKey]
}

// Holds implements Holder: the record runs here, or the leader's resume is
// not done, in which case it says true for every record.
func (w *Worker) Holds(key types.NamespacedName) bool {
	if w == nil {
		return false
	}
	return !w.resumed.Load() || w.InFlight(key)
}

// InFlight implements Holder: the record runs here.
func (w *Worker) InFlight(key types.NamespacedName) bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inFlightRecords[key]
}

func (w *Worker) startRun(ctx context.Context, r run) {
	w.mu.Lock()
	if w.inFlightRecords[r.key] {
		w.mu.Unlock()
		return
	}
	delete(w.posted, r.key) // of an earlier record of its name
	w.inFlightRecords[r.key] = true
	w.running[r.docKey]++
	w.mu.Unlock()
	w.wg.Go(func() {
		defer func() {
			w.mu.Lock()
			w.running[r.docKey]--
			delete(w.inFlightRecords, r.key)
			w.mu.Unlock()
			select {
			case w.freed <- struct{}{}:
			default:
			}
		}()
		if err := w.drive(ctx, r); err != nil && ctx.Err() == nil {
			log.FromContext(ctx).Error(err, "drive the investigation", "investigation", r.key.Name)
		}
	})
}

// Finish implements Holder: a completed record left unpublished, its end
// written but the write's answer lost, is taken as at a leader's start. One
// whose publication is refused for its size is left as it is.
func (w *Worker) Finish(key types.NamespacedName) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finishing != nil && !w.posted[key].full {
		w.finishing(key)
	}
}

// finishEndedLocked does what is left undone of an ended record, held meanwhile
// so that only one does; it takes no slot of the Doc. The caller has mu.
func (w *Worker) finishEndedLocked(ctx context.Context, r run) {
	if w.inFlightRecords[r.key] {
		return
	}
	w.inFlightRecords[r.key] = true
	w.wg.Go(func() {
		defer func() {
			w.mu.Lock()
			delete(w.inFlightRecords, r.key)
			w.mu.Unlock()
		}()
		var inv v1alpha1.TakeCareInvestigation
		if _, err := w.take(ctx, r, &inv); client.IgnoreNotFound(err) != nil && ctx.Err() == nil {
			log.FromContext(ctx).Error(err, "finish the ended investigation", "investigation", r.key.Name)
		}
	})
}

// resume follows again the runs a previous leader left Running: by their
// task ID when it was recorded, the engine telling whether it still knows
// the task; a run without a task ID may or may not have been sent, and is
// treated as lost. It also does what that leader left undone of the runs it
// ended, their usage or their publication, on the records read afresh
// (take). The API server lists them: the cache may still show Queued one
// that leader ran, which nothing would take up later. The cache's list is
// better than none when that one fails.
func (w *Worker) resume(ctx context.Context) error {
	list, err := runs.ListToResume[v1alpha1.TakeCareInvestigationList](ctx, w.reader(), w.Client, w.Namespace)
	if err != nil {
		return fmt.Errorf("list investigations: %w", err)
	}
	for i := range list.Items {
		inv := &list.Items[i]
		if inv.Spec.RoleRef.Kind != v1alpha1.KindTakeCareDoc {
			continue
		}
		r := run{
			key:     client.ObjectKeyFromObject(inv),
			docKey:  types.NamespacedName{Namespace: inv.Namespace, Name: inv.Spec.RoleRef.Name},
			resumed: true, unaccounted: usageRestartedBeforeRead,
		}
		switch {
		case inv.Status.Phase == v1alpha1.PhaseRunning:
			w.startRun(ctx, r)
		case endedUnaccounted(inv), unpublished(inv):
			w.mu.Lock()
			w.finishEndedLocked(ctx, r)
			w.mu.Unlock()
		}
	}
	return nil
}

// sayUnaccounted says the usage unknown, and why, when a run's end was
// written and its usage was not: its start snapshot is gone. A usage
// written meanwhile stands, and inv is then the record that holds it.
func (w *Worker) sayUnaccounted(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, why string) {
	if !endedUnaccounted(inv) {
		return
	}
	updated, err := w.patchIf(ctx, inv, endedUnaccounted, usageUnknown(why))
	if err != nil && !errors.Is(err, errMoved) {
		log.FromContext(ctx).Error(err, "record the unknown usage", "investigation", inv.Name)
		return
	}
	if updated.UID != inv.UID {
		return // another record of its name
	}
	*inv = updated
}

// unpublished: a completed run whose publication was not recorded.
func unpublished(inv *v1alpha1.TakeCareInvestigation) bool {
	return inv.Status.Phase == v1alpha1.PhaseCompleted && inv.Status.Published == nil
}

// endedUnaccounted: a run's end without the usage condition.
func endedUnaccounted(inv *v1alpha1.TakeCareInvestigation) bool {
	switch inv.Status.Phase {
	case v1alpha1.PhaseCompleted, v1alpha1.PhaseFailed, v1alpha1.PhaseTimedOut:
		return meta.FindStatusCondition(inv.Status.Conditions, ConditionUsageAttributed) == nil
	}
	return false
}

// republish publishes a record a previous leader completed and did not
// publish. The root span was lost with that leader: the publication's span
// is a child under the recorded trace, with the resumed event, like a
// resumed run's.
func (w *Worker) republish(ctx context.Context, inv *v1alpha1.TakeCareInvestigation) {
	d, err := w.doc(ctx, inv)
	if err != nil {
		log.FromContext(ctx).Error(err, "read the Doc to publish", "investigation", inv.Name)
		return
	}
	if d == nil {
		w.statusOnly(ctx, inv, "status only: the Doc no longer exists")
		return
	}
	ctx, span := w.span(ctx, inv, d, true)
	defer span.End()
	w.publish(ctx, inv, d, span, nil)
}

// take reads the record a run starts from. A resumed one is read from the
// API server: the previous leader may have written since resume's list. When
// that leader ended it, only what it left undone is done, and take returns
// true.
func (w *Worker) take(ctx context.Context, r run, inv *v1alpha1.TakeCareInvestigation) (bool, error) {
	if !r.resumed {
		return false, w.read(ctx, w.Client, r.key, inv)
	}
	if err := w.read(ctx, w.reader(), r.key, inv); err != nil {
		return false, err
	}
	if inv.Status.Phase == v1alpha1.PhaseRunning {
		return false, nil
	}
	w.sayUnaccounted(ctx, inv, r.unaccounted)
	if unpublished(inv) {
		w.republish(ctx, inv)
	}
	return true, nil
}

// drive runs one investigation to its end: start (or resume), follow,
// retry a lost task once within the record's timeout, and record the end.
// When ctx ends (the operator stops), it leaves the record Running for the
// next leader to resume.
func (w *Worker) drive(ctx context.Context, r run) error {
	var inv v1alpha1.TakeCareInvestigation
	if ended, err := w.take(ctx, r, &inv); err != nil || ended {
		return client.IgnoreNotFound(err)
	}
	// Before the record is Running it is out of the queue: anything that
	// stops the run there puts it back, or it would never run.
	requeue := func(err error) error {
		if !r.resumed {
			w.Queue.Add(r.key, inv.CreationTimestamp.Time)
		}
		return err
	}
	d, err := w.doc(ctx, &inv)
	if err != nil {
		return requeue(err)
	}
	if d == nil {
		w.failIn(ctx, r.still(&inv), &inv, nil, v1alpha1.PhaseFailed, ReasonDocMissing, "the Doc "+inv.Spec.RoleRef.Name+" no longer exists", "", usageUnknown(usageNeverReachedEngine))
		return nil
	}
	gatewayURL, err := w.gatewayURL(ctx)
	if err != nil {
		return requeue(err)
	}
	ctx, span := w.span(ctx, &inv, d, r.resumed)
	if !r.resumed {
		switch err := w.markRunning(ctx, &inv, d, span); {
		case errors.Is(err, errMoved):
			// Taken or ended since it was queued: nothing runs here, and
			// the span, never ended, is not exported.
			return nil
		case err != nil:
			span.End()
			return requeue(err)
		}
	}
	defer span.End()
	// The usage's start snapshot, and the grouped alerts the run's message
	// carries (unknown for a resumed run).
	m := w.startMeter(ctx, d, r.resumed)
	var sent map[string]bool
	if !r.resumed {
		sent = doc.Sent(&inv)
	}
	started := inv.CreationTimestamp.Time
	if inv.Status.StartedAt != nil {
		started = inv.Status.StartedAt.Time
	}
	limit := runs.EngineDeadline(started, timeout(d))
	run, err := doc.Run(d, &inv, w.EngineNamespace, gatewayURL)
	if err != nil {
		return err
	}
	run.ToolUse = w.givenTools(ctx, d, inv.Status.Degraded)
	var out runs.Outcome
	taskID := ""
	if inv.Status.Engine != nil {
		taskID = inv.Status.Engine.TaskID
	}
	switch {
	case r.resumed && taskID != "":
		out, err = w.Executor.Follow(ctx, run, taskID, limit)
	case r.resumed:
		out = runs.Outcome{Outcome: engine.OutcomeLost, Reason: "the operator stopped before the task ID was recorded"}
	default:
		await := runs.AgentAwait{Gate: w.Agents, Wait: w.AgentWait, Interval: w.Executor.Interval, Clock: w.clock()}
		if err = await.Await(ctx, run.Namespace, run.Agent, limit); err == nil {
			out, err = runs.Sender{Executor: w.Executor, RetryWait: w.SendRetryWait, ResendNotSent: true}.Send(ctx, run, limit, w.recorder(&inv))
		}
	}
	for err == nil && startsAgain(out) != "" &&
		inv.Status.Attempts < maxAttempts && w.clock().Now().Before(limit) {
		if inv, err = w.patchIf(ctx, &inv, runningAt(inv.Status.Attempts), func(i *v1alpha1.TakeCareInvestigation) {
			i.Status.Attempts++
			if i.Status.Engine != nil {
				i.Status.Engine.TaskID = ""
			}
		}); errors.Is(err, errMoved) {
			return nil // ended or retried meanwhile: not started again
		} else if err != nil {
			return err
		}
		span.AddEvent(semconv.EventInvestigationRetried, trace.WithAttributes(attribute.Int(semconv.RunAttempt, int(inv.Status.Attempts)), attribute.String("reason", startsAgain(out))))
		out, err = w.Executor.Execute(ctx, run, limit, w.recorder(&inv))
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil // the next leader resumes the run
		}
		// A record that moved on before its task was recorded refuses this
		// end too.
		w.notStarted(ctx, &inv, d, span, m, err)
		return nil
	}
	ended := w.finish(ctx, &inv, d, span, out)
	if ended == nil {
		return nil
	}
	ended = w.account(ctx, ended, d, m)
	if ended.Status.Phase == v1alpha1.PhaseCompleted {
		w.publish(ctx, ended, d, span, sent)
	}
	return nil
}

// startsAgain is why a run that ended so is started again, "" when it is
// not: its task was lost, or its agent called no tool.
func startsAgain(out runs.Outcome) string {
	switch {
	case out.TimedOut:
		return ""
	case out.NoToolCall:
		return noToolCalled
	case out.Outcome == engine.OutcomeLost:
		return ReasonTaskLost + ": " + out.Reason
	}
	return ""
}

// notStarted ends a run whose send failed. Its usage is measured when an
// earlier attempt may have used the model; otherwise there is none.
func (w *Worker) notStarted(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, d *v1alpha1.TakeCareDoc, span trace.Span, m *meter, err error) {
	if inv.Status.Attempts < 2 {
		w.fail(ctx, inv, span, v1alpha1.PhaseFailed, ReasonStartFailed, err.Error(), "", usageUnknown(usageNeverReachedEngine))
		return
	}
	if ended := w.fail(ctx, inv, span, v1alpha1.PhaseFailed, ReasonStartFailed, err.Error(), ""); ended != nil {
		w.account(ctx, ended, d, m)
	}
}

// read gets the record from c, into an empty inv (a field the answer leaves
// out would keep its value), retrying a transient error until ctx ends: a
// record left unread would stay Queued out of the queue, or Running with
// nobody following it until the next leader.
func (w *Worker) read(ctx context.Context, c client.Reader, key types.NamespacedName, inv *v1alpha1.TakeCareInvestigation) error {
	for {
		*inv = v1alpha1.TakeCareInvestigation{}
		err := c.Get(ctx, key, inv)
		if err == nil || apierrors.IsNotFound(err) {
			return err
		}
		log.FromContext(ctx).Error(err, "read the investigation, retrying", "investigation", key.Name)
		select {
		case <-ctx.Done():
			return fmt.Errorf("read investigation %s: %w", key.Name, ctx.Err())
		case <-w.clock().After(w.GateRetry):
		}
	}
}

// recorder writes the task ID into the record before the task is followed,
// while the record is still Running at the attempt that sent it (errMoved
// otherwise: the task is not followed).
func (w *Worker) recorder(inv *v1alpha1.TakeCareInvestigation) runs.Recorder {
	of := inv.DeepCopy() // that attempt, whatever inv becomes
	return func(ctx context.Context, taskID string) error {
		_, err := w.patchIf(ctx, of, runningAt(of.Status.Attempts), func(i *v1alpha1.TakeCareInvestigation) {
			if i.Status.Engine == nil {
				i.Status.Engine = &v1alpha1.EngineRun{}
			}
			i.Status.Engine.TaskID = taskID
		})
		return err
	}
}

// markRunning writes the start of the run in one patch: phase, start,
// attempt, engine, trace and degradation. Only a Queued record starts
// (errMoved otherwise): a resumed run, already Running, is not marked
// again.
func (w *Worker) markRunning(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, d *v1alpha1.TakeCareDoc, span trace.Span) error {
	degraded, err := w.degradation(ctx, d)
	if err != nil {
		return err
	}
	if degraded != nil {
		span.SetAttributes(attribute.StringSlice(semconv.DegradedConnectors, degraded.Connectors), attribute.String(semconv.DegradedReason, degraded.Reason))
	}
	now := metav1.NewTime(w.clock().Now())
	updated, err := w.patchIf(ctx, inv, in(v1alpha1.PhaseQueued), func(i *v1alpha1.TakeCareInvestigation) {
		i.Status.Phase = v1alpha1.PhaseRunning
		i.Status.Reason = ""
		i.Status.StartedAt = &now
		i.Status.Attempts = 1
		i.Status.Engine = &v1alpha1.EngineRun{Kind: w.EngineKind, Agent: doc.AgentName(d)}
		i.Status.TraceID = span.SpanContext().TraceID().String()
		i.Status.Degraded = degraded
	})
	if err != nil {
		return err
	}
	*inv = updated
	w.count(inv, v1alpha1.PhaseRunning)
	span.AddEvent(semconv.EventInvestigationStarted, trace.WithAttributes(attribute.Int(semconv.RunAttempt, 1)))
	return nil
}

// finish records how the run ended, and returns the record as written (nil
// when it could not be written). A failure after an answer keeps the text
// in status.diagnosis, never published (spec 02 §2).
func (w *Worker) finish(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, d *v1alpha1.TakeCareDoc, span trace.Span, out runs.Outcome) *v1alpha1.TakeCareInvestigation {
	span.SetAttributes(attribute.String(semconv.RunOutcome, out.Label()))
	switch {
	case out.TimedOut:
		reason := ReasonTimedOut + ": " + out.Reason + " (cancellation: " + string(out.Cancel) + ")"
		return w.fail(ctx, inv, span, v1alpha1.PhaseTimedOut, ReasonTimedOut, reason, "")
	case out.NoToolCall:
		return w.fail(ctx, inv, span, v1alpha1.PhaseFailed, ReasonNoToolCalled, noToolCalled, out.Text)
	case out.Outcome == engine.OutcomeCompleted:
		if out.CallsUnread != "" || out.CallsPartial {
			log.FromContext(ctx).Info("whether the agent called a tool could not be checked: its answer is taken as it is", "investigation", inv.Name, "task", out.TaskID)
		}
		now := metav1.NewTime(w.clock().Now()).Rfc3339Copy() // as stored
		// The confidence is measured only: publication does not depend on it.
		confidence, capped := doc.Confidence(out.Text, inv.Spec.Alert, d.Status.BlindSpots)
		updated, err := w.end(ctx, inv, runningAt(inv.Status.Attempts), func(i *v1alpha1.TakeCareInvestigation) {
			i.Status.Phase = v1alpha1.PhaseCompleted
			i.Status.Reason = ""
			i.Status.CompletedAt = &now
			i.Status.Diagnosis = out.Text
			i.Status.Confidence = confidence
			i.Status.ConfidenceCapped = capped
		})
		if err != nil {
			if !errors.Is(err, errMoved) { // an end written meanwhile stands
				log.FromContext(ctx).Error(err, "record the completed investigation", "investigation", inv.Name)
			}
			return nil
		}
		w.count(&updated, v1alpha1.PhaseCompleted)
		level := strings.ToLower(string(confidence))
		span.SetAttributes(attribute.String(semconv.Confidence, level))
		if w.Confidences != nil {
			w.Confidences.WithLabelValues(updated.Spec.RoleRef.Kind, level).Inc()
		}
		span.AddEvent(semconv.EventInvestigationCompleted)
		w.lastInvestigation(ctx, d, &updated)
		return &updated
	case out.Outcome == engine.OutcomeFailedAfterAnswer:
		return w.fail(ctx, inv, span, v1alpha1.PhaseFailed, ReasonEngineFailedAfterAnswer, out.Reason, out.Text)
	case out.Outcome == engine.OutcomeLost:
		return w.fail(ctx, inv, span, v1alpha1.PhaseFailed, ReasonTaskLost, out.Reason+fmt.Sprintf(" (after %d attempts)", inv.Status.Attempts), "")
	default:
		return w.fail(ctx, inv, span, v1alpha1.PhaseFailed, ReasonEngineFailed, out.Reason, "")
	}
}

// fail ends a record still Running at the run's attempt (failIn).
func (w *Worker) fail(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, span trace.Span, phase v1alpha1.RunPhase, token, detail, text string, also ...func(*v1alpha1.TakeCareInvestigation)) *v1alpha1.TakeCareInvestigation {
	return w.failIn(ctx, runningAt(inv.Status.Attempts), inv, span, phase, token, detail, text, also...)
}

// failIn ends in phase a record that still is, with a reason opened by its
// token, and a warning event: a failed run publishes nothing (spec 02 §4).
// It returns the record as written, nil when it was not: the write failed,
// or the record was taken or ended meanwhile, and that stands.
// also changes the same patch: the ends that never measure the usage say so.
func (w *Worker) failIn(ctx context.Context, still func(*v1alpha1.TakeCareInvestigation) bool, inv *v1alpha1.TakeCareInvestigation, span trace.Span, phase v1alpha1.RunPhase, token, detail, text string, also ...func(*v1alpha1.TakeCareInvestigation)) *v1alpha1.TakeCareInvestigation {
	reason := detail
	if !strings.HasPrefix(reason, token) {
		reason = token + ": " + detail
	}
	now := metav1.NewTime(w.clock().Now()).Rfc3339Copy() // as stored
	updated, err := w.end(ctx, inv, still, func(i *v1alpha1.TakeCareInvestigation) {
		i.Status.Phase = phase
		i.Status.Reason = reason
		i.Status.CompletedAt = &now
		if text != "" {
			i.Status.Diagnosis = text
		}
		for _, change := range also {
			change(i)
		}
	})
	if err != nil {
		if !errors.Is(err, errMoved) {
			log.FromContext(ctx).Error(err, "record the failed investigation", "investigation", inv.Name)
		}
		return nil
	}
	w.count(&updated, phase)
	w.Recorder.Eventf(&updated, nil, corev1.EventTypeWarning, token, "Run", "%s", reason)
	if span != nil {
		span.SetStatus(codes.Error, token)
		span.AddEvent(semconv.EventInvestigationCompleted, trace.WithAttributes(attribute.String("reason", token)))
	}
	if d, err := w.doc(ctx, &updated); err == nil && d != nil {
		w.lastInvestigation(ctx, d, &updated)
	}
	return &updated
}

// A run's end is written at most endTries times, endRetry apart.
const (
	endTries = 4
	endRetry = 2 * time.Second
)

// end is patchIf for a run's end, tried again when it fails. A write that
// failed may have been applied, its answer lost: a record that moved on
// meanwhile holds this end when the change leaves it as it is.
func (w *Worker) end(ctx context.Context, of *v1alpha1.TakeCareInvestigation, still func(*v1alpha1.TakeCareInvestigation) bool, change func(*v1alpha1.TakeCareInvestigation)) (v1alpha1.TakeCareInvestigation, error) {
	for try := 1; ; try++ {
		inv, err := w.patchIf(ctx, of, still, change)
		if try > 1 && errors.Is(err, errMoved) && inv.UID == of.UID {
			again := inv.DeepCopy()
			if change(again); equality.Semantic.DeepEqual(again.Status, inv.Status) {
				return inv, nil
			}
		}
		if err == nil || errors.Is(err, errMoved) || apierrors.IsNotFound(err) || try == endTries {
			return inv, err
		}
		select {
		case <-ctx.Done():
			return inv, err
		case <-w.clock().After(min(w.GateRetry, endRetry)):
		}
	}
}

// span opens the root span invoke_agent doc, backdated to the record's
// creation (the alert's acceptance, spec 02 §6). A resumed run cannot reopen
// the root span, lost with the previous leader: it opens a child under the
// recorded trace ID, with the same attributes and an event saying so.
func (w *Worker) span(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, d *v1alpha1.TakeCareDoc, resumed bool) (context.Context, trace.Span) {
	attrs := []attribute.KeyValue{
		attribute.String(semconv.GenAIOperationName, semconv.OperationInvokeAgent),
		attribute.String(semconv.GenAIAgentName, doc.Kind),
		attribute.String(semconv.GenAIAgentID, string(d.UID)),
		attribute.String(semconv.GenAIConversationID, inv.Name),
		attribute.String(semconv.Role, doc.Kind),
		attribute.String(semconv.Level, string(inv.Spec.Level)),
		attribute.String(semconv.AlertName, inv.Spec.Alert.Name),
		attribute.String(semconv.AlertFingerprint, inv.Spec.Alert.Fingerprint),
	}
	if p, m := w.model(ctx, d); m != "" {
		attrs = append(attrs, attribute.String(semconv.GenAIProviderName, p), attribute.String(semconv.GenAIRequestModel, m))
	}
	opts := make([]trace.SpanStartOption, 0, 4)
	opts = append(opts, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
	if resumed {
		if parent, ok := recordedParent(inv.Status.TraceID); ok {
			ctx = trace.ContextWithRemoteSpanContext(ctx, parent)
		}
		ctx, span := w.Tracer.Start(ctx, semconv.OperationInvokeAgent+" "+doc.Kind, opts...)
		span.AddEvent(semconv.EventInvestigationResumed)
		return ctx, span
	}
	opts = append(opts, trace.WithTimestamp(inv.CreationTimestamp.Time), trace.WithNewRoot())
	ctx, span := w.Tracer.Start(ctx, semconv.OperationInvokeAgent+" "+doc.Kind, opts...)
	span.AddEvent(semconv.EventAlertAccepted, trace.WithTimestamp(inv.CreationTimestamp.Time))
	return ctx, span
}

// recordedParent is the remote parent of a resumed run's span: the recorded
// trace ID, and a span ID derived from it that stands for the lost root.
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

// degradation lists the Doc's bound connectors that are not Ready when the
// run starts: the run goes on without them and says so (issue #10).
func (w *Worker) degradation(ctx context.Context, d *v1alpha1.TakeCareDoc) (*v1alpha1.Degradation, error) {
	c := d.Spec.Connectors
	var down []string
	for _, name := range slices.Concat(c.Cluster, c.Metrics, c.Knowledge, c.Changes, c.Tickets, c.Cloud, c.Map) {
		if slices.Contains(down, name) {
			continue
		}
		var conn v1alpha1.TakeCareConnector
		err := w.Client.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: name}, &conn)
		switch {
		case apierrors.IsNotFound(err):
			down = append(down, name)
		case err != nil:
			return nil, fmt.Errorf("read connector %s: %w", name, err)
		case !meta.IsStatusConditionTrue(conn.Status.Conditions, v1alpha1.ConditionReady):
			down = append(down, name)
		}
	}
	if len(down) == 0 {
		return nil, nil
	}
	slices.Sort(down)
	return &v1alpha1.Degradation{Connectors: down, Reason: "not ready when the run started: " + strings.Join(down, ", ")}, nil
}

// givenTools says whether the Doc's agent is given a tool, as the Doc's
// controller renders it, by a connector that was Ready when the run
// started (degraded is what the record says of it, and the publication's
// "Degraded" line); false, which turns the check of its calls off, when
// that cannot be read.
func (w *Worker) givenTools(ctx context.Context, d *v1alpha1.TakeCareDoc, degraded *v1alpha1.Degradation) bool {
	c := d.Spec.Connectors
	names := slices.Concat(c.Cluster, c.Metrics, c.Knowledge, c.Changes, c.Tickets, c.Cloud, c.Map)
	if degraded != nil {
		names = slices.DeleteFunc(names, func(n string) bool { return slices.Contains(degraded.Connectors, n) })
	}
	if len(names) == 0 {
		return false
	}
	res, err := equipment.Equip(ctx, w.Client, v1alpha1.EquipmentRoleDoc, "", d.Namespace, names)
	for i := 0; err == nil && i < len(names); i++ {
		var conn v1alpha1.TakeCareConnector
		err = client.IgnoreNotFound(w.Client.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: names[i]}, &conn))
		if read, _ := roleagent.Tools(&conn, d.Spec.ContentTools); len(read) > 0 && !res.LeftOut(names[i]) {
			return true
		}
	}
	if err != nil {
		log.FromContext(ctx).Error(err, "read the Doc's tools: whether its agent calls one is not checked", "doc", d.Name)
	}
	return false
}

// errMoved: the record is no longer as a change was decided on; nothing was
// written, and what was written meanwhile stands.
var errMoved = errors.New("the investigation moved on meanwhile")

// in says whether a record is in phase.
func in(phase v1alpha1.RunPhase) func(*v1alpha1.TakeCareInvestigation) bool {
	return func(i *v1alpha1.TakeCareInvestigation) bool { return i.Status.Phase == phase }
}

// runningAt says whether a record is Running at that attempt.
func runningAt(attempt int32) func(*v1alpha1.TakeCareInvestigation) bool {
	return func(i *v1alpha1.TakeCareInvestigation) bool {
		return i.Status.Phase == v1alpha1.PhaseRunning && i.Status.Attempts == attempt
	}
}

// patchIf applies change to the status of of, the record it was decided on,
// read afresh outside the cache: it must be that very record, not another
// of its name, and still be so, errMoved otherwise, with the record as
// read. It writes a merge patch of the fields it changes only (the intake
// folds alerts in concurrently), with the resourceVersion it was computed
// from: a write in between is a conflict, and the change is applied again
// to a new read. A cached read could miss the worker's own last write, and
// an increment from it would undo that write.
func (w *Worker) patchIf(ctx context.Context, of *v1alpha1.TakeCareInvestigation, still func(*v1alpha1.TakeCareInvestigation) bool, change func(*v1alpha1.TakeCareInvestigation)) (v1alpha1.TakeCareInvestigation, error) {
	key, uid := client.ObjectKeyFromObject(of), of.UID
	var inv v1alpha1.TakeCareInvestigation
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		inv = v1alpha1.TakeCareInvestigation{}
		if err := w.reader().Get(ctx, key, &inv); err != nil {
			return fmt.Errorf("read investigation %s: %w", key.Name, err)
		}
		if inv.UID != uid || !still(&inv) {
			return errMoved
		}
		before := inv.DeepCopy()
		change(&inv)
		inv.Status.ObservedGeneration = inv.Generation
		if err := w.Client.Status().Patch(ctx, &inv, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return fmt.Errorf("update status of %s: %w", key.Name, err)
		}
		return nil
	})
	return inv, err
}

func (w *Worker) reader() client.Reader {
	if w.Reader == nil {
		return w.Client
	}
	return w.Reader
}

func (w *Worker) count(inv *v1alpha1.TakeCareInvestigation, phase v1alpha1.RunPhase) {
	if w.Phases != nil {
		w.Phases.WithLabelValues(inv.Spec.RoleRef.Kind, string(phase)).Inc()
	}
}

// lastInvestigation records the record on the Doc's status.
func (w *Worker) lastInvestigation(ctx context.Context, d *v1alpha1.TakeCareDoc, inv *v1alpha1.TakeCareInvestigation) {
	before := d.DeepCopy()
	d.Status.LastInvestigation = inv.Name
	d.Status.LastInvestigationTime = inv.Status.CompletedAt
	if err := w.Client.Status().Patch(ctx, d, client.MergeFrom(before)); err != nil {
		log.FromContext(ctx).Error(err, "record the last investigation on the Doc", "doc", d.Name)
	}
}

// doc reads the record's Doc, nil when it does not exist: a record ends for
// good on that, and the cache may not hold a new Doc yet, so the API server
// says it.
func (w *Worker) doc(ctx context.Context, inv *v1alpha1.TakeCareInvestigation) (*v1alpha1.TakeCareDoc, error) {
	var d v1alpha1.TakeCareDoc
	key := client.ObjectKey{Namespace: inv.Namespace, Name: inv.Spec.RoleRef.Name}
	err := w.Client.Get(ctx, key, &d)
	if apierrors.IsNotFound(err) {
		err = w.reader().Get(ctx, key, &d)
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read Doc %s: %w", inv.Spec.RoleRef.Name, err)
	}
	return &d, nil
}

// errNoGateway: the platform has no gateway URL yet; the Doc would not be
// EngineReady either.
var errNoGateway = errors.New("the platform's gateway URL is not known")

func (w *Worker) platform(ctx context.Context) (*v1alpha1.TakeCarePlatform, error) {
	var list v1alpha1.TakeCarePlatformList
	if err := w.Client.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list platforms: %w", err)
	}
	if len(list.Items) == 0 {
		return nil, nil
	}
	slices.SortFunc(list.Items, func(a, b v1alpha1.TakeCarePlatform) int { return strings.Compare(a.Name, b.Name) })
	return &list.Items[0], nil
}

func (w *Worker) gatewayURL(ctx context.Context) (string, error) {
	p, err := w.platform(ctx)
	if err != nil {
		return "", err
	}
	if p == nil || p.Status.GatewayURL == "" {
		return "", errNoGateway
	}
	return p.Status.GatewayURL, nil
}

// model returns the provider and model the Doc runs on, for the span.
func (w *Worker) model(ctx context.Context, d *v1alpha1.TakeCareDoc) (provider, model string) {
	p, err := w.platform(ctx)
	if err != nil || p == nil || len(p.Spec.Models) == 0 {
		return "", ""
	}
	name := p.Spec.Models[0].Name
	if d.Spec.Model != nil {
		name = d.Spec.Model.Name
	}
	for _, m := range p.Spec.Models {
		if m.Name == name {
			return m.Provider, m.Model
		}
	}
	return "", ""
}
