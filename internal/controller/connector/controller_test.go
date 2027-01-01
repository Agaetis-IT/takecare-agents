// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	operatorNS   = "takecare-system"
	appNS        = "demo-apps"
	addonSA      = "takecare-addon-kubernetes"
	verbGet      = "get"
	resDBProxies = "dbproxies"
	groupRDS     = "rds.services.k8s.aws"
	rbacGroup    = "rbac.authorization.k8s.io"
	kindSA       = "ServiceAccount"
	toolPodsLog  = "pods_log"
	toolPodsList = "pods_list"
	driftName    = "drift"
	driftStar    = "drift-star"
	bearer       = "Bearer t"
	timeout      = 20 * time.Second
	tick         = 200 * time.Millisecond
)

// fakeLister routes the controller's MCP calls to a test server, whatever
// URL the controller computed (the add-on's Service does not exist here).
type fakeLister struct {
	client *mcp.Client
	url    string
	// lastEndpoint is what the controller asked for, for assertions.
	lastEndpoint mcp.Endpoint
	probeReply   string
	probeIsError bool
	probeCalls   int
	probeArgs    map[string]any
	// twice lists each tool twice, which mcptest's server cannot.
	twice atomic.Bool
}

func (f *fakeLister) ListTools(ctx context.Context, ep mcp.Endpoint) ([]mcp.Tool, error) {
	f.lastEndpoint = ep
	ep.URL = f.url
	tools, err := f.client.ListTools(ctx, ep)
	if f.twice.Load() {
		tools = append(tools, tools...)
	}
	return tools, err
}

func (f *fakeLister) Call(_ context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	if !ep.Allowed(tool, nil) {
		return mcp.Result{}, mcp.ErrCallForbidden
	}
	f.probeCalls++
	f.probeArgs = args
	return mcp.Result{IsError: f.probeIsError, Text: f.probeReply}, nil
}

type harness struct {
	t       *testing.T
	c       client.Client
	cfg     *rest.Config
	ctx     context.Context
	lister  *fakeLister
	r       *Reconciler
	now     time.Time
	statusz *fakeStatusz
}

// requeueSoon requeues every second: a Secret is read by name and not
// watched (spec 02 §3), so its change is seen at the next requeue.
func requeueSoon(r *Reconciler) { r.Requeue = time.Second }

func start(t *testing.T, srv *mcptest.Server, opts ...func(*Reconciler)) *harness {
	t.Helper()
	env := testenv.StartOperator(t)
	cfg := env.Admin
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, apiextensionsv1.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	skip := true
	// The operator's identity and cache: its Roles authorize every request.
	mgr, err := ctrl.NewManager(env.Operator, ctrl.Options{
		Scheme:     scheme,
		Metrics:    metricsserver.Options{BindAddress: "0"},
		Cache:      cachescope.Options(operatorNS, testenv.EngineNamespace, platform.OperatorNamespaceKinds()),
		Client:     cachescope.ClientOptions(),
		Controller: config.Controller{SkipNameValidation: &skip},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, cfg: cfg, now: time.Now()}
	h.lister = &fakeLister{client: &mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}, url: srv.URL, probeReply: "[]"}
	h.statusz = startStatusz(t)
	h.r = &Reconciler{Client: mgr.GetClient(), Recorder: mgr.GetEventRecorder("test"), OperatorNamespace: operatorNS, MCP: h.lister, HTTP: h.statusz.client, Now: func() time.Time { return h.now }}
	for _, opt := range opts {
		opt(h.r)
	}
	if err := h.r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		if err := mgr.Start(ctx); err != nil {
			t.Errorf("manager stopped: %v", err)
		}
	}()
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	h.c, h.ctx = c, ctx
	h.must(c.Create(ctx, &corev1.Namespace{Name: appNS}))
	return h
}

func (h *harness) must(err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

// endpoints plays the endpoint controller, absent from envtest: one
// endpoint of the add-on's Service, ready or not.
func (h *harness) endpoints(service string, ready bool) {
	h.t.Helper()
	slice := &discoveryv1.EndpointSlice{
		Name: service + "-abc", Namespace: operatorNS, Labels: map[string]string{discoveryv1.LabelServiceName: service},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.9"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}}},
		Ports:       []discoveryv1.EndpointPort{{Name: new("http"), Port: new(int32(8080))}},
	}
	var existing discoveryv1.EndpointSlice
	if err := h.c.Get(h.ctx, client.ObjectKeyFromObject(slice), &existing); err == nil {
		existing.Endpoints = slice.Endpoints
		h.must(h.c.Update(h.ctx, &existing))
		return
	}
	h.must(h.c.Create(h.ctx, slice))
}

// addon creates what the chart renders for the kubernetes add-on: the
// Deployment, the ServiceAccount, a ready endpoint and a read-only Role in
// the app namespace.
func (h *harness) addon() { h.addonNamed(restartableAddon) }

// addonNamed is addon for the add-on named addon.
func (h *harness) addonNamed(addon string) {
	sa := addonNamePrefix + addon
	h.endpoints(sa, true)
	labels := map[string]string{"app": sa}
	h.must(h.c.Create(h.ctx, &appsv1.Deployment{
		Name: sa, Namespace: operatorNS,
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "s", Image: "x:1"}}}},
		},
	}))
	h.must(h.c.Create(h.ctx, &corev1.ServiceAccount{Name: sa, Namespace: operatorNS}))
	h.must(h.c.Create(h.ctx, &rbacv1.Role{
		Name: sa, Namespace: appNS,
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"pods", "pods/log", "events", "configmaps"}, Verbs: []string{verbGet, "list", "watch"}},
			{APIGroups: []string{groupRDS}, Resources: []string{resDBProxies}, Verbs: []string{verbGet, "list", "watch"}},
		},
	}))
	h.must(h.c.Create(h.ctx, &rbacv1.RoleBinding{
		Name: sa, Namespace: appNS,
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacGroup, Kind: "Role", Name: sa},
		Subjects: []rbacv1.Subject{{Kind: kindSA, Name: sa, Namespace: operatorNS}},
	}))
}

func (h *harness) connector(name string, spec v1alpha1.TakeCareConnectorSpec) {
	c := &v1alpha1.TakeCareConnector{Name: name, Namespace: operatorNS, Spec: spec}
	h.must(h.c.Create(h.ctx, c))
}

// acceptBackend plays agentgateway: it marks the generated backend Accepted.
func (h *harness) acceptBackend(name string) {
	h.t.Helper()
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(backendGVK)
	h.eventually("backend "+name, func() bool {
		return h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: "mcp-" + name}, obj) == nil
	})
	// The controller applies the backend too: retry on a conflict.
	h.must(testenv.UpdateStatus(h.ctx, h.c, obj, func(obj *unstructured.Unstructured) {
		obj.Object["status"] = map[string]any{"conditions": []any{map[string]any{
			"type": "Accepted", "status": "True", "reason": "Accepted", "message": "ok", "lastTransitionTime": metav1.Now().UTC().Format(time.RFC3339),
		}}}
	}))
}

func (h *harness) eventually(what string, ok func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(tick)
	}
	h.t.Fatalf("timed out waiting for %s", what)
}

func (h *harness) get(name string) *v1alpha1.TakeCareConnector {
	var c v1alpha1.TakeCareConnector
	if err := h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: name}, &c); err != nil {
		return nil
	}
	return &c
}

// waitCondition waits for a condition computed for the connector's current
// generation: a condition left by an earlier reconcile, with the same status
// and reason, does not count (it raced with the reconcile under CI load).
func (h *harness) waitCondition(name, condType string, status metav1.ConditionStatus, reason string) *metav1.Condition {
	h.t.Helper()
	var got *metav1.Condition
	h.eventually(fmt.Sprintf("%s %s=%s %s", name, condType, status, reason), func() bool {
		c := h.get(name)
		if c == nil {
			return false
		}
		got = meta.FindStatusCondition(c.Status.Conditions, condType)
		return got != nil && got.ObservedGeneration == c.Generation && got.Status == status && (reason == "" || got.Reason == reason)
	})
	return got
}

func clusterSpec(extra ...v1alpha1.ResourceRef) v1alpha1.TakeCareConnectorSpec {
	return v1alpha1.TakeCareConnectorSpec{
		Types:      []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster, v1alpha1.ConnectorLogs},
		MCP:        v1alpha1.MCPSpec{Addon: "kubernetes"},
		Kubernetes: &v1alpha1.KubernetesSpec{Namespaces: []v1alpha1.Namespace{appNS}, ExtraResources: extra},
	}
}

func TestClusterConnectorBecomesReady(t *testing.T) {
	t.Parallel()
	srv := mcptest.Start(t,
		mcptest.ToolSpec{Name: toolPodsList, ReadOnly: true},
		mcptest.ToolSpec{Name: toolPodsLog, ReadOnly: false},
		mcptest.ToolSpec{Name: "resources_delete", ReadOnly: false},
		mcptest.ToolSpec{Name: "mystery", Unannotated: true},
		mcptest.ToolSpec{Name: mcp.ProbeTool, ReadOnly: true, Reply: "[]"},
	)
	h := start(t, srv)
	h.addon()
	spec := clusterSpec(v1alpha1.ResourceRef{Resource: "configmaps"})
	// pods_log: class and content; pods_list: content only, its class kept
	// and no relaxation recorded (ADR 0014 §5).
	content := true
	spec.Tools = []v1alpha1.ToolOverride{{Name: toolPodsLog, Class: v1alpha1.ToolRead, Content: &content}, {Name: toolPodsList, Content: &content}}
	h.connector("kubernetes", spec)
	h.acceptBackend("kubernetes")
	h.waitCondition("kubernetes", v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)

	c := h.get("kubernetes")
	classes := map[string]string{}
	for _, tool := range c.Status.Tools {
		classes[tool.Name] = string(tool.Class) + "/" + tool.Source
		if tool.Content {
			classes[tool.Name] += "/content"
		}
	}
	want := map[string]string{toolPodsList: "read/annotation/content", toolPodsLog: "read/override/content", "resources_delete": "act/annotation", "mystery": "act/annotation", mcp.ProbeTool: "read/annotation"}
	for name, w := range want {
		if classes[name] != w {
			t.Errorf("tool %s = %s, want %s", name, classes[name], w)
		}
	}
	if len(c.Status.Overrides) != 1 || c.Status.Overrides[0].From != v1alpha1.ToolAct || c.Status.Overrides[0].To != v1alpha1.ToolRead {
		t.Errorf("overrides = %+v", c.Status.Overrides)
	}
	if c.Status.ToolCount != 5 || c.Status.LastDiscovery == nil || c.Status.ObservedGeneration != c.Generation {
		t.Errorf("status = count %d, lastDiscovery %v, observedGeneration %d", c.Status.ToolCount, c.Status.LastDiscovery, c.Status.ObservedGeneration)
	}
	// Spec 18 §3.2: a server that answers the same in both sessions of the
	// round is pinned, its digest in the status.
	if !strings.HasPrefix(c.Status.ToolsDigest, "sha256:") || !meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionToolsPinned) {
		t.Errorf("toolsDigest %q, ToolsPinned %+v", c.Status.ToolsDigest, meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionToolsPinned))
	}
	if got := h.lister.lastEndpoint.URL; got != "http://takecare-addon-kubernetes.takecare-system.svc:8080/mcp" {
		t.Errorf("the operator reaches the add-on's Service directly, got %s", got)
	}
	guard := meta.FindStatusCondition(c.Status.Conditions, ConditionReadOnlyGuard)
	if guard.Status != metav1.ConditionTrue || !strings.Contains(guard.Message, "sampled") {
		t.Errorf("ReadOnlyGuard = %+v", guard)
	}

	t.Run("a forbidden right on the add-on's ServiceAccount is caught, and the fix clears it", func(t *testing.T) {
		role := &rbacv1.Role{
			Name: driftName, Namespace: appNS,
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{verbGet}}},
		}
		h.must(h.c.Create(h.ctx, role))
		rb := &rbacv1.RoleBinding{
			Name: driftName, Namespace: appNS,
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacGroup, Kind: "Role", Name: driftName},
			Subjects: []rbacv1.Subject{{Kind: kindSA, Name: addonSA, Namespace: operatorNS}},
		}
		h.must(h.c.Create(h.ctx, rb))
		// Nothing watches Roles: the next discovery sees it.
		h.must(h.c.Patch(h.ctx, h.get("kubernetes"), client.RawPatch(types.MergePatchType, []byte(`{"spec":{"description":"touched"}}`))))
		cond := h.waitCondition("kubernetes", ConditionReadOnlyGuard, metav1.ConditionFalse, ReasonReadOnlyGuardViolated)
		if !strings.Contains(cond.Message, "read Secrets in "+appNS) {
			t.Errorf("message = %s", cond.Message)
		}
		h.waitCondition("kubernetes", v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonNotReady)
		h.must(h.c.Delete(h.ctx, rb))
		h.must(h.c.Delete(h.ctx, role))
		h.must(h.c.Patch(h.ctx, h.get("kubernetes"), client.RawPatch(types.MergePatchType, []byte(`{"spec":{"description":"touched again"}}`))))
		h.waitCondition("kubernetes", v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	})

	t.Run("a pod gone not ready (a revoked token on a report server) is seen at once", func(t *testing.T) {
		h.endpoints(addonSA, false)
		cond := h.waitCondition("kubernetes", v1alpha1.ConditionReachable, metav1.ConditionFalse, ReasonNoReadyEndpoint)
		if !strings.Contains(cond.Message, "check the pod's readiness") {
			t.Errorf("message = %s", cond.Message)
		}
		h.waitCondition("kubernetes", v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonNotReady)
		h.endpoints(addonSA, true)
		h.waitCondition("kubernetes", v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	})

	t.Run("a wildcard is caught cluster-wide", func(t *testing.T) {
		cr := &rbacv1.ClusterRole{Name: driftStar, Rules: []rbacv1.PolicyRule{{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}}}}
		h.must(h.c.Create(h.ctx, cr))
		crb := &rbacv1.ClusterRoleBinding{
			Name:     driftStar,
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacGroup, Kind: "ClusterRole", Name: driftStar},
			Subjects: []rbacv1.Subject{{Kind: kindSA, Name: addonSA, Namespace: operatorNS}},
		}
		h.must(h.c.Create(h.ctx, crb))
		h.must(h.c.Patch(h.ctx, h.get("kubernetes"), client.RawPatch(types.MergePatchType, []byte(`{"spec":{"description":"star"}}`))))
		cond := h.waitCondition("kubernetes", ConditionReadOnlyGuard, metav1.ConditionFalse, ReasonReadOnlyGuardViolated)
		if !strings.Contains(cond.Message, "cluster-wide") {
			t.Errorf("message = %s", cond.Message)
		}
		h.must(h.c.Delete(h.ctx, crb))
		h.must(h.c.Delete(h.ctx, cr))
	})
}

func TestDiscoveryCacheIsRefreshed(t *testing.T) {
	t.Parallel()
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.ProbeTool, ReadOnly: true})
	h := start(t, srv)
	h.addon()
	spec := clusterSpec(v1alpha1.ResourceRef{Group: groupRDS, Resource: resDBProxies})
	h.connector("kubernetes", spec)
	h.acceptBackend("kubernetes")

	// The CRD is not installed: reported, no restart.
	cond := h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionFalse, ReasonCRDNotInstalled)
	if !strings.Contains(cond.Message, "dbproxies.rds.services.k8s.aws") {
		t.Errorf("message = %s", cond.Message)
	}
	var dep appsv1.Deployment
	h.must(h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: addonSA}, &dep))
	if dep.Spec.Template.Annotations[restartAnnotation] != "" {
		t.Error("the add-on was restarted for a CRD that does not exist")
	}

	// The CRD appears but the server does not see it: one restart, then a
	// cooldown, then the server sees it.
	h.lister.probeIsError, h.lister.probeReply = true, "no matches for kind DBProxy"
	h.must(h.c.Create(h.ctx, dbProxyCRD()))
	h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionFalse, ReasonServerRestarted)
	h.must(h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: addonSA}, &dep))
	first := dep.Spec.Template.Annotations[restartAnnotation]
	if first == "" {
		t.Fatal("the add-on was not restarted")
	}
	h.must(h.c.Patch(h.ctx, h.get("kubernetes"), client.RawPatch(types.MergePatchType, []byte(`{"spec":{"description":"again"}}`))))
	cond = h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionFalse, ReasonServerRestarted)
	if !strings.Contains(cond.Message, "waiting") {
		t.Errorf("a second restart within the cooldown: %s", cond.Message)
	}
	h.must(h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: addonSA}, &dep))
	if dep.Spec.Template.Annotations[restartAnnotation] != first {
		t.Error("restarted twice within the cooldown")
	}
	h.lister.probeIsError, h.lister.probeReply = false, "[]"
	h.must(h.c.Patch(h.ctx, h.get("kubernetes"), client.RawPatch(types.MergePatchType, []byte(`{"spec":{"description":"seen"}}`))))
	h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionTrue, ReasonReady)
}

// A probe that the server answers with an error is never a listable resource:
// a refused one is reported as such, and one whose CRD was removed since as
// not installed. Neither restarts the add-on.
func TestResourceNoLongerListable(t *testing.T) {
	t.Parallel()
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.ProbeTool, ReadOnly: true})
	h := start(t, srv)
	h.addon()
	h.must(h.c.Create(h.ctx, dbProxyCRD()))
	h.connector("kubernetes", clusterSpec(v1alpha1.ResourceRef{Group: groupRDS, Resource: resDBProxies}))
	h.acceptBackend("kubernetes")
	h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionTrue, ReasonReady)
	answers := func(text string) {
		h.t.Helper()
		h.lister.probeIsError, h.lister.probeReply = true, text
		h.must(h.c.Patch(h.ctx, h.get("kubernetes"), client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"spec":{"description":%q}}`, text))))
	}

	for _, text := range []string{"failed to list resources: dbproxies is forbidden", "failed to list resources: the server could not find the requested resource"} {
		answers(text)
		cond := h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionFalse, ReasonNotListable)
		if !strings.Contains(cond.Message, "dbproxies.rds.services.k8s.aws") || strings.Contains(cond.Message, text) {
			t.Errorf("message = %s", cond.Message)
		}
	}

	h.must(h.c.Delete(h.ctx, dbProxyCRD()))
	h.eventually("the API server to serve dbproxies no more", func() bool {
		httpClient, err := rest.HTTPClientFor(h.cfg)
		h.must(err)
		fresh, err := apiutil.NewDynamicRESTMapper(h.cfg, httpClient)
		h.must(err)
		_, err = fresh.KindFor(schema.GroupVersionResource{Group: groupRDS, Resource: resDBProxies})
		return meta.IsNoMatchError(err)
	})
	answers("no matches for kind DBProxy")
	h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionFalse, ReasonCRDNotInstalled)
	var dep appsv1.Deployment
	h.must(h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: addonSA}, &dep))
	if got := dep.Spec.Template.Annotations[restartAnnotation]; got != "" {
		t.Errorf("the add-on was restarted at %s", got)
	}
}

// unconfirmed is the operator's client when the API server's discovery fails
// for one resource name.
type unconfirmed struct {
	client.Client
	name string
}

func (u unconfirmed) RESTMapper() meta.RESTMapper {
	return failingMapper{u.Client.RESTMapper(), u.name}
}

type failingMapper struct {
	meta.RESTMapper
	name string
}

const outage = "the backend of the group is down"

func (m failingMapper) KindFor(gvr schema.GroupVersionResource) (schema.GroupVersionKind, error) {
	if gvr.Resource == m.name {
		return schema.GroupVersionKind{}, errors.New(outage)
	}
	return m.RESTMapper.KindFor(gvr)
}

// A resource that the API server cannot confirm is not listable, and that is
// all: nothing restarts, and what the read-only guard finds is still said.
func TestDiscoveryNotRead(t *testing.T) {
	t.Parallel()
	t.Run("before the probe", func(t *testing.T) {
		t.Parallel()
		discoveryNotRead(t, resDBProxies)
	})
	t.Run("after the probe", func(t *testing.T) {
		t.Parallel()
		discoveryNotRead(t, "-") // the name stillServed asks for first
	})
}

func discoveryNotRead(t *testing.T, name string) {
	t.Helper()
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.ProbeTool, ReadOnly: true})
	h := start(t, srv, requeueSoon, func(r *Reconciler) { r.Client = unconfirmed{r.Client, name} })
	h.addon()
	h.must(h.c.Create(h.ctx, dbProxyCRD()))
	h.lister.probeIsError, h.lister.probeReply = true, `no matches for kind "DBProxy" in version "rds.services.k8s.aws/v1alpha1"`
	h.connector("kubernetes", clusterSpec(v1alpha1.ResourceRef{Group: groupRDS, Resource: resDBProxies}))
	h.acceptBackend("kubernetes")
	cond := h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionFalse, ReasonProbeFailed)
	if !strings.Contains(cond.Message, "dbproxies.rds.services.k8s.aws") || strings.Contains(cond.Message, outage) {
		t.Errorf("message = %s", cond.Message)
	}
	h.waitCondition("kubernetes", ConditionReadOnlyGuard, metav1.ConditionTrue, ReasonReady)

	h.must(h.c.Create(h.ctx, &rbacv1.Role{
		Name: driftName, Namespace: appNS,
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"apps"}, Resources: []string{"deployments"}, Verbs: []string{"patch"}}},
	}))
	h.must(h.c.Create(h.ctx, &rbacv1.RoleBinding{
		Name: driftName, Namespace: appNS,
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacGroup, Kind: historyRole, Name: driftName},
		Subjects: []rbacv1.Subject{{Kind: kindSA, Name: addonSA, Namespace: operatorNS}},
	}))
	h.waitCondition("kubernetes", ConditionReadOnlyGuard, metav1.ConditionFalse, ReasonReadOnlyGuardViolated)
	var dep appsv1.Deployment
	h.must(h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: addonSA}, &dep))
	if got := dep.Spec.Template.Annotations[restartAnnotation]; got != "" {
		t.Errorf("the add-on was restarted at %s", got)
	}
}

// readNodePools is probed as an extra resource is, without a namespace: the
// kind is cluster-scoped (spec 19 §4.1). Off, nothing is asked.
func TestNodePoolsAreProbed(t *testing.T) {
	t.Parallel()
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.ProbeTool, ReadOnly: true})
	h := start(t, srv)
	h.addon()
	h.connector("kubernetes", clusterSpec())
	h.acceptBackend("kubernetes")
	h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionTrue, ReasonNotApplicable)
	if h.lister.probeCalls != 0 {
		t.Errorf("%d probes with the opt-in off", h.lister.probeCalls)
	}

	h.must(h.c.Patch(h.ctx, h.get("kubernetes"), client.RawPatch(types.MergePatchType, []byte(`{"spec":{"kubernetes":{"readNodePools":true}}}`))))
	cond := h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionFalse, ReasonCRDNotInstalled)
	if !strings.Contains(cond.Message, "nodepools.karpenter.sh") {
		t.Errorf("message = %s", cond.Message)
	}

	h.must(h.c.Create(h.ctx, extraCRD("karpenter.sh", "nodepools", "nodepool", "NodePool", "v1", apiextensionsv1.ClusterScoped)))
	h.waitCondition("kubernetes", ConditionResourcesListable, metav1.ConditionTrue, ReasonReady)
	if diff := cmp.Diff(map[string]any{"apiVersion": "karpenter.sh/v1", "kind": "NodePool"}, h.lister.probeArgs); diff != "" {
		t.Errorf("the probe (-want +got):\n%s", diff)
	}
}

// dbProxyCRD is the demo's DBProxy CRD, an extra resource the server's
// discovery may not see yet.
func dbProxyCRD() *apiextensionsv1.CustomResourceDefinition {
	return extraCRD(groupRDS, resDBProxies, "dbproxy", "DBProxy", "v1alpha1", apiextensionsv1.NamespaceScoped)
}

func extraCRD(group, plural, singular, kind, version string, scope apiextensionsv1.ResourceScope) *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		Name: plural + "." + group,
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: group, Scope: scope,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: plural, Singular: singular, Kind: kind},
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{Name: version, Served: true, Storage: true,
				Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{Type: "object", XPreserveUnknownFields: new(true)}}}},
		},
	}
}

// The operator patches the kubernetes add-on's Deployment by name and no
// other (spec 02 §3): another add-on whose discovery is stale is reported,
// never restarted, and the operator's Role refuses the patch anyway.
func TestOnlyTheKubernetesAddonIsRestarted(t *testing.T) {
	t.Parallel()
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.ProbeTool, ReadOnly: true})
	h := start(t, srv)
	const other = "kubernetes-east"
	h.addonNamed(other)
	h.lister.probeIsError, h.lister.probeReply = true, "no matches for kind DBProxy"
	h.must(h.c.Create(h.ctx, dbProxyCRD()))
	spec := clusterSpec(v1alpha1.ResourceRef{Group: groupRDS, Resource: resDBProxies})
	spec.MCP.Addon = other
	h.connector("east", spec)
	h.acceptBackend("east")
	cond := h.waitCondition("east", ConditionResourcesListable, metav1.ConditionFalse, ReasonStaleDiscovery)
	if want := "restart Deployment takecare-addon-kubernetes-east"; !strings.Contains(cond.Message, want) {
		t.Errorf("message %q, want it to say %q", cond.Message, want)
	}
	var dep appsv1.Deployment
	h.must(h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: addonNamePrefix + other}, &dep))
	if got := dep.Spec.Template.Annotations[restartAnnotation]; got != "" {
		t.Errorf("the %s add-on was restarted at %s", other, got)
	}
	// What the operator's Roles allow, asked as the admin: a refused
	// request of the operator itself would fail the test (testenv).
	for name, want := range map[string]bool{addonNamePrefix + restartableAddon: true, addonNamePrefix + other: false} {
		sar := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
			User:   "system:serviceaccount:" + operatorNS + ":takecare-operator",
			Groups: []string{"system:serviceaccounts", "system:serviceaccounts:" + operatorNS, "system:authenticated"},
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace: operatorNS, Verb: "patch", Group: "apps", Resource: "deployments", Name: name,
			},
		}}
		h.must(h.c.Create(h.ctx, sar))
		if sar.Status.Allowed != want {
			t.Errorf("the operator may patch Deployment %s: %t, want %t", name, sar.Status.Allowed, want)
		}
	}
}

// refusesBackendsByField: the API server itself refuses a url's backend, by the
// gateway CRD's own rule, the status names the field, not the credential, and
// the backend of the address before is gone.
func (h *harness) refusesBackendsByField(t *testing.T) {
	for name, address := range credentialURLs {
		t.Run("a url the gateway backend cannot hold: "+name, func(t *testing.T) {
			h.connector(name, v1alpha1.TakeCareConnectorSpec{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorTickets}, MCP: v1alpha1.MCPSpec{URL: "https://MCP.Example.com./mcp"}})
			h.acceptBackend(name) // the API takes the host in lower case, with its final dot
			h.waitCondition(name, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
			h.must(h.c.Patch(h.ctx, h.get(name), client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"spec":{"mcp":{"url":%q}}}`, address))))
			cond := h.waitCondition(name, ConditionBackendAccepted, metav1.ConditionFalse, ReasonBackendRefused)
			if !strings.Contains(cond.Message, sniField+" (FieldValueInvalid)") {
				t.Errorf("message %q", cond.Message)
			}
			if !h.noBackend(name) {
				t.Error("the backend of the address before is kept")
			}
			if got := fmt.Sprintf("%+v", h.get(name).Status); strings.Contains(got, inHost) {
				t.Errorf("the status shows the credential: %s", got)
			}
		})
	}
}

func TestConnectorsThatCannotWork(t *testing.T) {
	t.Parallel()
	srv := mcptest.Start(t, mcptest.ToolSpec{Name: "search", ReadOnly: true})
	h := start(t, srv, requeueSoon)
	t.Run("an add-on that is not deployed", func(t *testing.T) {
		h.connector("absent", v1alpha1.TakeCareConnectorSpec{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics}, MCP: v1alpha1.MCPSpec{Addon: "prometheus"}})
		cond := h.waitCondition("absent", v1alpha1.ConditionReachable, metav1.ConditionFalse, ReasonAddonMissing)
		if !strings.Contains(cond.Message, "addons.prometheus") {
			t.Errorf("message = %s", cond.Message)
		}
	})
	t.Run("a url connector whose header Secret is missing, then not bound to it, then bound", func(t *testing.T) {
		h.connector("tickets", v1alpha1.TakeCareConnectorSpec{
			Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorTickets},
			MCP:   v1alpha1.MCPSpec{URL: "https://mcp.example.com/mcp", HeadersFrom: []v1alpha1.HeaderFrom{{Name: "Authorization", SecretKeyRef: v1alpha1.SecretKeyRef{Name: "tickets-token", Key: "token"}}}},
		})
		h.waitCondition("tickets", v1alpha1.ConditionReachable, metav1.ConditionFalse, ReasonSecretMissing)
		h.waitCondition("tickets", ConditionBackendAccepted, metav1.ConditionFalse, ReasonSecretMissing)
		secret := &corev1.Secret{Name: ticketsKey, Namespace: operatorNS, StringData: map[string]string{"token": bearer}}
		h.must(h.c.Create(h.ctx, secret))
		// Not bound, then bound to another connector: refused, no backend,
		// and the server never sees the value.
		for _, tc := range []struct{ label, want string }{{"", "is not bound to a connector"}, {"crm", "is bound to the connector crm"}} {
			label, want := tc.label, tc.want
			if label != "" {
				h.must(h.c.Patch(h.ctx, secret, client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"metadata":{"labels":{%q:%q}}}`, v1alpha1.LabelConnectorCredential, label))))
			}
			h.eventually("refused: "+want, func() bool {
				c := h.get("tickets")
				cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionReady)
				return cond != nil && cond.Reason == ReasonSecretNotAllowed && strings.Contains(cond.Message, want) &&
					strings.Contains(cond.Message, v1alpha1.LabelConnectorCredential+"=tickets")
			})
			h.waitCondition("tickets", ConditionBackendAccepted, metav1.ConditionFalse, ReasonSecretNotAllowed)
			obj := &unstructured.Unstructured{}
			obj.SetGroupVersionKind(backendGVK)
			if err := h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: "mcp-tickets"}, obj); err == nil {
				t.Errorf("label %q: a backend names a refused Secret", label)
			}
			if got, _ := srv.LastAuthorization.Load().(string); got == bearer {
				t.Errorf("label %q: the server received the refused Secret's value", label)
			}
		}
		h.must(h.c.Patch(h.ctx, secret, client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"metadata":{"labels":{%q:"tickets"}}}`, v1alpha1.LabelConnectorCredential))))
		h.acceptBackend("tickets")
		h.waitCondition("tickets", v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
		if got := h.lister.lastEndpoint.Headers.Get("Authorization"); got != bearer {
			t.Errorf("header from the Secret = %q", got)
		}
		if got := srv.LastAuthorization.Load().(string); got != bearer {
			t.Errorf("the server received %q", got)
		}

		// refusedAgain waits for the connector to be refused, its backend
		// gone, then for one more full reconcile that sends nothing.
		refusedAgain := func(why, want string) {
			t.Helper()
			h.eventually(why+": refused, no backend", func() bool {
				cond := meta.FindStatusCondition(h.get("tickets").Status.Conditions, v1alpha1.ConditionReady)
				return cond != nil && cond.Status == metav1.ConditionFalse && cond.Reason == ReasonSecretNotAllowed &&
					strings.Contains(cond.Message, want) && h.noBackend("tickets")
			})
			srv.LastAuthorization.Store("")
			h.must(h.c.Patch(h.ctx, h.get("tickets"), client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"spec":{"description":%q}}`, why))))
			h.waitCondition("tickets", v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonSecretNotAllowed)
			if !h.noBackend("tickets") {
				t.Errorf("%s: a backend names a refused Secret", why)
			}
			if got := srv.LastAuthorization.Load().(string); got != "" {
				t.Errorf("%s: the server received an Authorization header", why)
			}
		}
		relabel := func(label string) {
			t.Helper()
			h.must(h.c.Patch(h.ctx, secret, client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"metadata":{"labels":{%q:%s}}}`, v1alpha1.LabelConnectorCredential, label))))
		}

		// The label removed after the connector was accepted: the Secret's
		// watch refuses it at once and deletes its backend.
		relabel("null")
		refusedAgain("label removed", "is not bound to a connector")
		relabel(`"tickets"`)
		h.acceptBackend("tickets")
		h.waitCondition("tickets", v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)

		// The bound Secret becomes a model's provider key: the
		// platform's watch refuses it at once, not at the next discovery.
		pl := &v1alpha1.TakeCarePlatform{Name: "main"}
		pl.Spec.Models = []v1alpha1.ModelSpec{{Name: "default", Model: "m", BaseURL: "https://llm.example.com/v1", APIKeySecretRef: v1alpha1.SecretKeyRef{Name: ticketsKey, Key: tokenKey}}}
		pl.Spec.Gateway.GatewayRef = &v1alpha1.ObjectRef{Name: "agentgateway-proxy"}
		h.must(h.c.Create(h.ctx, pl))
		refusedAgain("a provider key", "the provider key of model default")
		h.must(h.c.Delete(h.ctx, pl))
		h.acceptBackend("tickets")
		h.waitCondition("tickets", v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	})
	t.Run("a cluster connector by url is never probed", func(t *testing.T) {
		h.connector("customer-cluster", v1alpha1.TakeCareConnectorSpec{
			Types:      []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster},
			MCP:        v1alpha1.MCPSpec{URL: "https://mcp.example.com/mcp"},
			Kubernetes: &v1alpha1.KubernetesSpec{Namespaces: []v1alpha1.Namespace{appNS}, ExtraResources: []v1alpha1.ResourceRef{{Group: groupRDS, Resource: resDBProxies}}},
		})
		before := h.lister.probeCalls
		cond := h.waitCondition("customer-cluster", ConditionResourcesListable, metav1.ConditionTrue, ReasonNotApplicable)
		if !strings.Contains(cond.Message, "not probed") || h.lister.probeCalls != before {
			t.Errorf("a customer's server was probed: %s, calls %d", cond.Message, h.lister.probeCalls-before)
		}
	})

	t.Run("a report connector: no backend, tools not classified", func(t *testing.T) {
		h.connector("report", reportSpec())
		h.waitCondition("report", v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
		if c := h.get("report"); len(c.Status.Tools) != 0 {
			t.Errorf("report tools classified: %v", c.Status.Tools)
		}
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(backendGVK)
		if err := h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: "mcp-report"}, obj); err == nil {
			t.Error("a report connector got a gateway backend")
		}
	})
	accepted := func() (c *v1alpha1.TakeCareConnector) {
		h.eventually("a tool set accepted", func() bool { c = h.get("tickets"); return c.Status.ToolsDigest != "" })
		return c
	}
	// The API server itself refuses the status, for its size or as invalid.
	for name, spoil := range map[string]func(st *status){
		"too large": func(st *status) {
			for i := range 20000 {
				st.tools = append(st.tools, v1alpha1.ToolStatus{Name: fmt.Sprintf("tool_%0100d", i), Class: v1alpha1.ToolAct, Source: v1alpha1.ToolSourceUntrusted})
			}
		},
		"with a tool twice": func(st *status) {
			one := v1alpha1.ToolStatus{Name: "search", Class: v1alpha1.ToolAct, Source: v1alpha1.ToolSourceUntrusted}
			st.tools = []v1alpha1.ToolStatus{one, one}
		},
		"with too long a message": func(st *status) {
			st.set(ConditionReadOnlyGuard, false, ReasonReadOnlyGuardViolated, strings.Repeat("x", 40000))
		},
	} {
		t.Run("a status "+name+" for the API server", func(t *testing.T) {
			c := accepted()
			st := &status{uid: c.UID, generation: c.Generation, conditions: c.Status.Conditions, discovered: true, toolsDigest: c.Status.ToolsDigest}
			spoil(st)
			h.must(h.r.writeStatus(h.ctx, c, st)) // c is then what the API server holds
			if cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionToolsPinned); c.Status.ToolsDigest != "" || len(c.Status.Tools) != 0 || cond.Reason != ReasonStatusRefused {
				t.Errorf("digest %q, %d tools, %+v", c.Status.ToolsDigest, len(c.Status.Tools), cond)
			}
		})
	}
	t.Run("a tool listed twice after an accepted round", func(t *testing.T) {
		accepted()
		h.lister.twice.Store(true)
		h.waitCondition("tickets", v1alpha1.ConditionToolsPinned, metav1.ConditionFalse, v1alpha1.ReasonDuplicateToolName)
		h.waitCondition("tickets", v1alpha1.ConditionToolsDiscovered, metav1.ConditionFalse, v1alpha1.ReasonDuplicateToolName)
		h.waitCondition("tickets", v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonNotReady)
		if c := h.get("tickets"); c.Status.ToolsDigest != "" || len(c.Status.Tools) != 0 || c.Status.ToolCount != 0 {
			t.Errorf("digest %q, %d tools", c.Status.ToolsDigest, len(c.Status.Tools))
		}
		h.lister.twice.Store(false)
		accepted()
	})
	t.Run("a header Secret's name no Secret can have, after an accepted round", func(t *testing.T) {
		accepted()
		rename := func(name string) {
			h.must(h.c.Patch(h.ctx, h.get("tickets"), client.RawPatch(types.MergePatchType, fmt.Appendf(nil,
				`{"spec":{"mcp":{"headersFrom":[{"name":"Authorization","secretKeyRef":{"name":%q,"key":"token"}}]}}}`, name))))
		}
		rename("a/b")
		h.waitCondition("tickets", v1alpha1.ConditionReachable, metav1.ConditionFalse, ReasonSecretMissing)
		if c := h.get("tickets"); c.Status.ToolsDigest != "" {
			t.Errorf("the last tool set stands: %s", c.Status.ToolsDigest)
		}
		rename(ticketsKey)
		accepted()
	})
	h.refusesBackendsByField(t)
	t.Run("a server that goes away", func(t *testing.T) {
		srv.Close()
		h.must(h.c.Patch(h.ctx, h.get("tickets"), client.RawPatch(types.MergePatchType, []byte(`{"spec":{"description":"down"}}`))))
		h.waitCondition("tickets", v1alpha1.ConditionReachable, metav1.ConditionFalse, ReasonUnreachable)
		h.waitCondition("tickets", v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonNotReady)
	})
}

func TestResolveDestination(t *testing.T) {
	c := &v1alpha1.TakeCareConnector{Name: "report", Spec: v1alpha1.TakeCareConnectorSpec{
		Types:  []v1alpha1.ConnectorType{v1alpha1.ConnectorReport},
		Report: &v1alpha1.ReportSpec{Adapter: "slack", Destinations: []v1alpha1.Destination{{Name: "on-call", Target: "C0123"}}},
	}}
	if got, err := ResolveDestination(c, "on-call"); err != nil || got != "C0123" {
		t.Errorf("on-call = %q, %v", got, err)
	}
	if _, err := ResolveDestination(c, "everyone"); err == nil {
		t.Error("an undeclared destination must be refused on the operator's side")
	}
	if _, err := ResolveDestination(&v1alpha1.TakeCareConnector{}, "on-call"); err == nil {
		t.Error("a connector without a report block has no destination")
	}
}
