// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package ranger

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	operatorNS = "takecare-system"
	gatewayNm  = "agentgateway-proxy"
	timeout    = 20 * time.Second
)

type harness struct {
	t   *testing.T
	c   client.Client
	ctx context.Context
}

func start(t *testing.T) *harness { t.Helper(); return startWith(t, nil) }

func startWith(t *testing.T, alerts *Alerts) *harness { t.Helper(); return startRope(t, alerts, "") }

// startRope starts the controller with the Rope Gateway's name (the
// chart's rope.enabled); the Gateway itself is not created.
func startRope(t *testing.T, alerts *Alerts, rope string) *harness {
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
		Scheme: scheme, Cache: cachescope.Options(operatorNS, testenv.EngineNamespace, platform.OperatorNamespaceKinds()), Client: cachescope.ClientOptions(),
		Metrics: metricsserver.Options{BindAddress: "0"}, Controller: config.Controller{SkipNameValidation: &skip},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: mgr.GetClient(), Recorder: mgr.GetEventRecorder("test"), OperatorNamespace: operatorNS, Alerts: alerts, RopeGateway: rope}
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
	h := &harness{t: t, c: c, ctx: ctx}
	h.gateway(gatewayNm)
	h.must(c.Create(ctx, &v1alpha1.TakeCarePlatform{Name: Name, Spec: v1alpha1.TakeCarePlatformSpec{
		Models:  []v1alpha1.ModelSpec{{Name: modelDefault, Model: "m", BaseURL: "https://x/v1", APIKeySecretRef: v1alpha1.SecretKeyRef{Name: "k", Key: "k"}}},
		Gateway: v1alpha1.GatewaySpec{GatewayRef: &v1alpha1.ObjectRef{Name: gatewayNm, Namespace: operatorNS}},
	}}))
	return h
}

// gateway creates a Gateway in the operator namespace.
func (h *harness) gateway(name string) {
	h.t.Helper()
	gw := &unstructured.Unstructured{}
	gw.SetGroupVersionKind(gatewayGVK)
	gw.SetName(name)
	gw.SetNamespace(operatorNS)
	gw.Object["spec"] = map[string]any{"gatewayClassName": "agentgateway", "listeners": []any{map[string]any{keyName: "http", "protocol": "HTTP", "port": int64(80)}}}
	h.must(h.c.Create(h.ctx, gw))
}

func gatewayRef() map[string]any {
	return map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", keyName: gatewayNm}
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

func (h *harness) update(change func(*v1alpha1.TakeCareRanger)) {
	h.t.Helper()
	h.must(retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var rg v1alpha1.TakeCareRanger
		if err := h.c.Get(h.ctx, client.ObjectKey{Name: Name}, &rg); err != nil {
			return err
		}
		change(&rg)
		return h.c.Update(h.ctx, &rg)
	}))
}

// condition waits for a condition of the Ranger with a status and reason.
func (h *harness) condition(condType string, status metav1.ConditionStatus, reason string) *v1alpha1.TakeCareRanger {
	h.t.Helper()
	var rg v1alpha1.TakeCareRanger
	h.eventually(condType+"="+string(status)+"/"+reason, func() (bool, string) {
		if err := h.c.Get(h.ctx, client.ObjectKey{Name: Name}, &rg); err != nil {
			return false, err.Error()
		}
		c := meta.FindStatusCondition(rg.Status.Conditions, condType)
		return c != nil && c.Status == status && c.Reason == reason && rg.Status.ObservedGeneration == rg.Generation, fmt.Sprintf("%+v", c)
	})
	return &rg
}

func (h *harness) policy(name string) (*unstructured.Unstructured, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(policyGVK)
	return obj, h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: name}, obj)
}

func (h *harness) policies() []string {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(policyGVK.GroupVersion().WithKind("AgentgatewayPolicyList"))
	h.must(h.c.List(h.ctx, list, client.InNamespace(operatorNS), client.HasLabels{labelRanger}))
	names := make([]string, 0, len(list.Items))
	for _, o := range list.Items {
		names = append(names, o.GetName())
	}
	slices.Sort(names)
	return names
}

// accept writes the gateway's verdict on a policy, as agentgateway would:
// Accepted and Attached True, or Accepted False with the message.
func (h *harness) accept(name string, ok bool, message string) {
	h.t.Helper()
	if ok {
		h.conditions(name, map[string]string{condAccepted: statusTrue, condAttached: statusTrue}, "")
		return
	}
	h.conditions(name, map[string]string{condAccepted: statusFalse, condAttached: statusTrue}, message)
}

// conditions writes a policy's ancestor conditions, by type and status; a
// False one carries the reason Invalid and the message.
func (h *harness) conditions(name string, statuses map[string]string, message string) {
	h.t.Helper()
	h.must(retry.RetryOnConflict(retry.DefaultRetry, func() error {
		obj, err := h.policy(name)
		if err != nil {
			return err
		}
		var conds []any
		for _, typ := range slices.Sorted(maps.Keys(statuses)) {
			reason, msg := typ, ""
			if statuses[typ] != statusTrue {
				reason, msg = "Invalid", message
			}
			conds = append(conds, map[string]any{
				"type": typ, keyStatus: statuses[typ], "reason": reason, "message": msg,
				"lastTransitionTime": metav1.Now().UTC().Format(time.RFC3339),
			})
		}
		obj.Object[keyStatus] = map[string]any{"ancestors": []any{map[string]any{
			"ancestorRef": gatewayRef(), "controllerName": "agentgateway.dev/agentgateway", "conditions": conds,
		}}}
		return h.c.Status().Update(h.ctx, obj)
	}))
}

func (h *harness) events(reason string) []string {
	evs := h.rangerEvents(reason)
	notes := make([]string, 0, len(evs))
	for _, e := range evs {
		notes = append(notes, e.Note)
	}
	return notes
}

// rangerEvents lists the Ranger's events of a reason.
func (h *harness) rangerEvents(reason string) []eventsv1.Event {
	var list eventsv1.EventList
	h.must(h.c.List(h.ctx, &list))
	var out []eventsv1.Event
	for _, e := range list.Items {
		if e.Reason == reason && e.Regarding.Kind == "TakeCareRanger" {
			out = append(out, e)
		}
	}
	return out
}

// typedEvents lists the Ranger's events of a reason as "Type: note".
func (h *harness) typedEvents(reason string) []string {
	evs := h.rangerEvents(reason)
	notes := make([]string, 0, len(evs))
	for _, e := range evs {
		notes = append(notes, e.Type+": "+e.Note)
	}
	return notes
}

func actions(t *testing.T, obj *unstructured.Unstructured) []string {
	t.Helper()
	entries, _, _ := unstructured.NestedSlice(obj.Object, "spec", "backend", "ai", "promptGuard", "request")
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		a, _, _ := unstructured.NestedString(e.(map[string]any), "regex", "action")
		out = append(out, a)
	}
	return out
}

// Apprentice: journal and guards in Audit, no caps; the journal sits beside
// the platform's tracing policy on the same Gateway with disjoint frontend
// fields; Ready once the gateway accepted both.
func TestApprenticeAudits(t *testing.T) {
	h := start(t)
	tracing := &unstructured.Unstructured{}
	tracing.SetGroupVersionKind(policyGVK)
	tracing.SetName("takecare-tracing")
	tracing.SetNamespace(operatorNS)
	tracing.Object["spec"] = map[string]any{
		"targetRefs": []any{gatewayRef()},
		"frontend":   map[string]any{"tracing": map[string]any{"backendRef": map[string]any{keyName: "otlp", "port": int64(4317)}}},
	}
	h.must(h.c.Create(h.ctx, tracing))
	tokens := int64(1000)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		Caps: v1alpha1.Caps{Gateway: &v1alpha1.Budget{TokensPerHour: &tokens}},
	}}))

	rg := h.condition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonMarkersPending)
	if got := h.policies(); !slices.Equal(got, []string{policyGuards, policyJournal}) {
		t.Fatalf("policies %v: Apprentice has no caps", got)
	}
	if c := meta.FindStatusCondition(rg.Status.Conditions, ConditionEnforcing); c == nil || c.Reason != ReasonAuditOnly {
		t.Errorf("Enforcing = %+v", c)
	}
	guards, err := h.policy(policyGuards)
	h.must(err)
	if got := actions(t, guards); !slices.Equal(got, []string{actionAudit, actionAudit, actionAudit}) {
		t.Errorf("guard actions %v, want Audit for the secret masking, the masking and the filtering", got)
	}
	journal, err := h.policy(policyJournal)
	h.must(err)
	tr, err := h.policy("takecare-tracing")
	h.must(err)
	jf, _, _ := unstructured.NestedMap(journal.Object, "spec", "frontend")
	tf, _, _ := unstructured.NestedMap(tr.Object, "spec", "frontend")
	if _, ok := jf["accessLog"]; !ok || len(jf) != 1 || len(tf) != 1 || tf["tracing"] == nil {
		t.Errorf("frontend fields: journal %v, tracing %v; want accessLog and tracing apart", jf, tf)
	}
	if owners := journal.GetOwnerReferences(); len(owners) != 1 || owners[0].Kind != "TakeCareRanger" {
		t.Errorf("journal owners = %v", owners)
	}

	h.accept(policyJournal, true, "")
	h.accept(policyGuards, true, "")
	rg = h.condition(v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	if len(rg.Status.Markers) != 4 || rg.Status.Markers[1].Name != "secret-masking" || rg.Status.Markers[3].Name != "filtering" || rg.Status.Markers[1].Target != "Gateway/"+gatewayNm {
		t.Errorf("markers = %+v", rg.Status.Markers)
	}
}

// A Marker is enforced only when the gateway reports both Accepted and
// Attached: Attached missing is pending, Attached False refuses it with its
// reason (the pair proves the plain failures, not enforcement).
func TestMarkerAttached(t *testing.T) {
	h := start(t)
	requests := int32(60)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		Level: v1alpha1.LevelPractitioner,
		Caps:  v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: &requests}},
	}}))
	h.condition(ConditionEnforcing, metav1.ConditionTrue, ReasonEnforcing)
	for _, p := range []string{policyGuards, policyJournal} {
		h.accept(p, true, "")
	}
	h.conditions(policyCaps, map[string]string{condAccepted: statusTrue}, "")
	rg := h.condition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonMarkersPending)
	if c := meta.FindStatusCondition(rg.Status.Conditions, v1alpha1.ConditionReady); !strings.Contains(c.Message, policyCaps) {
		t.Errorf("Ready message = %q, want the caps pending", c.Message)
	}
	h.conditions(policyCaps, map[string]string{condAccepted: statusTrue, condAttached: statusFalse}, "no matching target")
	rg = h.condition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonMarkerRefused)
	if c := meta.FindStatusCondition(rg.Status.Conditions, v1alpha1.ConditionReady); !strings.Contains(c.Message, "ranger-caps: Attached Invalid no matching target") {
		t.Errorf("Ready message = %q", c.Message)
	}
	h.accept(policyCaps, true, "")
	h.condition(v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
}

// Practitioner enforces and caps; Expert is supported without a budget per
// agent and counts each agent once it has one; a
// refused Marker is said once; suspend removes every Marker.
func TestLevelsRefusalAndSuspend(t *testing.T) {
	h := start(t)
	tokens, requests := int64(1000), int32(60)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		Level: v1alpha1.LevelPractitioner,
		Caps:  v1alpha1.Caps{Gateway: &v1alpha1.Budget{TokensPerHour: &tokens, RequestsPerMinute: &requests}},
	}}))
	h.condition(ConditionEnforcing, metav1.ConditionTrue, ReasonEnforcing)
	if got := h.policies(); !slices.Equal(got, []string{policyCaps, policyGuards, policyJournal}) {
		t.Fatalf("policies %v", got)
	}
	guards, err := h.policy(policyGuards)
	h.must(err)
	if got := actions(t, guards); !slices.Equal(got, []string{actionMask, actionMask, actionReject}) {
		t.Errorf("guard actions %v", got)
	}
	for _, p := range []string{policyCaps, policyGuards, policyJournal} {
		h.accept(p, true, "")
	}
	h.condition(v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)

	h.update(func(rg *v1alpha1.TakeCareRanger) { rg.Spec.Level = v1alpha1.LevelExpert })
	rg := h.condition(v1alpha1.ConditionLevelSupported, metav1.ConditionTrue, ReasonSupported)
	if c := meta.FindStatusCondition(rg.Status.Conditions, v1alpha1.ConditionLevelSupported); c.Message != "level Expert" {
		t.Errorf("LevelSupported message = %q", c.Message)
	}
	h.eventually("one LevelChanged event", func() (bool, string) {
		e := h.events(ReasonLevelChanged)
		return len(e) == 1 && strings.Contains(e[0], "Expert level (was Practitioner)"), strings.Join(e, " | ")
	})
	agentRequests := int32(6)
	h.update(func(rg *v1alpha1.TakeCareRanger) {
		rg.Spec.Caps.PerAgent = &v1alpha1.Budget{RequestsPerMinute: &agentRequests}
	})
	keyed := func(local []any) (n int) {
		for _, l := range local {
			if l.(map[string]any)["key"] == callerKey {
				n++
			}
		}
		return n
	}
	plain := func() (bool, string) {
		caps, err := h.policy(policyCaps)
		if err != nil {
			return false, err.Error()
		}
		local, _, _ := unstructured.NestedSlice(caps.Object, "spec", keyTraffic, "rateLimit", "local")
		return len(local) == 3 && keyed(local) == 1, fmt.Sprint(caps.Object["spec"])
	}
	// No A2A route yet: every route counts each agent.
	h.eventually("ranger-caps counts each agent", plain)

	// A role's A2A route, and an MCP route whose connector's name ends the
	// same: only the first is named. Accepted by the API server under
	// agentgateway's CRD: the A2A route counts the shared entries alone,
	// every other route each agent too.
	doc := routes.Role{Kind: legacyKind, Name: legacyKind}
	a2aName := routes.A2ARouteName(doc)
	h.route(a2aName, v1alpha1.KindTakeCareDoc, map[string]string{routes.RoleLabel: doc.Key()}, a2aName)
	mcp := routes.MCPRouteName(doc, "c-a2a")
	h.route(mcp, v1alpha1.KindTakeCareDoc, map[string]string{routes.RoleLabel: doc.Key()}, mcp)
	want := `proxy.route.namespace == "` + operatorNS + `" && proxy.route.kind == "HTTPRoute" && proxy.route.name in ["` + a2aName + `"]`
	h.eventually("ranger-caps counts each agent, off the A2A route", func() (bool, string) {
		caps, err := h.policy(policyCaps)
		if err != nil {
			return false, err.Error()
		}
		conditional, _, _ := unstructured.NestedSlice(caps.Object, "spec", keyTraffic, "rateLimit", "conditional")
		if len(conditional) != 2 {
			return false, fmt.Sprint(caps.Object["spec"])
		}
		a2a, _, _ := unstructured.NestedSlice(conditional[0].(map[string]any), "policy", "local")
		rest, _, _ := unstructured.NestedSlice(conditional[1].(map[string]any), "policy", "local")
		_, last := conditional[1].(map[string]any)["condition"]
		return conditional[0].(map[string]any)["condition"] == want && !last &&
			len(a2a) == 2 && keyed(a2a) == 0 && len(rest) == 3 && keyed(rest) == 1, fmt.Sprint(conditional)
	})

	// The route gone, its name goes with it.
	gone := &unstructured.Unstructured{}
	gone.SetGroupVersionKind(routes.HTTPRouteGVK)
	gone.SetName(a2aName)
	gone.SetNamespace(operatorNS)
	h.must(h.c.Delete(h.ctx, gone))
	h.eventually("ranger-caps counts each agent again, no A2A route left", plain)

	h.accept(policyGuards, false, "regex does not compile")
	rg = h.condition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonMarkerRefused)
	if c := meta.FindStatusCondition(rg.Status.Conditions, v1alpha1.ConditionReady); !strings.Contains(c.Message, "ranger-guards: Accepted Invalid regex does not compile") {
		t.Errorf("Ready message = %q", c.Message)
	}
	h.eventually("one MarkerRefused event", func() (bool, string) {
		e := h.events(ReasonMarkerRefused)
		return len(e) == 1, strings.Join(e, " | ")
	})

	h.update(func(rg *v1alpha1.TakeCareRanger) { rg.Spec.Suspend = true })
	h.condition(ConditionEnforcing, metav1.ConditionFalse, ReasonSuspended)
	h.eventually("every policy deleted", func() (bool, string) {
		got := h.policies()
		return len(got) == 0, strings.Join(got, ",")
	})
	// Events reach the API through an asynchronous broadcaster: waited for.
	h.eventually("one EnforcingChanged event", func() (bool, string) {
		e := h.events(ReasonEnforcingChanged)
		return len(e) == 1, strings.Join(e, " | ")
	})
}

// modelRoute creates a role's route to a model, as the role controllers
// do: controlled by the role resource of kind (none when empty).
func (h *harness) modelRoute(name, kind, model string) {
	h.t.Helper()
	h.route(name, kind, map[string]string{routes.ModelLabel: model}, "model-"+model)
}

// route creates a role's route with its labels and backend, as the role
// controllers do: controlled by the role resource of kind (none when
// empty).
func (h *harness) route(name, kind string, labels map[string]string, backend string) {
	h.t.Helper()
	r := &unstructured.Unstructured{}
	r.SetGroupVersionKind(routes.HTTPRouteGVK)
	r.SetName(name)
	r.SetNamespace(operatorNS)
	r.SetLabels(labels)
	if kind != "" {
		r.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(&metav1.ObjectMeta{Name: "role", UID: types.UID("uid-" + name)}, v1alpha1.GroupVersion.WithKind(kind))})
	}
	r.Object["spec"] = map[string]any{
		"parentRefs": []any{map[string]any{keyName: gatewayNm}},
		"rules": []any{map[string]any{"backendRefs": []any{map[string]any{
			"group": "agentgateway.dev", "kind": "AgentgatewayBackend", keyName: backend,
		}}}},
	}
	h.must(h.c.Create(h.ctx, r))
}

// Past the CRD's 16384 characters, ranger-caps counts the budget per agent
// on the A2A routes too, and the Ranger says so: Enforcing's reason and a
// Warning event, once for the transition; the condition fits again once
// the routes are gone.
func TestA2AExclusionSkippedSaid(t *testing.T) {
	h := start(t)
	tokens, agentTokens := int64(1000), int64(100)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		Level: v1alpha1.LevelExpert,
		Caps:  v1alpha1.Caps{Gateway: &v1alpha1.Budget{TokensPerHour: &tokens}, PerAgent: &v1alpha1.Budget{TokensPerHour: &agentTokens}},
	}}))
	h.condition(ConditionEnforcing, metav1.ConditionTrue, ReasonEnforcing)
	// Role names of 58 characters keep the role label within 63: about 78
	// characters a route in the condition, 215 routes past 16384.
	const n = 215
	for i := range n {
		role := routes.Role{Kind: legacyKind, Name: fmt.Sprintf("r%03d-", i) + strings.Repeat("a", 53)}
		name := routes.A2ARouteName(role)
		h.route(name, v1alpha1.KindTakeCareDoc, map[string]string{routes.RoleLabel: role.Key()}, name)
	}
	h.condition(ConditionEnforcing, metav1.ConditionTrue, ReasonA2AExclusionSkipped)
	// The reason turns as soon as the names no longer fit, a few routes
	// before the last one: wait for the message to count them all.
	h.eventually("Enforcing names every A2A route and the limit", func() (bool, string) {
		var rg v1alpha1.TakeCareRanger
		if err := h.c.Get(h.ctx, client.ObjectKey{Name: Name}, &rg); err != nil {
			return false, err.Error()
		}
		c := meta.FindStatusCondition(rg.Status.Conditions, ConditionEnforcing)
		return c != nil && c.Reason == ReasonA2AExclusionSkipped && strings.Contains(c.Message, fmt.Sprintf("the %d A2A routes", n)) && strings.Contains(c.Message, "16384"), fmt.Sprintf("%+v", c)
	})
	caps, err := h.policy(policyCaps)
	h.must(err)
	if _, conditional, _ := unstructured.NestedSlice(caps.Object, "spec", keyTraffic, keyRateLimit, "conditional"); conditional {
		t.Errorf("ranger-caps holds a condition past the length: %v", caps.Object["spec"])
	}
	h.eventually("one A2AExclusionSkipped Warning", func() (bool, string) {
		e := h.typedEvents(ReasonA2AExclusionSkipped)
		return len(e) == 1 && strings.HasPrefix(e[0], "Warning: ") && strings.Contains(e[0], "16384"), strings.Join(e, " | ")
	})

	// The Gateway goes missing: ranger-caps stays in its fallback form, and
	// Enforcing keeps saying so. Back, it is no new transition.
	// The platform names the Gateway, and its change is what the Ranger
	// watches.
	platformGateway := func(name string) {
		h.must(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			var p v1alpha1.TakeCarePlatform
			if err := h.c.Get(h.ctx, client.ObjectKey{Name: Name}, &p); err != nil {
				return err
			}
			p.Spec.Gateway.GatewayRef.Name = name
			return h.c.Update(h.ctx, &p)
		}))
	}
	platformGateway("absent")
	rg := h.condition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonGatewayMissing)
	if c := meta.FindStatusCondition(rg.Status.Conditions, ConditionEnforcing); c == nil || c.Status != metav1.ConditionTrue || c.Reason != ReasonA2AExclusionSkipped || !strings.Contains(c.Message, "16384") {
		t.Errorf("Enforcing without the Gateway: %+v, want it unchanged", c)
	}
	platformGateway(gatewayNm)
	h.condition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonMarkersPending)
	h.condition(ConditionEnforcing, metav1.ConditionTrue, ReasonA2AExclusionSkipped)

	// Every route gone: Enforcing as before, and no second event. A repeat
	// of the same event would be counted in its series, not listed.
	route := &unstructured.Unstructured{}
	route.SetGroupVersionKind(routes.HTTPRouteGVK)
	h.must(h.c.DeleteAllOf(h.ctx, route, client.InNamespace(operatorNS), client.HasLabels{routes.RoleLabel}))
	h.condition(ConditionEnforcing, metav1.ConditionTrue, ReasonEnforcing)
	if e := h.rangerEvents(ReasonA2AExclusionSkipped); len(e) != 1 || e[0].Series != nil {
		t.Errorf("A2AExclusionSkipped events %+v, want one, never repeated", e)
	}
}

// Per-model Markers follow the roles' model routes: a cap on the route to
// a capped model, a refusal of a model the kind may not call, said once;
// a route gone takes its Markers with it.
func TestPerModelMarkers(t *testing.T) {
	h := start(t)
	h.modelRoute("role-doc-3-doc-model-7-default", v1alpha1.KindTakeCareDoc, modelDefault)
	h.modelRoute("role-doc-3-doc-model-3-big", v1alpha1.KindTakeCareDoc, modelBig)
	h.modelRoute("role-intendant-9-intendant-model-3-big", v1alpha1.KindTakeCareIntendant, modelBig)
	h.modelRoute("no-role-model-big", "", modelBig)
	tokens := int64(1000)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		Level:  v1alpha1.LevelPractitioner,
		Caps:   v1alpha1.Caps{Models: []v1alpha1.ModelCap{{Name: modelBig, TokensPerHour: &tokens}}},
		Models: []v1alpha1.RoleModels{{Kind: v1alpha1.KindTakeCareDoc, Allowed: []string{modelDefault}}},
	}}))
	// The Intendant's route is capped and, its kind not listed, not refused;
	// a route no role controls gets nothing.
	want := []string{"ranger-cap-role-doc-3-doc-model-3-big", intendantCapBig, "ranger-deny-role-doc-3-doc-model-3-big", policyGuards, policyJournal}
	h.eventually("the per-model policies", func() (bool, string) {
		got := h.policies()
		return slices.Equal(got, want), strings.Join(got, ",")
	})
	deny, err := h.policy("ranger-deny-role-doc-3-doc-model-3-big")
	h.must(err)
	if refs, _, _ := unstructured.NestedSlice(deny.Object, "spec", "targetRefs"); len(refs) != 1 || refs[0].(map[string]any)["kind"] != "HTTPRoute" {
		t.Errorf("the refusal targets %v, want the role's route", refs)
	}
	h.eventually("one ModelNotAllowed event", func() (bool, string) {
		e := h.events(ReasonModelNotAllowed)
		return len(e) == 1 && strings.Contains(e[0], "HTTPRoute/role-doc-3-doc-model-3-big"), strings.Join(e, " | ")
	})

	// A models entry for the Intendant refuses it the big model.
	h.update(func(rg *v1alpha1.TakeCareRanger) {
		rg.Spec.Models = append(rg.Spec.Models, v1alpha1.RoleModels{Kind: v1alpha1.KindTakeCareIntendant, Allowed: []string{modelDefault}})
	})
	intendantMarkers := []string{intendantCapBig, intendantDenyBig, policyGuards, policyJournal}
	h.eventually("the Intendant's refusal", func() (bool, string) {
		got := h.policies()
		return slices.Contains(got, intendantDenyBig), strings.Join(got, ",")
	})

	r := &unstructured.Unstructured{}
	r.SetGroupVersionKind(routes.HTTPRouteGVK)
	r.SetName("role-doc-3-doc-model-3-big")
	r.SetNamespace(operatorNS)
	h.must(h.c.Delete(h.ctx, r))
	h.eventually("the route's Markers gone with it", func() (bool, string) {
		got := h.policies()
		return slices.Equal(got, intendantMarkers), strings.Join(got, ",")
	})
	// One per refused route; the second is emitted after the reconcile's
	// status patch, through an asynchronous broadcaster: waited for.
	h.eventually("one ModelNotAllowed event per refused route", func() (bool, string) {
		e := h.events(ReasonModelNotAllowed)
		return len(e) == 2, strings.Join(e, " | ")
	})

	// A gateway budget is repeated in each capped route's cap: a route-level
	// limit replaces the gateway's on that route (spec 09 §4).
	rpm := int32(60)
	h.update(func(rg *v1alpha1.TakeCareRanger) { rg.Spec.Caps.Gateway = &v1alpha1.Budget{RequestsPerMinute: &rpm} })
	h.eventually("the gateway budget repeated on the capped route", func() (bool, string) {
		p, err := h.policy(intendantCapBig)
		if err != nil {
			return false, err.Error()
		}
		local, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "local")
		return len(local) == 2 && fmt.Sprint(local[1]) == "map[requests:60 unit:Minutes]", fmt.Sprint(local)
	})
	rg := h.condition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonMarkersPending)
	var names []string
	for _, m := range rg.Status.Markers {
		if m.Policy == intendantCapBig {
			names = append(names, m.Name)
		}
	}
	if !slices.Equal(names, []string{markerBudget, "gateway-request-limit"}) {
		t.Errorf("the capped route's Marker lines %v, want the model's budget and the gateway's request limit", names)
	}
}

// The Expert's extra Markers and its webhook's backend exist at Expert
// only, owned by the Ranger.
func TestExpertExtraMarkers(t *testing.T) {
	h := start(t)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		Level: v1alpha1.LevelExpert,
		Extra: &v1alpha1.ExtraMarkers{
			SourceCIDRs: []string{testCIDR},
			Webhook:     &v1alpha1.WebhookGuard{URL: "https://guard.example.internal"},
		},
	}}))
	backend := func() error {
		b := &unstructured.Unstructured{}
		b.SetGroupVersionKind(routes.BackendGVK)
		return h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: backendWebhook}, b)
	}
	h.eventually("ranger-extra and the webhook's backend", func() (bool, string) {
		got := h.policies()
		return slices.Contains(got, policyExtra) && backend() == nil, strings.Join(got, ",")
	})
	guards, err := h.policy(policyGuards)
	h.must(err)
	entries, _, _ := unstructured.NestedSlice(guards.Object, "spec", "backend", "ai", "promptGuard", "request")
	if last := entries[len(entries)-1].(map[string]any); last["webhook"] == nil {
		t.Errorf("the guards' last entry is %v, want the webhook", last)
	}

	h.update(func(rg *v1alpha1.TakeCareRanger) {
		rg.Spec.Level = v1alpha1.LevelPractitioner
		rg.Spec.Extra = nil
	})
	h.eventually("no extra Marker and no webhook backend below Expert", func() (bool, string) {
		got := h.policies()
		return !slices.Contains(got, policyExtra) && apierrors.IsNotFound(backend()), strings.Join(got, ",")
	})
}
