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

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// serverOf is the name EnsureAgent gives the tool server of a.Tools[i].
func serverOf(t *testing.T, a engine.Agent, i int) string {
	t.Helper()
	return remoteMCPServer(a, a.Tools[i], agentLabels(a)).GetName()
}

// A tool server's name follows its own render only: the same at every
// render, the same when the rest of the agent changes, another when its
// spec does; within an object name's bounds for the longest agent and
// connector names; and two agents' servers never share one.
func TestServerName(t *testing.T) {
	a := sampleAgent()
	name := serverOf(t, a, 0)
	if !strings.HasPrefix(name, a.Name+"-") || !strings.HasSuffix(name, "-"+a.Tools[0].Connector) ||
		len(name) != len(a.Name)+1+serverHashLen+1+len(a.Tools[0].Connector) {
		t.Errorf("name %q, want %s-<%d hex>-%s", name, a.Name, serverHashLen, a.Tools[0].Connector)
	}
	if again := serverOf(t, sampleAgent(), 0); again != name {
		t.Errorf("the same render gives %q, then %q", name, again)
	}
	same := sampleAgent()
	same.Instructions += "More.\n"
	same.Model = "other"
	same.Description += " Again."
	same.Tools[0].Tools = append(same.Tools[0].Tools, "events_list")
	same.Labels = map[string]string{"takecare.agaetis.fr/role": "kine"}
	if got := serverOf(t, same, 0); got != name {
		t.Errorf("a render that leaves the server's spec as it is renames it: %q, then %q", name, got)
	}
	moved := sampleAgent()
	moved.Tools[0].URL += "-v2"
	if got := serverOf(t, moved, 0); got == name {
		t.Error("a server whose URL changed kept its name")
	}

	longest := engine.Agent{Name: "takecare-doc-" + strings.Repeat("a", 50), Namespace: engineNS}
	const gw = "http://gw/mcp/x"
	ts := engine.ToolServer{Connector: strings.Repeat("c", 63), URL: gw}
	if long := remoteMCPServer(longest, ts, nil).GetName(); len(long) > 144 || len(validation.IsDNS1123Subdomain(long)) > 0 {
		t.Errorf("the longest name %q (%d characters): %v", long, len(long), validation.IsDNS1123Subdomain(long))
	}

	// A connector stored past the API's bound (a report connector given
	// another type since) is cut to it: still a valid name within the
	// bound, still its own.
	if maxConnectorPart != v1alpha1.MaxConnectorName {
		t.Errorf("the connector's part is bound to %d, the API's connectors to %d", maxConnectorPart, v1alpha1.MaxConnectorName)
	}
	past := strings.Repeat("c", 62) + "-" + strings.Repeat("d", 190)
	cut := remoteMCPServer(longest, engine.ToolServer{Connector: past, URL: gw}, nil).GetName()
	if len(cut) > 144 || len(validation.IsDNS1123Subdomain(cut)) > 0 {
		t.Errorf("a connector past the bound gives %q (%d characters): %v", cut, len(cut), validation.IsDNS1123Subdomain(cut))
	}
	if other := remoteMCPServer(longest, engine.ToolServer{Connector: past + "e", URL: gw}, nil).GetName(); other == cut {
		t.Errorf("two connectors past the bound share the name %q", cut)
	}

	// Under <agent>-<connector>, the Doc x's connector y-map and the Doc
	// x-y's connector map shared takecare-doc-x-y-map.
	one := remoteMCPServer(engine.Agent{Name: "takecare-doc-x"}, engine.ToolServer{Connector: "y-map", URL: "u"}, nil).GetName()
	two := remoteMCPServer(engine.Agent{Name: "takecare-doc-x-y"}, engine.ToolServer{Connector: "map", URL: "u"}, nil).GetName()
	if one == two {
		t.Errorf("two agents' servers share the name %q", one)
	}
}

// write is one write EnsureAgent made: its verb, kind and name.
type write struct{ verb, kind, name string }

// The verbs a write records.
const verbApply, verbDelete = "apply", "delete"

func (w write) String() string { return w.verb + " " + w.kind + " " + w.name }

// recorder wraps a client, records every write and fails the one whose
// index is failAt (from 0; negative fails none). It records the kind of
// every list too.
type recorder struct {
	writes []write
	lists  []string
	failAt int
}

var errInjected = errors.New("injected failure")

func (r *recorder) record(verb string, obj client.Object) error {
	kind := "ConfigMap"
	if u, ok := obj.(*unstructured.Unstructured); ok {
		kind = u.GetKind()
	}
	r.writes = append(r.writes, write{verb, kind, obj.GetName()})
	if len(r.writes)-1 == r.failAt {
		return errInjected
	}
	return nil
}

func (r *recorder) client(c client.WithWatch) client.WithWatch {
	return interceptor.NewClient(c, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if err := r.record(verbApply, obj); err != nil {
				return err
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if err := r.record(verbDelete, obj); err != nil {
				return err
			}
			return c.Delete(ctx, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if u, ok := list.(*unstructured.UnstructuredList); ok {
				r.lists = append(r.lists, u.GetKind())
			}
			return c.List(ctx, list, opts...)
		},
	})
}

func watchClient(t *testing.T) client.WithWatch {
	t.Helper()
	cfg := testenv.Start(t)
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Create(context.Background(), &corev1.Namespace{Name: engineNS}); err != nil {
		t.Fatal(err)
	}
	return c
}

// agentServers are the tool servers the Agent names, nil without Agent.
func agentServers(ctx context.Context, t *testing.T, c client.Client, name string) []string {
	t.Helper()
	agent := &unstructured.Unstructured{}
	agent.SetGroupVersionKind(agentGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: engineNS, Name: name}, agent); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return nil
		}
		t.Fatal(err)
	}
	tools, _, _ := unstructured.NestedSlice(agent.Object, "spec", "declarative", "tools")
	var out []string
	for _, item := range tools {
		n, _, _ := unstructured.NestedString(item.(map[string]any), "mcpServer", "name")
		out = append(out, n)
	}
	return out
}

// assertNamedExist fails when the Agent names a tool server that does not
// exist: kagent could not compile it.
func assertNamedExist(ctx context.Context, t *testing.T, c client.Client, name, when string) {
	t.Helper()
	have := serverNames(ctx, t, c, name)
	for _, s := range agentServers(ctx, t, c, name) {
		if !slices.Contains(have, s) {
			t.Errorf("%s: the Agent names %s, which does not exist (servers %v)", when, s, have)
		}
	}
}

// changed is sampleAgent with its kubernetes server moved and its
// instructions changed: one server new, one kept.
func changed() engine.Agent {
	b := sampleAgent()
	b.Tools[0].URL += "-v2"
	b.Instructions += "Changed.\n"
	return b
}

// A changed render writes its new servers, then the Agent, then deletes
// the old ones: no server the Agent names is ever written in place, so
// kagent rolls the agent once for it. The same render again writes
// nothing new. Before issue #549 the server the Agent named was changed
// in place, before the Agent: one roll for it, one for the Agent.
func TestEnsureAgentOrder(t *testing.T) {
	base := watchClient(t)
	ctx := context.Background()
	a, b := sampleAgent(), changed()
	if err := (&Agents{Client: base}).EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	before := agentServers(ctx, t, base, a.Name)

	rec := &recorder{failAt: -1}
	if err := (&Agents{Client: rec.client(base)}).EnsureAgent(ctx, b); err != nil {
		t.Fatal(err)
	}
	server := remoteMCPServerGVK.Kind
	want := []write{
		{verbApply, server, serverOf(t, b, 0)},
		{verbApply, server, serverOf(t, b, 1)},
		{verbApply, "ConfigMap", instructionsName(b.Name)},
		{verbApply, "Agent", b.Name},
		{verbDelete, server, serverOf(t, a, 0)},
	}
	if fmt.Sprint(rec.writes) != fmt.Sprint(want) {
		t.Errorf("writes\n%v\nwant\n%v", rec.writes, want)
	}
	agentAt := slices.IndexFunc(rec.writes, func(w write) bool { return w.kind == "Agent" })
	for _, w := range rec.writes[:agentAt] {
		if w.kind == server && w.name != serverOf(t, b, 1) && slices.Contains(before, w.name) {
			t.Errorf("%v changes a server the Agent named, before the Agent switched", w)
		}
	}
	if got := agentServers(ctx, t, base, b.Name); fmt.Sprint(got) != fmt.Sprint([]string{serverOf(t, b, 0), serverOf(t, b, 1)}) {
		t.Errorf("the Agent names %v", got)
	}

	t.Run("no change at rest", func(t *testing.T) {
		versions := func() map[string]string {
			out := map[string]string{}
			list := &unstructured.UnstructuredList{}
			list.SetGroupVersionKind(remoteMCPServerGVK.GroupVersion().WithKind("RemoteMCPServerList"))
			if err := base.List(ctx, list, client.InNamespace(engineNS)); err != nil {
				t.Fatal(err)
			}
			for _, s := range list.Items {
				out[s.GetName()] = s.GetResourceVersion()
			}
			out["Agent"] = getAgent(ctx, t, base, b.Name).GetResourceVersion()
			return out
		}
		was := versions()
		rec := &recorder{failAt: -1}
		g := &Agents{Client: rec.client(base)}
		if err := g.EnsureAgent(ctx, b); err != nil {
			t.Fatal(err)
		}
		if err := g.PruneServers(ctx, b); err != nil {
			t.Fatal(err)
		}
		if now := versions(); fmt.Sprint(now) != fmt.Sprint(was) {
			t.Errorf("the same render changed objects: %v, then %v", was, now)
		}
		if slices.ContainsFunc(rec.writes, func(w write) bool { return w.verb == verbDelete }) {
			t.Errorf("the same render deleted: %v", rec.writes)
		}
	})
}

// A failure at any write leaves the Agent on tool servers that exist, and
// the next EnsureAgent, or PruneServers once the render is held, finishes:
// the Agent names the new servers and the old one is gone.
func TestEnsureAgentFailures(t *testing.T) {
	base := watchClient(t)
	ctx := context.Background()
	for step := range 5 {
		a, b := sampleAgent(), changed()
		a.Name = fmt.Sprintf("takecare-doc-step%d", step)
		b.Name = a.Name
		if err := (&Agents{Client: base}).EnsureAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
		rec := &recorder{failAt: step}
		err := (&Agents{Client: rec.client(base)}).EnsureAgent(ctx, b)
		if !errors.Is(err, errInjected) {
			t.Fatalf("step %d (%v): %v, want the injected failure", step, rec.writes, err)
		}
		assertNamedExist(ctx, t, base, a.Name, fmt.Sprintf("after a failure at %v", rec.writes[step]))
		g := &Agents{Client: base}
		if h, _ := g.RenderedHash(ctx, b); h == g.Hash(b) {
			err = g.PruneServers(ctx, b)
		} else {
			err = g.EnsureAgent(ctx, b)
		}
		if err != nil {
			t.Fatal(err)
		}
		want := []string{serverOf(t, b, 0), serverOf(t, b, 1)}
		if got := agentServers(ctx, t, base, b.Name); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("step %d: the Agent names %v, want %v", step, got, want)
		}
		if got := serverNames(ctx, t, base, b.Name); len(got) != 2 || !slices.Contains(got, want[0]) || !slices.Contains(got, want[1]) {
			t.Errorf("step %d: servers %v, want %v", step, got, want)
		}
	}
}

// noModels stands for the engine's model configurations, which the tool
// servers do not depend on.
type noModels struct{ engine.Models }

func (noModels) EnsureModel(context.Context, engine.Model) error { return nil }

// sorted is a sorted copy of names.
func sorted(names []string) []string {
	out := slices.Clone(names)
	slices.Sort(out)
	return out
}

// An agent rendered by 0.9.0 has its servers named <agent>-<connector>,
// and its Agent the hash of its render, which server names are not part
// of. Through roleagent.Apply, its render is held: it keeps 0.9.0's
// servers, nothing is written or deleted, and the namespace's agents are
// not listed at each reconcile. Its next render change writes the new
// servers, switches the Agent to them and deletes 0.9.0's (the product
// owner's decision on issue #549: no forced roll at the upgrade). Before,
// every held reconcile listed the namespace's Agents.
func TestUpgradeFromConnectorNames(t *testing.T) {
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
	agent := renderAgent(a, labels, g.Hash(a), old)
	if err := c.Patch(ctx, agent, client.Apply, client.FieldOwner("takecare-operator"), client.ForceOwnership); err != nil { //nolint:staticcheck // as above
		t.Fatal(err)
	}
	if err := c.Patch(ctx, instructionsConfigMap(a), client.Apply, client.FieldOwner("takecare-operator"), client.ForceOwnership); err != nil { //nolint:staticcheck // as above
		t.Fatal(err)
	}

	held := func(t *testing.T, d engine.Agent, servers []string) {
		t.Helper()
		versions := func() string {
			cm := &corev1.ConfigMap{}
			if err := c.Get(ctx, client.ObjectKey{Namespace: engineNS, Name: instructionsName(d.Name)}, cm); err != nil {
				t.Fatal(err)
			}
			return cm.ResourceVersion + "/" + getAgent(ctx, t, c, d.Name).GetResourceVersion()
		}
		was := versions()
		rec := &recorder{failAt: -1}
		if err := roleagent.Apply(ctx, &Agents{Client: rec.client(c)}, noModels{}, d, engine.Model{}); err != nil {
			t.Fatal(err)
		}
		if now := versions(); now != was {
			t.Errorf("a held render changed the instructions or the Agent: %s, then %s", was, now)
		}
		// The instructions, which the operator may not read, are applied
		// again: nothing else is written, and nothing changes stored.
		if want := []write{{verbApply, instructionsConfigMap(d).Kind, instructionsName(d.Name)}}; fmt.Sprint(rec.writes) != fmt.Sprint(want) {
			t.Errorf("a held render wrote %v, want %v", rec.writes, want)
		}
		if slices.ContainsFunc(rec.lists, func(k string) bool { return k != "RemoteMCPServerList" }) {
			t.Errorf("a held render listed %v, want its servers only", rec.lists)
		}
		if got := agentServers(ctx, t, c, d.Name); fmt.Sprint(got) != fmt.Sprint(servers) {
			t.Errorf("the Agent names %v, want %v", got, servers)
		}
		if got := serverNames(ctx, t, c, d.Name); fmt.Sprint(sorted(got)) != fmt.Sprint(sorted(servers)) {
			t.Errorf("servers %v, want %v", got, servers)
		}
	}
	for range 2 {
		held(t, a, old)
	}

	b := changed()
	if err := roleagent.Apply(ctx, g, noModels{}, b, engine.Model{}); err != nil {
		t.Fatal(err)
	}
	want := []string{serverOf(t, b, 0), serverOf(t, b, 1)}
	if got := agentServers(ctx, t, c, b.Name); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("after the render change, the Agent names %v, want %v", got, want)
	}
	if got := serverNames(ctx, t, c, b.Name); fmt.Sprint(sorted(got)) != fmt.Sprint(sorted(want)) {
		t.Errorf("after the render change, servers %v, want %v: 0.9.0's %v gone", got, want, old)
	}
	held(t, b, want)
}

// A server an Agent or a SandboxAgent still names is kept, whoever's it
// is, and goes at the first prune after none names it.
func TestPruneWaitsForTheAgents(t *testing.T) {
	c := watchClient(t)
	ctx := context.Background()
	a, b := sampleAgent(), changed()
	g := &Agents{Client: c}
	if err := g.EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	gone := serverOf(t, a, 0)
	other := sampleAgent()
	other.Name = "someone-else"
	holder := renderAgent(other, map[string]string{}, "h", []string{gone, "unrelated"})
	if err := c.Create(ctx, holder); err != nil {
		t.Fatal(err)
	}
	if err := g.EnsureAgent(ctx, b); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(serverNames(ctx, t, c, a.Name), gone) {
		t.Fatalf("%s deleted while an Agent names it", gone)
	}
	// A person's SandboxAgent naming it keeps it as well: kagent watches
	// a server for both kinds.
	sandbox := renderAgent(other, map[string]string{}, "h", []string{"unrelated", gone})
	sandbox.SetGroupVersionKind(sandboxAgentGVK)
	if err := c.Create(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, holder); err != nil {
		t.Fatal(err)
	}
	if err := g.PruneServers(ctx, b); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(serverNames(ctx, t, c, a.Name), gone) {
		t.Fatalf("%s deleted while a SandboxAgent names it", gone)
	}
	if err := c.Delete(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if err := g.PruneServers(ctx, b); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(serverNames(ctx, t, c, a.Name), gone) {
		t.Errorf("%s left once no agent names it", gone)
	}
	if err := g.DeleteAgent(ctx, engineNS, b.Name); err != nil {
		t.Fatal(err)
	}
	if left := serverNames(ctx, t, c, b.Name); len(left) != 0 {
		t.Errorf("servers left after the deletion: %v", left)
	}
}

// The prune reads the agents that name a server through Live when it is
// set, as rollout does: a Client that would answer from a stale cache
// (here, one that sees no agent at all) never lets it delete a server an
// agent still names.
func TestPruneReadsTheAgentsLive(t *testing.T) {
	c := watchClient(t)
	ctx := context.Background()
	a, b := sampleAgent(), changed()
	if err := (&Agents{Client: c}).EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	gone := serverOf(t, a, 0)
	other := sampleAgent()
	other.Name = "someone-else"
	if err := c.Create(ctx, renderAgent(other, map[string]string{}, "h", []string{gone, other.Name + "-other"})); err != nil {
		t.Fatal(err)
	}
	// The render change: the role's own Agent no longer names gone, the
	// person's still does.
	if err := (&Agents{Client: c}).EnsureAgent(ctx, b); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(serverNames(ctx, t, c, a.Name), gone) {
		t.Fatalf("%s deleted while an Agent names it", gone)
	}
	// Every read of an agent through the Client fails the test, the Get of
	// the role's own Agent as much as the namespace's lists.
	agentKinds := map[string]bool{agentGVK.Kind: true, sandboxAgentGVK.Kind: true}
	stale := interceptor.NewClient(c, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if u, ok := obj.(*unstructured.Unstructured); ok && agentKinds[u.GetKind()] {
				t.Errorf("the prune read the %s %s through the Client, not Live", u.GetKind(), key.Name)
				return apierrors.NewNotFound(schema.GroupResource{Group: kagentGroup, Resource: "agents"}, key.Name)
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if u, ok := list.(*unstructured.UnstructuredList); ok && agentKinds[strings.TrimSuffix(u.GetKind(), "List")] {
				t.Errorf("the prune listed the %s through the Client, not Live", u.GetKind())
				return nil
			}
			return c.List(ctx, list, opts...)
		},
	})
	if err := (&Agents{Client: stale, Live: c}).PruneServers(ctx, b); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(serverNames(ctx, t, c, a.Name), gone) {
		t.Errorf("%s deleted while an Agent names it: the prune read the Client, not Live", gone)
	}
}

// A server that carries the agent's label but is not named <agent>-… is
// not one the operator rendered for it: neither the prune of a render
// change nor the agent's deletion removes it.
func TestPruneKeepsServersNamedForAnother(t *testing.T) {
	c := watchClient(t)
	ctx := context.Background()
	a := sampleAgent()
	g := &Agents{Client: c}
	if err := g.EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	foreign := remoteMCPServer(a, a.Tools[0], agentLabels(a))
	foreign.SetName("someone-else-server")
	if err := c.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if err := g.EnsureAgent(ctx, changed()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(serverNames(ctx, t, c, a.Name), foreign.GetName()) {
		t.Fatalf("the prune deleted %s, which is not named after %s", foreign.GetName(), a.Name)
	}
	if err := g.DeleteAgent(ctx, engineNS, a.Name); err != nil {
		t.Fatal(err)
	}
	if got := serverNames(ctx, t, c, a.Name); !slices.Equal(got, []string{foreign.GetName()}) {
		t.Errorf("servers after the deletion: %v, want only %s", got, foreign.GetName())
	}
}

// Without the SandboxAgent CRD (a kagent installed without it), the
// prune reads that kind as an empty list and still deletes a stale
// server; without the Agent CRD it fails, as every other read does.
func TestPruneWithoutSandboxAgentKind(t *testing.T) {
	c := watchClient(t)
	ctx := context.Background()
	a, b := sampleAgent(), changed()
	if err := (&Agents{Client: c}).EnsureAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	gone := serverOf(t, a, 0)
	missing := func(kind string) client.WithWatch {
		return interceptor.NewClient(c, interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if u, ok := list.(*unstructured.UnstructuredList); ok && u.GetKind() == kind+"List" {
					return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: kagentGroup, Kind: kind}, SearchedVersions: []string{kagentVersion}}
				}
				return c.List(ctx, list, opts...)
			},
		})
	}
	if err := (&Agents{Client: missing("Agent")}).EnsureAgent(ctx, b); !meta.IsNoMatchError(err) {
		t.Fatalf("without the Agent kind: got %v, want a no-match error", err)
	}
	if !slices.Contains(serverNames(ctx, t, c, a.Name), gone) {
		t.Fatalf("%s deleted while the Agents could not be read", gone)
	}
	if err := (&Agents{Client: missing("SandboxAgent")}).EnsureAgent(ctx, b); err != nil {
		t.Fatalf("without the SandboxAgent kind: %v", err)
	}
	if slices.Contains(serverNames(ctx, t, c, a.Name), gone) {
		t.Errorf("%s left without the SandboxAgent kind", gone)
	}
}
