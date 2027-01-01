// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleagent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// The applies fakeEngine records.
const callAgent, callModel = "agent", "model"

// fakeEngine records the order of the applies, and holds one rendering.
type fakeEngine struct {
	engine.Agents
	engine.Models
	held  string
	ready bool
	calls []string
}

func (f *fakeEngine) RenderedHash(context.Context, engine.Agent) (string, error) {
	return f.held, nil
}
func (f *fakeEngine) Hash(a engine.Agent) string { return "h-" + a.Name + "-" + a.Instructions }
func (f *fakeEngine) EnsureAgent(_ context.Context, a engine.Agent) error {
	f.calls, f.held = append(f.calls, callAgent), f.Hash(a)
	return nil
}
func (f *fakeEngine) EnsureModel(context.Context, engine.Model) error {
	f.calls = append(f.calls, callModel)
	return nil
}
func (f *fakeEngine) AgentReadiness(context.Context, string, string) (engine.Readiness, error) {
	return engine.Readiness{Ready: f.ready}, nil
}

// B1's apply order, shared by every role (ADR 0030, decision 8): a new
// agent's model configuration first, a running agent's template first,
// the model configuration alone when the render is already held.
func TestApplyOrder(t *testing.T) {
	desired := engine.Agent{Name: "takecare-kine-k", Namespace: "kagent", Instructions: "v2"}
	for _, tt := range []struct {
		name, held string
		want       []string
	}{
		{"a new agent", "", []string{callModel, callAgent}},
		{"a running agent with a new render", "h-takecare-kine-k-v1", []string{callAgent, callModel}},
		{"the render already held", "h-takecare-kine-k-v2", []string{callModel}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeEngine{held: tt.held}
			if err := Apply(context.Background(), f, f, desired, engine.Model{}); err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, f.calls); diff != "" {
				t.Errorf("apply order (-want +got):\n%s", diff)
			}
		})
	}
}

// pruningEngine is fakeEngine with the engine's PruneServers.
type pruningEngine struct{ fakeEngine }

const callPrune = "prune"

func (p *pruningEngine) PruneServers(context.Context, engine.Agent) error {
	p.calls = append(p.calls, callPrune)
	return nil
}

// A render the engine already holds finishes its prune (issue #549): the
// tool servers of an earlier render left by a failed or deferred prune go
// at the next reconcile, after the model configuration. A new render
// leaves its prune to EnsureAgent.
func TestApplyFinishesThePrune(t *testing.T) {
	desired := engine.Agent{Name: "takecare-kine-k", Instructions: "v2"}
	for held, want := range map[string][]string{
		"h-takecare-kine-k-v2": {callModel, callPrune},
		"h-takecare-kine-k-v1": {callAgent, callModel},
	} {
		p := &pruningEngine{fakeEngine{held: held}}
		if err := Apply(context.Background(), p, p, desired, engine.Model{}); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, p.calls); diff != "" {
			t.Errorf("held %s (-want +got):\n%s", held, diff)
		}
	}
}

// The policies wait for the agent Ready at the render that carries the
// sidecar: Ready at an older render does not count.
func TestCurrentReady(t *testing.T) {
	desired := engine.Agent{Name: "a", Instructions: "v2"}
	for _, tt := range []struct {
		held  string
		ready bool
		want  bool
	}{{"h-a-v2", true, true}, {"h-a-v2", false, false}, {"h-a-v1", true, false}, {"", true, false}} {
		got, err := CurrentReady(context.Background(), &fakeEngine{held: tt.held, ready: tt.ready}, desired)
		if err != nil || got != tt.want {
			t.Errorf("held %q ready %t: %t %v, want %t", tt.held, tt.ready, got, err, tt.want)
		}
	}
}

// currentEngine is a fakeEngine with the engine's verdict on the current
// render (AgentCurrent).
type currentEngine struct {
	*fakeEngine
	verdict engine.Readiness
}

func (c currentEngine) AgentCurrent(context.Context, string, string) (engine.Readiness, error) {
	return c.verdict, nil
}

// An agent whose Deployment the operator may not read keeps its Bib
// pending, and the state says which right is missing (ADR 0041); any
// other verdict keeps the Bib's own message.
func TestDeclareUnreadable(t *testing.T) {
	desired := engine.Agent{Name: "a", Instructions: "v2"}
	b := &Bib{Keys: func() bib.Keys { return testKeys }}
	const why = "the operator cannot get Deployments in kagent: it needs get on apps/deployments"
	for _, tt := range []struct {
		verdict engine.Readiness
		want    string
	}{
		{engine.Readiness{Reason: engine.ReasonAgentUnreadable, Message: why}, why},
		{engine.Readiness{Reason: "AgentRolloutPending", Message: "rolling out"}, "2 of the agent's 2 routes"},
	} {
		s := &store{objs: map[string]*unstructured.Unstructured{}}
		f := currentEngine{fakeEngine: &fakeEngine{}, verdict: tt.verdict}
		f.held = f.Hash(desired)
		st, err := b.Declare(context.Background(), s, f, docRole, desired, Routes(docRoutes, subject))
		if err != nil || st.InForce || st.Rejected || len(s.objs) != 0 || !strings.Contains(st.Message, tt.want) {
			t.Errorf("%s: %+v, %v, %d policies; want pending, none applied, message with %q", tt.verdict.Reason, st, err, len(s.objs), tt.want)
		}
	}
}

// A pending Bib is looked at again soon; any other state keeps the role's
// own wait, and a sooner one always wins.
func TestRequeue(t *testing.T) {
	for _, tt := range []struct {
		reason     string
		wait, want time.Duration
	}{
		{v1alpha1.ReasonBibPending, 0, requeuePending},
		{v1alpha1.ReasonBibPending, time.Hour, requeuePending},
		{v1alpha1.ReasonBibPending, time.Second, time.Second},
		{reasonReady, 0, 0},
		{v1alpha1.ReasonBibRejected, time.Hour, time.Hour},
	} {
		if got := Requeue(tt.reason, tt.wait); got != tt.want {
			t.Errorf("Requeue(%s, %s) = %s, want %s", tt.reason, tt.wait, got, tt.want)
		}
	}
}

// Each route gets its own subjects, sorted in the rule, an empty one
// dropped; with no subject left, the policy refuses every call.
func TestPoliciesPerRouteSubjects(t *testing.T) {
	s := &store{objs: map[string]*unstructured.Unstructured{}}
	b := &Bib{Keys: func() bib.Keys { return testKeys }}
	operator := bib.Subject("takecare-system", "takecare-operator")
	rs := []Route{
		{Name: "role-doc-doc-model-default", Subjects: []string{subject}},
		{Name: "role-doc-doc-mcp-kubernetes", Subjects: []string{subject, operator}},
		{Name: "role-doc-doc-mcp-map", Subjects: []string{""}},
	}
	if _, err := b.Policies(context.Background(), s, docRole, rs, true); err != nil {
		t.Fatal(err)
	}
	expr := func(route string) []string {
		got, _, _ := unstructured.NestedStringSlice(s.objs[route+bib.PolicySuffix].Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
		return got
	}
	if diff := cmp.Diff([]string{bib.AgentExpression(testKeys.Issuer, []string{subject})}, expr(rs[0].Name)); diff != "" {
		t.Errorf("model route (-want +got):\n%s", diff)
	}
	want := `jwt.iss == "` + testKeys.Issuer + `" && jwt.sub in ["` + subject + `", "` + operator + `"]`
	if !slices.IsSorted([]string{subject, operator}) {
		want = `jwt.iss == "` + testKeys.Issuer + `" && jwt.sub in ["` + operator + `", "` + subject + `"]`
	}
	if diff := cmp.Diff([]string{want}, expr(rs[1].Name)); diff != "" {
		t.Errorf("MCP route with the operator (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"false"}, expr(rs[2].Name)); diff != "" {
		t.Errorf("no subject (-want +got):\n%s", diff)
	}
}

// The operator presents its token only on a route whose Bib policy is
// applied and accepted whole at its generation (open question 4).
func TestInForce(t *testing.T) {
	ctx := context.Background()
	s := &store{objs: map[string]*unstructured.Unstructured{}}
	route := "role-intendant-i-mcp-map"
	if ok, err := InForce(ctx, s, docRole.Namespace, route); ok || err != nil {
		t.Fatalf("no policy: %t %v", ok, err)
	}
	b := &Bib{Keys: func() bib.Keys { return testKeys }}
	if _, err := b.Policies(ctx, s, docRole, Routes([]string{route}, subject), true); err != nil {
		t.Fatal(err)
	}
	if ok, _ := InForce(ctx, s, docRole.Namespace, route); ok {
		t.Error("a policy not accepted yet is in force")
	}
	s.accept("True", "PartiallyValid")
	if ok, _ := InForce(ctx, s, docRole.Namespace, route); ok {
		t.Error("a partially valid policy is in force")
	}
	s.accept("True", "Accepted")
	if ok, _ := InForce(ctx, s, docRole.Namespace, route); !ok {
		t.Error("an accepted policy is not in force")
	}
}

// The Bib's state joins EngineReady only once the agent is Ready; a held
// render (True, RenderPending) turns False on a refused policy only.
func TestCarryEngineReady(t *testing.T) {
	for _, tt := range []struct {
		name       string
		state      BibState
		ready      bool
		reason     string
		wantSet    bool
		wantOK     bool
		wantReason string
	}{
		{"ready, in force", BibState{InForce: true}, true, reasonReady, false, false, ""},
		{"ready, pending", BibState{Message: "p"}, true, reasonReady, true, true, v1alpha1.ReasonBibPending},
		{"ready, rejected", BibState{Rejected: true}, true, reasonReady, true, false, v1alpha1.ReasonBibRejected},
		{"held, pending", BibState{Message: "p"}, true, "RenderPending", false, false, ""},
		{"held, rejected", BibState{Rejected: true}, true, "RenderPending", true, false, v1alpha1.ReasonBibRejected},
		{"not ready, rejected", BibState{Rejected: true}, false, "NotReady", false, false, ""},
	} {
		called := false
		tt.state.CarryEngineReady(tt.ready, tt.reason, func(_ string, ok bool, reason, _ string) {
			called = true
			if ok != tt.wantOK || reason != tt.wantReason {
				t.Errorf("%s: set %t %s", tt.name, ok, reason)
			}
		})
		if called != tt.wantSet {
			t.Errorf("%s: set called %t", tt.name, called)
		}
	}
}

// A role looks again soon while its model configuration's write is
// refused, and never later than it would have; any other readiness of the
// model changes nothing.
func TestRequeueModel(t *testing.T) {
	refused := engine.Readiness{Reason: engine.ReasonObjectDrifted}
	for _, tt := range []struct {
		name       string
		model      engine.Readiness
		wait, want time.Duration
	}{
		{"refused, nothing else to wait for", refused, 0, requeuePending},
		{"refused, a later wait", refused, time.Hour, requeuePending},
		{"refused, a sooner wait", refused, time.Second, time.Second},
		{"ready", engine.Readiness{Ready: true}, 0, 0},
		{"not accepted by the engine yet", engine.Readiness{Reason: "ModelConfigPending"}, time.Hour, time.Hour},
	} {
		if got := RequeueModel(tt.model, tt.wait); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}
