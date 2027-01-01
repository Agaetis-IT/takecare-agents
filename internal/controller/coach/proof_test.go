// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// gateway is agentgateway in front of the Coach's metrics connector: it
// says it enforces each policy at once, and enforces it unless it is stuck
// on the rule it had.
type gateway struct {
	mu sync.Mutex
	// rule are the namespaces of the rule it enforces, none for no rule;
	// open says whether the tool list it enforces admits the query tool.
	rule []string
	open bool
	// stuck keeps the rule as it is; silent answers no canary; mute says
	// nothing on the policies of these names.
	stuck, silent bool
	mute          []string
	// during runs while the canaries do, once, under their context.
	during func(context.Context)
	// gone are the namespaces tried by each canary run; queries counts the
	// calls admitted that read something.
	gone    [][]string
	queries int
	// late is how many calls it still refuses once its status says the
	// route open; early counts those that were no probe.
	late, early int
	next        collect.Caller
}

// named are the namespaces of a rule, as its scope pattern writes them.
var named = regexp.MustCompile(`namespace="\(([a-z0-9|-]+)\)`)

func (g *gateway) set(change func(*gateway)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change(g)
}

// sync reads the route's policies, enforces them, then writes the verdicts:
// a slow look never says more than the gateway enforces.
func (g *gateway) sync(ctx context.Context, c client.Client, role routes.Role) {
	var found []*unstructured.Unstructured
	read := func(name string) *unstructured.Unstructured {
		p := &unstructured.Unstructured{}
		p.SetGroupVersionKind(routes.PolicyGVK)
		if err := c.Get(ctx, client.ObjectKey{Namespace: role.Namespace, Name: name}, p); err != nil {
			return nil
		}
		found = append(found, p)
		return p
	}
	expression := func(p *unstructured.Unstructured, field ...string) string {
		if p == nil {
			return ""
		}
		e, _, _ := unstructured.NestedStringSlice(p.Object, append(field, "authorization", "policy", "matchExpressions")...)
		return strings.Join(e, "")
	}
	read(routes.MCPRouteName(role, connProm) + bib.PolicySuffix)
	rule := expression(read(routes.CallsPolicyName(role, connProm)), "spec", "traffic")
	list := expression(read(routes.MCPPolicyName(role, connProm)), "spec", "backend", "mcp")
	var mute []string
	g.set(func(g *gateway) {
		mute = slices.Clone(g.mute)
		g.open = strings.Contains(list, collect.QueryTool)
		// stuck is read here: a look begun before it was set changes nothing.
		if m := named.FindStringSubmatch(rule); m != nil && !g.stuck {
			g.rule = strings.Split(m[1], "|")
		}
	})
	for _, p := range found {
		if _, said := p.Object[statusField]; !slices.Contains(mute, p.GetName()) && (!said || generationSaid(p) != p.GetGeneration()) {
			says(p, yes, conditionAccepted, yes, p.GetGeneration())
			_ = c.Status().Update(ctx, p)
		}
	}
}

func generationSaid(p *unstructured.Unstructured) int64 {
	ancestors, _, _ := unstructured.NestedSlice(p.Object, statusField, "ancestors")
	conditions, _, _ := unstructured.NestedSlice(ancestors[0].(map[string]any), "conditions")
	n, _, _ := unstructured.NestedInt64(conditions[0].(map[string]any), "observedGeneration")
	return n
}

func (g *gateway) QueryCanaries(ctx context.Context, ep mcp.Endpoint, admitted map[string]any, gone []string) (mcp.CanaryVerdict, int) {
	g.mu.Lock()
	during := g.during
	g.during, g.gone = nil, append(g.gone, gone)
	g.mu.Unlock()
	if during != nil {
		during(ctx)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !ep.CoachQueries.Admits(collect.QueryTool, admitted) || !ep.Bib {
		return mcp.CanaryPending, 0
	}
	switch passed := g.rule == nil || slices.ContainsFunc(gone, func(ns string) bool { return slices.Contains(g.rule, ns) }); {
	case g.silent:
		return mcp.CanaryPending, 0
	case passed && g.open:
		return mcp.CanaryLetThrough, 200
	case passed:
		return mcp.CanaryClosed, 400
	}
	return mcp.CanaryRefused, 403
}

func (g *gateway) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	if ep.CoachQueries == nil {
		return g.next.Call(ctx, ep, tool, args)
	}
	probe := strings.HasPrefix(fmt.Sprint(args["time"]), "1970-")
	g.mu.Lock()
	open := g.open && g.rule != nil && ep.Allowed(tool, args)
	if open && g.late > 0 {
		open = false
		g.late--
		if !probe {
			g.early++
		}
	}
	if open && !probe {
		g.queries++
	}
	g.mu.Unlock()
	switch {
	case !open:
		return mcp.Result{}, errors.New("403 Forbidden")
	case probe:
		return mcp.Result{Texts: 1}, nil
	}
	return g.next.Call(ctx, ep, tool, args)
}

func (g *gateway) seen() (gone [][]string, queries int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.gone), g.queries
}

// proofStage is a stage with its metrics route: the controller's part of
// it, and the gateway.
type proofStage struct {
	*stage
	gw   *gateway
	r    *Reconciler
	rec  *kevents.FakeRecorder
	name string
	// spans are the reviews', over every operator it plays.
	spans *tracetest.SpanRecorder
	tp    *sdktrace.TracerProvider
	// reads are the current runner's.
	reads *ruleReads
}

// ruleReads is a runner's reader: it counts its looks at the metrics
// route's rule, and answers none while broken.
type ruleReads struct {
	client.Reader
	n      atomic.Int64
	broken atomic.Bool
}

func (r *ruleReads) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if obj.GetObjectKind().GroupVersionKind() == routes.PolicyGVK && strings.HasSuffix(key.Name, "-calls") {
		r.n.Add(1)
		if r.broken.Load() {
			return errors.New("no answer")
		}
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// render keeps the Coach's metrics route as the controller does, and the
// gateway up to date, until ctx ends.
func (p *proofStage) render(ctx context.Context) {
	for ; ctx.Err() == nil; time.Sleep(10 * time.Millisecond) {
		var c v1alpha1.TakeCareCoach
		conn := v1alpha1.TakeCareConnector{}
		if p.op.Get(ctx, client.ObjectKey{Namespace: ns, Name: p.name}, &c) != nil || p.op.Get(ctx, client.ObjectKey{Namespace: ns, Name: connProm}, &conn) != nil {
			continue
		}
		var b binding
		var err error
		if b.metricsRoute, b.metricsState, err = p.r.metricsRoute(ctx, &c, &conn); err == nil {
			_ = p.r.render(ctx, &c, roleOf(&c), routes.Gateway{Name: gatewayName}, b, "")
		}
		p.gw.sync(ctx, p.c, roleOf(&c))
	}
}

// start plays the runner and the route.
func (p *proofStage) start() {
	if p.spans == nil {
		p.spans, p.tp = recording()
	}
	p.play(func(w *Runner) {
		w.Caller, w.Canary, w.Bib, w.RoutePoll, w.Tracer = p.gw, p.gw, testBib(), 10*time.Millisecond, p.tp.Tracer("test")
		p.reads = &ruleReads{Reader: w.Reader}
		w.Reader = p.reads
	})
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { p.render(ctx) })
	halt := p.halt
	p.halt = sync.OnceFunc(func() {
		halt()
		cancel()
		wg.Wait()
	})
	p.t.Cleanup(p.halt)
}

// reviewed runs one review to its end, in a second of its own: of two
// proofs in one second, the one that proves nothing counts.
func (p *proofStage) reviewed(name string) *v1alpha1.TakeCarePeakReview {
	p.t.Helper()
	p.clock.by.Add(int64(time.Second))
	p.review(name, p.name, nil)
	return p.phase(name, v1alpha1.RunCompleted, "")
}

// found checks a review's proof, and that it read the series, or not.
func (p *proofStage) found(rv *v1alpha1.TakeCarePeakReview, verdict v1alpha1.MetricsRouteVerdict, read bool) {
	p.t.Helper()
	switch m := rv.Status.MetricsRoute; {
	case verdict == "" && m != nil:
		p.t.Errorf("%s: a proof without canaries: %+v", rv.Name, m)
	case verdict != "" && (m == nil || m.Verdict != verdict || m.Connector != connProm || m.CheckedAt.IsZero()):
		p.t.Errorf("%s: proof %+v, want %s", rv.Name, m, verdict)
	}
	if blind := slices.ContainsFunc(rv.Status.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool {
		return b.Reason == v1alpha1.PeakBlindMetricsRouteUnproven
	}); blind == read {
		p.t.Errorf("%s: read %t, blind spots %+v", rv.Name, !blind, rv.Status.BlindSpots)
	}
	// Its spans say the same.
	canaries := spansOf(p.spans, rv.Status.TraceID, spanCanary)
	if (len(canaries) > 0) != (verdict != "") {
		p.t.Fatalf("%s: %d canary spans for the verdict %q", rv.Name, len(canaries), verdict)
	}
	if n := len(canaries); n > 0 {
		last := canaries[n-1]
		if bad := last.Status().Code == codes.Error; bad == (verdict == v1alpha1.MetricsRouteProven) || attr(last, semconv.PeakReviewConnector) != connProm || attr(last, semconv.CallRuleVerdict) == "" {
			p.t.Errorf("%s: canary span %v %v", rv.Name, last.Status(), last.Attributes())
		}
	}
	if queries := spansOf(p.spans, rv.Status.TraceID, "query "); (len(queries) > 0) != read {
		p.t.Errorf("%s: %d query spans, want read %t", rv.Name, len(queries), read)
	}
}

// open waits for the route to admit the query tool, or no tool, and for the
// gateway to say that it enforces it, unless it says nothing of that policy.
func (p *proofStage) open(want bool) {
	p.t.Helper()
	var tools []string
	if want {
		tools = []string{collect.QueryTool}
	}
	role := roleOf(p.getCoach(p.t, p.name))
	name := routes.MCPPolicyName(role, connProm)
	eventually(p.t, fmt.Sprintf("the route open: %t", want), func() (bool, string) {
		p.gw.mu.Lock()
		mute := slices.Contains(p.gw.mute, name)
		p.gw.mu.Unlock()
		if got := p.expression(p.t, name); mute || got != routes.Expression(tools) {
			return got == routes.Expression(tools), got
		}
		ok, problem, err := routes.ToolListEnforced(context.Background(), p.c, role, connProm, tools)
		return ok, fmt.Sprint(problem, err)
	})
}

// inForceNow waits until the gateway says it enforces a policy as it stands.
func (p *proofStage) inForceNow(name string) {
	p.t.Helper()
	eventually(p.t, name+" in force", func() (bool, string) {
		u, err := p.get(routes.PolicyGVK, ns, name)
		if err != nil {
			return false, err.Error()
		}
		_, said := u.Object[statusField]
		return said && generationSaid(u) == u.GetGeneration(), "no verdict on its generation"
	})
}

// admits waits for the rule of the scope, and the namespaces on its policy.
func (p *proofStage) admits(names ...string) {
	p.t.Helper()
	c := p.getCoach(p.t, p.name)
	rule, err := collect.CallRule(sortedScope(c))
	if err != nil {
		p.t.Fatal(err)
	}
	eventually(p.t, "the scope's rule", func() (bool, string) {
		st, problem, err := routes.ReadCallRule(context.Background(), p.c, roleOf(c), connProm, rule.CEL())
		return err == nil && problem == "" && slices.Equal(st.Namespaces, names), fmt.Sprint(st.Namespaces, " ", problem, err)
	})
	// A review sends no canary before the two other policies are in force.
	p.inForceNow(routes.MCPPolicyName(roleOf(c), connProm))
	p.inForceNow(routes.MCPRouteName(roleOf(c), connProm) + bib.PolicySuffix)
}

// unstuck lets the gateway follow the policies again, and waits until it
// enforces the rule of these namespaces.
func (p *proofStage) unstuck(names ...string) {
	p.t.Helper()
	p.gw.set(func(g *gateway) { g.stuck = false })
	eventually(p.t, "the rule enforced again", func() (bool, string) {
		p.gw.mu.Lock()
		defer p.gw.mu.Unlock()
		return slices.Equal(p.gw.rule, names), fmt.Sprint(p.gw.rule)
	})
}

// unsaid removes what the gateway said of a policy.
func (p *proofStage) unsaid(name string) {
	p.t.Helper()
	u, err := p.get(routes.PolicyGVK, ns, name)
	if err != nil {
		p.t.Fatal(err)
	}
	delete(u.Object, statusField)
	if err := p.c.Status().Update(context.Background(), u); err != nil {
		p.t.Fatal(err)
	}
}

func (p *proofStage) scope(names ...v1alpha1.Namespace) {
	p.t.Helper()
	p.update(p.t, p.name, func(c *v1alpha1.TakeCareCoach) { c.Spec.Scope.Namespaces = names })
}

// said are the route's events so far.
func (p *proofStage) said() []string {
	var out []string
	for {
		select {
		case e := <-p.rec.Events:
			out = append(out, strings.Join(strings.Fields(e)[:2], " "))
		default:
			return out
		}
	}
}

const (
	saidOpen   = "Normal " + ReasonMetricsRouteReopened
	saidClosed = "Warning " + ReasonMetricsRouteClosed
)

// proofs are what a review's canaries may find, and what the route and the
// review do then (spec 19 §11).
var proofs = []struct {
	name string
	run  func(*proofStage)
}{
	{"proven", func(p *proofStage) {
		p.start()
		p.admits(string(shop))
		p.open(false)
		rv := p.reviewed("r")
		p.found(rv, v1alpha1.MetricsRouteProven, true)
		if got := digestOf(p.t, p.c, p.getCoach(p.t, p.name), connProm); rv.Status.MetricsRoute.RuleDigest != got {
			p.t.Errorf("digest %s, want %s", rv.Status.MetricsRoute.RuleDigest, got)
		}
		p.open(true)
		if _, queries := p.gw.seen(); queries == 0 {
			p.t.Error("the review asked no query")
		}
		// Each review proves it again, on an open route too.
		p.found(p.reviewed("r2"), v1alpha1.MetricsRouteProven, true)
		if got := p.said(); !slices.Equal(got, []string{saidOpen}) {
			p.t.Errorf("events %v", got)
		}
	}},
	{"let through", func(p *proofStage) {
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteProven, true)
		// The gateway loses the rule, its status unchanged.
		p.gw.set(func(g *gateway) { g.rule, g.stuck = nil, true })
		_, before := p.gw.seen()
		p.found(p.reviewed("r2"), v1alpha1.MetricsRouteLetThrough, false)
		p.open(false)
		if _, after := p.gw.seen(); after != before {
			p.t.Errorf("%d queries through a route without its rule", after-before)
		}
		// Closed, the tool list refuses what the rule should.
		p.found(p.reviewed("r3"), v1alpha1.MetricsRouteToolListRefused, false)
		p.unstuck(string(shop))
		p.found(p.reviewed("r4"), v1alpha1.MetricsRouteProven, true)
		p.open(true)
		if got := p.said(); !slices.Equal(got, []string{saidOpen, saidClosed, saidOpen}) {
			p.t.Errorf("events %v", got)
		}
	}},
	{"not checked", func(p *proofStage) {
		p.gw.silent = true
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteNotChecked, false)
		p.open(false)
	}},
	{"a scope narrowed, then widened", func(p *proofStage) {
		p.start()
		p.scope(shop, billing)
		p.admits(string(billing), string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteProven, true)
		// Two changes and no review between them, on a gateway that keeps
		// the first rule and says otherwise.
		p.gw.set(func(g *gateway) { g.stuck = true })
		p.scope(shop, "web")
		p.admits(string(shop), "web", string(billing))
		p.open(false)
		p.scope(shop)
		p.admits(string(shop), "web", string(billing))
		rv := p.reviewed("r2")
		p.found(rv, v1alpha1.MetricsRouteToolListRefused, false)
		if gone, _ := p.gw.seen(); !slices.Equal(gone[1], []string{"web", string(billing)}) {
			p.t.Errorf("canaries on %v", gone[1])
		}
		p.admits(string(shop), "web", string(billing))
		p.unstuck(string(shop))
		p.found(p.reviewed("r3"), v1alpha1.MetricsRouteProven, true)
		// Proven: nothing is left to prove of them.
		p.admits(string(shop))
		p.open(true)
		// The first scope again is another rule: its proof is not this one's.
		p.scope(shop, billing)
		p.admits(string(billing), string(shop))
		p.open(false)
		p.found(p.reviewed("r4"), v1alpha1.MetricsRouteProven, true)
		p.open(true)
	}},
	{"a policy remade", func(p *proofStage) {
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteProven, true)
		p.open(true)
		old, err := p.get(routes.PolicyGVK, ns, routes.CallsPolicyName(roleOf(p.getCoach(p.t, p.name)), connProm))
		if err != nil {
			p.t.Fatal(err)
		}
		if err := p.c.Delete(context.Background(), old); err != nil {
			p.t.Fatal(err)
		}
		p.open(false)
		p.admits(string(shop))
		p.open(false)
		p.found(p.reviewed("r2"), v1alpha1.MetricsRouteProven, true)
		p.open(true)
	}},
	{"a rule that changes while the canaries run", func(p *proofStage) {
		p.gw.during = func(context.Context) {
			p.scope(shop, billing)
			p.admits(string(billing), string(shop))
		}
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteNotChecked, false)
		p.open(false)
	}},
	{"the same rule remade while the canaries run", func(p *proofStage) {
		p.gw.during = func(context.Context) { p.remade() }
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteNotChecked, false)
		p.open(false)
	}},
	{"canaries that end with their time", func(p *proofStage) {
		// The policies are read again all the same: what they showed counts.
		p.update(p.t, p.name, func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Timeout = &metav1.Duration{Duration: 40 * time.Second} })
		p.gw.during = func(ctx context.Context) { <-ctx.Done() }
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteProven, true)
		p.open(true)
	}},
	{"a policy detached while the canaries run", func(p *proofStage) {
		p.gw.during = func(context.Context) {
			u, err := p.get(routes.PolicyGVK, ns, routes.CallsPolicyName(roleOf(p.getCoach(p.t, p.name)), connProm))
			if err != nil {
				p.t.Error(err)
				return
			}
			says(u, yes, conditionAccepted, no, u.GetGeneration())
			if err := p.c.Status().Update(context.Background(), u); err != nil {
				p.t.Error(err)
			}
		}
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteNotChecked, false)
	}},
	{"namespaces that change under the same rule while the canaries run", func(p *proofStage) {
		p.gw.during = func(context.Context) {
			u, err := p.get(routes.PolicyGVK, ns, routes.CallsPolicyName(roleOf(p.getCoach(p.t, p.name)), connProm))
			if err != nil {
				p.t.Error(err)
				return
			}
			a := u.GetAnnotations()
			a[routes.CallNamespacesAnnotation] += ",web"
			u.SetAnnotations(a)
			if err := p.c.Update(context.Background(), u); err != nil {
				p.t.Error(err)
			}
		}
		p.start()
		p.admits(string(shop))
		// No canary was sent on that namespace.
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteNotChecked, false)
		p.open(false)
	}},
	{"policies that cannot be read again", func(p *proofStage) {
		p.gw.during = func(context.Context) { p.reads.broken.Store(true) }
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteNotChecked, false)
		p.open(false)
	}},
	{"a gateway behind its status", func(p *proofStage) {
		p.gw.late = 5
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteProven, true)
		p.gw.mu.Lock()
		defer p.gw.mu.Unlock()
		if p.gw.late != 0 || p.gw.early != 0 {
			p.t.Errorf("%d queries sent before the route let one through", p.gw.early)
		}
	}},
	{"a policy that is not in force", func(p *proofStage) {
		role := roleOf(p.getCoach(p.t, p.name))
		all := []string{routes.MCPRouteName(role, connProm) + bib.PolicySuffix, routes.CallsPolicyName(role, connProm), routes.MCPPolicyName(role, connProm)}
		for i, name := range all {
			p.gw.set(func(g *gateway) { g.mute = []string{name} })
			p.start()
			eventually(p.t, "the route rendered", func() (bool, string) {
				_, err := p.get(routes.HTTPRouteGVK, ns, routes.MCPRouteName(role, connProm))
				return err == nil, fmt.Sprint(err)
			})
			// That policy alone is not in force: the two others are.
			for _, other := range all {
				if other != name {
					p.inForceNow(other)
				}
			}
			p.found(p.reviewed(fmt.Sprintf("r%d", i)), "", false)
			p.halt()
			// The next one starts on policies the gateway says nothing of.
			for _, o := range all {
				if u, err := p.get(routes.PolicyGVK, ns, o); err == nil {
					_ = p.c.Delete(context.Background(), u)
				}
			}
		}
		if gone, _ := p.gw.seen(); len(gone) != 0 {
			p.t.Errorf("%d canary runs", len(gone))
		}
	}},
	{"a restart in the middle", func(p *proofStage) {
		held := make(chan struct{})
		p.gw.during = func(ctx context.Context) { close(held); <-ctx.Done() }
		p.start()
		p.admits(string(shop))
		p.review("r", p.name, nil)
		<-held
		p.halt()
		if rv := p.phase("r", v1alpha1.RunRunning, ""); rv.Status.MetricsRoute != nil {
			p.t.Errorf("a stopped operator wrote %+v", rv.Status.MetricsRoute)
		}
		p.start()
		rv := p.phase("r", v1alpha1.RunCompleted, "")
		p.found(rv, v1alpha1.MetricsRouteProven, true)
		if gone, _ := p.gw.seen(); len(gone) != 2 || rv.Status.Attempts != 2 {
			p.t.Errorf("%d canary runs, %d attempts", len(gone), rv.Status.Attempts)
		}
	}},
	{"a scope changed and back before the route opens", func(p *proofStage) {
		p.start()
		p.admits(string(shop))
		proven := p.reviewed("r").Status.MetricsRoute
		p.open(true)
		p.halt()
		ctx, c := context.Background(), p.getCoach(p.t, p.name)
		path, err := p.w.metricsPath(ctx, c, connProm, gwURL)
		if err != nil {
			p.t.Fatal(err)
		}
		p.gw.sync(ctx, p.c, roleOf(c)) // the halt cut its last look short
		if !p.w.opened(ctx, path, proven.RuleDigest, 0) {
			p.t.Fatal("the route is not open on its proof")
		}
		// The same rule again, in force, the tool list not closed yet: it is
		// not the one the canaries met.
		name := routes.CallsPolicyName(roleOf(c), connProm)
		for _, scope := range [][]string{{string(billing), string(shop)}, {string(shop)}} {
			rule, err := collect.CallRule(scope)
			if err != nil {
				p.t.Fatal(err)
			}
			u, err := p.get(routes.PolicyGVK, ns, name)
			if err != nil {
				p.t.Fatal(err)
			}
			if err := errors.Join(
				unstructured.SetNestedStringSlice(u.Object, []string{routes.CallsExpression(rule.CEL())}, "spec", "traffic", "authorization", "policy", "matchExpressions"),
				p.c.Update(ctx, u)); err != nil {
				p.t.Fatal(err)
			}
		}
		p.gw.sync(ctx, p.c, roleOf(c))
		if rule, open, problem, err := p.w.inForce(ctx, path); err != nil || problem != "" || !open || rule.Digest == proven.RuleDigest {
			p.t.Fatalf("open %t, digest %s, %q, %v", open, rule.Digest, problem, err)
		}
		if p.w.opened(ctx, path, proven.RuleDigest, 0) {
			p.t.Error("the route is taken as open on the proof of the rule it had")
		}
	}},
	{"let through by a review that fails", func(p *proofStage) {
		p.start()
		p.admits(string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteProven, true)
		p.gw.set(func(g *gateway) { g.rule, g.stuck = nil, true })
		p.engine.set("")
		p.clock.by.Add(int64(time.Second))
		p.review("r2", p.name, nil)
		p.following("r2")
		p.clock.by.Add(int64(defaultTimeout))
		// What its canaries met outlives its facts: the older proof does not
		// count again.
		rv := p.phase("r2", v1alpha1.RunFailed, failNotFinished)
		if m := rv.Status.MetricsRoute; m == nil || m.Verdict != v1alpha1.MetricsRouteLetThrough {
			p.t.Errorf("proof %+v", m)
		}
		p.open(false)
	}},
	{"an entry that is no namespace's name", func(p *proofStage) {
		p.start()
		p.scope(shop, billing)
		p.admits(string(billing), string(shop))
		p.found(p.reviewed("r"), v1alpha1.MetricsRouteProven, true)
		p.scope(shop)
		p.admits(string(shop), string(billing))
		p.halt()
		u, err := p.get(routes.PolicyGVK, ns, routes.CallsPolicyName(roleOf(p.getCoach(p.t, p.name)), connProm))
		if err != nil {
			p.t.Fatal(err)
		}
		u.SetAnnotations(map[string]string{routes.CallNamespacesAnnotation: string(shop) + ",Not_A_Name," + string(billing)})
		if err := p.c.Update(context.Background(), u); err != nil {
			p.t.Fatal(err)
		}
		// The names that are ones are still tried, and the route opens. Until
		// the tool list is closed on the new scope, it is open on the proof
		// of the old one, and the canaries would be let through.
		p.start()
		p.open(false)
		p.found(p.reviewed("r2"), v1alpha1.MetricsRouteProven, true)
		if gone, _ := p.gw.seen(); !slices.Equal(gone[1], []string{string(billing)}) {
			p.t.Errorf("canaries on %v", gone[1])
		}
		p.open(true)
	}},
	{"the nodes, once proven", nodesOnceProven},
	{"a route that does not open in time", func(p *proofStage) {
		p.start()
		p.admits(string(shop))
		// Proven, but the gateway never says it enforces the open tool list.
		p.gw.set(func(g *gateway) {
			g.during = func(context.Context) {
				p.gw.set(func(g *gateway) { g.mute = []string{routes.MCPPolicyName(roleOf(p.getCoach(p.t, p.name)), connProm)} })
			}
		})
		p.review("r", p.name, nil)
		eventually(p.t, "the proof", func() (bool, string) {
			rv := p.phase("r", v1alpha1.RunRunning, "")
			return rv.Status.MetricsRoute != nil, ""
		})
		p.open(true)
		if rv := p.phase("r", v1alpha1.RunRunning, ""); collected(&rv.Status) {
			p.t.Error("collected before the route opened")
		}
		p.clock.by.Add(int64(maxProofWait))
		p.found(p.phase("r", v1alpha1.RunCompleted, ""), v1alpha1.MetricsRouteProven, false)
	}},
}

// A metrics connector that is not Ready is asked nothing, and named as
// such: its route is not what is missing.
func TestAMetricsConnectorNotReady(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.connector(t, connProm, v1alpha1.ConnectorMetrics, tools([]string{collect.QueryTool}), false)
	gw := &gateway{next: s.ground}
	s.ready("a", nil)
	s.play(func(w *Runner) { w.Canary, w.Bib = gw, testBib() })
	s.review("r", "a", nil)
	rv := s.phase("r", v1alpha1.RunCompleted, "")
	why := map[v1alpha1.PeakBlindSpotReason]bool{}
	for _, b := range rv.Status.BlindSpots {
		if b.Ref == connProm {
			why[b.Reason] = true
		}
	}
	if gone, _ := gw.seen(); !why[v1alpha1.PeakBlindConnectorNotReady] || why[v1alpha1.PeakBlindMetricsRouteUnproven] || len(gone) != 0 || rv.Status.MetricsRoute != nil {
		t.Errorf("blind spots %v, %d canary runs, proof %+v", why, len(gone), rv.Status.MetricsRoute)
	}
}

func TestMetricsProof(t *testing.T) {
	t.Parallel()
	admin, operator, live := realServer(t)
	first := newStage(t, admin, operator, live)
	first.build()
	first.connector(t, connProm, v1alpha1.ConnectorMetrics, tools([]string{collect.QueryTool}), true)
	for i, tc := range slices.Concat(proofs, pastPeakPlays) {
		t.Run(tc.name, func(t *testing.T) {
			s := newStage(t, admin, operator, live)
			p := &proofStage{stage: s, gw: &gateway{next: s.ground}, rec: kevents.NewFakeRecorder(100), name: fmt.Sprintf("c%d", i)}
			p.r = &Reconciler{Client: operator, Reader: live, Recorder: p.rec, OperatorNamespace: ns, EngineNamespace: engineNS,
				Engine: &kagent0103.Agents{Client: operator}, Bib: testBib()}
			defer func() {
				if p.halt != nil {
					p.halt()
				}
				for _, o := range []client.Object{&v1alpha1.TakeCarePeakReview{}, &v1alpha1.TakeCareCoach{}} {
					if err := admin.DeleteAllOf(context.Background(), o, client.InNamespace(ns)); err != nil {
						t.Error(err)
					}
				}
			}()
			p.ready(p.name, nil)
			tc.run(p)
		})
	}
}
