// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/controller/connector"
)

// The intake reads the alert tokens by name, never by list or watch:
// Secrets are not cached (cachescope.ClientOptions), so the operator's
// Role holds get alone on them.
//
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get,namespace=takecare-system

// Defaults and names the chart and the intake agree on (spec 02 §1).
const (
	MaxBody         = 1 << 20
	TokenSecretName = connector.DefaultAlertsTokenSecret
	TokenSecretKey  = "token"
	roleDoc         = "doc"
	defaultCooldown = 15 * time.Minute
)

// Reasons an alert is not turned into a new investigation.
const (
	ReasonOutOfScope = "out_of_scope"
	// ReasonOutsideGround: the namespace is in a Doc's scope but is one of
	// its blind spots (ADR 0014 §2): nothing could be checked there.
	ReasonOutsideGround = "outside_ground"
	ReasonNotMatched    = "not_matched"
	ReasonNoRole        = "no_role"
	ReasonSuspended     = "suspended"
	// ReasonNameTooLong: the Doc was stored with a name past its bound
	// before the API refused it, and can never run.
	ReasonNameTooLong = "name_too_long"
	ReasonCooldown    = "cooldown"
	ReasonGrouped     = "grouped"
	ReasonDuplicate   = "duplicate"
	ReasonNotFiring   = "not_firing"
	ReasonNoNamespace = "no_namespace"
	// ReasonClusterMismatch: the alert's cluster label contradicts the
	// cluster its token identifies.
	ReasonClusterMismatch = "cluster_mismatch"
	// ReasonRateLimited: the alert would have started an investigation,
	// but its cluster has spent its tokens (Limiter).
	ReasonRateLimited = "rate_limited"
	// ReasonOverCap: the delivery held more than MaxAlertsPerWebhook
	// alerts; those past the cap are not handled.
	ReasonOverCap = "over_cap"
)

// Metrics of the intake (spec 02, "Metrics").
type Metrics struct {
	Received prometheus.Counter
	Ignored  *prometheus.CounterVec
	Created  prometheus.Counter
	Resolved *prometheus.CounterVec
}

// NewMetrics creates and registers the intake's metrics.
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	received, err := register(reg, prometheus.NewCounter(prometheus.CounterOpts{Name: "takecare_alerts_received_total", Help: "Alerts received on the webhook."}))
	if err != nil {
		return nil, err
	}
	ignored, err := register(reg, prometheus.NewCounterVec(prometheus.CounterOpts{Name: "takecare_alerts_ignored_total", Help: "Alerts that created no investigation, by reason."}, []string{"reason"}))
	if err != nil {
		return nil, err
	}
	created, err := register(reg, prometheus.NewCounter(prometheus.CounterOpts{Name: "takecare_investigations_created_total", Help: "Investigations created from alerts."}))
	if err != nil {
		return nil, err
	}
	resolved, err := register(reg, prometheus.NewCounterVec(prometheus.CounterOpts{Name: "takecare_alerts_resolved_total", Help: "Firing alerts resolved to a Map entry at intake, by result: hit, miss, unavailable, none."}, []string{"result"}))
	if err != nil {
		return nil, err
	}
	return &Metrics{Received: received, Ignored: ignored, Created: created, Resolved: resolved}, nil
}

// register registers a collector, or returns the one already registered
// under the same name (the manager is built once per process, tests build
// it more often).
func register[C prometheus.Collector](reg prometheus.Registerer, c C) (C, error) {
	if err := reg.Register(c); err != nil {
		if already, ok := errors.AsType[prometheus.AlreadyRegisteredError](err); ok {
			if existing, ok := already.ExistingCollector.(C); ok {
				return existing, nil
			}
		}
		return c, fmt.Errorf("register alert metrics: %w", err)
	}
	return c, nil
}

// Handler serves POST /v1/alerts. Every replica serves it: creating the
// record is idempotent, the run happens on the leader.
type Handler struct {
	// Client is the manager's client: it reads the Docs and connectors
	// from the cache, the token Secrets by name from the API server (they
	// are not cached; tokens keeps them TokenTTL, so a rotated Secret is
	// seen without a restart), and writes investigations.
	Client client.Client
	// TokenSecret names the Secret holding the bearer token in the
	// operator namespace (key TokenSecretKey); empty means TokenSecretName.
	// The chart sets it from alerting.existingSecret.
	TokenSecret string
	// Reader reads investigations by name straight from the API server:
	// the duplicate check, and the record recent() found, so that a fold
	// patches the current object.
	Reader client.Reader
	// Indexed says that Client reads investigations from a cache holding
	// IndexRecent (IndexInvestigations): recent() then lists one incident's
	// or one fingerprint's records instead of the namespace's. Off, it
	// lists through Reader by label, which the API server answers by
	// reading every investigation of the namespace.
	Indexed   bool
	Namespace string
	Metrics   *Metrics
	// Resolver finds a firing alert's Map entry; nil resolves nothing.
	Resolver Resolver
	// Now is replaceable in tests.
	Now func() time.Time
	// Limit bounds the investigations each cluster starts; nil means
	// NewLimiter's defaults.
	Limit *Limiter

	limitOnce sync.Once
	// created holds what this handler created, for as long as the cache
	// may not show it yet (Indexed only).
	created createdMemo
	// tokens holds the alert tokens read during the last TokenTTL.
	tokens tokenMemo
}

// delivery is the state of one webhook call.
type delivery struct {
	cluster string
	// seen holds the investigations this delivery created, by incident
	// key.
	seen map[string]*v1alpha1.TakeCareInvestigation
	// retryAfter is the longest wait a limited alert was told; zero when
	// none was limited.
	retryAfter time.Duration
}

// ServeHTTP authenticates, parses and records; it answers 202 once the
// records exist, the work being asynchronous, and 429 when the cluster's
// limit kept at least one alert from starting an investigation.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()
	logger := log.FromContext(ctx).WithName("alerts")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cluster, err := h.authenticate(ctx, r)
	if errors.Is(err, errTokensUnreadable) {
		logger.Error(err, "alerts not authenticated")
		http.Error(w, "could not check the token, retry", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		logger.V(1).Info("rejected", "reason", err.Error())
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil || len(body) > MaxBody {
		http.Error(w, "payload too large or unreadable", http.StatusBadRequest)
		return
	}
	var p Payload
	if err := json.Unmarshal(body, &p); err != nil {
		http.Error(w, "malformed Alertmanager payload", http.StatusBadRequest)
		return
	}
	// An error on one alert answers 503 although the alerts before it are
	// recorded: Alertmanager then resends the whole group, which is
	// idempotent by construction (the records' names are deterministic, a
	// resent alert is a duplicate). The metrics therefore count deliveries,
	// not distinct alerts (spec 02 §1).
	d := &delivery{cluster: cluster, seen: map[string]*v1alpha1.TakeCareInvestigation{}}
	for i, in := range fromAlertmanager(p) {
		h.Metrics.Received.Inc()
		if i >= MaxAlertsPerWebhook && in.state != stateResolved {
			h.ignore(ReasonOverCap)
			continue
		}
		// The token says the cluster; a cluster label that contradicts it
		// is not believed (ADR 0016 §5).
		if label := in.record.Labels[labelCluster]; label != "" && label != cluster {
			h.ignore(ReasonClusterMismatch)
			continue
		}
		in.record.Cluster = cluster
		if err := h.handle(ctx, in, d); err != nil {
			logger.Error(err, "alert not recorded", "alertname", in.record.Name, "fingerprint", in.record.Fingerprint)
			http.Error(w, "alert not recorded, retry", http.StatusServiceUnavailable)
			return
		}
	}
	if d.retryAfter > 0 {
		// The records already made stay. Alertmanager does not retry a
		// 429: a limited alert comes back with its group's next
		// notification (group_interval, repeat_interval).
		logger.V(1).Info("rate limited", "cluster", cluster, "retryAfter", d.retryAfter)
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(d.retryAfter.Seconds()))))
		http.Error(w, "too many investigations for this cluster, retry later", http.StatusTooManyRequests)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) limiter() *Limiter {
	h.limitOnce.Do(func() {
		if h.Limit == nil {
			h.Limit = NewLimiter()
		}
	})
	return h.Limit
}

func (h *Handler) ignore(reason string) { h.Metrics.Ignored.WithLabelValues(reason).Inc() }

// handle turns one alert into a record, or not, and says why not. Only a
// new investigation spends the cluster's limit: duplicates, cooldown and
// grouping cost nothing, so one incident's storm still folds.
func (h *Handler) handle(ctx context.Context, in incoming, d *delivery) error {
	seen := d.seen
	a := in.record
	ns := a.Namespace
	if in.state == stateResolved {
		h.ignore(ReasonNotFiring)
		return h.resolve(ctx, a)
	}
	if in.state != stateFiring {
		h.ignore(ReasonNotFiring)
		return nil
	}
	if ns == "" {
		h.ignore(ReasonNoNamespace)
		return nil
	}
	// The entity routes the alert (ADR 0015 §5): it is resolved first.
	a.Entity = h.entity(ctx, a)
	doc, reason, err := h.docFor(ctx, a)
	if err != nil {
		return err
	}
	if doc == nil {
		h.ignore(reason)
		return nil
	}
	name := InvestigationName(roleDoc, a.Fingerprint, a.FiredAt.Time)
	var existing v1alpha1.TakeCareInvestigation
	switch err := h.reader().Get(ctx, client.ObjectKey{Namespace: h.Namespace, Name: name}, &existing); {
	case err == nil:
		h.ignore(ReasonDuplicate)
		return nil
	case !apierrors.IsNotFound(err):
		return fmt.Errorf("get investigation %s: %w", name, err)
	}
	cooldown := defaultCooldown
	if c := doc.Spec.Investigation.Cooldown; c != nil {
		cooldown = c.Duration
	}
	since := h.now().Add(-cooldown)
	if recent, err := h.recent(ctx, v1alpha1.LabelFingerprint, labelSafe(a.Fingerprint), since); err != nil {
		return err
	} else if recent != nil {
		h.ignore(ReasonCooldown)
		return nil
	}
	key := IncidentKey(a)
	if inv, ok := seen[key]; ok {
		h.ignore(ReasonGrouped)
		return h.fold(ctx, inv, a)
	}
	if recent, err := h.recent(ctx, LabelIncident, key, since); err != nil {
		return err
	} else if recent != nil {
		h.ignore(ReasonGrouped)
		return h.fold(ctx, recent, a)
	}
	labels := map[string]string{
		v1alpha1.LabelRole:           roleDoc,
		v1alpha1.LabelFingerprint:    labelSafe(a.Fingerprint),
		v1alpha1.LabelAlertNamespace: labelSafe(ns),
		v1alpha1.LabelAlertName:      labelSafe(a.Name),
		LabelIncident:                key,
	}
	if a.Entity != "" {
		labels[v1alpha1.LabelAlertEntity] = labelSafe(strings.ReplaceAll(string(a.Entity), "/", "."))
	}
	if a.Cluster != "" {
		labels[v1alpha1.LabelAlertCluster] = labelSafe(a.Cluster)
	}
	inv := &v1alpha1.TakeCareInvestigation{
		Name: name, Namespace: h.Namespace, Labels: labels,
		Spec: v1alpha1.TakeCareInvestigationSpec{
			RoleRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareDoc, Name: doc.Name},
			Alert:   a,
			Level:   effectiveLevel(doc.Spec.Level),
			Silent:  in.silent,
		},
	}
	if ok, wait := h.limiter().Take(d.cluster, h.now()); !ok {
		h.ignore(ReasonRateLimited)
		d.retryAfter = max(d.retryAfter, wait)
		return nil
	}
	if err := h.Client.Create(ctx, inv); err != nil {
		h.limiter().Give(d.cluster, h.now())
		if apierrors.IsAlreadyExists(err) {
			h.ignore(ReasonDuplicate)
			return nil
		}
		return fmt.Errorf("create investigation %s: %w", name, err)
	}
	h.Metrics.Created.Inc()
	seen[key] = inv
	if h.Indexed {
		h.created.add(inv, h.now())
	}
	return nil
}

func (h *Handler) reader() client.Reader {
	if h.Reader != nil {
		return h.Reader
	}
	return h.Client
}

// LabelIncident carries the incident key on an investigation.
const LabelIncident = "takecare.agaetis.fr/incident"

// docFor finds the Doc whose scope covers the alert (ADR 0015 §5): its
// entity is in scope.entities, or its namespace in scope.namespaces; then
// its matchers and suspend. Candidates are taken by creation time, then
// name, so that an overlap, which the Doc controller flags (ScopeOverlap),
// still routes to the earlier Doc. An alert on one of the Doc's blind
// spots, its entity or its namespace, is outside_ground.
func (h *Handler) docFor(ctx context.Context, a v1alpha1.AlertRecord) (*v1alpha1.TakeCareDoc, string, error) {
	var docs v1alpha1.TakeCareDocList
	if err := h.Client.List(ctx, &docs, client.InNamespace(h.Namespace)); err != nil {
		return nil, "", fmt.Errorf("list TakeCareDocs: %w", err)
	}
	if len(docs.Items) == 0 {
		return nil, ReasonNoRole, nil
	}
	slices.SortFunc(docs.Items, func(x, y v1alpha1.TakeCareDoc) int {
		if c := x.CreationTimestamp.Compare(y.CreationTimestamp.Time); c != 0 {
			return c
		}
		return strings.Compare(x.Name, y.Name)
	})
	reason := ReasonOutOfScope
	for i := range docs.Items {
		d := &docs.Items[i]
		byEntity := a.Entity != "" && slices.Contains(d.Spec.Scope.Entities, a.Entity)
		byPlace := false
		if slices.Contains(d.Spec.Scope.Namespaces, v1alpha1.Namespace(a.Namespace)) {
			clusters, err := h.clustersOf(ctx, d)
			if err != nil {
				return nil, "", err
			}
			byPlace = slices.Contains(clusters, a.Cluster)
		}
		if !byEntity && !byPlace {
			continue
		}
		spot := v1alpha1.EntityKey("environment/" + a.Namespace)
		if a.Cluster != "" {
			spot = v1alpha1.EntityKey("environment/" + a.Cluster + "." + a.Namespace)
		}
		if byEntity {
			spot = a.Entity
		}
		if slices.ContainsFunc(d.Status.BlindSpots, func(s v1alpha1.BlindSpot) bool { return s.Entity == spot }) {
			reason = ReasonOutsideGround
			continue
		}
		if !matches(d.Spec.Alerts.Matchers, a.Labels) {
			reason = ReasonNotMatched
			continue
		}
		if d.Spec.Suspend {
			reason = ReasonSuspended
			continue
		}
		if len(d.Name) > v1alpha1.MaxDocName {
			// Stored before the API refused its name: it can never run
			// (its Ready says why), so no investigation waits on it.
			reason = ReasonNameTooLong
			continue
		}
		return d, "", nil
	}
	return nil, reason, nil
}

func matches(matchers []v1alpha1.AlertMatcher, labels map[string]string) bool {
	for _, m := range matchers {
		if labels[m.Name] != m.Value {
			return false
		}
	}
	return true
}

// recent returns the newest investigation carrying the label value created
// after since, if any.
func (h *Handler) recent(ctx context.Context, label, value string, since time.Time) (*v1alpha1.TakeCareInvestigation, error) {
	if !h.Indexed {
		var list v1alpha1.TakeCareInvestigationList
		if err := h.reader().List(ctx, &list, client.InNamespace(h.Namespace), client.MatchingLabels{label: value}); err != nil {
			return nil, fmt.Errorf("list investigations by %s: %w", label, err)
		}
		return newest(list.Items, since), nil
	}
	var list v1alpha1.TakeCareInvestigationList
	if err := h.Client.List(ctx, &list, client.InNamespace(h.Namespace), client.MatchingFields{IndexRecent: label + "=" + value}); err != nil {
		return nil, fmt.Errorf("list investigations by %s: %w", label, err)
	}
	// The cache may lag a record this handler created a moment ago (two
	// webhooks of one incident in a row): the memo covers that window.
	// What the cache or the memo holds is read again by name from the API
	// server, newest first, so that a deleted record is not believed and
	// a fold patches the current object.
	candidates := append(list.Items, h.created.match(label, value, h.now())...)
	for {
		inv := newest(candidates, since)
		if inv == nil {
			return nil, nil
		}
		var current v1alpha1.TakeCareInvestigation
		err := h.reader().Get(ctx, client.ObjectKeyFromObject(inv), &current)
		if err == nil {
			return &current, nil
		}
		if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("get investigation %s: %w", inv.Name, err)
		}
		candidates = slices.DeleteFunc(candidates, func(c v1alpha1.TakeCareInvestigation) bool { return c.Name == inv.Name })
	}
}

// newest is the newest of items created after since, nil if none.
func newest(items []v1alpha1.TakeCareInvestigation, since time.Time) *v1alpha1.TakeCareInvestigation {
	var out *v1alpha1.TakeCareInvestigation
	for i := range items {
		inv := &items[i]
		if inv.CreationTimestamp.Time.Before(since) {
			continue
		}
		if out == nil || inv.CreationTimestamp.After(out.CreationTimestamp.Time) {
			out = inv
		}
	}
	return out
}

// IndexRecent is the cache's field index of investigations by their
// fingerprint and their incident, each key being "<label>=<value>". The
// creation time is not in the key: one fingerprint's or one incident's
// records are few, and recent() keeps those created within the cooldown.
const IndexRecent = "metadata.labels.recent"

// IndexInvestigations registers IndexRecent on the manager's cache.
func IndexInvestigations(ctx context.Context, indexer client.FieldIndexer) error {
	if err := indexer.IndexField(ctx, &v1alpha1.TakeCareInvestigation{}, IndexRecent, recentKeys); err != nil {
		return fmt.Errorf("index investigations for the alert intake: %w", err)
	}
	return nil
}

// recentKeys is an investigation's values in IndexRecent.
func recentKeys(o client.Object) []string {
	var keys []string
	for _, label := range []string{v1alpha1.LabelFingerprint, LabelIncident} {
		if v, ok := o.GetLabels()[label]; ok {
			keys = append(keys, label+"="+v)
		}
	}
	return keys
}

// cacheLag bounds how long the cache may take to show a record created
// through the API server; an informer usually takes milliseconds.
const cacheLag = 30 * time.Second

// createdMemo remembers the investigations a handler created during the
// last cacheLag.
type createdMemo struct {
	mu    sync.Mutex
	items []createdItem
}

type createdItem struct {
	inv *v1alpha1.TakeCareInvestigation
	at  time.Time
}

func (m *createdMemo) add(inv *v1alpha1.TakeCareInvestigation, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items = slices.DeleteFunc(m.items, func(c createdItem) bool { return now.Sub(c.at) > cacheLag })
	m.items = append(m.items, createdItem{inv: inv.DeepCopy(), at: now})
}

// match returns copies of the investigations carrying the label value
// remembered during the last cacheLag before now: an older one is the
// cache's to show. One created without a creation time (a fake client)
// gets the time it was remembered.
func (m *createdMemo) match(label, value string, now time.Time) []v1alpha1.TakeCareInvestigation {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []v1alpha1.TakeCareInvestigation
	for _, c := range m.items {
		if now.Sub(c.at) > cacheLag || c.inv.Labels[label] != value {
			continue
		}
		inv := *c.inv.DeepCopy()
		if inv.CreationTimestamp.IsZero() {
			inv.CreationTimestamp = metav1.NewTime(c.at)
		}
		out = append(out, inv)
	}
	return out
}

// fold records an alert of the same incident on the existing investigation.
func (h *Handler) fold(ctx context.Context, inv *v1alpha1.TakeCareInvestigation, a v1alpha1.AlertRecord) error {
	if inv.Spec.Alert.Fingerprint == a.Fingerprint || slices.ContainsFunc(inv.Status.Alerts, func(g v1alpha1.GroupedAlert) bool { return g.Fingerprint == a.Fingerprint }) {
		return nil
	}
	if len(inv.Status.Alerts) >= 50 {
		return nil
	}
	patch := client.MergeFrom(inv.DeepCopy())
	inv.Status.Alerts = append(inv.Status.Alerts, v1alpha1.GroupedAlert{Name: a.Name, Fingerprint: a.Fingerprint, FiredAt: a.FiredAt})
	if err := h.Client.Status().Patch(ctx, inv, patch); err != nil {
		return fmt.Errorf("fold alert into %s: %w", inv.Name, err)
	}
	return nil
}

// resolve stamps resolvedAt on the investigation of a resolved alert.
func (h *Handler) resolve(ctx context.Context, a v1alpha1.AlertRecord) error {
	var inv v1alpha1.TakeCareInvestigation
	name := InvestigationName(roleDoc, a.Fingerprint, a.FiredAt.Time)
	if err := h.Client.Get(ctx, client.ObjectKey{Namespace: h.Namespace, Name: name}, &inv); err != nil {
		return client.IgnoreNotFound(err)
	}
	if inv.Status.ResolvedAt != nil {
		return nil
	}
	patch := client.MergeFrom(inv.DeepCopy())
	now := metav1.NewTime(h.now())
	inv.Status.ResolvedAt = &now
	if err := h.Client.Status().Patch(ctx, &inv, patch); err != nil {
		return fmt.Errorf("resolve %s: %w", name, err)
	}
	return nil
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// effectiveLevel is the level recorded at creation; Expert behaves as
// Practitioner in milestone 1 (spec 02 §7).
func effectiveLevel(l v1alpha1.Level) v1alpha1.Level {
	if l == "" {
		return v1alpha1.LevelApprentice
	}
	return l
}

// labelSafe trims a value to what a label accepts.
var labelUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func labelSafe(v string) string {
	v = labelUnsafe.ReplaceAllString(v, "_")
	if len(v) > 63 {
		v = v[:63]
	}
	return strings.Trim(v, "._-")
}
