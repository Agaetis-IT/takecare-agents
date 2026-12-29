// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// A review resumed may wait, its Coach paused, with a task the engine
// still runs. No run of it is there to stop when it is deleted or ended
// meanwhile, and its status is gone with it: the runner keeps what names
// that task until the review starts again.

// keepTask remembers the task of a review put back in the queue.
func (w *Runner) keepTask(rv *v1alpha1.TakeCarePeakReview) {
	if !sent(rv) {
		return
	}
	left := &v1alpha1.TakeCarePeakReview{Name: rv.Name, Namespace: rv.Namespace, UID: rv.UID}
	left.Spec.CoachRef = rv.Spec.CoachRef
	left.Status.Engine, left.Status.SendContextID = rv.Status.Engine.DeepCopy(), rv.Status.SendContextID
	w.left[client.ObjectKeyFromObject(rv)] = left
}

// sent says whether the engine may hold a task of the review.
func sent(rv *v1alpha1.TakeCarePeakReview) bool {
	return rv.Status.Engine != nil || rv.Status.SendContextID != ""
}

// cancelStrays cancels the task of each review resumed that will not run
// again. Start calls it before it admits another, whose usage would
// otherwise be read with that task's.
func (w *Runner) cancelStrays(ctx context.Context) {
	for key, left := range w.left {
		if w.Queue.Contains(key) {
			continue
		}
		var rv v1alpha1.TakeCarePeakReview
		err := w.Reader.Get(ctx, key, &rv)
		switch {
		case err != nil && !apierrors.IsNotFound(err):
			continue // looked at again at the next pass
		case err == nil && rv.UID == left.UID && rv.DeletionTimestamp.IsZero() && !ended(rv.Status.Phase):
			continue // the queuer queues it again
		}
		w.cancelStray(ctx, key, left)
	}
}

// cancelStray cancels the task of one review that will not run again, and
// marks its Coach: a canceled run may still finish a model call.
func (w *Runner) cancelStray(ctx context.Context, key types.NamespacedName, left *v1alpha1.TakeCarePeakReview) {
	delete(w.left, key)
	owner := types.NamespacedName{Namespace: left.Namespace, Name: left.Spec.CoachRef.Name}
	w.markStray(owner)
	ctx, done := context.WithTimeout(ctx, 10*time.Second)
	defer done()
	c := &v1alpha1.TakeCareCoach{ObjectMeta: metav1.ObjectMeta{Namespace: owner.Namespace, Name: owner.Name}}
	r := engine.Run{Namespace: w.EngineNamespace, Agent: coachagent.AgentName(c), A2ARoute: roleagent.A2ARoute(roleOf(c)), ConversationID: left.Name}
	p, err := platformOf(ctx, w.Client)
	if err == nil && p != nil {
		r.GatewayURL = p.Status.GatewayURL
		var task string
		if task, _, err = w.sentBefore(ctx, left, r); err == nil && task != "" {
			_, err = w.Runs.Cancel(ctx, r, task)
		}
	}
	if err != nil {
		log.FromContext(ctx).Error(nil, "cancel the task of a peak review that is gone", "review", left.Name, "class", classOf(err))
	}
}

// markStray says that the engine may still finish a task of the Coach's
// that no review records.
func (w *Runner) markStray(owner types.NamespacedName) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.strays == nil {
		w.strays = map[types.NamespacedName]bool{}
	}
	w.strays[owner] = true
}

// tookStray says whether the Coach has such a task, once: the usage of the
// review that follows it is not claimed exact.
func (w *Runner) tookStray(owner types.NamespacedName) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	had := w.strays[owner]
	delete(w.strays, owner)
	return had
}
