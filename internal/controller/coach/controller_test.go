// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/mapserver"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	ns       = "takecare-system"
	engineNS = "kagent"
	gwURL    = "http://agentgateway-proxy.takecare-system.svc"
	// gatewayName is the Gateway's.
	gatewayName = "agentgateway-proxy"

	connK8s  = "kubernetes"
	connProm = "prometheus"
	connDep  = "deployments"
	connMap  = "map"
	connRep  = "report"
	// queryRange is the metrics connector's tool.
	queryRange = "query_range"
	// conditionAccepted is the engine's and the gateway's condition.
	conditionAccepted = "Accepted"
	// statusField is an object's status, and a condition's.
	statusField = "status"
	nameField   = "name"
	// connMetrics is a second metrics connector.
	connMetrics = "metrics"
	podsLog     = "pods_log"
	listAny     = "resources_list"
	// listDeployments is the deployments connector's tool.
	listDeployments = "list_deployments"
	// coachName is the Coach the fixtures create, coachAgent its agent.
	coachName  = "coach"
	coachAgent = v1alpha1.CoachAgentPrefix + coachName
	// otherCoach is a Coach that never exists; elsewhere a namespace
	// that is not the operator's.
	otherCoach = "peaks"
	elsewhere  = "elsewhere"
	// reasonTest is the reason of the conditions the tests set.
	reasonTest = "Test"
)

var (
	kagentGV       = schema.GroupVersion{Group: "kagent.dev", Version: "v1alpha2"}
	agentGVK       = kagentGV.WithKind("Agent")
	modelConfigGVK = kagentGV.WithKind("ModelConfig")
	shop           = v1alpha1.Namespace("shop")
	billing        = v1alpha1.Namespace("billing")
)

// TestMain gives controller-runtime a logger before envtest starts.
func TestMain(m *testing.M) {
	ctrl.SetLogger(logr.Discard())
	os.Exit(m.Run())
}

type fixture struct {
	c client.Client
	// maps routes the Coach's entry calls to a test Map server.
	maps *mapCaller
	// r is the reconciler the manager runs, on its cache.
	r *Reconciler
	// clock is how far the operator's time is ahead; stop stops it and
	// waits until it has.
	clock atomic.Int64
	stop  func()
}

// start runs the Coach's reconciler as the operator, under its own Roles:
// a request its Roles refuse fails the test. Each change is made to the
// reconciler before it runs.
func start(t *testing.T, changes ...func(*Reconciler)) *fixture {
	t.Helper()
	return startOn(t, testenv.StartOperator(t), changes...)
}

// startOn is start on an API server that runs already.
func startOn(t *testing.T, env testenv.Env, changes ...func(*Reconciler)) *fixture {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c, err := client.New(env.Admin, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{c: c, maps: &mapCaller{}}
	skip := true
	mgr, err := ctrl.NewManager(env.Operator, ctrl.Options{
		Scheme: scheme, Cache: cachescope.Options(ns, engineNS, platform.OperatorNamespaceKinds()), Client: cachescope.ClientOptions(),
		Metrics: metricsserver.Options{BindAddress: "0"}, Controller: config.Controller{SkipNameValidation: &skip},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Now().Add(time.Duration(f.clock.Load())) }
	r := &Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("test"), Now: now,
		OperatorNamespace: ns, EngineNamespace: engineNS,
		Engine: &kagent0103.Agents{Client: mgr.GetClient()}, Models: &kagent0103.Models{Client: mgr.GetClient()},
		Lookup: &coverage.Lookup{MCP: f.maps},
	}
	for _, change := range changes {
		change(r)
	}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	// The reviews' queuer, with nobody to serve the queue.
	if err := (&ReviewQueuer{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("test"), Now: now,
		Queue: runs.NewQueue(0), Runs: holder(false),
	}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	f.r = r
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	f.stop = sync.OnceFunc(func() {
		cancel()
		<-done
	})
	t.Cleanup(f.stop)
	go func() {
		defer close(done)
		_ = mgr.Start(ctx)
	}()
	return f
}

// platform creates the platform with a model and a ready gateway.
func (f *fixture) platform(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	p := &v1alpha1.TakeCarePlatform{Name: "main"}
	p.Spec.Models = []v1alpha1.ModelSpec{{Name: "default", Model: "m", BaseURL: "https://x/v1", APIKeySecretRef: v1alpha1.SecretKeyRef{Name: "k", Key: "k"}}}
	p.Spec.Gateway.GatewayRef = &v1alpha1.ObjectRef{Name: gatewayName}
	if err := f.c.Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.Status.GatewayURL = gwURL
	if err := f.c.Status().Update(ctx, p); err != nil {
		t.Fatal(err)
	}
}

// tools are discovered read tools, content when their name is in content.
func tools(names []string, content ...string) []v1alpha1.ToolStatus {
	out := make([]v1alpha1.ToolStatus, 0, len(names))
	for _, n := range names {
		out = append(out, v1alpha1.ToolStatus{Name: n, Class: v1alpha1.ToolRead, Content: slices.Contains(content, n), Source: "annotation"})
	}
	return out
}

// k8sTools are the cluster connector's: two lists and a content tool.
var k8sTools = tools([]string{"pods_list", listAny, podsLog}, podsLog)

// connector creates a connector of one type with discovered tools and a
// readiness.
func (f *fixture) connector(t *testing.T, name string, typ v1alpha1.ConnectorType, discovered []v1alpha1.ToolStatus, ready bool) {
	t.Helper()
	ctx := context.Background()
	c := &v1alpha1.TakeCareConnector{Name: name, Namespace: ns}
	c.Spec.Types = []v1alpha1.ConnectorType{typ}
	c.Spec.MCP.Addon = name
	if typ == v1alpha1.ConnectorCluster {
		c.Spec.Kubernetes = &v1alpha1.KubernetesSpec{Namespaces: []v1alpha1.Namespace{shop, billing, "web"}}
	}
	if typ == v1alpha1.ConnectorReport {
		c.Spec.Report = &v1alpha1.ReportSpec{Adapter: "log", Destinations: []v1alpha1.Destination{{Name: "peaks", Target: "#peaks"}}}
	}
	if err := f.c.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	c.Status.Tools = discovered
	f.setReady(t, c, ready)
}

// setReady writes a connector's discovered tools and readiness.
func (f *fixture) setReady(t *testing.T, c *v1alpha1.TakeCareConnector, ready bool) {
	t.Helper()
	status := metav1.ConditionFalse
	if ready {
		status = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: status, Reason: reasonTest})
	if err := f.c.Status().Update(context.Background(), c); err != nil {
		t.Fatal(err)
	}
}

// coach creates a Coach on the shop namespace with the cluster and metrics
// connectors, before mutate.
func (f *fixture) coach(t *testing.T, name string, mutate func(*v1alpha1.TakeCareCoach)) {
	t.Helper()
	c := &v1alpha1.TakeCareCoach{Name: name, Namespace: ns}
	c.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{shop}}
	c.Spec.Connectors.Cluster = []string{connK8s}
	c.Spec.Connectors.Metrics = connProm
	if mutate != nil {
		mutate(c)
	}
	if err := f.c.Create(context.Background(), c); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) update(t *testing.T, name string, mutate func(*v1alpha1.TakeCareCoach)) {
	t.Helper()
	eventually(t, "update "+name, func() (bool, string) {
		c := f.getCoach(t, name)
		mutate(c)
		err := f.c.Update(context.Background(), c)
		return err == nil, fmt.Sprint(err)
	})
}

func (f *fixture) getCoach(t *testing.T, name string) *v1alpha1.TakeCareCoach {
	t.Helper()
	var c v1alpha1.TakeCareCoach
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &c); err != nil {
		t.Fatal(err)
	}
	return &c
}

func eventually(t *testing.T, what string, cond func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	last := ""
	for time.Now().Before(deadline) {
		ok, msg := cond()
		if ok {
			return
		}
		last = msg
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s: %s", what, last)
}

// describe summarizes a Coach's conditions for failure messages.
func describe(c *v1alpha1.TakeCareCoach) string {
	parts := make([]string, 0, len(c.Status.Conditions))
	for _, x := range c.Status.Conditions {
		parts = append(parts, x.Type+"="+string(x.Status)+" "+x.Reason+": "+x.Message)
	}
	return strings.Join(parts, " | ")
}

// waitCondition waits for a condition, at the Coach's current generation.
func (f *fixture) waitCondition(t *testing.T, name, condType string, status metav1.ConditionStatus, reason string) *v1alpha1.TakeCareCoach {
	t.Helper()
	var c *v1alpha1.TakeCareCoach
	eventually(t, name+" "+condType+"="+string(status)+" "+reason, func() (bool, string) {
		c = f.getCoach(t, name)
		x := meta.FindStatusCondition(c.Status.Conditions, condType)
		if x == nil {
			return false, "no condition yet"
		}
		return x.Status == status && (reason == "" || x.Reason == reason) && x.ObservedGeneration == c.Generation, describe(c)
	})
	return c
}

// waitMessage waits for a reason of ConnectorsReady and a phrase of its
// message.
func (f *fixture) waitMessage(t *testing.T, name, reason, phrase string) {
	t.Helper()
	const condType = v1alpha1.ConditionConnectorsReady
	eventually(t, name+" "+condType+" "+reason+" saying "+phrase, func() (bool, string) {
		c := f.getCoach(t, name)
		x := meta.FindStatusCondition(c.Status.Conditions, condType)
		return x != nil && x.Reason == reason && strings.Contains(x.Message, phrase), describe(c)
	})
}

func (f *fixture) get(gvk schema.GroupVersionKind, namespace, name string) (*unstructured.Unstructured, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	err := f.c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, obj)
	return obj, err
}

// agentReady writes the conditions kagent sets once the pod runs, on
// coachName's model configuration and on its agent.
func (f *fixture) agentReady(t *testing.T) {
	t.Helper()
	for _, gvk := range []schema.GroupVersionKind{modelConfigGVK, agentGVK} {
		var obj *unstructured.Unstructured
		eventually(t, gvk.Kind+" "+coachAgent, func() (bool, string) {
			var err error
			obj, err = f.get(gvk, engineNS, coachAgent)
			return err == nil, fmt.Sprint(err)
		})
		// The controller applies these objects too: retry on a conflict.
		if err := testenv.UpdateStatus(context.Background(), f.c, obj, func(obj *unstructured.Unstructured) {
			obj.Object[statusField] = map[string]any{"conditions": []any{
				map[string]any{"type": conditionAccepted, statusField: "True", "reason": conditionAccepted, "message": "", "lastTransitionTime": "2026-11-25T00:00:00Z"},
				map[string]any{"type": "Ready", statusField: "True", "reason": "Ready", "message": "", "lastTransitionTime": "2026-11-25T00:00:00Z"},
			}}
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// expression is a policy's authorization expression, empty when it does
// not exist.
func (f *fixture) expression(t *testing.T, name string) string {
	t.Helper()
	p, err := f.get(routes.PolicyGVK, ns, name)
	if apierrors.IsNotFound(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	return strings.Join(e, " && ")
}

// roleObjects lists the names of the Coach's routes, policies and
// backends.
func (f *fixture) roleObjects(t *testing.T, name string) []string {
	t.Helper()
	var out []string
	for _, gvk := range routes.Kinds() {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		if err := f.c.List(context.Background(), list, client.InNamespace(ns), client.MatchingLabels{routes.RoleLabel: Kind + "." + name}); err != nil {
			t.Fatal(err)
		}
		out = slices.Grow(out, len(list.Items))
		for _, o := range list.Items {
			out = append(out, gvk.Kind+"/"+o.GetName())
		}
	}
	return out
}

func (f *fixture) events(t *testing.T, reason string) []string {
	t.Helper()
	var list eventsv1.EventList
	if err := f.c.List(context.Background(), &list, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, e := range list.Items {
		if e.Reason == reason {
			notes = append(notes, e.Note)
		}
	}
	return notes
}

// mapCaller sends the Coach's entry calls to a test Map server.
type mapCaller struct {
	url atomic.Value
}

func (m *mapCaller) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	url, _ := m.url.Load().(string)
	if url == "" {
		return mcp.Result{}, fmt.Errorf("no Map server")
	}
	ep.URL = url
	return (&mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}).Call(ctx, ep, tool, args)
}

// startMap serves a Map directory built from entries (key → YAML body
// after the key line).
func startMap(t *testing.T, entries map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for key, body := range entries {
		path := filepath.Join(dir, "map/"+key+".yaml")
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("key: "+key+"\ncreated: 2026-11-05\n"+body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := mapserver.New(mapserver.Config{Dir: dir, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv.URL + "/mcp"
}

// The Coach's routes and agent (spec 19 §9, §11), lot CO1b1: one MCP route
// per connector given to the agent, with its read tools and the listed
// content tools only, the same at every level; its A2A route and its model
// route; the metrics connector's, the collector's, with the argument rule
// of its scope, closed until a review proves it, which degrades the Coach
// and does not stop it; no route for the report connector (the
// operator's). Each route is controlled by
// the Coach. Practitioner and Expert work as Apprentice in 1.0. Deleted,
// the finalizer removes its routes, its agent and its metrics' series, then
// lets it go.
func TestRoutes(t *testing.T) {
	t.Parallel()
	m := testMetrics(t)
	f := start(t, func(r *Reconciler) { r.Metrics = m })
	f.platform(t)
	f.connector(t, connK8s, v1alpha1.ConnectorCluster, k8sTools, true)
	f.connector(t, connProm, v1alpha1.ConnectorMetrics, tools([]string{collect.QueryTool, queryRange}), true)
	f.connector(t, connDep, v1alpha1.ConnectorChanges, tools([]string{listDeployments}), true)
	f.connector(t, connRep, v1alpha1.ConnectorReport, tools([]string{"post_message"}), true)
	f.coach(t, "coach", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Connectors.Changes = []string{connDep}
		c.Spec.Connectors.Report = connRep
		c.Spec.ContentTools = []string{podsLog}
	})
	f.agentReady(t)
	c := f.waitCondition(t, "coach", v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	for _, x := range []struct {
		condType string
		status   metav1.ConditionStatus
		reason   string
	}{
		{v1alpha1.ConditionEngineReady, metav1.ConditionTrue, ReasonReady},
		{v1alpha1.ConditionLevelSupported, metav1.ConditionTrue, ReasonSupported},
		{v1alpha1.ConditionModelResolved, metav1.ConditionTrue, ReasonResolved},
		{v1alpha1.ConditionConnectorsReady, metav1.ConditionFalse, ReasonConnectorsDegraded},
		{v1alpha1.ConditionPeaksValid, metav1.ConditionTrue, ReasonPeaksValid},
	} {
		if got := meta.FindStatusCondition(c.Status.Conditions, x.condType); got == nil || got.Status != x.status || got.Reason != x.reason {
			t.Errorf("%s: want %s %s: %s", x.condType, x.status, x.reason, describe(c))
		}
	}
	if c.Status.Level != v1alpha1.LevelApprentice || !slices.Contains(c.Finalizers, Finalizer) {
		t.Errorf("level %s, finalizers %v", c.Status.Level, c.Finalizers)
	}
	// The floor is known, with no peak to give one, and the Coach never
	// writes RoleStatus's blind spots.
	if c.Status.ObservedGeneration != c.Generation || c.Status.BlindSpots != nil {
		t.Errorf("observedGeneration %d, blind spots %v", c.Status.ObservedGeneration, c.Status.BlindSpots)
	}
	role := roleOf(c)
	k8sRoute, depRoute, promRoute := routes.MCPRouteName(role, connK8s), routes.MCPRouteName(role, connDep), routes.MCPRouteName(role, connProm)
	eventually(t, "the routes", func() (bool, string) {
		got := f.roleObjects(t, "coach")
		slices.Sort(got)
		want := []string{
			"AgentgatewayBackend/" + routes.A2ARouteName(role),
			"AgentgatewayPolicy/" + depRoute, "AgentgatewayPolicy/" + k8sRoute,
			"AgentgatewayPolicy/" + promRoute, "AgentgatewayPolicy/" + routes.CallsPolicyName(role, connProm),
			"HTTPRoute/" + routes.A2ARouteName(role), "HTTPRoute/" + depRoute, "HTTPRoute/" + k8sRoute, "HTTPRoute/" + promRoute,
			"HTTPRoute/" + routes.ModelRouteName(role, "default"),
		}
		slices.Sort(want)
		return slices.Equal(got, want), strings.Join(got, " ")
	})
	f.metricsRouteClosed(t, c)

	k8sPolicy := `mcp.tool.name in ["pods_list", "pods_log", "resources_list"]`
	if got := f.expression(t, k8sRoute); got != k8sPolicy {
		t.Errorf("cluster allow-list = %s", got)
	}
	if got := f.expression(t, depRoute); got != `mcp.tool.name in ["list_deployments"]` {
		t.Errorf("changes allow-list = %s", got)
	}
	for _, name := range []string{k8sRoute, routes.A2ARouteName(role), routes.ModelRouteName(role, "default")} {
		r, err := f.get(routes.HTTPRouteGVK, ns, name)
		if err != nil {
			t.Fatal(err)
		}
		if ref := metav1.GetControllerOf(r); ref == nil || ref.Kind != v1alpha1.KindTakeCareCoach || ref.Name != "coach" || ref.BlockOwnerDeletion == nil || !*ref.BlockOwnerDeletion {
			t.Errorf("route %s is not controlled by its Coach: %v", name, r.GetOwnerReferences())
		}
		if l := r.GetLabels(); l[v1alpha1.LabelRole] != Kind || l["app.kubernetes.io/part-of"] != "takecare" {
			t.Errorf("route %s labels: %v", name, l)
		}
	}

	// Practitioner works as Apprentice, with the same allow-list.
	f.update(t, "coach", func(c *v1alpha1.TakeCareCoach) { c.Spec.Level = v1alpha1.LevelPractitioner })
	if c := f.waitCondition(t, "coach", v1alpha1.ConditionLevelSupported, metav1.ConditionFalse, ReasonNotImplemented); c.Status.Level != v1alpha1.LevelApprentice {
		t.Errorf("a Practitioner Coach works at %s", c.Status.Level)
	}
	if got := f.expression(t, k8sRoute); got != k8sPolicy {
		t.Errorf("cluster allow-list at Practitioner = %s", got)
	}

	// A content tool no longer listed leaves the allow-list; an unbound
	// connector loses its route and its policy.
	f.update(t, "coach", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.ContentTools = nil
		c.Spec.Connectors.Changes = nil
	})
	eventually(t, "the narrowed allow-list and the pruned route", func() (bool, string) {
		got := f.expression(t, k8sRoute)
		objs := strings.Join(f.roleObjects(t, "coach"), " ")
		return got == `mcp.tool.name in ["pods_list", "resources_list"]` && !strings.Contains(objs, connDep), got + " / " + objs
	})

	// Deletion: the finalizer removes the routes, the agent and the series,
	// then lets the Coach go.
	if n := testutil.CollectAndCount(m.Findings); n == 0 {
		t.Error("the Coach has no findings series")
	}
	if err := f.c.Delete(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the Coach, its routes and its agent gone", func() (bool, string) {
		err := f.c.Get(context.Background(), client.ObjectKeyFromObject(c), &v1alpha1.TakeCareCoach{})
		objs := f.roleObjects(t, "coach")
		_, agentErr := f.get(agentGVK, engineNS, coachAgent)
		return apierrors.IsNotFound(err) && len(objs) == 0 && apierrors.IsNotFound(agentErr), fmt.Sprint(err, objs, agentErr)
	})
	if n := testutil.CollectAndCount(m.Findings) + testutil.CollectAndCount(m.Readiness); n != 0 {
		t.Errorf("%d series of a Coach that is gone", n)
	}
}

// Without a usable cluster connector the Coach cannot read the workloads
// it reviews; without a bound metrics connector, what gave at past peaks;
// a metrics connector bound but not ready, or an optional connector that
// cannot be read, degrades the reviews without stopping the Coach; the
// report connector is checked when given; a listed content tool no
// connector exposes is said once (spec 19 §3.1).
func TestConnectors(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	f.coach(t, "coach", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Connectors.Changes = []string{connDep}
		c.Spec.ContentTools = []string{podsLog, "logs_get"}
	})
	c := f.waitCondition(t, "coach", v1alpha1.ConditionConnectorsReady, metav1.ConditionFalse, ReasonClusterMissing)
	if msg := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionConnectorsReady).Message; !strings.HasPrefix(msg, "connector kubernetes does not exist: the Coach cannot read the workloads it reviews") {
		t.Errorf("ConnectorsReady message = %q", msg)
	}
	if x := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionReady); !strings.HasPrefix(x.Message, "ConnectorsReady: ") {
		t.Errorf("Ready does not name the cluster connector: %s", x.Message)
	}

	// The cluster connector: the metrics one is missing.
	f.connector(t, connK8s, v1alpha1.ConnectorCluster, k8sTools, true)
	f.waitMessage(t, "coach", ReasonMetricsMissing, "metrics connector prometheus does not exist: the Coach cannot read what gave at past peaks")
	// Bound under another type, it is still missing.
	f.connector(t, connProm, v1alpha1.ConnectorHistory, tools([]string{queryRange}), true)
	f.waitMessage(t, "coach", ReasonMetricsMissing, "connector prometheus is bound as metrics but does not declare that type")
	f.update(t, "coach", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Metrics = connMetrics })
	f.connector(t, connMetrics, v1alpha1.ConnectorMetrics, tools([]string{collect.QueryTool}), false)

	// Bound and not ready, with the changes connector never discovered:
	// degraded, the content tools unknown while it is.
	f.connector(t, connDep, v1alpha1.ConnectorChanges, nil, false)
	// Degraded already held before the connector existed: wait for the
	// message that names it, then read the Coach.
	eventually(t, "ConnectorsReady degraded, naming the changes connector", func() (bool, string) {
		c = f.getCoach(t, "coach")
		x := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionConnectorsReady)
		return x != nil && x.Status == metav1.ConditionFalse && x.Reason == ReasonConnectorsDegraded &&
			strings.Contains(x.Message, "connector deployments was never discovered"), describe(c)
	})
	msg := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionConnectorsReady).Message
	if !strings.Contains(msg, "connector deployments was never discovered") || !strings.Contains(msg, "metrics connector metrics is not Ready") || !strings.Contains(msg, "the reviews do not name the others") || strings.Contains(msg, "logs_get") {
		t.Errorf("ConnectorsReady message = %q", msg)
	}
	if x := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionReady); strings.HasPrefix(x.Message, "ConnectorsReady: ") {
		t.Errorf("a degraded connector stops the Coach: %s", x.Message)
	}
	if objs := strings.Join(f.roleObjects(t, "coach"), " "); strings.Contains(objs, connDep) {
		t.Errorf("a connector never discovered is routed: %s", objs)
	}

	// Discovered and ready: the content tool no connector exposes is
	// named, once.
	var conn v1alpha1.TakeCareConnector
	for _, name := range []string{connDep, connMetrics} {
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &conn); err != nil {
			t.Fatal(err)
		}
		if name == connDep {
			conn.Status.Tools = tools([]string{listDeployments})
		}
		f.setReady(t, &conn, true)
	}
	phrase := "spec.contentTools lists logs_get, which no bound connector exposes as a content tool"
	// Only the metrics route's proof is left to wait for.
	eventually(t, "ConnectorsReady naming the metrics route and the content tool alone", func() (bool, string) {
		c = f.getCoach(t, "coach")
		x := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionConnectorsReady)
		return x != nil && x.Reason == ReasonConnectorsDegraded && strings.HasPrefix(x.Message, "metrics connector metrics is not queried: ") &&
			strings.Contains(x.Message, phrase) && !strings.Contains(x.Message, connDep), describe(c)
	})
	f.update(t, "coach", func(c *v1alpha1.TakeCareCoach) { c.Spec.Suspend = true })
	f.waitCondition(t, "coach", v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonSuspended)
	eventually(t, "one ContentToolUnknown event", func() (bool, string) {
		e := f.events(t, ReasonContentToolUnknown)
		return len(e) == 1 && e[0] == phrase, strings.Join(e, " | ")
	})

	// A report connector of another type.
	f.update(t, "coach", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Suspend = false
		c.Spec.Connectors.Report = connDep
	})
	f.waitMessage(t, "coach", ReasonConnectorMissing, "connector deployments is bound as report but does not declare that type")

	// A connector bound as metrics and in a slot of the agent's: its one
	// route is the collector's.
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: connMetrics}, &conn); err != nil {
		t.Fatal(err)
	}
	conn.Spec.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics, v1alpha1.ConnectorChanges}
	if err := f.c.Update(context.Background(), &conn); err != nil {
		t.Fatal(err)
	}
	f.update(t, "coach", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Connectors.Report = ""
		c.Spec.Connectors.Changes = []string{connMetrics}
	})
	c = f.waitCondition(t, "coach", v1alpha1.ConditionConnectorsReady, metav1.ConditionFalse, ReasonConnectorsDegraded)
	if msg := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionConnectorsReady).Message; !strings.Contains(msg, "connector metrics is the metrics connector too, whose route is the collector's alone: bind another connector as changes") {
		t.Errorf("ConnectorsReady message = %q", msg)
	}
	if got := f.expression(t, routes.MCPRouteName(roleOf(c), connMetrics)); got != "false" {
		t.Errorf("the shared connector's allow-list = %s", got)
	}
}

// Two Coaches of one namespace whose scopes overlap: the later one is
// ScopeOverlap, naming the other, and renders nothing; the earlier one is
// not flagged; a disjoint scope lifts it (spec 19 §3.1, ADR 0015 §5). An
// entity counts by its place only through a Map the Coach binds.
func TestScopeOverlap(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.maps.url.Store(startMap(t, map[string]string{
		"compute/checkout-api": "provenance: declared\nstatus: validated\nsources:\n  - kubernetes: shop/Deployment/checkout-api\n",
	}))
	f.platform(t)
	f.connector(t, connK8s, v1alpha1.ConnectorCluster, k8sTools, true)
	f.connector(t, connProm, v1alpha1.ConnectorMetrics, tools([]string{queryRange}), true)
	f.connector(t, connMap, v1alpha1.ConnectorMap, tools([]string{"entry", "map_at"}), true)
	var m v1alpha1.TakeCareConnector
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: connMap}, &m); err != nil {
		t.Fatal(err)
	}
	m.Status.MapRevision = "rev1"
	if err := f.c.Status().Update(context.Background(), &m); err != nil {
		t.Fatal(err)
	}
	f.coach(t, "coach", nil)
	f.waitCondition(t, "coach", v1alpha1.ConditionEngineReady, metav1.ConditionFalse, "AgentAcceptedPending")
	// A Coach's entities need a namespace beside them; without a Map, its
	// entity is not placed: no overlap.
	f.coach(t, "second", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{billing}, Entities: []v1alpha1.EntityKey{"compute/checkout-api"}}
	})
	f.waitCondition(t, "second", v1alpha1.ConditionEngineReady, metav1.ConditionFalse, "AgentAcceptedPending")
	f.update(t, "second", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Map = connMap })
	second := f.waitCondition(t, "second", v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonScopeOverlap)
	if msg := meta.FindStatusCondition(second.Status.Conditions, v1alpha1.ConditionReady).Message; !strings.Contains(msg, "TakeCareCoach coach, which came first (entity compute/checkout-api in namespace shop)") {
		t.Errorf("message = %q", msg)
	}
	// Equipped speaks of the current generation, under ScopeOverlap too.
	if e := meta.FindStatusCondition(second.Status.Conditions, v1alpha1.ConditionEquipped); e == nil || e.ObservedGeneration != second.Generation {
		t.Errorf("Equipped at generation %d: %+v", second.Generation, e)
	}
	eventually(t, "the later Coach's routes and agent removed", func() (bool, string) {
		objs := f.roleObjects(t, "second")
		_, err := f.get(agentGVK, engineNS, "takecare-coach-second")
		return len(objs) == 0 && apierrors.IsNotFound(err), strings.Join(objs, " ") + fmt.Sprint(err)
	})
	eventually(t, "one ScopeOverlap event", func() (bool, string) {
		e := f.events(t, v1alpha1.ReasonScopeOverlap)
		return len(e) == 1, strings.Join(e, " | ")
	})
	if c := f.getCoach(t, "coach"); meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionReady).Reason == v1alpha1.ReasonScopeOverlap {
		t.Errorf("the earlier Coach is flagged: %s", describe(c))
	}

	// A disjoint scope.
	f.update(t, "second", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{billing}}
	})
	f.waitCondition(t, "second", v1alpha1.ConditionEngineReady, metav1.ConditionFalse, "AgentAcceptedPending")

	// A shared namespace.
	f.update(t, "coach", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Scope.Namespaces = []v1alpha1.Namespace{shop, billing}
	})
	second = f.waitCondition(t, "second", v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonScopeOverlap)
	if msg := meta.FindStatusCondition(second.Status.Conditions, v1alpha1.ConditionReady).Message; !strings.Contains(msg, "(namespace billing)") {
		t.Errorf("message = %q", msg)
	}
}

// A person's pause on the role (ADR 0023): its Paused condition, its
// status.pause and its events through a pause, ignored values and an end;
// the operator, under its own Roles, never writes the annotation.
func TestPauseCycle(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.coach(t, "paused", nil)
	testenv.PauseCycle(t, f.c, testenv.WallClock, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareCoach), client.ObjectKey{Namespace: ns, Name: "paused"})
}
