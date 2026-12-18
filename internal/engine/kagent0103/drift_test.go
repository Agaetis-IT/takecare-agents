// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
)

// someone patches obj as another writer than the operator.
func someone(ctx context.Context, t *testing.T, c client.Client, gvk schema.GroupVersionKind, name, patch string) {
	t.Helper()
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	u.SetNamespace(engineNS)
	u.SetName(name)
	if err := c.Patch(ctx, u, client.RawPatch(types.MergePatchType, []byte(patch)), client.FieldOwner("someone-else")); err != nil {
		t.Fatal(err)
	}
}

// agentWrites counts the Agent's applies among writes.
func agentWrites(writes []write) int {
	return len(slices.DeleteFunc(slices.Clone(writes), func(w write) bool { return w.kind != agentGVK.Kind }))
}

// A render the engine holds is applied again when one of its objects is
// not what the operator renders: a tool server deleted or changed, the
// Agent's spec or its annotations. Before, a held render was judged on
// the Agent's hash annotation alone: a deleted server was never written
// again, and a changed spec that kept the hash stayed.
func TestHeldRenderRepairsDrift(t *testing.T) {
	c := watchClient(t)
	ctx := context.Background()
	cases := []struct {
		name  string
		drift func(t *testing.T, a engine.Agent)
		// stays names the object of a drift the apply cannot undo: a
		// field the operator does not render, which its apply leaves.
		stays func(t *testing.T, a engine.Agent) string
	}{
		{"a tool server deleted", func(t *testing.T, a engine.Agent) {
			s := remoteMCPServer(a, a.Tools[0], agentLabels(a))
			if err := c.Delete(ctx, s); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"a tool server's spec changed", func(t *testing.T, a engine.Agent) {
			someone(ctx, t, c, remoteMCPServerGVK, serverOf(t, a, 1), `{"spec":{"timeout":"5s"}}`)
		}, nil},
		{"a tool server's discovery turned off", func(t *testing.T, a engine.Agent) {
			someone(ctx, t, c, remoteMCPServerGVK, serverOf(t, a, 1), `{"metadata":{"labels":{"kagent.dev/discovery":"disabled"}}}`)
		}, func(t *testing.T, a engine.Agent) string {
			return "RemoteMCPServer " + engineNS + "/" + serverOf(t, a, 1)
		}},
		{"a tool server's agent label changed", func(t *testing.T, a engine.Agent) {
			someone(ctx, t, c, remoteMCPServerGVK, serverOf(t, a, 0), `{"metadata":{"labels":{"takecare.agaetis.fr/role":"guide"}}}`)
		}, nil},
		{"the Agent's spec changed, its hash kept", func(t *testing.T, a engine.Agent) {
			someone(ctx, t, c, agentGVK, a.Name, `{"spec":{"declarative":{"modelConfig":"persons-model"}}}`)
		}, nil},
		{"the Agent's role label changed", func(t *testing.T, a engine.Agent) {
			someone(ctx, t, c, agentGVK, a.Name, `{"metadata":{"labels":{"takecare.agaetis.fr/role":"guide"}}}`)
		}, nil},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := sampleAgent()
			a.Name = fmt.Sprintf("takecare-doc-drift%d", i)
			g := &Agents{Client: c}
			if err := g.EnsureAgent(ctx, a); err != nil {
				t.Fatal(err)
			}
			tc.drift(t, a)
			if h, err := g.RenderedHash(ctx, a); err != nil || h != "" {
				t.Fatalf("a drifted agent's held render: %q, %v; want none", h, err)
			}
			if err := roleagent.Apply(ctx, g, noModels{}, a, engine.Model{}); err != nil {
				t.Fatal(err)
			}
			if h, err := g.RenderedHash(ctx, a); err != nil || h != g.Hash(a) {
				t.Errorf("after the apply: %q, %v; want %q", h, err, g.Hash(a))
			}
			r, err := g.AgentReadiness(ctx, engineNS, a.Name)
			switch {
			case err != nil:
				t.Fatal(err)
			case tc.stays == nil && r.Reason == engine.ReasonObjectDrifted:
				t.Errorf("after the apply, readiness %+v", r)
			case tc.stays != nil && (r.Reason != engine.ReasonObjectDrifted || !strings.Contains(r.Message, tc.stays(t, a)+" ")):
				t.Errorf("after the apply, readiness %+v; want %s naming %s", r, engine.ReasonObjectDrifted, tc.stays(t, a))
			}
			assertNamedExist(ctx, t, c, a.Name, "after the apply")
		})
	}
}

// A drift the operator's apply cannot undo (another writer's annotation,
// which a server-side apply leaves) is applied again once, then reported
// on the agent's readiness, naming the object, and never applied again
// while it stays the same. A new drift is applied again once more; the
// drift gone, the report goes; deleting the agent forgets it.
func TestDriftIsBounded(t *testing.T) {
	base := watchClient(t)
	ctx := context.Background()
	a := sampleAgent()
	rec := &recorder{failAt: -1}
	g := &Agents{Client: rec.client(base)}
	if err := g.EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	rec.writes = nil
	someone(ctx, t, base, agentGVK, a.Name, `{"metadata":{"annotations":{"example.invalid/note":"a"}}}`)
	apply := func() {
		t.Helper()
		if err := roleagent.Apply(ctx, g, noModels{}, a, engine.Model{}); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		apply()
	}
	if n := agentWrites(rec.writes); n != 1 {
		t.Errorf("the Agent applied %d times for one drift, want 1: %v", n, rec.writes)
	}
	r, err := g.AgentReadiness(ctx, engineNS, a.Name)
	if err != nil || r.Ready || r.Reason != engine.ReasonObjectDrifted || !strings.Contains(r.Message, "Agent "+engineNS+"/"+a.Name) {
		t.Errorf("readiness %+v, %v; want %s naming the Agent", r, err, engine.ReasonObjectDrifted)
	}
	if r, err := g.AgentCurrent(ctx, engineNS, a.Name); err != nil || r.Reason != engine.ReasonObjectDrifted {
		t.Errorf("current %+v, %v; want %s", r, err, engine.ReasonObjectDrifted)
	}
	// kagent's status writes are no new drift.
	status := getAgent(ctx, t, base, a.Name)
	status.Object["status"] = map[string]any{"observedGeneration": int64(1)}
	if err := base.Status().Update(ctx, status); err != nil {
		t.Fatal(err)
	}
	apply()
	if n := agentWrites(rec.writes); n != 1 {
		t.Errorf("a status write started another apply: %v", rec.writes)
	}

	someone(ctx, t, base, agentGVK, a.Name, `{"metadata":{"annotations":{"example.invalid/note":"b"}}}`)
	apply()
	apply()
	if n := agentWrites(rec.writes); n != 2 {
		t.Errorf("the Agent applied %d times for two drifts, want 2: %v", n, rec.writes)
	}

	someone(ctx, t, base, agentGVK, a.Name, `{"metadata":{"annotations":{"example.invalid/note":null}}}`)
	apply()
	if r, err := g.AgentReadiness(ctx, engineNS, a.Name); err != nil || r.Reason == engine.ReasonObjectDrifted {
		t.Errorf("the drift gone, readiness %+v, %v", r, err)
	}

	someone(ctx, t, base, agentGVK, a.Name, `{"metadata":{"annotations":{"example.invalid/note":"c"}}}`)
	apply()
	if r, _ := g.AgentReadiness(ctx, engineNS, a.Name); r.Reason != engine.ReasonObjectDrifted {
		t.Fatalf("a third drift: readiness %+v", r)
	}
	if err := g.DeleteAgent(ctx, engineNS, a.Name); err != nil {
		t.Fatal(err)
	}
	if r, _ := g.AgentReadiness(ctx, engineNS, a.Name); r.Reason != reasonAgentMissing {
		t.Errorf("a deleted agent: readiness %+v, want AgentMissing", r)
	}
}

// An Agent that no render of the operator holds (a render-hash of
// another form) is drifted at any render; one held at another render of
// the operator is that render's, for the caller to replace.
func TestDriftInvariants(t *testing.T) {
	c := watchClient(t)
	ctx := context.Background()
	a := sampleAgent()
	g := &Agents{Client: c}
	if err := g.EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	b := changed()
	if h, err := g.RenderedHash(ctx, b); err != nil || h != g.Hash(a) {
		t.Errorf("another render: %q, %v; want %q", h, err, g.Hash(a))
	}
	someone(ctx, t, c, agentGVK, a.Name, `{"metadata":{"annotations":{"`+hashAnnotation+`":"not-a-hash"}}}`)
	for _, d := range []engine.Agent{a, b} {
		if h, err := g.RenderedHash(ctx, d); err != nil || h != "" {
			t.Errorf("a hash of another form: %q, %v; want none", h, err)
		}
	}
}

// A write the operator's own admission policies refuse stops the render
// without an error: the agent's readiness names the object, the next
// reconcile does not write it again while nothing changed, and once the
// object changes the render is applied again.
func TestOwnRefusalIsDrift(t *testing.T) {
	base := watchClient(t)
	ctx := context.Background()
	a := sampleAgent()
	if err := (&Agents{Client: base}).EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	refuse := true
	var agentApplies int
	c := interceptor.NewClient(base, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == agentGVK.Kind {
				agentApplies++
				if refuse {
					return apierrors.NewForbidden(schema.GroupResource{Group: kagentGroup, Resource: "agents"}, obj.GetName(),
						errors.New("ValidatingAdmissionPolicy 'takecare-operator-declarative-agents' with binding 'takecare-operator-declarative-agents' denied request"))
				}
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})
	g := &Agents{Client: c}
	b := changed()
	for range 3 {
		if err := roleagent.Apply(ctx, g, noModels{}, b, engine.Model{}); err != nil {
			t.Fatalf("a refused apply: %v, want none", err)
		}
	}
	if agentApplies != 1 {
		t.Errorf("the refused Agent applied %d times, want 1", agentApplies)
	}
	r, err := g.AgentReadiness(ctx, engineNS, a.Name)
	if err != nil || r.Reason != engine.ReasonObjectDrifted || !strings.Contains(r.Message, "Agent "+engineNS+"/"+a.Name) || !strings.Contains(r.Message, "refused") {
		t.Errorf("readiness %+v, %v; want %s naming the refused Agent", r, err, engine.ReasonObjectDrifted)
	}
	refuse = false
	someone(ctx, t, base, agentGVK, a.Name, `{"metadata":{"labels":{"example.invalid/x":"y"}}}`)
	if err := roleagent.Apply(ctx, g, noModels{}, b, engine.Model{}); err != nil {
		t.Fatal(err)
	}
	if h, _ := g.RenderedHash(ctx, b); h != g.Hash(b) {
		t.Errorf("after the object changed, the render was not applied: %q", h)
	}
	if r, _ := g.AgentReadiness(ctx, engineNS, a.Name); r.Reason == engine.ReasonObjectDrifted {
		t.Errorf("readiness still %+v", r)
	}
}

// An agent rendered by 0.9.0 whose <agent>-<connector> server someone
// changed is drifted: it is applied again under the servers' current
// names, and 0.9.0's go.
func TestLegacyServerDrift(t *testing.T) {
	c := watchClient(t)
	ctx := context.Background()
	a := sampleAgent()
	labels := agentLabels(a)
	old := make([]string, 0, len(a.Tools))
	for _, ts := range a.Tools {
		s := remoteMCPServer(a, ts, labels)
		s.SetName(a.Name + "-" + ts.Connector)
		old = append(old, s.GetName())
		if err := c.Patch(ctx, s, client.Apply, client.FieldOwner("takecare-operator"), client.ForceOwnership); err != nil { //nolint:staticcheck // the operator's own apply, as apply.Strict
			t.Fatal(err)
		}
	}
	g := &Agents{Client: c}
	if err := c.Patch(ctx, renderAgent(a, labels, g.Hash(a), old), client.Apply, client.FieldOwner("takecare-operator"), client.ForceOwnership); err != nil { //nolint:staticcheck // as above
		t.Fatal(err)
	}
	if h, err := g.RenderedHash(ctx, a); err != nil || h != g.Hash(a) {
		t.Fatalf("an unchanged 0.9.0 agent: %q, %v; want held", h, err)
	}
	someone(ctx, t, c, remoteMCPServerGVK, old[1], `{"spec":{"url":"http://elsewhere.invalid/mcp"}}`)
	if h, err := g.RenderedHash(ctx, a); err != nil || h != "" {
		t.Fatalf("a changed 0.9.0 server: %q, %v; want none", h, err)
	}
	if err := roleagent.Apply(ctx, g, noModels{}, a, engine.Model{}); err != nil {
		t.Fatal(err)
	}
	want := []string{serverOf(t, a, 0), serverOf(t, a, 1)}
	if got := agentServers(ctx, t, c, a.Name); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the Agent names %v, want %v", got, want)
	}
	if got := serverNames(ctx, t, c, a.Name); fmt.Sprint(sorted(got)) != fmt.Sprint(sorted(want)) {
		t.Errorf("servers %v, want %v: 0.9.0's gone", got, want)
	}
}
