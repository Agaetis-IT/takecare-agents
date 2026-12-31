// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/cluster"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/reportslack"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	// hReq is the finding of the collector on the stage's ground.
	hReq = "H-REQ/winter/shop/Deployment/checkout-api"
	// firstTask is the engine's first, secondTask the one after.
	firstTask, secondTask = "t-1", "t-2"
	// secondUID is another review's of the same name, nextReview the name of
	// the one after.
	secondUID, nextReview = "uid-second", "next"
	// goodAnswer explains it, and names a finding nobody computed.
	goodText   = "Gives first."
	goodAnswer = "```json\n" + `{"findings": [{"id": "` + hReq + `", "text": "` + goodText + `"},{"id": "made-up", "text": "x"}],
 "changes": [], "summaries": [{"peak": "winter", "summary": "Not ready."}]}` + "\n```"
)

// agentRuns is the engine: every run does what mode says. mode "" is a run
// that works on.
type agentRuns struct {
	mu     sync.Mutex
	mode   engine.Outcome
	reason string
	text   string
	// tasks are those the sends opened, by context; lose is how many
	// sends, first, open theirs and answer an error.
	tasks map[string]string
	lose  int
	// refuse is what every send and lookup answers, when set.
	refuse   error
	sent     []engine.Run
	canceled []string
}

func (r *agentRuns) Start(_ context.Context, run engine.Run) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, run)
	if r.refuse != nil {
		return "", r.refuse
	}
	id := fmt.Sprintf("t-%d", len(r.sent))
	r.tasks[run.ContextID] = id
	if r.lose > 0 {
		r.lose--
		return "", context.DeadlineExceeded
	}
	return id, nil
}

func (r *agentRuns) FindTask(_ context.Context, run engine.Run) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tasks[run.ContextID], r.refuse
}

func (r *agentRuns) Poll(context.Context, engine.Run, string) (engine.Result, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return engine.Result{Outcome: r.mode, Text: r.text, Reason: r.reason}, r.mode != "", nil
}

func (r *agentRuns) Cancel(_ context.Context, _ engine.Run, task string) (engine.CancelResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.canceled = append(r.canceled, task)
	return engine.CancelUnsupported, nil
}

func (r *agentRuns) set(mode engine.Outcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mode = mode
}

func (r *agentRuns) seen() (sent []engine.Run, canceled []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.sent), slices.Clone(r.canceled)
}

// ground answers the collector from recorded objects, once it is open.
type ground struct {
	replay *collecttest.Replay
	mu     sync.Mutex
	shut   chan struct{}
	eps    []mcp.Endpoint
}

func (g *ground) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	g.mu.Lock()
	if args["kind"] == "Deployment" && args["name"] == nil {
		g.eps = append(g.eps, ep)
	}
	shut := g.shut
	g.mu.Unlock()
	if shut != nil {
		select {
		case <-ctx.Done():
			return mcp.Result{}, ctx.Err()
		case <-shut:
		}
	}
	ep.URL = collecttest.Endpoint(path.Base(ep.URL), nil).URL
	return g.replay.Call(ctx, ep, tool, args)
}

// close holds every call until the returned function opens it.
func (g *ground) close() (open func()) {
	shut := make(chan struct{})
	g.mu.Lock()
	defer g.mu.Unlock()
	g.shut = shut
	return sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.shut = nil
		close(shut)
	})
}

// collections are the endpoints of the namespaces read, one per
// collection and namespace.
func (g *ground) collections() []mcp.Endpoint {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.eps)
}

// stage runs the runner and the queuer over an API server, a fake one or a
// real one under the operator's Roles, with a clock the test moves ahead.
type stage struct {
	*fixture
	t      *testing.T
	op     client.Client
	live   client.Reader
	w      *Runner
	q      *ReviewQueuer
	engine *agentRuns
	ground *ground
	clock  *shifted
	logged sync.Mutex
	logs   []string
	// halt stops the runner and the queuer, as an operator that stops.
	halt func()
}

// shifted is the real clock, ahead by what the test added.
type shifted struct{ by atomic.Int64 }

func (c *shifted) Now() time.Time { return time.Now().Add(time.Duration(c.by.Load())) }

func (*shifted) After(d time.Duration) <-chan time.Time { return time.After(d) }

func fakeServer(t *testing.T) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(
		&v1alpha1.TakeCareCoach{}, &v1alpha1.TakeCarePeakReview{}, &v1alpha1.TakeCareConnector{}, &v1alpha1.TakeCarePlatform{},
		&v1alpha1.TakeCareInvestigation{}, &v1alpha1.TakeCareReview{}, &v1alpha1.TakeCareMaintenance{}).Build()
}

// realServer is an API server, and the operator's own connection to it:
// its cache, scoped as the manager's, and its live reader.
func realServer(t *testing.T) (admin, operator client.Client, live client.Reader) {
	t.Helper()
	env := testenv.StartOperator(t)
	scheme := runtime.NewScheme()
	if err := errors.Join(clientgoscheme.AddToScheme(scheme), v1alpha1.AddToScheme(scheme)); err != nil {
		t.Fatal(err)
	}
	admin, err := client.New(env.Admin, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	cl, err := cluster.New(env.Operator, func(o *cluster.Options) {
		o.Scheme, o.Cache, o.Client = scheme, cachescope.Options(ns, engineNS, platform.OperatorNamespaceKinds()), cachescope.ClientOptions()
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { _ = cl.Start(ctx) })
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	return admin, cl.GetClient(), cl.GetAPIReader()
}

// newStage prepares a stage; play starts it. ground writes the platform
// and the connectors, once per API server.
func newStage(t *testing.T, admin, operator client.Client, live client.Reader) *stage {
	t.Helper()
	raw, err := os.ReadFile("../../coach/collect/collecttest/testdata/cases/hpa-missing-cpu-request/objects.yaml")
	if err != nil {
		t.Fatal(err)
	}
	objects, err := collecttest.Objects(raw)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := collecttest.NewReplay(objects, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &stage{
		fixture: &fixture{c: admin}, t: t, op: operator, live: live, clock: &shifted{}, ground: &ground{replay: replay},
		engine: &agentRuns{mode: engine.OutcomeCompleted, text: goodAnswer, tasks: map[string]string{}},
	}
}

// fakeStage is a stage on a fake API server, with its ground.
func fakeStage(t *testing.T) *stage {
	t.Helper()
	c := fakeServer(t)
	s := newStage(t, c, c, c)
	s.build()
	return s
}

func (s *stage) build() {
	s.t.Helper()
	s.platform(s.t)
	s.connector(s.t, connK8s, v1alpha1.ConnectorCluster, tools([]string{"resources_get", listAny, podsLog}, podsLog), true)
	s.connector(s.t, connRep, v1alpha1.ConnectorReport, tools([]string{reportslack.ToolName}), true)
}

// play starts an operator's runner and queuer.
func (s *stage) play(changes ...func(*Runner)) {
	s.t.Helper()
	queue := runs.NewQueue(8)
	s.w = &Runner{
		Client: s.op, Reader: s.live, Namespace: ns, Queue: queue, Caller: s.ground, Runs: s.engine, EngineKind: "kagent", EngineNamespace: engineNS,
		Interval: 10 * time.Millisecond, GateRetry: 20 * time.Millisecond, SendRetryWait: 10 * time.Millisecond, Clock: s.clock, Now: s.clock.Now,
	}
	for _, change := range changes {
		change(s.w)
	}
	s.q = &ReviewQueuer{Client: s.op, Reader: s.live, Queue: s.w.Queue, Runs: s.w, Now: s.clock.Now}
	ctx, cancel := context.WithCancel(log.IntoContext(context.Background(), funcr.New(func(prefix, args string) {
		s.logged.Lock()
		defer s.logged.Unlock()
		s.logs = append(s.logs, prefix+args)
	}, funcr.Options{})))
	var wg sync.WaitGroup
	wg.Go(func() { _ = s.w.Start(ctx) })
	wg.Go(func() { s.pump(ctx) })
	s.halt = sync.OnceFunc(func() {
		cancel()
		wg.Wait()
	})
	s.t.Cleanup(s.halt)
}

// pump reconciles every review there is, or was, as the manager's watch
// would.
func (s *stage) pump(ctx context.Context) {
	known := map[types.NamespacedName]bool{}
	for ctx.Err() == nil {
		var list v1alpha1.TakeCarePeakReviewList
		if err := s.op.List(ctx, &list, client.InNamespace(ns)); err != nil {
			continue
		}
		for i := range list.Items {
			if !ended(list.Items[i].Status.Phase) {
				known[client.ObjectKeyFromObject(&list.Items[i])] = true
			}
		}
		for key := range known {
			_, _ = s.q.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ready creates a Ready Coach with the winter peak ahead.
func (s *stage) ready(name string, mutate func(*v1alpha1.TakeCareCoach)) *v1alpha1.TakeCareCoach {
	s.t.Helper()
	begin := s.clock.Now().UTC().Truncate(time.Second).Add(12 * day)
	s.coach(s.t, name, func(c *v1alpha1.TakeCareCoach) {
		c.UID = types.UID("uid-" + name)
		c.Spec.Peaks = []v1alpha1.Peak{peakAt(winter, begin, begin.Add(8*time.Hour))}
		if mutate != nil {
			mutate(c)
		}
	})
	s.setCondition(name, v1alpha1.ConditionReady, true, ReasonReady)
	return s.getCoach(s.t, name)
}

func (s *stage) setCondition(coach, condType string, ok bool, reason string) {
	s.t.Helper()
	c := s.getCoach(s.t, coach)
	cond := metav1.Condition{Type: condType, Status: metav1.ConditionFalse, Reason: reason, Message: "said by the test"}
	if ok {
		cond.Status = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&c.Status.Conditions, cond)
	if err := s.c.Status().Update(context.Background(), c); err != nil {
		s.t.Fatal(err)
	}
}

// review creates an on-demand review of a Coach, as a person does.
func (s *stage) review(name, coach string, mutate func(*v1alpha1.TakeCarePeakReview)) {
	s.t.Helper()
	rv := &v1alpha1.TakeCarePeakReview{Name: name, Namespace: ns, UID: types.UID("uid-" + name), CreationTimestamp: metav1.NewTime(time.Now().Truncate(time.Second))}
	rv.Spec = v1alpha1.TakeCarePeakReviewSpec{CoachRef: v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: coach}, Trigger: demandBy}
	if mutate != nil {
		mutate(rv)
	}
	if err := s.c.Create(context.Background(), rv); err != nil {
		s.t.Fatal(err)
	}
}

// status rewrites a review's status, as an earlier operator left it, and
// waits for the operator's cache to hold it: an operator that starts reads
// a cache just filled, where the stage keeps one through its restarts.
func (s *stage) status(name string, change func(*v1alpha1.TakeCarePeakReviewStatus)) {
	s.t.Helper()
	var rv v1alpha1.TakeCarePeakReview
	eventually(s.t, "write the status of "+name, func() (bool, string) {
		if err := s.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &rv); err != nil {
			return false, err.Error()
		}
		change(&rv.Status)
		err := s.c.Status().Update(context.Background(), &rv)
		return err == nil, fmt.Sprint(err)
	})
	eventually(s.t, "the operator's cache holds "+name, func() (bool, string) {
		var seen v1alpha1.TakeCarePeakReview
		err := s.op.Get(context.Background(), client.ObjectKeyFromObject(&rv), &seen)
		return err == nil && seen.ResourceVersion == rv.ResourceVersion, fmt.Sprint(err, " at ", seen.ResourceVersion)
	})
}

// phase waits for a review's phase and a part of its reason.
func (s *stage) phase(name string, phase v1alpha1.RunPhase, reason string) *v1alpha1.TakeCarePeakReview {
	s.t.Helper()
	var rv v1alpha1.TakeCarePeakReview
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if err := s.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &rv); err == nil &&
			rv.Status.Phase == phase && strings.Contains(rv.Status.Reason, reason) {
			return &rv
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.t.Fatalf("%s is %s %q, want %s %q", name, rv.Status.Phase, rv.Status.Reason, phase, reason)
	return nil
}

// following waits until the engine follows a review's task.
func (s *stage) following(name string) *v1alpha1.TakeCarePeakReview {
	s.t.Helper()
	var rv *v1alpha1.TakeCarePeakReview
	eventually(s.t, name+" followed", func() (bool, string) {
		rv = s.phase(name, v1alpha1.RunRunning, "")
		return rv.Status.Engine != nil, fmt.Sprintf("%+v", rv.Status.RunStatus)
	})
	return rv
}

// factsAlone checks that a completed review holds the collector's facts,
// none of the agent's texts, and that nothing published it.
func (s *stage) factsAlone(rv *v1alpha1.TakeCarePeakReview) {
	s.t.Helper()
	st := rv.Status
	if len(st.Findings) != 1 || st.Findings[0].ID != hReq || st.Findings[0].Text != "" || st.Plan == nil || len(st.Plan.FloorIncomplete) != 1 ||
		len(st.Verdicts) != 1 || st.Verdicts[0].Summary != "" || st.Counts == nil || st.Counts.Gives != 1 {
		s.t.Errorf("not the facts alone: %+v", st)
	}
	s.unpublished(rv)
}

func (s *stage) unpublished(rv *v1alpha1.TakeCarePeakReview) {
	s.t.Helper()
	if p := rv.Status.Published; p != nil {
		s.t.Errorf("published = %+v with nothing to post through", p)
	}
}

// nothing checks that a failed review holds no fact.
func (s *stage) nothing(rv *v1alpha1.TakeCarePeakReview) {
	s.t.Helper()
	if st := rv.Status; st.Plan != nil || st.Counts != nil || len(st.Peaks)+len(st.Findings)+len(st.Verdicts)+len(st.BlindSpots) > 0 || st.Published != nil || st.CompletedAt == nil {
		s.t.Errorf("a failed review holds %+v", st)
	}
}
