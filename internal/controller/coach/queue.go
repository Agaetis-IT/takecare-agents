// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/pause"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// Why a review waits: status.reason while it is Queued (spec 19 §3.3).
const (
	ReasonCoachBusy = "CoachBusy"
	ReasonQueueFull = "QueueFull"
	// ReasonNoRunner: this version of the operator has no runner.
	ReasonNoRunner = "NotImplemented"
)

// Why a review never starts.
const (
	reasonBadCoachName = "coachRef.name is not the name of a Coach"
	reasonDeleted      = "the review was deleted before it started"
	reasonNoOwner      = "the review has no owner and is not a new on-demand one: only its Coach makes such a review"
	reasonNotOurs      = "the review's reference to its Coach is not one the operator writes"
)

const messageNoRunner = ReasonNoRunner + ": this version does not run peak reviews yet; the review stays queued for the one that does"

const (
	// defaultTimeout is reviews.timeout's default.
	defaultTimeout = 15 * time.Minute
	// maxTimeout is the longest reviews.timeout the API takes.
	maxTimeout = 2 * time.Hour
	// queuedResync: a Queued review is looked at again this often, so that
	// one that left the queue without running is put back.
	queuedResync = time.Minute
	// fullRetry: a review the full queue refused is tried again this often.
	fullRetry = 30 * time.Second
	// backstopGrace: the cancellation's bound (10 s) and a margin.
	backstopGrace = 40 * time.Second
	maxReason     = 256
)

// Holder is the runner as the queuer sees it: whether it holds a review.
type Holder interface {
	Holds(key types.NamespacedName) bool
}

// ReviewQueuer feeds the runner: a review with no phase is Queued at once,
// owned by its Coach when it was made by hand, and goes into the queue; a
// Queued one is looked at again every minute; a Running one nobody holds
// is ended past its bound (the backstop, spec 19 §9).
type ReviewQueuer struct {
	client.Client
	// Reader reads a review and its Coach before a write, outside the
	// cache; Client when nil.
	Reader   client.Reader
	Queue    *runs.Queue
	Recorder recorder.EventRecorder
	// Runs says which reviews the runner holds. Nil without a runner, as
	// in this version (lot CO3 brings it): a review stays Queued, saying
	// so, and none enters the queue.
	Runs Holder
	// ScrapeWait is the runner's; the backstop's bound counts it.
	ScrapeWait time.Duration
	Now        func() time.Time

	mu sync.Mutex
	// full holds the Coaches told that the queue is full: said once, until
	// it has room again.
	full map[types.NamespacedName]bool
}

// Reconcile queues one review, or ends one nobody runs.
func (q *ReviewQueuer) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var rv v1alpha1.TakeCarePeakReview
	if err := q.Get(ctx, req.NamespacedName, &rv); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	switch rv.Status.Phase {
	case "", v1alpha1.RunQueued:
		if !rv.DeletionTimestamp.IsZero() {
			// Ended, so that one a finalizer keeps holds no trigger back.
			return ctrl.Result{}, client.IgnoreNotFound(q.refuse(ctx, &rv, reasonDeleted))
		}
		c, err := q.adopt(ctx, &rv)
		if err != nil || c == nil {
			return ctrl.Result{}, err
		}
		if _, err := patchStatus(ctx, q.Client, q.reader(), req.NamespacedName, setQueued); err != nil {
			return ctrl.Result{}, err
		}
		return q.enqueue(ctx, &rv, c)
	case v1alpha1.RunRunning:
		return q.backstop(ctx, &rv)
	}
	return ctrl.Result{}, nil
}

// adopt reads a waiting review's Coach, nil when the review has none and
// was ended for it: its Coach does not exist or is being deleted, the
// review is another object's, or nobody's and not fresh (spec 19 §7), or
// it asks for another level than its Coach's. A review made by hand gets
// its Coach's controller reference, once: a controller already set, another
// Coach's included, is never replaced. The lock on the version read makes
// that hold against a write in between.
func (q *ReviewQueuer) adopt(ctx context.Context, rv *v1alpha1.TakeCarePeakReview) (*v1alpha1.TakeCareCoach, error) {
	name := rv.Spec.CoachRef.Name
	if len(validation.IsDNS1123Subdomain(name)) > 0 {
		// Never sent: the API client refuses some of these names itself, and
		// the review would be tried again for good.
		return nil, q.refuse(ctx, rv, reasonBadCoachName)
	}
	var c v1alpha1.TakeCareCoach
	reason := ""
	switch err := q.reader().Get(ctx, types.NamespacedName{Namespace: rv.Namespace, Name: name}, &c); {
	case apierrors.IsNotFound(err):
		reason = fmt.Sprintf("the Coach %s does not exist", name)
	case err != nil:
		return nil, fmt.Errorf("read the Coach of peak review %s: %w", rv.Name, err)
	case !c.DeletionTimestamp.IsZero():
		reason = fmt.Sprintf("the Coach %s is being deleted", name)
	default:
		owner, lvl := metav1.GetControllerOf(rv), level(&c, &status{})
		switch {
		case owner != nil && owner.UID != c.UID:
			// Any text can stand there: quoted and cut.
			reason = fmt.Sprintf("the review belongs to another object, %.63q %.63q, and names the Coach %s", owner.Kind, owner.Name, name)
		case owner != nil && !controls(c.UID, rv):
			reason = reasonNotOurs
		case owner == nil && !fresh(rv):
			reason = reasonNoOwner
		case rv.Spec.Level != "" && rv.Spec.Level != lvl:
			reason = fmt.Sprintf("the review asks for the %s level and its Coach works at the %s level", rv.Spec.Level, lvl)
		}
	}
	if reason != "" {
		return nil, q.refuse(ctx, rv, reason)
	}
	if metav1.GetControllerOf(rv) == nil {
		before := rv.DeepCopy()
		// A plain reference to the Coach becomes its controller reference.
		rv.OwnerReferences = append(slices.DeleteFunc(rv.OwnerReferences, func(o metav1.OwnerReference) bool { return o.UID == c.UID }),
			*metav1.NewControllerRef(&c, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareCoach)))
		if err := q.Patch(ctx, rv, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return nil, fmt.Errorf("set the owner of peak review %s: %w", rv.Name, err)
		}
	}
	return &c, nil
}

// refuse ends a review that never started, saying why.
func (q *ReviewQueuer) refuse(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, reason string) error {
	_, err := patchStatus(ctx, q.Client, q.reader(), client.ObjectKeyFromObject(rv), fail(reason, metav1.NewTime(q.now())))
	return err
}

// enqueue puts a Queued review in the queue and says why it waits. A full
// queue never loses it: its Coach is told once, and it is tried again.
func (q *ReviewQueuer) enqueue(ctx context.Context, rv *v1alpha1.TakeCarePeakReview, c *v1alpha1.TakeCareCoach) (ctrl.Result, error) {
	key, owner := client.ObjectKeyFromObject(rv), client.ObjectKeyFromObject(c)
	say := func(reason string) error {
		_, err := patchStatus(ctx, q.Client, q.reader(), key, waitingFor(reason))
		return err
	}
	if q.Runs == nil {
		return ctrl.Result{}, say(messageNoRunner)
	}
	if q.Queue.Len() < q.Queue.Cap() {
		// Room again: the next refusal is said again.
		q.mu.Lock()
		clear(q.full)
		q.mu.Unlock()
	}
	if q.Queue.Add(key, rv.CreationTimestamp.Time) {
		h, err := reviewsOf(ctx, q.Client, c)
		if err != nil {
			return ctrl.Result{}, err
		}
		reason := ""
		for _, x := range h {
			if x.Status.Phase == v1alpha1.RunRunning {
				reason = fmt.Sprintf("%s: the Coach %s runs review %s", ReasonCoachBusy, c.Name, x.Name)
			}
		}
		return ctrl.Result{RequeueAfter: queuedResync}, say(reason)
	}
	if err := say(fmt.Sprintf("%s: the peak review queue is full (%d)", ReasonQueueFull, q.Queue.Cap())); err != nil {
		return ctrl.Result{}, err
	}
	q.mu.Lock()
	told := q.full[owner]
	if q.full == nil {
		q.full = map[types.NamespacedName]bool{}
	}
	q.full[owner] = true
	q.mu.Unlock()
	if !told && q.Recorder != nil {
		q.Recorder.Eventf(c, nil, corev1.EventTypeWarning, ReasonQueueFull, "Queue",
			"the peak review queue is full (%d): review %s waits until one ends", q.Queue.Cap(), rv.Name)
	}
	return ctrl.Result{RequeueAfter: fullRetry}, nil
}

// backstop ends a Running review nobody holds once past its bound, its
// start plus its Coach's reviews.timeout, the scrape wait and a grace: its
// outcome was never written. A start that is not known, or is ahead of any
// clock's drift, is its creation. A held review is never ended here.
func (q *ReviewQueuer) backstop(ctx context.Context, rv *v1alpha1.TakeCarePeakReview) (ctrl.Result, error) {
	timeout := defaultTimeout
	var c v1alpha1.TakeCareCoach
	if err := q.Get(ctx, types.NamespacedName{Namespace: rv.Namespace, Name: rv.Spec.CoachRef.Name}, &c); err == nil && metav1.IsControlledBy(rv, &c) {
		if t := c.Spec.Reviews.Timeout; t != nil && t.Duration > 0 {
			timeout = min(t.Duration, maxTimeout)
		}
	}
	now, start := q.now(), rv.CreationTimestamp.Time
	if at := rv.Status.StartedAt; at != nil && !at.After(now.Add(pause.Tolerance)) {
		start = at.Time
	}
	bound := start.Add(timeout + q.ScrapeWait + backstopGrace)
	if now.Before(bound) {
		return ctrl.Result{RequeueAfter: bound.Sub(now) + time.Second}, nil
	}
	key := client.ObjectKeyFromObject(rv)
	if q.Runs != nil && q.Runs.Holds(key) {
		return ctrl.Result{RequeueAfter: backstopGrace}, nil
	}
	reason := fmt.Sprintf("%s: %s; the operator ended it at %s", v1alpha1.ReasonAbandoned, v1alpha1.MessageEndNotRecorded, instant(now))
	done, err := patchStatus(ctx, q.Client, q.reader(), key, abandon(reason, metav1.NewTime(now)))
	if err != nil || !done {
		return ctrl.Result{}, err
	}
	if q.Recorder != nil {
		q.Recorder.Eventf(rv, nil, corev1.EventTypeWarning, v1alpha1.ReasonAbandoned, "Run", "%s", reason)
	}
	return ctrl.Result{}, nil
}

func (q *ReviewQueuer) reader() client.Reader {
	if q.Reader != nil {
		return q.Reader
	}
	return q.Client
}

func (q *ReviewQueuer) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

// SetupWithManager watches the peak reviews.
func (q *ReviewQueuer) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).Named("takecarepeakreview").For(&v1alpha1.TakeCarePeakReview{}).Complete(q)
}

// The writers of a review's status, each for one phase: change returns
// false when the review moved past the state it is for, and nothing is
// written.

// setQueued: a new review is Queued.
func setQueued(st *v1alpha1.TakeCarePeakReviewStatus) bool {
	if st.Phase != "" {
		return false
	}
	st.Phase = v1alpha1.RunQueued
	return true
}

// waitingFor: why a Queued review waits, written only when it changes. A
// reason of the runner's (a pause, the agent's equipment) stays while the
// runner has the review in its queue.
func waitingFor(reason string) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	reason = cut(reason, maxReason)
	has := func(s string, reasons ...string) bool {
		return slices.ContainsFunc(reasons, func(r string) bool { return strings.HasPrefix(s, r+": ") })
	}
	return func(st *v1alpha1.TakeCarePeakReviewStatus) bool {
		if st.Phase != v1alpha1.RunQueued || st.Reason == reason {
			return false
		}
		queued := !has(reason, ReasonQueueFull, ReasonNoRunner)
		if queued && st.Reason != "" && !has(st.Reason, ReasonCoachBusy, ReasonQueueFull, ReasonNoRunner) {
			return false
		}
		st.Reason = reason
		return true
	}
}

// fail ends a review that never started.
func fail(reason string, at metav1.Time) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	reason = cut(reason, maxReason)
	return func(st *v1alpha1.TakeCarePeakReviewStatus) bool {
		if st.Phase != "" && st.Phase != v1alpha1.RunQueued {
			return false
		}
		st.Phase, st.Reason, st.CompletedAt = v1alpha1.RunFailed, reason, &at
		return true
	}
}

// abandon: the backstop ends a review still Running, its usage said not
// measured; an outcome written meanwhile stands.
func abandon(reason string, at metav1.Time) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	reason = cut(reason, maxReason)
	return func(st *v1alpha1.TakeCarePeakReviewStatus) bool {
		if st.Phase != v1alpha1.RunRunning {
			return false
		}
		st.Phase, st.Reason, st.CompletedAt = v1alpha1.RunFailed, reason, &at
		meta.SetStatusCondition(&st.Conditions, metav1.Condition{
			Type: v1alpha1.ConditionUsageAttributed, Status: metav1.ConditionFalse,
			Reason: v1alpha1.ReasonNotMeasured, Message: v1alpha1.MessageEndNotRecorded,
		})
		return true
	}
}

// patchStatus is every write of a review's status: on a fresh read, under
// an optimistic lock, again on a conflict.
func patchStatus(ctx context.Context, c client.Client, r client.Reader, key types.NamespacedName, change func(*v1alpha1.TakeCarePeakReviewStatus) bool) (bool, error) {
	applied := false
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cur v1alpha1.TakeCarePeakReview
		if err := r.Get(ctx, key, &cur); err != nil {
			return err
		}
		before := cur.DeepCopy()
		if applied = change(&cur.Status); !applied {
			return nil
		}
		cur.Status.ObservedGeneration = cur.Generation
		return c.Status().Patch(ctx, &cur, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})
	if err != nil {
		return false, fmt.Errorf("update peak review %s: %w", key.Name, err)
	}
	return applied, nil
}
