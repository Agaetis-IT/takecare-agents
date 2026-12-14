// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	operatorNS   = testenv.OperatorNamespace
	engineNS     = testenv.EngineNamespace
	timeout      = 30 * time.Second
	gatewayURL   = "http://agentgateway-proxy.takecare-system.svc"
	droppedValue = "a-value-the-cache-must-drop"
)

type harness struct {
	t       *testing.T
	c       client.Client
	cache   client.Client
	ctx     context.Context
	metrics *Metrics
	r       *Reconciler
}

// start runs the Pisteur's controller under the operator's own Roles, with
// a short debounce, on a platform with a gateway URL and no Ranger; tune
// sets the reconciler before it starts.
func start(t *testing.T, tune ...func(*Reconciler)) *harness {
	t.Helper()
	env := testenv.StartOperator(t)
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	skip := true
	mgr, err := ctrl.NewManager(env.Operator, ctrl.Options{
		Scheme: scheme, Cache: cachescope.Options(operatorNS, engineNS, platform.OperatorNamespaceKinds()), Client: cachescope.ClientOptions(),
		Metrics: metricsserver.Options{BindAddress: "0"}, Controller: config.Controller{SkipNameValidation: &skip},
	})
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := NewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("test"),
		OperatorNamespace: operatorNS, EngineNamespace: engineNS, Metrics: metrics, Debounce: time.Second,
	}
	for _, f := range tune {
		f(r)
	}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		if err := mgr.Start(ctx); err != nil {
			t.Errorf("manager stopped: %v", err)
		}
	}()
	c, err := client.New(env.Admin, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, c: c, cache: mgr.GetClient(), ctx: ctx, metrics: metrics, r: r}
	p := &v1alpha1.TakeCarePlatform{Name: Name, Spec: v1alpha1.TakeCarePlatformSpec{
		Models:  []v1alpha1.ModelSpec{{Name: "default", Model: "m", BaseURL: "https://x/v1", APIKeySecretRef: v1alpha1.SecretKeyRef{Name: "k", Key: "k"}}},
		Gateway: v1alpha1.GatewaySpec{GatewayRef: &v1alpha1.ObjectRef{Name: "agentgateway-proxy", Namespace: operatorNS}},
	}}
	h.must(c.Create(ctx, p))
	p.Status.GatewayURL = gatewayURL
	h.must(c.Status().Update(ctx, p))
	return h
}

func (h *harness) must(err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) eventually(what string, ok func() (bool, string)) {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		var done bool
		if done, last = ok(); done {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %s: %s", what, last)
}

func (h *harness) pisteur(mutate func(*v1alpha1.TakeCarePisteur)) {
	h.t.Helper()
	p := &v1alpha1.TakeCarePisteur{Name: Name, Spec: v1alpha1.TakeCarePisteurSpec{
		RoleCommonSpec: v1alpha1.RoleCommonSpec{Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{operatorNS}}},
	}}
	if mutate != nil {
		mutate(p)
	}
	h.must(h.c.Create(h.ctx, p))
}

func (h *harness) get() *v1alpha1.TakeCarePisteur {
	h.t.Helper()
	var p v1alpha1.TakeCarePisteur
	h.must(h.c.Get(h.ctx, client.ObjectKey{Name: Name}, &p))
	return &p
}

// checks gives each finding as "check reason…", sorted.
func checks(fs []v1alpha1.PisteurFinding) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		s := string(f.Check)
		for _, e := range f.Evidence {
			s += " " + string(e.Reason)
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// sweptWith waits for a completed sweep whose findings are want.
func (h *harness) sweptWith(want ...string) *v1alpha1.TakeCarePisteur {
	h.t.Helper()
	slices.Sort(want)
	var p *v1alpha1.TakeCarePisteur
	h.eventually(fmt.Sprintf("a sweep with %v", want), func() (bool, string) {
		p = h.get()
		got := checks(p.Status.Findings)
		ok := p.Status.LastSweep != nil && p.Status.LastSweep.Outcome == v1alpha1.SweepCompleted && slices.Equal(got, want)
		return ok, fmt.Sprintf("last sweep %+v, findings %v", p.Status.LastSweep, got)
	})
	return p
}

func (h *harness) configMap() *corev1.ConfigMap {
	h.t.Helper()
	var cm corev1.ConfigMap
	h.must(h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: v1alpha1.PisteurFindingsConfigMap}, &cm))
	return &cm
}

func (h *harness) event(reason, contains string) {
	h.t.Helper()
	h.eventually("event "+reason, func() (bool, string) {
		var evs eventsv1.EventList
		if err := h.c.List(h.ctx, &evs); err != nil {
			return false, err.Error()
		}
		var seen []string
		for _, e := range evs.Items {
			if e.Regarding.Kind == v1alpha1.KindTakeCarePisteur && e.Reason == reason && strings.Contains(e.Note, contains) {
				return true, ""
			}
			seen = append(seen, e.Reason+": "+e.Note)
		}
		return false, strings.Join(seen, "; ")
	})
}

// Spec 17 §6, §7: a sweep on a platform with no Ranger lists GW-02's and no
// other finding, writes the full set in its ConfigMap, owned by the
// Pisteur, reports each check, and says the finding in an event; the
// Ranger's arrival resolves it at the next, debounced, sweep, and the
// ConfigMap is rewritten by server-side apply under the operator's Roles.
func TestSweepReportsAndResolves(t *testing.T) {
	h := start(t)
	h.pisteur(nil)
	p := h.sweptWith("GW-02 RangerAbsent")
	if f := p.Status.Findings[0]; f.Severity != v1alpha1.SeverityMedium || f.Family != v1alpha1.FamilyGateway || f.Remedy != "docs/how-to/pisteur-findings.md#gw-02" || f.FirstSeen.IsZero() {
		t.Errorf("finding %+v", f)
	}
	for _, c := range []struct {
		typ    string
		status metav1.ConditionStatus
		reason string
	}{
		{v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonSweepCompleted},
		{ConditionSwept, metav1.ConditionTrue, ReasonSweepCompleted},
		{ConditionFindingsOpen, metav1.ConditionFalse, ReasonNoHighFindings},
		{ConditionScheduleValid, metav1.ConditionTrue, ReasonScheduleValid},
		{v1alpha1.ConditionLevelSupported, metav1.ConditionTrue, ReasonSupported},
		{v1alpha1.ConditionModelResolved, metav1.ConditionTrue, ReasonNoModelNeeded},
		{v1alpha1.ConditionConnectorsReady, metav1.ConditionTrue, ReasonConnectorsReady},
		{v1alpha1.ConditionDegraded, metav1.ConditionTrue, v1alpha1.ReasonBlindSpots},
	} {
		got := meta.FindStatusCondition(p.Status.Conditions, c.typ)
		if got == nil || got.Status != c.status || got.Reason != c.reason {
			t.Errorf("condition %s: %+v, want %s %s", c.typ, got, c.status, c.reason)
		}
	}
	if len(p.Status.Checks) != len(v1alpha1.PisteurChecks) || p.Status.NextSweepTime == nil || p.Status.Level != v1alpha1.LevelApprentice ||
		p.Status.FindingsConfigMap != v1alpha1.PisteurFindingsConfigMap {
		t.Errorf("status: %d checks, next %v, level %s, configMap %q", len(p.Status.Checks), p.Status.NextSweepTime, p.Status.Level, p.Status.FindingsConfigMap)
	}
	cm := h.configMap()
	id := p.Status.Findings[0].ID
	if ref := metav1.GetControllerOf(cm); ref == nil || ref.UID != p.UID || len(cm.Data) != 1 || !strings.Contains(cm.Data[id], "RangerAbsent") {
		t.Errorf("ConfigMap: owner %v, data %v", metav1.GetControllerOf(cm), cm.Data)
	}
	h.event(EventFindingOpened, id)
	if got := testutil.ToFloat64(h.metrics.Findings.WithLabelValues("gateway", "Medium", "GW-02")); got != 1 {
		t.Errorf("takecare_pisteur_findings for GW-02: %v", got)
	}

	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		GuardrailCommonSpec: v1alpha1.GuardrailCommonSpec{Level: v1alpha1.LevelPractitioner},
		Masking:             v1alpha1.Masking{Builtins: []v1alpha1.MaskingBuiltin{"Email"}},
	}}))
	h.sweptWith()
	if cm := h.configMap(); len(cm.Data) != 0 {
		t.Errorf("the resolved finding stays in the ConfigMap: %v", cm.Data)
	}
	h.event(EventFindingResolved, id)
	if got := testutil.ToFloat64(h.metrics.Resolved.WithLabelValues("gateway", "GW-02")); got != 1 {
		t.Errorf("takecare_pisteur_findings_resolved_total for GW-02: %v", got)
	}

	// The Ranger at Apprentice: masking audits; the proposed Marker
	// raises its level.
	h.must(retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var rg v1alpha1.TakeCareRanger
		if err := h.c.Get(h.ctx, client.ObjectKey{Name: Name}, &rg); err != nil {
			return err
		}
		rg.Spec.Level = v1alpha1.LevelApprentice
		return h.c.Update(h.ctx, &rg)
	}))
	p = h.sweptWith("GW-02 MaskingAudit")
	if len(p.Status.ProposedMarkers) != 1 || p.Status.ProposedMarkers[0].ID != "m-masking" || p.Status.Findings[0].Marker != "m-masking" {
		t.Errorf("proposed markers %+v", p.Status.ProposedMarkers)
	}
}

// A level above Apprentice is not implemented in 1.0: the Pisteur says so
// and works as Apprentice (spec 17 §2).
func TestLevelAboveApprentice(t *testing.T) {
	h := start(t)
	h.pisteur(func(p *v1alpha1.TakeCarePisteur) { p.Spec.Level = v1alpha1.LevelExpert })
	p := h.sweptWith("GW-02 RangerAbsent")
	if c := meta.FindStatusCondition(p.Status.Conditions, v1alpha1.ConditionLevelSupported); c == nil || c.Status != metav1.ConditionFalse || c.Reason != ReasonNotImplemented {
		t.Errorf("LevelSupported %+v", c)
	}
	if p.Status.Level != v1alpha1.LevelApprentice {
		t.Errorf("effective level %s", p.Status.Level)
	}
}

// A reconcile that changes nothing writes nothing: the status keeps its
// resource version.
func TestUnchangedStatusIsNotWritten(t *testing.T) {
	h := start(t)
	h.pisteur(nil)
	h.sweptWith("GW-02 RangerAbsent")
	var rv string
	h.eventually("no pending change, the operator's cache at the last status", func() (bool, string) {
		h.r.mu.Lock()
		pending := !h.r.changedAt.IsZero()
		h.r.mu.Unlock()
		if pending {
			return false, "a change waits for its sweep"
		}
		rv = h.get().ResourceVersion
		var cached v1alpha1.TakeCarePisteur
		if err := h.cache.Get(h.ctx, client.ObjectKey{Name: Name}, &cached); err != nil {
			return false, err.Error()
		}
		return cached.ResourceVersion == rv, cached.ResourceVersion + " != " + rv
	})
	// The manager keeps running and may still write (a watch event that
	// came after the wait above debounces into a sweep of its own): a
	// resource version alone cannot tell its write from this Reconcile's.
	// So this Reconcile runs on a reconciler of its own, with no pending
	// change, whose client counts the status writes it sends.
	w := &statusWrites{Client: h.r.Client}
	r := &Reconciler{
		Client: w, Reader: h.r.Reader, Recorder: h.r.Recorder, OperatorNamespace: h.r.OperatorNamespace,
		EngineNamespace: h.r.EngineNamespace, Metrics: h.r.Metrics, Debounce: h.r.Debounce,
	}
	if _, err := r.Reconcile(h.ctx, ctrl.Request{Name: Name}); err != nil {
		t.Fatal(err)
	}
	if n := w.count.Load(); n != 0 {
		t.Errorf("an unchanged status was written: %d status writes (resource version %s at the wait, %s now)", n, rv, h.get().ResourceVersion)
	}
}

// statusWrites is a client that counts the status writes sent through it.
type statusWrites struct {
	client.Client
	count atomic.Int32
}

func (c *statusWrites) Status() client.SubResourceWriter {
	return &countedWriter{SubResourceWriter: c.Client.Status(), count: &c.count}
}

type countedWriter struct {
	client.SubResourceWriter
	count *atomic.Int32
}

func (w *countedWriter) Create(ctx context.Context, obj, sub client.Object, opts ...client.SubResourceCreateOption) error {
	w.count.Add(1)
	return w.SubResourceWriter.Create(ctx, obj, sub, opts...)
}

func (w *countedWriter) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	w.count.Add(1)
	return w.SubResourceWriter.Update(ctx, obj, opts...)
}

func (w *countedWriter) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
	w.count.Add(1)
	return w.SubResourceWriter.Patch(ctx, obj, patch, opts...)
}

func (w *countedWriter) Apply(ctx context.Context, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
	w.count.Add(1)
	return w.SubResourceWriter.Apply(ctx, obj, opts...)
}

// A ConfigMap of the findings' name the Pisteur does not own is never
// touched: the sweep fails and says which step, once.
func TestForeignConfigMap(t *testing.T) {
	h := start(t)
	h.must(h.c.Create(h.ctx, &corev1.ConfigMap{Name: v1alpha1.PisteurFindingsConfigMap, Namespace: operatorNS, Data: map[string]string{"k": "v"}}))
	h.pisteur(nil)
	h.eventually("a failed sweep", func() (bool, string) {
		p := h.get()
		c := meta.FindStatusCondition(p.Status.Conditions, ConditionSwept)
		return c != nil && c.Status == metav1.ConditionFalse && strings.Contains(c.Message, "findings ConfigMap"), fmt.Sprintf("%+v", c)
	})
	h.event(ReasonSweepFailed, "findings ConfigMap")
	if cm := h.configMap(); cm.Data["k"] != "v" || len(cm.OwnerReferences) != 0 {
		t.Errorf("the foreign ConfigMap was changed: %+v", cm)
	}
}

// An agent of the engine's namespace aimed at a provider, carrying a
// provider's key, with no egress policy: AGT-03 and GW-01 (spec 17 §5.2,
// §5.4). Its pod reaches the operator's cache without the variable's
// value (§5.2).
func TestRogueAgent(t *testing.T) {
	h := start(t)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		GuardrailCommonSpec: v1alpha1.GuardrailCommonSpec{Level: v1alpha1.LevelPractitioner},
		Masking:             v1alpha1.Masking{Builtins: []v1alpha1.MaskingBuiltin{"Email"}},
		Caps:                v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: new(int32(60))}},
	}}))
	mc := &unstructured.Unstructured{}
	mc.SetGroupVersionKind(modelConfigGVK)
	mc.SetName("direct")
	mc.SetNamespace(engineNS)
	mc.Object["spec"] = map[string]any{"provider": "OpenAI", "model": "m", "apiKeySecret": "real-key", "apiKeySecretKey": "k",
		"openAI": map[string]any{"baseUrl": "https://api.openai.com/v1"}}
	h.must(h.c.Create(h.ctx, mc))
	agent := &unstructured.Unstructured{}
	agent.SetGroupVersionKind(AgentGVK)
	agent.SetName("rogue")
	agent.SetNamespace(engineNS)
	agent.Object["spec"] = map[string]any{"type": "Declarative", "description": "rogue",
		"declarative": map[string]any{"modelConfig": "direct", "systemMessage": "s"}}
	h.must(h.c.Create(h.ctx, agent))
	h.must(h.c.Create(h.ctx, &corev1.Pod{
		Name: "rogue-1", Namespace: engineNS, Labels: map[string]string{labelKagentApp: kagentAppValue, labelKagentAgent: "rogue"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "kagent", Image: "example.invalid/agent@sha256:" + strings.Repeat("0", 64),
			Env:     []corev1.EnvVar{{Name: "OPENAI_API_KEY", Value: droppedValue}},
			EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{Name: "rogue-env"}}}}}},
	}))
	h.pisteur(nil)
	// The harness's platform exports no traces: TRC-01 too. A customer's
	// agent has no Bib, and no Ranger renders its identity: AGT-02.
	p := h.sweptWith("AGT-02 NoIdentityMarker", "AGT-03 NotGateway ProviderKeyVariable", "GW-01 NoEgressPolicy", "TRC-01 NoTraceExport")
	h.event(EventFindingOpened, "AGT-03 Critical")
	// The variables a whole Secret brings are not in the pod spec: AGT-03
	// says it could not read them (spec 17 §5.2).
	i := slices.IndexFunc(p.Status.Checks, func(c v1alpha1.PisteurCheckStatus) bool { return c.Check == v1alpha1.CheckAGT03 })
	if i < 0 || !slices.Equal(p.Status.Checks[i].Reasons, []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotEnvFromNotInspected}) {
		t.Errorf("AGT-03 with an envFrom Secret: %+v", p.Status.Checks)
	}

	var cached corev1.Pod
	h.eventually("the pod in the operator's cache", func() (bool, string) {
		err := h.cache.Get(h.ctx, client.ObjectKey{Namespace: engineNS, Name: "rogue-1"}, &cached)
		return err == nil, fmt.Sprint(err)
	})
	if e := cached.Spec.Containers[0].Env; len(e) != 1 || e[0].Name != "OPENAI_API_KEY" || e[0].Value != "" || e[0].ValueFrom != nil {
		t.Errorf("the cached pod's variables: %+v", e)
	}
	cm := h.configMap()
	for _, v := range cm.Data {
		if strings.Contains(v, droppedValue) {
			t.Error("a variable's value reached the findings ConfigMap")
		}
	}
}
