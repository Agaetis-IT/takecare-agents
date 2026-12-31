// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/doc"
	"github.com/agaetis-it/takecare-agents/internal/report"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// ConditionUsageAttributed says whether the record's usage could be
// measured (spec 02 §5): False with the reason when it could not, and the
// usage is then absent, never a wrong number.
const ConditionUsageAttributed = v1alpha1.ConditionUsageAttributed

// Why a record's usage is unknown on the ends that never measure it: every
// ended record says it (spec 02 §5), so that a reader waiting for the usage
// never waits for nothing.
const (
	usageNeverReachedEngine  = "the run never reached the engine"
	usageRestartedBeforeRead = "the operator restarted before the usage was read"
)

// usageUnknown sets UsageAttributed=False/NotMeasured with why, in the
// patch of an end that does not measure the usage.
func usageUnknown(why string) func(*v1alpha1.TakeCareInvestigation) {
	return func(i *v1alpha1.TakeCareInvestigation) {
		i.Status.Usage = nil
		meta.SetStatusCondition(&i.Status.Conditions, metav1.Condition{
			Type: ConditionUsageAttributed, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonNotMeasured,
			Message: why, ObservedGeneration: i.Generation,
		})
	}
}

// Poster calls the report connector's tool: internal/mcp in production.
type Poster = report.Poster

// UsageSource gives the usage source of the platform, nil when it declares
// no Prometheus.
type UsageSource func(p *v1alpha1.TakeCarePlatform) usage.Source

// Accounting is the part of the worker that measures and publishes.
type Accounting struct {
	Usage UsageSource
	// ScrapeWait is how long after a run's end the gateway's last calls are
	// in Prometheus (one scrape interval, spec 02 §5).
	ScrapeWait time.Duration
	Poster     Poster
	// Backoff is the first wait between two publication attempts; it
	// doubles. report.Backoff when zero.
	Backoff time.Duration
	// PublishTimeout bounds one diagnosis' publication (publishTimeout
	// when zero).
	PublishTimeout time.Duration
	// Duration observes alert accepted to diagnosis published
	// (takecare_investigation_duration_seconds).
	Duration *prometheus.HistogramVec
	// UsageMetrics count the recorded usage, once per investigation.
	UsageMetrics *usage.Metrics
}

// NewDurationMetric creates and registers takecare_investigation_duration_seconds.
func NewDurationMetric(reg prometheus.Registerer) (*prometheus.HistogramVec, error) {
	h := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "takecare_investigation_duration_seconds",
		Help:    "Time from the alert's acceptance to the diagnosis' publication.",
		Buckets: []float64{15, 30, 60, 90, 120, 180, 300, 600},
	}, []string{labelRole})
	if err := reg.Register(h); err != nil {
		if already, ok := errors.AsType[prometheus.AlreadyRegisteredError](err); ok {
			if existing, ok := already.ExistingCollector.(*prometheus.HistogramVec); ok {
				return existing, nil
			}
		}
		return nil, fmt.Errorf("register the duration metric: %w", err)
	}
	return h, nil
}

// meter holds a run's start snapshot.
type meter struct {
	source usage.Source
	start  usage.Counters
	// reason is set when the usage cannot be measured.
	reason string
}

// startMeter reads the counters when the run starts, on the Doc's own model
// route: another role's calls never count (spec 02 §5). A resumed run lost
// its start snapshot with the previous leader.
func (w *Worker) startMeter(ctx context.Context, d *v1alpha1.TakeCareDoc, resumed bool) *meter {
	m := &meter{}
	p, err := w.platform(ctx)
	switch {
	case resumed:
		m.reason = "the operator restarted during the run: its start was not measured"
		return m
	case w.Accounting.Usage == nil:
		m.reason = "the operator measures no usage"
		return m
	case err != nil || p == nil:
		m.reason = "the platform is not readable"
		return m
	}
	if m.source = w.Accounting.Usage(p); m.source == nil {
		m.reason = "the platform declares no Prometheus (observability.metrics.prometheusURL)"
		return m
	}
	if model, _, _ := roleagent.Model(p, d.Spec.Model); model != "" {
		m.source = usage.ForRoute(m.source, routes.ModelRoute(routes.Role{Kind: doc.Kind, Name: d.Name, Namespace: d.Namespace}, model))
	}
	if m.start, err = m.source.Snapshot(ctx); err != nil {
		m.reason = err.Error()
	}
	return m
}

// account measures the run once it ended: one scrape interval later, the
// gateway's counters are read again and the difference priced. When the
// start could not be read, or Prometheus cannot be reached, it does not
// wait: the record says why there is no usage.
func (w *Worker) account(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, d *v1alpha1.TakeCareDoc, m *meter) *v1alpha1.TakeCareInvestigation {
	reason := m.reason
	var rec *v1alpha1.Usage
	if reason == "" {
		select {
		case <-ctx.Done():
			return inv
		case <-w.clock().After(w.Accounting.ScrapeWait):
		}
		end, err := m.source.Snapshot(ctx)
		if err == nil {
			var delta usage.Counters
			if delta, err = usage.Delta(m.start, end); err == nil {
				var u v1alpha1.Usage
				u, err = usage.Record(delta, w.pricing(ctx, d), maxConcurrent(d) > 1)
				rec = &u
			}
		}
		if err != nil {
			reason, rec = err.Error(), nil
		}
	}
	// first: this write records the usage, none was there; a record that
	// already holds one (an earlier write) is never counted again.
	first := false
	ended := in(inv.Status.Phase) // the end this usage is of
	updated, err := w.patchIf(ctx, inv, ended, func(i *v1alpha1.TakeCareInvestigation) {
		first = i.Status.Usage == nil && rec != nil
		i.Status.Usage = rec
		c := metav1.Condition{Type: ConditionUsageAttributed, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonMeasured, Message: "usage from the gateway's metrics", ObservedGeneration: i.Generation}
		if rec == nil {
			c.Status, c.Reason, c.Message = metav1.ConditionFalse, v1alpha1.ReasonNotMeasured, reason
		} else if rec.Approximate {
			c.Message += "; approximate: the Doc may run investigations at the same time"
		}
		meta.SetStatusCondition(&i.Status.Conditions, c)
	})
	if errors.Is(err, errMoved) {
		return inv
	}
	if err != nil {
		log.FromContext(ctx).Error(err, "record the usage", "investigation", inv.Name)
		return inv
	}
	if first {
		w.Accounting.UsageMetrics.Count(updated.Spec.RoleRef.Kind, updated.Spec.RoleRef.Name, rec)
	}
	return &updated
}

// pricing is the Doc's model's pricing, nil when it has none.
func (w *Worker) pricing(ctx context.Context, d *v1alpha1.TakeCareDoc) *v1alpha1.Pricing {
	p, err := w.platform(ctx)
	if err != nil || p == nil || len(p.Spec.Models) == 0 {
		return nil
	}
	name := p.Spec.Models[0].Name
	if d.Spec.Model != nil {
		name = d.Spec.Model.Name
	}
	for _, m := range p.Spec.Models {
		if m.Name == name {
			return m.Pricing
		}
	}
	return nil
}

// publish posts a completed investigation's diagnosis through the Doc's
// report connector, to the destination its level gives (spec 02 §4); the
// model never decides where or whether. Three retries with backoff, or
// the server's Retry-After, within publishTimeout, which bounds how long
// the publication holds the investigation's slot; the outcome goes to status.published, a final failure to a warning event. A
// record kept in status only says so in status.published too, so that a
// record without it is one the operator still has to publish (resume). One
// published meanwhile stands: it is read again just before the post, and
// the outcome is written, counted and said only on one still unpublished.
func (w *Worker) publish(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, d *v1alpha1.TakeCareDoc, span trace.Span, sent map[string]bool) {
	destination, ok := doc.Destination(d, inv)
	if !ok {
		reason := "status only: the Apprentice level has no destination"
		if inv.Spec.Silent {
			reason = "status only: a silent investigation is never published"
		}
		w.statusOnly(ctx, inv, reason)
		return
	}
	var cur v1alpha1.TakeCareInvestigation
	if err := w.read(ctx, w.reader(), client.ObjectKeyFromObject(inv), &cur); err != nil || cur.UID != inv.UID || !unpublished(&cur) {
		return // deleted or published meanwhile, or the operator stops
	}
	inv = &cur
	if done, ok := w.postedAs(inv); ok {
		// Posted already, its record alone was not written.
		if _, err := w.recordPublication(ctx, inv, done); err != nil && !errors.Is(err, errMoved) {
			log.FromContext(ctx).Error(err, "record the publication", "investigation", inv.Name)
		}
		return
	}
	reason := ""
	switch c := meta.FindStatusCondition(inv.Status.Conditions, ConditionUsageAttributed); {
	case c == nil:
		// A record published by a new leader whose predecessor stopped
		// before the usage was read.
		reason = "the operator restarted before the usage was read"
	case c.Status == metav1.ConditionFalse:
		reason = c.Message
	}
	pub := doc.NewPublication(inv, w.clock().Now(), reason, sent)
	pub.Nickname = string(d.Spec.DisplayName)
	result := v1alpha1.Publication{Connector: d.Spec.Connectors.Report, Destination: destination}
	pctx, cancel := context.WithTimeout(ctx, w.publishTimeout())
	err := w.post(pctx, d, destination, pub, publicationKey(inv))
	cancel()
	if err != nil && ctx.Err() != nil {
		return // the operator stops: the next leader publishes (resume)
	}
	if err == nil {
		result.OK = true
	} else {
		result.Reason = err.Error()
	}
	updated, perr := w.recordPublication(ctx, inv, result)
	if errors.Is(perr, errMoved) {
		return
	}
	if perr != nil {
		log.FromContext(ctx).Error(perr, "record the publication", "investigation", inv.Name)
		updated = *inv
	}
	if err != nil {
		w.Recorder.Eventf(&updated, nil, corev1.EventTypeWarning, "PublicationFailed", "Publish", "%s", result.Reason)
		return
	}
	span.AddEvent(semconv.EventDiagnosisPublished, trace.WithAttributes(attribute.String("destination", destination)))
	if w.Accounting.Duration != nil {
		w.Accounting.Duration.WithLabelValues(doc.Kind).Observe(w.clock().Now().Sub(inv.CreationTimestamp.Time).Seconds())
	}
}

// statusOnly records that a completed record is published nowhere else.
func (w *Worker) statusOnly(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, reason string) {
	if _, err := w.recordPublication(ctx, inv, v1alpha1.Publication{OK: true, Reason: reason}); err != nil && !errors.Is(err, errMoved) {
		log.FromContext(ctx).Error(err, "record the status-only publication", "investigation", inv.Name)
	}
}

// recordPublication writes a publication's outcome on a record still
// unpublished (errMoved otherwise), and keeps it for the next take when the
// write failed: what was posted is not posted again.
func (w *Worker) recordPublication(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, result v1alpha1.Publication) (v1alpha1.TakeCareInvestigation, error) {
	updated, err := w.patchIf(ctx, inv, unpublished, func(i *v1alpha1.TakeCareInvestigation) { i.Status.Published = &result })
	if apply.TooLarge(err) {
		w.Recorder.Eventf(inv, nil, corev1.EventTypeWarning, "PublicationNotRecorded", "Publish",
			"the API server refuses this record for its size: the outcome of its publication is not written, and a message already posted is posted again after a restart of the operator")
	}
	key := client.ObjectKeyFromObject(inv)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err == nil || errors.Is(err, errMoved) || apierrors.IsNotFound(err) {
		delete(w.posted, key)
		return updated, err
	}
	if w.posted == nil {
		w.posted = map[types.NamespacedName]posting{}
	}
	w.posted[key] = posting{uid: inv.UID, result: result, full: apply.TooLarge(err)}
	return updated, err
}

// posting is a publication made, of the record uid, whose record was not
// written. full: it was refused for its size, and is not tried again.
type posting struct {
	uid    types.UID
	result v1alpha1.Publication
	full   bool
}

func (w *Worker) postedAs(inv *v1alpha1.TakeCareInvestigation) (v1alpha1.Publication, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	p, ok := w.posted[client.ObjectKeyFromObject(inv)]
	return p.result, ok && p.uid == inv.UID
}

// Forget implements Holder.
func (w *Worker) Forget(key types.NamespacedName) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.posted, key)
}

// publishTimeout bounds one diagnosis' publication, and so how long it
// holds its investigation's slot: report.Post's four attempts of at most
// 30 s each (the MCP client's timeout) and its 2+4+8 s of backoff, 134 s,
// fit in it. A rate limit's Retry-After that would outlast it ends the
// publication at once, as a failure naming the rate limit.
const publishTimeout = 3 * time.Minute

func (w *Worker) publishTimeout() time.Duration {
	if w.Accounting.PublishTimeout > 0 {
		return w.Accounting.PublishTimeout
	}
	return publishTimeout
}

// post calls post_message through the Doc's report connector.
func (w *Worker) post(ctx context.Context, d *v1alpha1.TakeCareDoc, destination string, pub doc.Publication, key string) error {
	return report.Post(ctx, w.Client, w.Accounting.Poster, w.clock().After, w.Accounting.Backoff,
		d.Namespace, d.Spec.Connectors.Report, destination, report.Message{Blocks: pub.Blocks(), Text: pub.Text(), Key: key})
}

// publicationKey is an investigation's identity as the report server's
// idempotency key: the same on every attempt and after a restart of the
// operator, another for each investigation.
func publicationKey(inv *v1alpha1.TakeCareInvestigation) string {
	return "investigation/" + string(inv.UID)
}
