// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const (
	ns          = "takecare-system"
	guideName   = "platform"
	connRunbook = "runbooks"
	connKube    = "kubernetes"
	ropeGW      = "takecare-rope"
	issuerURL   = "https://idp.example.com/realms/teams"
	shopBot     = "team-shop-assistant"
	alice       = "alice"
	ropeRoute   = "rope-guide-platform"
	otherGuide  = "other"
	rbRestart   = "rb-restart"
	runningTurn = "guide-platform-running"
	// Keys of the unstructured objects and maps the tests read.
	fieldName, fieldKind, fieldStatus, fieldObserved, fieldType = "name", "kind", "status", "observedGeneration", "type"
	ropePolicy                                                  = ropeRoute + bib.PolicySuffix
)

// fakeEngine records what the controller asks of the engine.
type fakeEngine struct {
	agents  map[string]engine.Agent
	models  map[string]engine.Model
	ready   bool
	deleted []string
}

func (f *fakeEngine) EnsureAgent(_ context.Context, a engine.Agent) error {
	f.agents[a.Name] = a
	return nil
}

// RenderedHash is the hash of the agent the engine holds, empty for none.
func (f *fakeEngine) RenderedHash(_ context.Context, d engine.Agent) (string, error) {
	a, ok := f.agents[d.Name]
	if !ok {
		return "", nil
	}
	return f.Hash(a), nil
}

func (*fakeEngine) Hash(a engine.Agent) string {
	b, _ := json.Marshal(a)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func (f *fakeEngine) AgentReadiness(context.Context, string, string) (engine.Readiness, error) {
	return engine.Readiness{Ready: f.ready, Reason: "NotReady", Message: "the pod is starting"}, nil
}
func (f *fakeEngine) DeleteAgent(_ context.Context, _, name string) error {
	delete(f.agents, name)
	f.deleted = append(f.deleted, name)
	return nil
}
func (*fakeEngine) Endpoint(_, name string) engine.Endpoint {
	return engine.Endpoint{Host: "kagent-controller.kagent", Port: 8083, Path: "/api/a2a/kagent/" + name}
}
func (*fakeEngine) AgentTypes() []schema.GroupVersionKind { return nil }
func (f *fakeEngine) EnsureModel(_ context.Context, m engine.Model) error {
	f.models[m.Name] = m
	return nil
}
func (f *fakeEngine) DeleteModel(_ context.Context, _, name string) error {
	delete(f.models, name)
	return nil
}
func (*fakeEngine) ModelReadiness(context.Context, string, string) (engine.Readiness, error) {
	return engine.Readiness{Ready: true}, nil
}
func (*fakeEngine) OwnedTypes() []schema.GroupVersionKind { return nil }

type fixture struct {
	c   client.Client
	r   *Reconciler
	eng *fakeEngine
	rec *kevents.FakeRecorder
}

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func readConnector(name string, types []v1alpha1.ConnectorType, tools ...v1alpha1.ToolStatus) *v1alpha1.TakeCareConnector {
	c := &v1alpha1.TakeCareConnector{Name: name, Namespace: ns}
	c.Spec.Types = types
	c.Status.Tools = tools
	c.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Test", LastTransitionTime: metav1.Now()}}
	return c
}

func tool(name string, class v1alpha1.ToolClass) v1alpha1.ToolStatus {
	return v1alpha1.ToolStatus{Name: name, Class: class, Source: v1alpha1.ToolSourceAnnotation}
}

func approved(callers ...v1alpha1.ApprovedCaller) *v1alpha1.TakeCareApprovedList {
	return &v1alpha1.TakeCareApprovedList{Name: bib.ListName, Spec: v1alpha1.TakeCareApprovedListSpec{
		Issuers: []v1alpha1.ApprovedIssuer{{
			Name: "corp-idp", Issuer: issuerURL, JWKSURL: issuerURL + "/certs",
			DiscoveryURL: issuerURL + "/.well-known/openid-configuration", Audience: "takecare-rope", MaxTokenLifetimeMinutes: 15,
		}},
		Callers: callers,
	}}
}

func listed(name string, kind v1alpha1.CallerKind) v1alpha1.ApprovedCaller {
	return v1alpha1.ApprovedCaller{Name: name, Kind: kind, Issuer: "corp-idp", Subject: name + "-subject"}
}

func guideFixture() *v1alpha1.TakeCareGuide {
	g := &v1alpha1.TakeCareGuide{Name: guideName, Namespace: ns, Generation: 1}
	g.Spec.Level = v1alpha1.LevelPractitioner
	g.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"shop"}}
	g.Spec.Connectors = []v1alpha1.GuideConnector{{Name: connRunbook}, {Name: connKube}}
	g.Spec.Rope = v1alpha1.GuideRope{
		Callers: []string{shopBot}, People: []string{alice},
		CallerLimit: v1alpha1.GuideCallerLimit{RequestsPerMinute: 10},
	}
	return g
}

func platformFixture() *v1alpha1.TakeCarePlatform {
	p := &v1alpha1.TakeCarePlatform{Name: "main"}
	p.Spec.Models = []v1alpha1.ModelSpec{{Name: "default", Model: "gpt-test"}}
	p.Spec.Gateway.GatewayRef = &v1alpha1.ObjectRef{Name: "takecare"}
	p.Status.GatewayURL = "http://agentgateway.takecare-system.svc"
	return p
}

func kube() *v1alpha1.TakeCareConnector {
	c := readConnector(connKube, []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster},
		tool("get_resource", v1alpha1.ToolRead), tool("delete_resource", v1alpha1.ToolAct), tool("scale", v1alpha1.ToolPropose))
	c.Spec.Kubernetes = &v1alpha1.KubernetesSpec{Namespaces: []v1alpha1.Namespace{"shop"}}
	return c
}

func start(t *testing.T, objs ...client.Object) *fixture {
	t.Helper()
	defaults := make([]client.Object, 0, 4+len(objs))
	defaults = append(defaults,
		platformFixture(),
		readConnector(connRunbook, []v1alpha1.ConnectorType{v1alpha1.ConnectorKnowledge}, tool("search_runbooks", v1alpha1.ToolRead)),
		kube(),
		approved(listed(shopBot, v1alpha1.CallerAssistant), listed(alice, v1alpha1.CallerPerson)),
	)
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).
		WithObjects(append(defaults, objs...)...).
		WithStatusSubresource(&v1alpha1.TakeCareGuide{}).Build()
	eng := &fakeEngine{agents: map[string]engine.Agent{}, models: map[string]engine.Model{}, ready: true}
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	r := &Reconciler{
		Client: c, OperatorNamespace: ns, EngineNamespace: "kagent", Engine: eng, Models: eng,
		Rope: Rope{Gateway: ropeGW, Host: "rope.example.com", Service: "takecare-operator-rope", Port: 8444},
		Now:  func() time.Time { return now },
	}
	rec := kevents.NewFakeRecorder(16)
	r.Recorder = rec
	return &fixture{c: c, r: r, eng: eng, rec: rec}
}

func (f *fixture) reconcile(t *testing.T) *v1alpha1.TakeCareGuide {
	t.Helper()
	var req ctrl.Request
	req.Namespace, req.Name = ns, guideName
	if _, err := f.r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	var g v1alpha1.TakeCareGuide
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: guideName}, &g); err != nil {
		t.Fatal(err)
	}
	return &g
}

func (f *fixture) get(t *testing.T, gvk schema.GroupVersionKind, name string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, u); err != nil {
		t.Fatalf("get %s %s: %v", gvk.Kind, name, err)
	}
	return u
}

// accept writes the gateway's Accepted on the Rope's route and policy.
func (f *fixture) accept(t *testing.T, status metav1.ConditionStatus) {
	t.Helper()
	f.acceptAt(t, status, 0)
}

// acceptAt writes the gateway's Accepted on the Rope's route and policy;
// the route's condition is observed lag generations behind its object.
func (f *fixture) acceptAt(t *testing.T, status metav1.ConditionStatus, lag int64) {
	t.Helper()
	for _, o := range []struct {
		gvk          schema.GroupVersionKind
		name, list   string
		parent, gate string
	}{
		{routes.HTTPRouteGVK, ropeRoute, "parents", "parentRef", ropeGW},
		{bib.PolicyGVK, ropePolicy, "ancestors", "ancestorRef", ropeGW},
	} {
		u := f.get(t, o.gvk, o.name)
		observedGen := u.GetGeneration()
		if o.gvk == routes.HTTPRouteGVK {
			observedGen -= lag
		}
		_ = unstructured.SetNestedSlice(u.Object, []any{map[string]any{
			o.parent:     map[string]any{fieldName: o.gate},
			"conditions": []any{map[string]any{fieldType: "Accepted", fieldStatus: string(status), "reason": "Test", "message": "refused for the test", fieldObserved: observedGen}},
		}}, fieldStatus, o.list)
		if err := f.c.Update(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
}

func cond(g *v1alpha1.TakeCareGuide, t string) metav1.Condition {
	if c := meta.FindStatusCondition(g.Status.Conditions, t); c != nil {
		return *c
	}
	return metav1.Condition{}
}

// The Guide's routes, agent and Rope (spec 16 §3.1, §10, §11): the agent
// gets only read tools, its routes carry the same allow-lists, the Rope's
// route goes to the operator's Rope Service with the Bib's policy, and
// Ready waits for the gateway's acceptance.
func TestReconcileRendersTheGuide(t *testing.T) {
	f := start(t, guideFixture())
	g := f.reconcile(t)
	a, ok := f.eng.agents["takecare-guide-platform"]
	if !ok {
		t.Fatal("no agent rendered")
	}
	for _, ts := range a.Tools {
		for _, name := range ts.Tools {
			if name == "delete_resource" || name == "scale" {
				t.Errorf("the agent is given %s, a propose or act tool", name)
			}
		}
	}
	mcp := f.get(t, routes.PolicyGVK, routes.MCPPolicyName(roleOf(g), connKube))
	if exprs, _, _ := unstructured.NestedStringSlice(mcp.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions"); !slices.Equal(exprs, []string{routes.Expression([]string{"get_resource"})}) {
		t.Errorf("the gateway's allow-list is %v", exprs)
	}
	route := f.get(t, routes.HTTPRouteGVK, ropeRoute)
	parents, _, _ := unstructured.NestedSlice(route.Object, "spec", "parentRefs")
	rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "rules")
	if len(parents) != 1 || parents[0].(map[string]any)[fieldName] != ropeGW || parents[0].(map[string]any)["sectionName"] != RopeListener {
		t.Errorf("the Rope's route attaches to %v", parents)
	}
	rule, _ := rules[0].(map[string]any)
	backend := rule["backendRefs"].([]any)[0].(map[string]any)
	if backend[fieldName] != "takecare-operator-rope" || backend["port"] != int64(8444) || len(rule["backendRefs"].([]any)) != 1 {
		t.Errorf("the Rope's backend is %v", rule["backendRefs"])
	}
	if p, _, _ := unstructured.NestedString(rule["matches"].([]any)[0].(map[string]any), "path", "value"); p != "/rope/platform/" {
		t.Errorf("the Rope's path is %s", p)
	}
	if ctl := metav1.GetControllerOf(route); ctl == nil || ctl.Kind != v1alpha1.KindTakeCareGuide || ctl.Name != guideName {
		t.Errorf("the Rope's route is controlled by %v", ctl)
	}
	if c := cond(g, v1alpha1.ConditionRopeReady); c.Status != metav1.ConditionFalse || c.Reason != ReasonRopePending {
		t.Errorf("RopeReady before acceptance: %+v", c)
	}
	if cond(g, v1alpha1.ConditionReady).Status != metav1.ConditionFalse {
		t.Error("Ready before the gateway accepted the Rope")
	}
	f.accept(t, metav1.ConditionTrue)
	g = f.reconcile(t)
	if c := cond(g, v1alpha1.ConditionRopeReady); c.Status != metav1.ConditionTrue || strings.Contains(c.Message, "ResolvedRefs") || strings.Contains(c.Message, "until") {
		t.Errorf("RopeReady once accepted: %+v", c)
	}
	if c := cond(g, v1alpha1.ConditionReady); c.Status != metav1.ConditionTrue {
		t.Errorf("Ready: %+v", c)
	}
	if g.Status.Rope == nil || g.Status.Rope.URL != "https://rope.example.com/rope/platform/" {
		t.Errorf("status.rope %+v", g.Status.Rope)
	}
	if g.Status.ObservedGeneration != 1 || g.Status.Level != v1alpha1.LevelPractitioner {
		t.Errorf("observedGeneration %d, level %s", g.Status.ObservedGeneration, g.Status.Level)
	}
	f.accept(t, metav1.ConditionFalse)
	if c := cond(f.reconcile(t), v1alpha1.ConditionRopeReady); c.Reason != ReasonRopeRejected {
		t.Errorf("RopeReady once refused: %+v", c)
	}
}

// An Accepted the gateway wrote for an older generation of the route is
// not its verdict on what the operator rendered: RopeReady stays False,
// and the Guide is not Ready (spec 16 §11).
func TestRopeIgnoresAStaleAcceptance(t *testing.T) {
	f := start(t, guideFixture())
	f.reconcile(t)
	f.acceptAt(t, metav1.ConditionTrue, 1)
	route := f.get(t, routes.HTTPRouteGVK, ropeRoute)
	parents, _, _ := unstructured.NestedSlice(route.Object, fieldStatus, "parents")
	conds, _, _ := unstructured.NestedSlice(parents[0].(map[string]any), "conditions")
	if seen, _, _ := unstructured.NestedInt64(conds[0].(map[string]any), fieldObserved); seen >= route.GetGeneration() {
		t.Fatalf("the test's Accepted is observed at %d, not behind the route's generation %d", seen, route.GetGeneration())
	}
	g := f.reconcile(t)
	if c := cond(g, v1alpha1.ConditionRopeReady); c.Status == metav1.ConditionTrue || c.Reason != ReasonRopePending {
		t.Errorf("RopeReady on a stale acceptance: %+v", c)
	}
	if cond(g, v1alpha1.ConditionReady).Status == metav1.ConditionTrue {
		t.Error("Ready on a stale acceptance")
	}
}

// G2 requires it: a route's limit replaces the Gateway's, so the Bib's
// policy repeats the Ranger's request limit on the Rope Gateway.
func TestRopePolicyCarriesTheRangerLimit(t *testing.T) {
	rpm, burst := int32(600), int32(50)
	rg := &v1alpha1.TakeCareRanger{Name: "main"}
	rg.Spec.Level = v1alpha1.LevelPractitioner
	rg.Spec.Caps.Gateway = &v1alpha1.Budget{RequestsPerMinute: &rpm, Burst: &burst}
	f := start(t, guideFixture(), rg)
	f.reconcile(t)
	local, _, _ := unstructured.NestedSlice(f.get(t, bib.PolicyGVK, ropePolicy).Object, "spec", "traffic", "rateLimit", "local")
	if len(local) != 2 {
		t.Fatalf("%d local limits, want the callers' and the Ranger's", len(local))
	}
	if first, _ := local[0].(map[string]any); first["key"] != bib.RateKey || first["requests"] != int64(10) || first["burst"] != int64(3) {
		t.Errorf("the callers' limit: %v", first)
	}
	if ranger, _ := local[1].(map[string]any); ranger["requests"] != int64(600) || ranger["burst"] != int64(50) {
		t.Errorf("the Ranger's limit: %v", ranger)
	}
}

// Spec 16 §3.1, §14: each named entry resolved or not; an entry not
// resolved is left out of the policy, the others served; a caller removed
// from the list disappears from the rule at the next reconcile.
func TestRopeResolvesItsAudience(t *testing.T) {
	g := guideFixture()
	g.Spec.Rope.Callers = []string{shopBot, alice, "gone"}
	f := start(t, g)
	got := f.reconcile(t)
	want := []v1alpha1.GuideCallerStatus{
		{Name: shopBot, Kind: v1alpha1.CallerAssistant, Resolution: "Resolved"},
		{Name: alice, Kind: v1alpha1.CallerAssistant, Resolution: "WrongKind"},
		{Name: "gone", Kind: v1alpha1.CallerAssistant, Resolution: "NotInList"},
		{Name: alice, Kind: v1alpha1.CallerPerson, Resolution: "Resolved"},
	}
	if !slices.Equal(got.Status.Callers, want) {
		t.Errorf("status.callers %v, want %v", got.Status.Callers, want)
	}
	f.accept(t, metav1.ConditionTrue)
	if c := cond(f.reconcile(t), v1alpha1.ConditionRopeReady); c.Reason != ReasonCallerUnresolved || !strings.Contains(c.Message, "gone (NotInList)") {
		t.Errorf("RopeReady with unresolved entries: %+v", c)
	}
	// The rule is one Require ORing one clause per resolved entry (ADR
	// 0030, decision 10).
	require := func() string {
		authz, _, _ := unstructured.NestedMap(f.get(t, bib.PolicyGVK, ropePolicy).Object, "spec", "traffic", "authorization")
		exprs, _, _ := unstructured.NestedStringSlice(authz, "policy", "matchExpressions")
		if authz["action"] != "Require" || len(exprs) != 1 {
			t.Fatalf("the rule is %v, want one Require expression", authz)
		}
		return exprs[0]
	}
	if n := strings.Count(require(), `-subject"`); n != 2 {
		t.Errorf("%d clauses, want the two resolved entries", n)
	}
	var l v1alpha1.TakeCareApprovedList
	if err := f.c.Get(context.Background(), client.ObjectKey{Name: bib.ListName}, &l); err != nil {
		t.Fatal(err)
	}
	l.Spec.Callers = []v1alpha1.ApprovedCaller{listed(shopBot, v1alpha1.CallerAssistant)}
	if err := f.c.Update(context.Background(), &l); err != nil {
		t.Fatal(err)
	}
	f.reconcile(t)
	if expr := require(); strings.Count(expr, `-subject"`) != 1 || strings.Contains(expr, "alice-subject") {
		t.Errorf("after alice's removal the rule is %s", expr)
	}
	// No list at all: the route refuses every call, never opens.
	if err := f.c.Delete(context.Background(), &l); err != nil {
		t.Fatal(err)
	}
	f.reconcile(t)
	if expr := require(); expr != "false" {
		t.Errorf("without the list the rule is %s, want false", expr)
	}
}

// B0b: a caller rule past the CRD's cap is never applied as is, which the
// API server would refuse while the previous rule stays in force: the
// policy refuses every call, RopeReady says why, and one event says so
// once. A list back under the cap is served again.
func TestRopeRuleTooLarge(t *testing.T) {
	g := guideFixture()
	g.Spec.Rope.People = nil
	g.Spec.Rope.Callers = nil
	many := make([]v1alpha1.ApprovedCaller, 0, bib.MaxCallers)
	for i := range bib.MaxCallers {
		c := listed(fmt.Sprintf("assistant-%02d", i), v1alpha1.CallerAssistant)
		c.Subject = fmt.Sprintf("%02d", i) + strings.Repeat("s", 253) // 255, the list's maximum
		g.Spec.Rope.Callers = append(g.Spec.Rope.Callers, c.Name)
		many = append(many, c)
	}
	f := start(t, g)
	f.setList(t, func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers = many })
	authz := func() (string, []string) {
		a, _, _ := unstructured.NestedMap(f.get(t, bib.PolicyGVK, ropePolicy).Object, "spec", "traffic", "authorization")
		exprs, _, _ := unstructured.NestedStringSlice(a, "policy", "matchExpressions")
		action, _ := a["action"].(string)
		return action, exprs
	}
	f.reconcile(t)
	f.accept(t, metav1.ConditionTrue)
	got := f.reconcile(t)
	if action, exprs := authz(); action != "Require" || !slices.Equal(exprs, []string{"false"}) {
		t.Errorf("past the cap the rule is %s %.80q, want Require [false]", action, exprs)
	}
	c := cond(got, v1alpha1.ConditionRopeReady)
	if c.Status != metav1.ConditionFalse || c.Reason != ReasonRopeRuleTooLarge || !strings.Contains(c.Message, "64 caller(s)") || !strings.Contains(c.Message, "16384") {
		t.Errorf("RopeReady past the cap: %+v", c)
	}
	if n := len(f.rec.Events); n != 1 {
		t.Fatalf("%d events past the cap, want 1", n)
	}
	if e := <-f.rec.Events; !strings.Contains(e, "Warning "+ReasonRopeRuleTooLarge) {
		t.Errorf("event %q", e)
	}
	f.reconcile(t)
	if n := len(f.rec.Events); n != 0 {
		t.Errorf("%d more events at the next reconcile, want none", n)
	}
	// Back under the cap: the rule lists the callers again.
	f.setList(t, func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers = many[:2] })
	f.reconcile(t)
	got = f.reconcile(t)
	if _, exprs := authz(); len(exprs) != 1 || strings.Count(exprs[0], `"0`) != 2 {
		t.Errorf("under the cap the rule is %.120q", exprs)
	}
	if c := cond(got, v1alpha1.ConditionRopeReady); c.Reason == ReasonRopeRuleTooLarge {
		t.Errorf("RopeReady under the cap: %+v", c)
	}
}

// Without the Rope Gateway nothing of the Rope is rendered, and what was
// is removed.
func TestRopeOff(t *testing.T) {
	f := start(t, guideFixture())
	f.reconcile(t)
	f.r.Rope = Rope{}
	g := f.reconcile(t)
	if c := cond(g, v1alpha1.ConditionRopeReady); c.Reason != ReasonRopeOff {
		t.Errorf("RopeReady without the Rope: %+v", c)
	}
	for _, o := range []struct {
		gvk  schema.GroupVersionKind
		name string
	}{{routes.HTTPRouteGVK, ropeRoute}, {bib.PolicyGVK, ropePolicy}} {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(o.gvk)
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: o.name}, u); err == nil {
			t.Errorf("%s %s is left without the Rope", o.gvk.Kind, o.name)
		}
	}
	if g.Status.Rope != nil {
		t.Errorf("status.rope without the Rope: %+v", g.Status.Rope)
	}
}

// ADR 0027 §2: a route of no Guide attached to the Rope Gateway is named.
func TestRopeForeignRoute(t *testing.T) {
	foreign := &unstructured.Unstructured{}
	foreign.SetGroupVersionKind(routes.HTTPRouteGVK)
	foreign.SetNamespace(ns)
	foreign.SetName("sneaky")
	foreign.Object["spec"] = map[string]any{"parentRefs": []any{map[string]any{fieldName: ropeGW}}}
	f := start(t, guideFixture(), foreign)
	f.reconcile(t)
	f.accept(t, metav1.ConditionTrue)
	if c := cond(f.reconcile(t), v1alpha1.ConditionRopeReady); c.Reason != ReasonForeignRoute || !strings.Contains(c.Message, "sneaky") {
		t.Errorf("RopeReady with a foreign route: %+v", c)
	}
}

// Expert works as Practitioner and says so; the agent's instructions are
// the Practitioner's (spec 16 §4).
func TestExpertWorksAsPractitioner(t *testing.T) {
	g := guideFixture()
	g.Spec.Level = v1alpha1.LevelExpert
	f := start(t, g)
	got := f.reconcile(t)
	if c := cond(got, v1alpha1.ConditionLevelSupported); c.Status != metav1.ConditionFalse || c.Reason != ReasonNotImplemented {
		t.Errorf("LevelSupported: %+v", c)
	}
	if got.Status.Level != v1alpha1.LevelPractitioner || !strings.Contains(f.eng.agents["takecare-guide-platform"].Instructions, "give its steps in their order") {
		t.Errorf("level %s", got.Status.Level)
	}
}

// Connectors and coverage (spec 16 §3.1, ADR 0014): knowledge required, a
// connector of no Guide type refused, a namespace no cluster connector
// reads is a blind spot told to the agent.
func TestConnectorsAndCoverage(t *testing.T) {
	t.Run("no knowledge connector", func(t *testing.T) {
		g := guideFixture()
		g.Spec.Connectors = []v1alpha1.GuideConnector{{Name: connKube}}
		f := start(t, g)
		if c := cond(f.reconcile(t), v1alpha1.ConditionConnectorsReady); c.Reason != ReasonKnowledgeMissing {
			t.Errorf("ConnectorsReady: %+v", c)
		}
	})
	t.Run("a connector of another type", func(t *testing.T) {
		g := guideFixture()
		g.Spec.Connectors = append(g.Spec.Connectors, v1alpha1.GuideConnector{Name: "tickets"})
		f := start(t, g, readConnector("tickets", []v1alpha1.ConnectorType{v1alpha1.ConnectorTickets}, tool("search", v1alpha1.ToolRead)))
		if c := cond(f.reconcile(t), v1alpha1.ConditionConnectorsReady); c.Reason != ReasonConnectorMissing || !strings.Contains(c.Message, "tickets") {
			t.Errorf("ConnectorsReady: %+v", c)
		}
	})
	t.Run("a namespace not covered", func(t *testing.T) {
		g := guideFixture()
		g.Spec.Scope.Namespaces = append(g.Spec.Scope.Namespaces, "payments")
		f := start(t, g)
		got := f.reconcile(t)
		if len(got.Status.BlindSpots) != 1 || !strings.Contains(string(got.Status.BlindSpots[0].Entity), "payments") {
			t.Errorf("blind spots %+v", got.Status.BlindSpots)
		}
		if c := cond(got, v1alpha1.ConditionDegraded); c.Status != metav1.ConditionTrue || c.Reason != v1alpha1.ReasonBlindSpots {
			t.Errorf("Degraded: %+v", c)
		}
		if !strings.Contains(f.eng.agents["takecare-guide-platform"].Instructions, "payments") {
			t.Error("the agent is not told its blind spot")
		}
		if cond(got, v1alpha1.ConditionConnectorsReady).Status != metav1.ConditionTrue {
			t.Error("a blind spot stops the Guide")
		}
	})
}

// Deleting the Guide removes its agent and its Rope; its routes on the
// internal Gateway are pruned.
func TestRemove(t *testing.T) {
	f := start(t, guideFixture())
	g := f.reconcile(t)
	if !slices.Contains(g.Finalizers, Finalizer) {
		t.Fatal("no finalizer")
	}
	if err := f.c.Delete(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(g)}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.eng.deleted, "takecare-guide-platform") {
		t.Error("the agent is not deleted")
	}
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(routes.HTTPRouteGVK)
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: ropeRoute}, u); err == nil {
		t.Error("the Rope's route is left")
	}
}

// refusedModel is the fake engine whose model configuration's write the
// operator's own admission policies refuse.
type refusedModel struct{ *fakeEngine }

func (refusedModel) ModelReadiness(context.Context, string, string) (engine.Readiness, error) {
	return engine.Readiness{Reason: engine.ReasonObjectDrifted}, nil
}

// A Guide whose agent is Ready looks again when its model configuration's
// write was refused: nothing wakes it soon once the policy admits it.
func TestModelRefusedLooksAgain(t *testing.T) {
	f := start(t, guideFixture())
	f.r.Models = refusedModel{f.eng}
	st := &status{level: v1alpha1.LevelPractitioner}
	b := binding{routes: []routes.MCP{{Connector: connRunbook, Tools: []string{"search_runbooks"}}}}
	g := guideFixture()
	wait, err := f.r.renderAgent(context.Background(), g, platformFixture(), roleOf(g), b, "default", st)
	if err != nil {
		t.Fatal(err)
	}
	if !st.isTrue(v1alpha1.ConditionEngineReady) || wait <= 0 || wait > requeueNotReady {
		t.Errorf("EngineReady %t, looks again after %s; want the agent Ready and a wait of at most %s", st.isTrue(v1alpha1.ConditionEngineReady), wait, requeueNotReady)
	}
}
