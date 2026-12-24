// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

const (
	ns          = "takecare-system"
	engineNS    = "kagent"
	gwURL       = "http://agentgateway-proxy.takecare-system.svc"
	connMap     = "map"
	connCluster = "kubernetes"
	connMetrics = "prometheus"
	waitFor     = 20 * time.Second
)

// clock is the fixture's time. The reconciler reads it once, at the start
// of each reconcile, and stamps that reading on whatever the reconcile
// writes: a reconcile already running when a test moves the clock finishes
// on the old time, even for state it reads after the move. A test that
// moves the clock and then changes state whose time the reconciler records
// (a readiness transition, a registration) uses moveClock, which waits for
// a reconcile that read the new time; reconciles of one Intendant are
// serialized, so the stale one has ended by then.
type clock struct {
	mu    sync.Mutex
	now   time.Time
	reads int // the reconciler's readings since the last Set
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// reconcilerNow is the reconciler's reading, counted.
func (c *clock) reconcilerNow() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	return c.now
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now, c.reads = t, 0
}

func (c *clock) readSinceSet() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads > 0
}

// moveClock sets the clock, wakes the Intendant name and waits for a
// reconcile that read the new time (see clock).
func (f *fixture) moveClock(t *testing.T, name string, to time.Time) {
	t.Helper()
	f.clock.Set(to)
	f.poke(t, name)
	for deadline := time.Now().Add(waitFor); !f.clock.readSinceSet(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no reconcile of %s read the clock moved to %s", name, to.Format(time.RFC3339))
		}
	}
}

// testStart is the fixture's clock when it starts. The test Map servers
// load at that time too: a directory Map answers for dates at or after
// its load, so a Map loaded on the real clock would refuse the fixture's
// dates once the day has changed.
var testStart = time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)

type fixture struct {
	// surveysSeen holds, per Intendant, the survey names the last two
	// waitSurveys calls returned: last tells the new survey by name, not by
	// a creation time of one-second grain. Only waitSurveys writes it.
	surveysMu   sync.Mutex
	surveysSeen map[string][2][]string
	c           client.Client
	clock       *clock
	cfg         *rest.Config // admin: the fixtures and assertions
	operator    *rest.Config // the operator's ServiceAccount: the manager
	// op is a client as the operator, for the reconcilers a test calls
	// directly and the objects it stores as an earlier operator wrote
	// them: the names of its ModelConfigs and RemoteMCPServers are
	// reserved to it.
	op     client.Client
	scheme *runtime.Scheme
	stop   context.CancelFunc
	// runner, when set, runs the survey queue and runner too, their routes
	// to a connector, by "<intendant>/<connector>", pointing at test servers.
	runner bool
	routes sync.Map
	// spans and metrics are what the runner records.
	spans   *tracetest.InMemoryExporter
	metrics *SurveyMetrics
	// counted is the usage the runner counts.
	counted *usage.Metrics
	// runs is the engine's run half the runner's agent pass calls, and
	// passClock the runner's clock: it starts at testStart and moves.
	runs *fakeRuns
	// quiet and firstPassWait are the reconciler's waits; zero, none.
	quiet, firstPassWait time.Duration
	passClock            *offsetClock
	// passTimeout, when set, replaces the package's passTimeout for the
	// reconciler, the runner and the backstop.
	passTimeout time.Duration
	// usageURL, when set, is the Prometheus the runner measures its
	// passes with.
	usageURL atomic.Value
	// poster receives the digests the runner publishes; publishTimeout,
	// when set, bounds each from its lock.
	poster         *fakePoster
	publishTimeout time.Duration
	// after, when set, is the runner's clock for its waits (time.After
	// otherwise).
	after func(time.Duration) <-chan time.Time
	// canary is the gateway's answer to the call rule's canary (refused
	// unless a test says otherwise), canaries the canaries sent.
	canary fakeCanary
	// bib, when set, is the Bib of the Intendant's agent and of the
	// operator on its routes, for the reconciler and the runner.
	bib *roleagent.Bib
	// gate, when set, is the runner's view of the agent's rendering.
	gate runs.AgentGate
}

// fakeCanary answers the call rule's canary with the verdict a test sets.
type fakeCanary struct {
	verdict atomic.Value
	sent    atomic.Int32
}

func (c *fakeCanary) CallRuleCanary(context.Context, mcp.Endpoint) (mcp.CanaryVerdict, int) {
	c.sent.Add(1)
	v, _ := c.verdict.Load().(mcp.CanaryVerdict)
	switch v {
	case mcp.CanaryLetThrough:
		return v, http.StatusOK
	case mcp.CanaryPending:
		return v, 0
	case mcp.CanaryClosed:
		return v, http.StatusBadRequest
	}
	return mcp.CanaryRefused, http.StatusForbidden
}

func start(t *testing.T) *fixture { return startWith(t, false) }

// startRunner starts the reconciler with the survey runner.
func startRunner(t *testing.T) *fixture { return startWith(t, true) }

func startWith(t *testing.T, runner bool, opts ...func(*fixture)) *fixture {
	t.Helper()
	env := testenv.StartOperator(t)
	cfg := env.Admin
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := NewSurveyMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	counted, err := usage.NewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	op, err := client.New(env.Operator, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{counted: counted,
		c: c, clock: &clock{now: testStart}, cfg: cfg, operator: env.Operator, op: op, scheme: scheme, runner: runner,
		spans: tracetest.NewInMemoryExporter(), metrics: metrics,
		runs: &fakeRuns{}, passClock: &offsetClock{base: testStart, t0: time.Now()}, poster: &fakePoster{},
	}
	for _, o := range opts {
		o(f)
	}
	f.startManager(t)
	return f
}

// usage is the runner's usage source: none until a test sets usageURL.
func (f *fixture) usage(*v1alpha1.TakeCarePlatform) usage.Source {
	u, _ := f.usageURL.Load().(string)
	if u == "" {
		return nil
	}
	return usage.Prometheus{HTTP: &http.Client{Timeout: 10 * time.Second}, URL: u}
}

// pass is the fixture's pass timeout: passTimeout unless a test sets one.
func (f *fixture) pass() time.Duration {
	if f.passTimeout != 0 {
		return f.passTimeout
	}
	return passTimeout
}

// startManager runs a manager with the Intendant's reconciler; restart
// stops it and runs a fresh one, as an operator restart would.
func (f *fixture) startManager(t *testing.T) {
	t.Helper()
	skip := true
	mgr, err := ctrl.NewManager(f.operator, ctrl.Options{
		Scheme: f.scheme, Cache: cachescope.Options(ns, engineNS, platform.OperatorNamespaceKinds()), Client: cachescope.ClientOptions(),
		Metrics: metricsserver.Options{BindAddress: "0"}, Controller: config.Controller{SkipNameValidation: &skip},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("test"), OperatorNamespace: ns,
		EngineNamespace: engineNS, AgentKinds: (&kagent0103.Agents{}).AgentTypes(), Now: f.clock.reconcilerNow, Metrics: f.metrics, PassTimeout: f.pass(),
		Agents: &kagent0103.Agents{Client: mgr.GetClient(), Live: mgr.GetAPIReader()}, Models: &kagent0103.Models{Client: mgr.GetClient()},
		Quiet: f.quiet, FirstPassWait: f.firstPassWait, Bib: f.bib,
	}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	if f.runner {
		queue := runs.NewQueue(16)
		runner := &Runner{
			Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Queue: queue, GateRetry: 100 * time.Millisecond,
			Caller: &mcp.Client{HTTP: &http.Client{Timeout: time.Minute}}, Canary: &f.canary, Now: f.passClock.Now, Metrics: f.metrics,
			Runs: f.runs, EngineKind: kagent0103.Kind, EngineNamespace: engineNS, OperatorNamespace: ns, Usage: f.usage, UsageMetrics: f.counted, PassTimeout: f.pass(), PassInterval: 50 * time.Millisecond, PassClock: f.passClock,
			Tracer: sdktrace.NewTracerProvider(sdktrace.WithSyncer(f.spans)).Tracer("test"),
			Poster: f.poster, Backoff: time.Millisecond, Recorder: mgr.GetEventRecorder("test"), PublishTimeout: f.publishTimeout, After: f.after,
			AgentKinds: (&kagent0103.Agents{}).AgentTypes(), Bib: f.bib,
			Agents: f.gate, AgentWait: 300 * time.Millisecond, SendRetryWait: 50 * time.Millisecond,
			Route: func(_ string, role routes.Role, connector string) string {
				u, _ := f.routes.Load(role.Name + "/" + connector)
				s, _ := u.(string)
				return s
			},
		}
		// The backstop as the operator wires it, on the runner's clock.
		if err := (&SurveyQueuer{Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Queue: queue, Recorder: mgr.GetEventRecorder("test"),
			Runs: runner, PassTimeout: f.pass(), Now: f.passClock.Now}).SetupWithManager(mgr); err != nil {
			t.Fatal(err)
		}
		if err := mgr.Add(runner); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	// stop waits for the manager, its runner's goroutines included: a
	// restart never has two runners at once, as leader election ensures
	// on a cluster.
	f.stop = func() {
		cancel()
		<-done
	}
	t.Cleanup(cancel)
	go func() {
		defer close(done)
		_ = mgr.Start(ctx)
	}()
}

func (f *fixture) restart(t *testing.T) {
	t.Helper()
	f.stop()
	f.startManager(t)
}

func (f *fixture) platform(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	p := &v1alpha1.TakeCarePlatform{Name: "main"}
	p.Spec.Models = []v1alpha1.ModelSpec{{Name: "default", Model: "m", BaseURL: "https://x/v1", APIKeySecretRef: v1alpha1.SecretKeyRef{Name: "k", Key: "k"}}}
	p.Spec.Gateway.GatewayRef = &v1alpha1.ObjectRef{Name: "agentgateway-proxy"}
	p.Spec.Observability.Metrics = &v1alpha1.MetricsSpec{PrometheusURL: "http://prometheus"}
	if err := f.c.Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.Status.GatewayURL = gwURL
	if err := f.c.Status().Update(ctx, p); err != nil {
		t.Fatal(err)
	}
}

// connector creates a Ready connector of one type with these tools, each
// read, content when its name is listed in content.
func (f *fixture) connector(t *testing.T, name string, typ v1alpha1.ConnectorType, tools []string, content ...string) {
	t.Helper()
	ctx := context.Background()
	c := &v1alpha1.TakeCareConnector{Name: name, Namespace: ns}
	c.Spec.Types = []v1alpha1.ConnectorType{typ}
	c.Spec.MCP.Addon = name
	if typ == v1alpha1.ConnectorCluster {
		c.Spec.Kubernetes = &v1alpha1.KubernetesSpec{Namespaces: []v1alpha1.Namespace{"shop"}}
	}
	if typ == v1alpha1.ConnectorReport {
		c.Spec.Report = &v1alpha1.ReportSpec{Adapter: "log", Destinations: []v1alpha1.Destination{{Name: onCall, Target: "#on-call"}}}
	}
	if err := f.c.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		isContent := false
		for _, n := range content {
			isContent = isContent || n == tool
		}
		c.Status.Tools = append(c.Status.Tools, v1alpha1.ToolStatus{Name: tool, Class: v1alpha1.ToolRead, Content: isContent, Source: "annotation"})
	}
	meta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Test"})
	c.Status.ObservedGeneration = c.Generation // settled, as the connector controller leaves it
	if err := f.c.Status().Update(ctx, c); err != nil {
		t.Fatal(err)
	}
}

// newIntendant is the tests' Intendant, before mutate.
func newIntendant(name string, mutate func(*v1alpha1.TakeCareIntendant)) *v1alpha1.TakeCareIntendant {
	in := &v1alpha1.TakeCareIntendant{Name: name, Namespace: ns}
	in.Spec.Level = v1alpha1.LevelPractitioner
	in.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"shop"}}
	in.Spec.Connectors = v1alpha1.IntendantConnectors{Map: []string{connMap}, Cluster: []string{connCluster}, Metrics: []string{connMetrics}}
	if mutate != nil {
		mutate(in)
	}
	return in
}

func (f *fixture) intendant(t *testing.T, name string, mutate func(*v1alpha1.TakeCareIntendant)) {
	t.Helper()
	in := newIntendant(name, mutate)
	if err := f.c.Create(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

// wait returns the Intendant once check passes on it.
func (f *fixture) wait(t *testing.T, name string, check func(*v1alpha1.TakeCareIntendant) bool) *v1alpha1.TakeCareIntendant {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	var in v1alpha1.TakeCareIntendant
	for time.Now().Before(deadline) {
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &in); err == nil && check(&in) {
			return &in
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("intendant %s: %s; conditions %+v", name, f.triggerState(&in), in.Status.Conditions)
	return nil
}

// triggerState is what a timed-out wait on a trigger needs to be read: the
// registrations' digest and since, the pending trigger, the last survey,
// EngineReady's transition and the fixture clock's reading, so that a late
// stamp (a reconcile that read an earlier time) shows in the failure.
func (f *fixture) triggerState(in *v1alpha1.TakeCareIntendant) string {
	since, engine := "-", "-"
	if in.Status.RegistrationsSince != nil {
		since = in.Status.RegistrationsSince.UTC().Format(time.RFC3339)
	}
	if c := meta.FindStatusCondition(in.Status.Conditions, v1alpha1.ConditionEngineReady); c != nil {
		engine = fmt.Sprintf("%s since %s", c.Status, c.LastTransitionTime.UTC().Format(time.RFC3339))
	}
	return fmt.Sprintf("clock %s, registrationsSince %s, registrations %.12s, pendingTrigger %q, lastSurvey %q, EngineReady %s",
		f.clock.Now().UTC().Format(time.RFC3339), since, in.Status.Registrations, in.Status.PendingTrigger, in.Status.LastSurvey, engine)
}

// update changes the Intendant on a fresh read, again on a conflict: the
// reconciler patches its status meanwhile.
func (f *fixture) update(t *testing.T, name string, mutate func(*v1alpha1.TakeCareIntendant)) {
	t.Helper()
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var in v1alpha1.TakeCareIntendant
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &in); err != nil {
			return err
		}
		mutate(&in)
		return f.c.Update(context.Background(), &in)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func cond(in *v1alpha1.TakeCareIntendant, typ string) *metav1.Condition {
	return meta.FindStatusCondition(in.Status.Conditions, typ)
}

func isStatus(in *v1alpha1.TakeCareIntendant, typ string, s metav1.ConditionStatus) bool {
	c := cond(in, typ)
	return c != nil && c.Status == s && c.ObservedGeneration == in.Generation
}

func (f *fixture) policy(t *testing.T, name, connector string) (string, bool) {
	t.Helper()
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(routes.PolicyGVK)
	err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: routes.MCPPolicyName(routes.Role{Kind: "intendant", Name: name}, connector)}, u)
	if err != nil {
		return "", false
	}
	exprs, _, _ := unstructured.NestedSlice(u.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	if len(exprs) != 1 {
		t.Fatalf("policy %s: %v", connector, exprs)
	}
	return exprs[0].(string), true
}

// The happy path: every connector ready, the routes on the gateway with
// their allow-lists: the operator's tools and the agent's read tools.
func TestReadyWithItsRoutes(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool, toolPath})
	f.connector(t, connCluster, v1alpha1.ConnectorCluster, []string{toolNamespaces, toolResources, "pods_log"}, "pods_log")
	f.connector(t, connMetrics, v1alpha1.ConnectorMetrics, []string{mcp.RulesTool, "execute_query"})
	f.intendant(t, "intendant", nil)
	f.verdict(t, "intendant", "True", "True") // the gateway enforces the argument rule
	in := f.wait(t, "intendant", func(in *v1alpha1.TakeCareIntendant) bool {
		return isStatus(in, v1alpha1.ConditionReady, metav1.ConditionTrue) && isStatus(in, v1alpha1.ConditionConnectorsReady, metav1.ConditionTrue)
	})
	for _, c := range []string{v1alpha1.ConditionConnectorsReady, ConditionLevelSupported, ConditionScheduleValid, ConditionRoutesReady} {
		if !isStatus(in, c, metav1.ConditionTrue) {
			t.Errorf("%s: %+v", c, cond(in, c))
		}
	}
	if in.Status.Level != v1alpha1.LevelPractitioner || in.Status.ObservedGeneration != in.Generation {
		t.Errorf("level %s, observed %d of %d", in.Status.Level, in.Status.ObservedGeneration, in.Generation)
	}
	if want := time.Date(2026, 11, 12, 3, 0, 0, 0, time.UTC); in.Status.NextSurveyTime == nil || !in.Status.NextSurveyTime.Time.Equal(want) {
		t.Errorf("nextSurveyTime %v, want %v (03:00 UTC after 10:00)", in.Status.NextSurveyTime, want)
	}
	for conn, want := range map[string]string{
		connMap:     `mcp.tool.name in ["entry", "map_at", "path"]`,
		connCluster: `mcp.tool.name in ["namespaces_list", "resources_list"]`,
		connMetrics: `mcp.tool.name in ["get_rules"]`,
	} {
		got, ok := f.policy(t, "intendant", conn)
		if !ok || got != want {
			t.Errorf("policy of %s: %q, want %q", conn, got, want)
		}
	}
}

// The Map is required; the cluster and metrics connectors are optional,
// each one that cannot be read named.
func TestConnectors(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool})
	f.connector(t, connCluster, v1alpha1.ConnectorCluster, []string{toolNamespaces, toolResources}, toolResources)
	f.intendant(t, "partial", nil)
	// A connector is created, then its status set: a reconcile in between
	// sees it not Ready. Wait for the message on the connectors as they end.
	wants := []string{"connector map does not expose map_at", "connector kubernetes does not expose resources_list", "connector prometheus does not exist"}
	in := f.wait(t, "partial", func(in *v1alpha1.TakeCareIntendant) bool {
		c := cond(in, v1alpha1.ConditionConnectorsReady)
		if !isStatus(in, v1alpha1.ConditionReady, metav1.ConditionFalse) || c == nil {
			return false
		}
		for _, want := range wants {
			if !strings.Contains(c.Message, want) {
				return false
			}
		}
		return true
	})
	if c := cond(in, v1alpha1.ConditionConnectorsReady); c.Reason != ReasonMapMissing {
		t.Errorf("ConnectorsReady %+v", c)
	}
	if _, ok := f.policy(t, "partial", connCluster); ok {
		t.Error("a cluster connector without its state tools got a route")
	}

	f.intendant(t, "no-metrics", func(in *v1alpha1.TakeCareIntendant) {
		in.Spec.Connectors = v1alpha1.IntendantConnectors{Map: []string{"map2"}}
	})
	f.connector(t, "map2", v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool})
	in = f.wait(t, "no-metrics", func(in *v1alpha1.TakeCareIntendant) bool {
		return isStatus(in, v1alpha1.ConditionReady, metav1.ConditionTrue)
	})
	if c := cond(in, v1alpha1.ConditionConnectorsReady); c.Reason != ReasonConnectorDegrade ||
		!strings.Contains(c.Message, "no cluster connector") || !strings.Contains(c.Message, "no metrics connector") {
		t.Errorf("ConnectorsReady %+v", c)
	}
}

// TestCustomerKnowledgeWithoutReadTool: a customer's knowledge server
// whose tools are act (its annotations untrusted, spec 05) is named, with
// what to do, and given nothing.
func TestCustomerKnowledgeWithoutReadTool(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool})
	f.connector(t, "tickets", v1alpha1.ConnectorKnowledge, nil)
	c := &v1alpha1.TakeCareConnector{}
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "tickets"}, c); err != nil {
		t.Fatal(err)
	}
	c.Status.Tools = []v1alpha1.ToolStatus{{Name: "search_tickets", Class: v1alpha1.ToolAct, Source: "untrusted"}}
	if err := f.c.Status().Update(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	f.intendant(t, "customer", func(in *v1alpha1.TakeCareIntendant) {
		in.Spec.Connectors = v1alpha1.IntendantConnectors{Map: []string{connMap}, Knowledge: []string{"tickets"}}
	})
	f.wait(t, "customer", func(in *v1alpha1.TakeCareIntendant) bool {
		c := cond(in, v1alpha1.ConditionConnectorsReady)
		return c != nil && strings.Contains(c.Message, "connector tickets has no read tool to give the agent (a customer's server: its tools are act until its spec.tools lists them as read)")
	})
	if _, ok := f.policy(t, "customer", "tickets"); ok {
		t.Error("a knowledge connector without a read tool got a route")
	}
}

// Expert works as Practitioner, and says so; an invalid schedule is
// reported, with no next survey.
func TestLevelAndSchedule(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool})
	f.intendant(t, "expert", func(in *v1alpha1.TakeCareIntendant) {
		in.Spec.Level = v1alpha1.LevelExpert
		in.Spec.Connectors = v1alpha1.IntendantConnectors{Map: []string{connMap}}
	})
	in := f.wait(t, "expert", func(in *v1alpha1.TakeCareIntendant) bool {
		return isStatus(in, ConditionLevelSupported, metav1.ConditionFalse)
	})
	if c := cond(in, ConditionLevelSupported); c.Reason != ReasonNotImplemented || in.Status.Level != v1alpha1.LevelPractitioner {
		t.Errorf("LevelSupported %+v, level %s", c, in.Status.Level)
	}
	f.intendant(t, "bad-schedule", func(in *v1alpha1.TakeCareIntendant) {
		in.Spec.Schedule = "every day"
		in.Spec.Connectors = v1alpha1.IntendantConnectors{Map: []string{connMap}}
	})
	in = f.wait(t, "bad-schedule", func(in *v1alpha1.TakeCareIntendant) bool {
		return isStatus(in, ConditionScheduleValid, metav1.ConditionFalse)
	})
	if in.Status.NextSurveyTime != nil || !isStatus(in, v1alpha1.ConditionReady, metav1.ConditionFalse) {
		t.Errorf("an invalid schedule: next %v, Ready %+v", in.Status.NextSurveyTime, cond(in, v1alpha1.ConditionReady))
	}
}

// A route the Intendant no longer needs goes.
func TestRoutesPruned(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool})
	f.connector(t, connMetrics, v1alpha1.ConnectorMetrics, []string{mcp.RulesTool})
	f.intendant(t, "pruned", func(in *v1alpha1.TakeCareIntendant) {
		in.Spec.Connectors = v1alpha1.IntendantConnectors{Map: []string{connMap}, Metrics: []string{connMetrics}}
	})
	f.wait(t, "pruned", func(in *v1alpha1.TakeCareIntendant) bool {
		_, ok := f.policy(t, "pruned", connMetrics)
		return ok
	})
	f.update(t, "pruned", func(in *v1alpha1.TakeCareIntendant) { in.Spec.Connectors.Metrics = nil })
	f.wait(t, "pruned", func(*v1alpha1.TakeCareIntendant) bool {
		_, ok := f.policy(t, "pruned", connMetrics)
		return !ok
	})
}
