// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	mecanoagent "github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/report"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// publishTimeout bounds one maintenance's publication: report.Post's four
// attempts of at most 30 s each (the MCP client's timeout) and its
// 2+4+8 s of backoff, 134 s, fit in it. The operator stopping ends it
// without a record, for the next leader to publish.
const publishTimeout = 3 * time.Minute

// Why a maintenance is not posted, in status.published.reason: fixed
// phrases (spec 12 §11), the unchanged one naming its reference.
const (
	reasonSilent     = "status only: a silent maintenance is never published"
	reasonApprentice = "status only: the Apprentice level has no maintenance destination"
	reasonNoDest     = "status only: the Mécano's level has no report destination"
	reasonGone       = "status only: the Mécano no longer exists"
	reasonNoReport   = "the Mécano has no report connector"
	// reasonUnchanged is followed by the last published maintenance.
	reasonUnchanged = "status only: findings unchanged since maintenance "
	// reasonSuperseded is followed by a newer maintenance already posted:
	// an older one published after it would post stale findings.
	reasonSuperseded = "status only: superseded by maintenance "
)

// spanPublish is the publication's span, a child of the maintenance's
// root.
const spanPublish = "publish maintenance"

// resumePace is the wait between two maintenances published after a
// restart: Slack takes about one message per second per channel, beyond
// short bursts (docs.slack.dev, rate limits).
const resumePace = time.Second

// rank orders the levels: a publication goes at the lower of two.
func rank(l v1alpha1.Level) int {
	switch l {
	case v1alpha1.LevelPractitioner:
		return 1
	case v1alpha1.LevelExpert:
		return 2
	}
	return 0
}

// publicationLevel is the level a maintenance is published at: the lower
// of the maintenance's and the Mécano's effective level now, so that a
// maintenance made by hand at Practitioner on an Apprentice Mécano never
// reaches the Practitioner's destination (spec 12 §10, §11; spec 06 §5,
// invariant 2). Expert is published as Practitioner (spec 12 §10).
func publicationLevel(mt *v1alpha1.TakeCareMaintenance, m *v1alpha1.TakeCareMecano) v1alpha1.Level {
	lvl := m.Status.Level
	if lvl == "" {
		lvl = v1alpha1.LevelApprentice
	}
	if mt.Spec.Level != "" && rank(mt.Spec.Level) < rank(lvl) {
		lvl = mt.Spec.Level
	}
	if lvl == v1alpha1.LevelExpert {
		lvl = v1alpha1.LevelPractitioner
	}
	return lvl
}

// destination is where a maintenance goes at its level, the Kiné's rule
// (spec 11 §8): the Apprentice's destination when one is set, never the
// Practitioner's; the Practitioner's otherwise.
func destination(m *v1alpha1.TakeCareMecano, lvl v1alpha1.Level) (string, string) {
	if lvl == v1alpha1.LevelApprentice {
		if m.Spec.Report.Apprentice == "" {
			return "", reasonApprentice
		}
		return m.Spec.Report.Apprentice, ""
	}
	if m.Spec.Report.Practitioner == "" {
		return "", reasonNoDest
	}
	return m.Spec.Report.Practitioner, ""
}

// posted says whether a maintenance's publication was really posted: a
// destination and a success. A status-only record (silent, unchanged, no
// destination) is not a publication "changed since" compares with.
func posted(mt *v1alpha1.TakeCareMaintenance) bool {
	p := mt.Status.Published
	return p != nil && p.OK && p.Destination != ""
}

// publishLocks serialize one Mécano's publications: from reading its
// last posted maintenance to recording the outcome, so that two
// publications of the same Mécano never compare with the same reference,
// nor post the same maintenance twice. A lock goes when no one holds or
// waits for it.
type publishLocks struct {
	mu    sync.Mutex
	locks map[types.NamespacedName]*publishLock
}

type publishLock struct {
	ch    chan struct{} // holds one token while the lock is held
	users int           // holders and waiters
}

// lock takes the Mécano's lock, or gives up when ctx ends; unlock is
// called once, after a successful lock.
func (l *publishLocks) lock(ctx context.Context, mecano types.NamespacedName) (unlock func(), err error) {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[types.NamespacedName]*publishLock{}
	}
	e := l.locks[mecano]
	if e == nil {
		e = &publishLock{ch: make(chan struct{}, 1)}
		l.locks[mecano] = e
	}
	e.users++
	l.mu.Unlock()
	release := func() {
		l.mu.Lock()
		if e.users--; e.users == 0 {
			delete(l.locks, mecano)
		}
		l.mu.Unlock()
	}
	select {
	case e.ch <- struct{}{}:
		return func() { <-e.ch; release() }, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
}

// startPublish publishes a completed maintenance in a goroutine of its
// own, so that its retries hold neither the Mécano's next maintenance nor
// the queue; the publication's span is a child of parent, the
// maintenance's root.
func (w *Runner) startPublish(ctx context.Context, key types.NamespacedName, parent trace.SpanContext) {
	if w.Poster == nil {
		return
	}
	w.wg.Go(func() { w.publish(ctx, key, parent) })
}

// publish posts a Completed maintenance not yet published through its
// Mécano's report connector, when it has news, and records the outcome in
// status.published, written once; a final failure is also a warning
// event. One Mécano's publications run one at a time (publishLocks). At
// least once: an operator stopped between the post and the record posts
// again, with the same idempotency key.
func (w *Runner) publish(ctx context.Context, key types.NamespacedName, parent trace.SpanContext) {
	logger := log.FromContext(ctx).WithValues("maintenance", key.Name)
	var mt v1alpha1.TakeCareMaintenance
	if !w.toPublish(ctx, key, &mt) {
		return
	}
	unlock, err := w.publishing.lock(ctx, types.NamespacedName{Namespace: mt.Namespace, Name: mt.Spec.MecanoRef.Name})
	if err != nil {
		return // the operator stops: the next leader publishes
	}
	defer unlock()
	// Read again under the lock: another publication may have recorded
	// this one, or a newer one, meanwhile.
	if !w.toPublish(ctx, key, &mt) {
		return
	}
	if !parent.IsValid() {
		parent = recordedParent(mt.Status.TraceID)
	}
	sctx, span := w.tracer().Start(trace.ContextWithSpanContext(ctx, parent), spanPublish,
		trace.WithAttributes(attribute.String(semconv.Role, Kind), attribute.String(semconv.MaintenanceName, mt.Name)))
	defer span.End()
	pctx, cancel := context.WithTimeout(sctx, w.publishTimeout())
	result := w.post(pctx, &mt)
	cancel()
	if ctx.Err() != nil {
		return // the operator stops: the next leader publishes
	}
	if _, err := w.patch(ctx, &mt, recordPublished(result)); err != nil {
		logger.Error(err, "record the publication")
	}
	if !result.OK {
		span.SetStatus(codes.Error, result.Reason)
		if w.Recorder != nil {
			w.Recorder.Eventf(&mt, nil, corev1.EventTypeWarning, "PublicationFailed", "Publish", "%s", result.Reason)
		}
	}
}

// toPublish reads the maintenance into mt and says whether it is
// Completed and not yet published.
func (w *Runner) toPublish(ctx context.Context, key types.NamespacedName, mt *v1alpha1.TakeCareMaintenance) bool {
	*mt = v1alpha1.TakeCareMaintenance{}
	if err := w.Reader.Get(ctx, key, mt); err != nil {
		if !apierrors.IsNotFound(err) && ctx.Err() == nil {
			log.FromContext(ctx).Error(err, "read the maintenance to publish", "maintenance", key.Name)
		}
		return false
	}
	return mt.Status.Phase == v1alpha1.RunCompleted && mt.Status.Published == nil
}

func (w *Runner) publishTimeout() time.Duration {
	if w.PublishTimeout > 0 {
		return w.PublishTimeout
	}
	return publishTimeout
}

// post posts the maintenance unless it is silent, has nowhere to go or
// nothing new, and returns the outcome. Only on change (spec 12 §11): its
// set of finding ids differs from the last posted maintenance of its
// Mécano, or it opened a pull request; the first one is always news. One
// that ended before a maintenance already posted is superseded: its
// findings are older than what the channel shows.
func (w *Runner) post(ctx context.Context, mt *v1alpha1.TakeCareMaintenance) v1alpha1.Publication {
	if mt.Spec.Silent {
		return v1alpha1.Publication{OK: true, Reason: reasonSilent}
	}
	var m v1alpha1.TakeCareMecano
	if err := w.Reader.Get(ctx, client.ObjectKey{Namespace: mt.Namespace, Name: mt.Spec.MecanoRef.Name}, &m); err != nil {
		if apierrors.IsNotFound(err) {
			return v1alpha1.Publication{OK: true, Reason: reasonGone}
		}
		return v1alpha1.Publication{Reason: "read the Mécano: " + err.Error()}
	}
	lvl := publicationLevel(mt, &m)
	dest, why := destination(&m, lvl)
	if dest == "" {
		return v1alpha1.Publication{OK: true, Reason: why}
	}
	prev, newer, err := w.lastPosted(ctx, mt)
	if err != nil {
		return v1alpha1.Publication{Reason: "read the last published maintenance: " + err.Error()}
	}
	if newer != nil {
		return v1alpha1.Publication{OK: true, Reason: reasonSuperseded + newer.Name}
	}
	var added []string
	if prev != nil {
		changed, ids := mecanoagent.Changed(mt.Status.Findings, prev.Status.Findings)
		opened := lvl != v1alpha1.LevelApprentice && mt.Status.Plan != nil && len(mt.Status.Plan.PullRequests) > 0
		if !changed && !opened {
			return v1alpha1.Publication{OK: true, Reason: reasonUnchanged + prev.Name}
		}
		added = ids
	}
	result := v1alpha1.Publication{Connector: m.Spec.Connectors.Report, Destination: dest}
	if result.Connector == "" {
		result.Reason = reasonNoReport
		return result
	}
	pub := mecanoagent.NewPublication(mt, lvl, added, usageReason(mt))
	pub.Nickname = string(m.Spec.DisplayName)
	msg := pub.Message()
	// The maintenance's identity, the same on every attempt and after a
	// restart: the report server posts it once (spec 05).
	msg.Key = "maintenance/" + string(mt.UID)
	after := w.After
	if after == nil {
		after = time.After
	}
	if err := report.Post(ctx, w.Client, w.Poster, after, w.Backoff, mt.Namespace, result.Connector, dest, msg); err != nil {
		result.Reason = err.Error()
		return result
	}
	result.OK = true
	return result
}

// lastPosted is the newest maintenance of mt's Mécano that was posted and
// ended before mt, nil when none was; and newer, one posted that ended
// after mt, nil when none was.
func (w *Runner) lastPosted(ctx context.Context, mt *v1alpha1.TakeCareMaintenance) (last, newer *v1alpha1.TakeCareMaintenance, err error) {
	var list v1alpha1.TakeCareMaintenanceList
	if err := w.Reader.List(ctx, &list, client.InNamespace(mt.Namespace)); err != nil {
		return nil, nil, fmt.Errorf("list the maintenances: %w", err)
	}
	for i := range list.Items {
		c := &list.Items[i]
		if c.UID == mt.UID || c.Spec.MecanoRef.Name != mt.Spec.MecanoRef.Name || !posted(c) {
			continue
		}
		if endedAt(c).After(endedAt(mt)) {
			newer = c
			continue
		}
		if last == nil || endedAt(c).After(endedAt(last)) || (endedAt(c).Equal(endedAt(last)) && c.Name > last.Name) {
			last = c
		}
	}
	return last, newer, nil
}

// usageReason is why the maintenance's usage is unknown, from its
// UsageAttributed condition.
func usageReason(mt *v1alpha1.TakeCareMaintenance) string {
	c := meta.FindStatusCondition(mt.Status.Conditions, v1alpha1.ConditionUsageAttributed)
	if c == nil {
		return "the operator restarted before the usage was read"
	}
	return c.Message
}

// recordPublished records the publication once: a record written
// meanwhile stands.
func recordPublished(p v1alpha1.Publication) func(*v1alpha1.TakeCareMaintenanceStatus) bool {
	p.Reason = p.Reason[:min(len(p.Reason), maxReason)]
	return func(st *v1alpha1.TakeCareMaintenanceStatus) bool {
		if st.Phase != v1alpha1.RunCompleted || st.Published != nil {
			return false
		}
		st.Published = &p
		return true
	}
}

// recordedParent stands for a maintenance's root span after a restart:
// the recorded trace ID, and a span ID derived from it, so that the
// publication stays in the maintenance's trace.
func recordedParent(traceID string) trace.SpanContext {
	tid, err := trace.TraceIDFromHex(traceID)
	if err != nil {
		return trace.SpanContext{}
	}
	sum := sha256.Sum256([]byte("root/" + traceID))
	var sid trace.SpanID
	copy(sid[:], sum[:8])
	return trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled, Remote: true})
}

// resumePublish publishes what a stopped operator left Completed and not
// yet published: in one goroutine, oldest first, resumePace apart, so
// that a long stop gives neither a fan-out of goroutines nor a burst of
// messages, and each one compares with the one published before it.
func (w *Runner) resumePublish(ctx context.Context, maintenances []v1alpha1.TakeCareMaintenance) {
	if w.Poster == nil {
		return
	}
	pending := slices.Clone(maintenances)
	pending = slices.DeleteFunc(pending, func(mt v1alpha1.TakeCareMaintenance) bool {
		return mt.Status.Phase != v1alpha1.RunCompleted || mt.Status.Published != nil
	})
	if len(pending) == 0 {
		return
	}
	slices.SortStableFunc(pending, func(a, b v1alpha1.TakeCareMaintenance) int {
		if c := endedAt(&a).Compare(endedAt(&b)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	after := w.After
	if after == nil {
		after = time.After
	}
	w.wg.Go(func() {
		for i := range pending {
			if i > 0 {
				select {
				case <-ctx.Done():
					return
				case <-after(resumePace):
				}
			}
			if ctx.Err() != nil {
				return
			}
			w.publish(ctx, client.ObjectKeyFromObject(&pending[i]), trace.SpanContext{})
		}
	})
}
