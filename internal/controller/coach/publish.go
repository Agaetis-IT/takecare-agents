// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/report"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

const (
	// publishTimeout bounds one review's publication: report.Post's four
	// attempts of at most 30 s each and its 2+4+8 s of backoff, 134 s, fit
	// in it. The operator stopping ends it without a record, for the next
	// leader to publish.
	publishTimeout = 3 * time.Minute
	// resumePace is the wait between two reviews published after a restart:
	// Slack takes about one message per second per channel, beyond short
	// bursts (docs.slack.dev, rate limits).
	resumePace = time.Second
)

// Why a review is not posted, in status.published.reason: fixed phrases
// (spec 19 §10).
const (
	reasonSilent     = "status only: a silent review is never published"
	reasonApprentice = "status only: the Apprentice level has no review destination"
	reasonNoDest     = "status only: the Coach's level has no report destination"
	reasonGone       = "status only: the Coach no longer exists"
	reasonNothing    = "status only: nothing gave"
	// reasonNothingSeen follows it when the review did not see everything.
	reasonNothingSeen = " that the review could see"
	reasonNoReport    = "the Coach has no report connector"
	reasonNoCoach     = "the Coach could not be read: "
)

// destination is where a review goes at its level, the Kiné's rule (spec 11
// §8): the Apprentice's destination when one is set, never the
// Practitioner's (spec 06 §5, invariant 2); the Practitioner's otherwise.
func destination(c *v1alpha1.TakeCareCoach, lvl v1alpha1.Level) (string, string) {
	switch lvl {
	case v1alpha1.LevelPractitioner, v1alpha1.LevelExpert:
		if c.Spec.Report.Practitioner == "" {
			return "", reasonNoDest
		}
		return c.Spec.Report.Practitioner, ""
	}
	if c.Spec.Report.Apprentice == "" {
		return "", reasonApprentice
	}
	return c.Spec.Report.Apprentice, ""
}

// startPublish publishes a completed review in a goroutine of its own, so
// that its retries hold neither the Coach's next review nor the queue.
// root is the review's root span.
func (w *Runner) startPublish(ctx context.Context, key types.NamespacedName, root trace.SpanContext) {
	if w.Poster == nil {
		return
	}
	w.wg.Go(func() { w.publish(ctx, key, root) })
}

// publish posts a Completed review not yet published through its Coach's
// report connector, and records the outcome in status.published, written
// once; a final failure is also a warning event. One Coach's publications
// run one at a time. At least once: an operator stopped between the post
// and the record posts again, with the same idempotency key, which the
// report server posts once. A pause holds no publication back: the review
// was made. Its span is root's child, or goes on in the recorded trace when
// root is not known.
func (w *Runner) publish(ctx context.Context, key types.NamespacedName, root trace.SpanContext) {
	logger := log.FromContext(ctx).WithValues("review", key.Name)
	var rv v1alpha1.TakeCarePeakReview
	if !w.toPublish(ctx, key, &rv) {
		return
	}
	unlock, err := w.publishing.Lock(ctx, types.NamespacedName{Namespace: rv.Namespace, Name: rv.Spec.CoachRef.Name})
	if err != nil {
		return // the operator stops: the next leader publishes
	}
	defer unlock()
	// Read again under the lock: it may have been published meanwhile.
	if !w.toPublish(ctx, key, &rv) {
		return
	}
	if !root.IsValid() {
		root = recordedParent(rv.Status.TraceID)
	}
	ctx, span := w.tracer().Start(trace.ContextWithSpanContext(ctx, root), spanPublish,
		trace.WithAttributes(attribute.String(semconv.PeakReviewName, rv.Name)))
	defer span.End()
	pctx, cancel := context.WithTimeout(ctx, publishTimeout)
	result := w.post(pctx, &rv)
	cancel()
	if ctx.Err() != nil {
		return // the operator stops: the next leader publishes
	}
	if !result.OK {
		// Not the reason: it may quote the report server's text.
		spanFailed(span, "the publication failed")
	}
	if _, err := w.patch(ctx, &rv, recordPublished(result)); err != nil && !apierrors.IsNotFound(err) {
		logger.Error(err, "record the publication")
	}
	if !result.OK && w.Recorder != nil {
		w.Recorder.Eventf(&rv, nil, corev1.EventTypeWarning, "PublicationFailed", "Publish", "%s", cut(result.Reason, maxReason))
	}
}

// toPublish reads the review into rv and says whether it is Completed and
// not yet published.
func (w *Runner) toPublish(ctx context.Context, key types.NamespacedName, rv *v1alpha1.TakeCarePeakReview) bool {
	*rv = v1alpha1.TakeCarePeakReview{}
	if err := w.Reader.Get(ctx, key, rv); err != nil {
		if !apierrors.IsNotFound(err) && ctx.Err() == nil {
			log.FromContext(ctx).Error(err, "read the peak review to publish", "review", key.Name)
		}
		return false
	}
	return unpublished(rv)
}

func unpublished(rv *v1alpha1.TakeCarePeakReview) bool {
	return rv.Status.Phase == v1alpha1.RunCompleted && rv.Status.Published == nil
}

// post posts the review unless it is silent, has nowhere to go, or replays
// a peak at which nothing gave, and returns the outcome. The Coach is read
// again: its level and its destinations are today's.
func (w *Runner) post(ctx context.Context, rv *v1alpha1.TakeCarePeakReview) v1alpha1.Publication {
	only := func(reason string) v1alpha1.Publication { return v1alpha1.Publication{OK: true, Reason: reason} }
	if rv.Spec.Silent {
		return only(reasonSilent)
	}
	var c v1alpha1.TakeCareCoach
	err := w.Reader.Get(ctx, client.ObjectKey{Namespace: rv.Namespace, Name: rv.Spec.CoachRef.Name}, &c)
	switch {
	case apierrors.IsNotFound(err), err == nil && !controls(&c, rv):
		return only(reasonGone)
	case err != nil:
		return v1alpha1.Publication{Reason: reasonNoCoach + classOf(err)}
	}
	lvl := levelOf(rv, &c)
	dest, why := destination(&c, lvl)
	if dest == "" {
		return only(why)
	}
	if rv.Spec.Trigger == v1alpha1.PeakReviewTriggerAfter && !coachagent.Gave(rv) {
		if len(rv.Status.BlindSpots) > 0 || rv.Status.Counts != nil && rv.Status.Counts.BlindSpotsOmitted > 0 {
			return only(reasonNothing + reasonNothingSeen)
		}
		return only(reasonNothing)
	}
	result := v1alpha1.Publication{Connector: c.Spec.Connectors.Report, Destination: dest}
	if result.Connector == "" {
		result.Reason = reasonNoReport
		return result
	}
	h, err := reviewsOf(ctx, w.Client, &c)
	if err != nil {
		// The message marks nothing as new.
		log.FromContext(ctx).Error(nil, "read the Coach's earlier reviews", "class", classOf(err))
	}
	pub := coachagent.NewPublication(rv, lvl, h, usageReason(rv))
	pub.Nickname = string(c.Spec.DisplayName)
	msg := pub.Message()
	// The review's identity, the same on every attempt and after a restart
	// (spec 05).
	msg.Key = "peakreview/" + string(rv.UID)
	if err := report.Post(ctx, w.Client, w.Poster, time.After, w.Backoff, rv.Namespace, result.Connector, dest, msg); err != nil {
		result.Reason = err.Error()
		return result
	}
	result.OK = true
	return result
}

// usageReason is why the review's usage is unknown, from its
// UsageAttributed condition: a fixed phrase, never the condition's text
// when it is not one. That one may quote the metrics server and its
// address (spec 19 §10).
func usageReason(rv *v1alpha1.TakeCarePeakReview) string {
	c := meta.FindStatusCondition(rv.Status.Conditions, v1alpha1.ConditionUsageAttributed)
	if c == nil {
		return usageNotRead
	}
	if slices.Contains([]string{usageNotRun, usageNotRead, usageResumed, usageNoSource, usageNoPrometheus, usageNoModel}, c.Message) {
		return c.Message
	}
	if phrase, ok := usage.Phrase(c.Message); ok {
		return phrase
	}
	return usageUnknown
}

// recordPublished records the publication once: a record written meanwhile
// stands.
func recordPublished(p v1alpha1.Publication) func(*v1alpha1.TakeCarePeakReviewStatus) bool {
	p.Reason = cut(p.Reason, maxReason)
	return func(st *v1alpha1.TakeCarePeakReviewStatus) bool {
		if st.Phase != v1alpha1.RunCompleted || st.Published != nil {
			return false
		}
		st.Published = &p
		return true
	}
}

// resumePublish publishes what a stopped operator left Completed and not
// yet published: in one goroutine, oldest first, resumePace apart, so that
// a long stop gives no burst of messages.
func (w *Runner) resumePublish(ctx context.Context, reviews []v1alpha1.TakeCarePeakReview) {
	if w.Poster == nil {
		return
	}
	type due struct {
		key types.NamespacedName
		at  time.Time
	}
	var pending []due
	for i := range reviews {
		if rv := &reviews[i]; unpublished(rv) {
			pending = append(pending, due{client.ObjectKeyFromObject(rv), endedAt(rv)})
		}
	}
	slices.SortFunc(pending, func(a, b due) int {
		return cmp.Or(a.at.Compare(b.at), strings.Compare(a.key.String(), b.key.String()))
	})
	w.wg.Go(func() {
		for i, p := range pending {
			if i > 0 {
				select {
				case <-ctx.Done():
				case <-time.After(resumePace):
				}
			}
			if ctx.Err() != nil {
				return
			}
			w.publish(ctx, p.key, trace.SpanContext{})
		}
	})
}
