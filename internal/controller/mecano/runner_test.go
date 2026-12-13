// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/codeserver"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	mecanoagent "github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

const (
	appImage   = "ghcr.io/example/app"
	mtName     = "maintenance-0a1b2c3d4e"
	firstTask  = "t-1"
	engineKind = "kagent"
	modeDone   = "complete"
	modeWork   = "working"
	kDeploy    = "Deployment"
	suspended  = "suspended"
)

var unitStart = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

func fakeAPI(t *testing.T, objs ...client.Object) client.WithWatch {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithStatusSubresource(objs...).Build()
}

// unitMecano is a Ready Mécano on shop, bound to the cluster and code
// connectors, at level.
func unitMecano(level v1alpha1.Level, mutate func(*v1alpha1.TakeCareMecano)) *v1alpha1.TakeCareMecano {
	m := &v1alpha1.TakeCareMecano{Name: mecanoName, Namespace: ns, UID: types.UID("uid-" + mecanoName)}
	m.Spec.Level = level
	m.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{shop}}
	m.Spec.Connectors.Cluster = []string{connCluster}
	m.Spec.Connectors.Code = []string{connCode}
	m.Status.Level = level
	meta.SetStatusCondition(&m.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: ReasonReady})
	if mutate != nil {
		mutate(m)
	}
	return m
}

// unitConnector is a Ready connector with its tools classed.
func unitConnector(name string, kinds []v1alpha1.ConnectorType, discovered []v1alpha1.ToolStatus, mutate func(*v1alpha1.TakeCareConnector)) *v1alpha1.TakeCareConnector {
	c := &v1alpha1.TakeCareConnector{Name: name, Namespace: ns}
	c.Spec.Types = kinds
	if slices.Contains(kinds, v1alpha1.ConnectorCluster) {
		c.Spec.Kubernetes = &v1alpha1.KubernetesSpec{Namespaces: []v1alpha1.Namespace{shop, "elsewhere"}}
	}
	c.Status.Tools = discovered
	meta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: reasonTest})
	if mutate != nil {
		mutate(c)
	}
	return c
}

func unitMaintenance(name string, phase v1alpha1.RunPhase, mutate func(*v1alpha1.TakeCareMaintenance)) *v1alpha1.TakeCareMaintenance {
	mt := &v1alpha1.TakeCareMaintenance{Name: name, Namespace: ns, CreationTimestamp: metav1.NewTime(unitStart)}
	mt.Spec.MecanoRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareMecano, Name: mecanoName}
	mt.Spec.Trigger = v1alpha1.MaintenanceTriggerOnDemand
	mt.Status.Phase = phase
	if mutate != nil {
		mutate(mt)
	}
	return mt
}

func gatewayPlatform() *v1alpha1.TakeCarePlatform {
	p := &v1alpha1.TakeCarePlatform{Name: platformName}
	p.Status.GatewayURL = gwURL
	return p
}

// fakeCaller answers the collector as the kubernetes add-on and the code
// server would: one Deployment of shop running app 1.0.0, Git declaring
// 1.1.0. It refuses, as the operator's client does, any call Allowed
// refuses, and records every call.
type fakeCaller struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeCaller) Call(_ context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf("%s %s %v", ep.URL, tool, args))
	f.mu.Unlock()
	if !ep.Allowed(tool, args) {
		return mcp.Result{}, mcp.ErrCallForbidden
	}
	structured := func(v any) mcp.Result {
		raw, _ := json.Marshal(v)
		return mcp.Result{Structured: raw}
	}
	text := func(v any) mcp.Result {
		raw, _ := json.Marshal(v)
		return mcp.Result{Text: string(raw)}
	}
	switch {
	case tool == "resources_list" && args["kind"] == kDeploy:
		return structured(map[string]any{"items": []any{map[string]any{
			"apiVersion": "apps/v1", "kind": kDeploy, "Namespace": string(shop), "Name": "app",
			"Images": appImage + ":1.0.0", "Labels": "", "Ready": "1/1",
		}}}), nil
	case tool == "resources_list":
		return structured(map[string]any{"items": []any{}}), nil
	case tool == "repositories_list":
		return text([]map[string]string{{"name": "deploy", "revision": "abc"}}), nil
	case tool == "manifests_index":
		return text(codeserver.Index{Repository: "deploy", Revision: "abc", Documents: []codeserver.Document{
			{Path: "app.yaml", APIVersion: "apps/v1", Kind: kDeploy, Namespace: string(shop), Name: "app", Images: []string{appImage + ":1.1.0"}},
		}}), nil
	}
	return mcp.Result{IsError: true, Text: "unexpected"}, nil
}

func (f *fakeCaller) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// fakeCanary answers the propose canary with a fixed verdict and counts
// the calls.
type fakeCanary struct {
	verdict mcp.CanaryVerdict
	mu      sync.Mutex
	urls    []string
}

func (f *fakeCanary) ProposeCanary(_ context.Context, ep mcp.Endpoint) (mcp.CanaryVerdict, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urls = append(f.urls, ep.URL)
	return f.verdict, 0
}

type fakeRuns struct {
	mu       sync.Mutex
	mode     string
	answer   string
	starts   int
	polled   []string
	messages []string
	// calls and unread are the completed run's; asked are the tools each
	// run asked the calls of.
	calls  []engine.ToolCall
	unread string
	asked  [][]string
	// noTask is how many sends, first, get no task; lostAnswer how many,
	// next, open their task but answer an error, as a send that timed out
	// after kagent took it. tasks are the tasks the sends opened, by
	// context; findErr fails every lookup, finds counts them. notSent is
	// how many sends, first, are refused at connect (engine.ErrNotSent).
	notSent    int
	noTask     int
	lostAnswer int
	tasks      map[string]string
	contexts   []string
	findErr    error
	finds      int
	// onStart, when set, sees each send as the engine gets it.
	onStart func(engine.Run)
}

func (r *fakeRuns) Start(_ context.Context, run engine.Run) (string, error) {
	if r.onStart != nil {
		r.onStart(run)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts++
	r.contexts = append(r.contexts, run.ContextID)
	if r.notSent > 0 {
		r.notSent--
		return "", fmt.Errorf("send the run: %w: dial tcp 10.43.0.1:8080: connect: connection refused", engine.ErrNotSent)
	}
	if r.noTask > 0 {
		r.noTask--
		return "", errors.New("send the run: connection refused")
	}
	r.messages = append(r.messages, run.Message)
	r.asked = append(r.asked, run.ToolResults)
	id := fmt.Sprintf("t-%d", r.starts)
	if r.tasks == nil {
		r.tasks = map[string]string{}
	}
	if run.ContextID != "" {
		r.tasks[run.ContextID] = id
	}
	if r.lostAnswer > 0 {
		r.lostAnswer--
		return "", errors.New("send the run: context deadline exceeded")
	}
	return id, nil
}

// FindTask implements TaskFinder: the task the send's context opened.
func (r *fakeRuns) FindTask(_ context.Context, run engine.Run) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finds++
	if r.findErr != nil {
		return "", r.findErr
	}
	return r.tasks[run.ContextID], nil
}

func (r *fakeRuns) Poll(_ context.Context, _ engine.Run, taskID string) (engine.Result, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.polled = append(r.polled, taskID)
	if r.mode == modeDone {
		return engine.Result{Outcome: engine.OutcomeCompleted, Text: r.answer, Calls: r.calls, CallsUnread: r.unread}, true, nil
	}
	return engine.Result{}, false, nil
}

func (r *fakeRuns) Cancel(context.Context, engine.Run, string) (engine.CancelResult, error) {
	return engine.CancelUnsupported, nil
}

func (r *fakeRuns) set(mode string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mode = mode
}

func (r *fakeRuns) seen() (int, []string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starts, slices.Clone(r.polled), slices.Clone(r.messages)
}

// answer is the agent's answer: the drift, one step, and a pull request
// on repoDeploy and the maintenance's branch.
func answer(maintenance string) string {
	return "```json\n" + `{"findings": [{"kind": "Drift", "component": "` + appImage + `", "text": "Git declares 1.1.0, 1.0.0 runs.", "severity": "Now"}],
 "plan": {"steps": [{"id": "1", "text": "Roll out 1.1.0.", "findings": ["Drift/` + appImage + `"], "class": "reversible"}]},
 "pullRequests": [{"repository": "` + repoDeploy + `", "url": "https://github.com/team/deploy/pull/7", "branch": "` + mecanoagent.Branch(maintenance) + `"}]}` + "\n```"
}

type runnerFixture struct {
	c      client.WithWatch
	w      *Runner
	runs   *fakeRuns
	caller *fakeCaller
	canary *fakeCanary
	rec    *kevents.FakeRecorder
}

// newRunnerFixture runs the runner over objs, with the cluster and code
// connectors, until the test ends.
func newRunnerFixture(t *testing.T, mode string, verdict mcp.CanaryVerdict, objs ...client.Object) *runnerFixture {
	t.Helper()
	objs = append(objs, gatewayPlatform(),
		unitConnector(connCluster, []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, tools(v1alpha1.ToolRead, "resources_get", "resources_list"), nil),
		unitConnector(connCode, []v1alpha1.ConnectorType{v1alpha1.ConnectorCode}, codeTools, nil))
	f := &runnerFixture{c: fakeAPI(t, objs...), runs: &fakeRuns{mode: mode, answer: answer(mtName)}, caller: &fakeCaller{},
		canary: &fakeCanary{verdict: verdict}, rec: kevents.NewFakeRecorder(20)}
	f.w = &Runner{
		Client: f.c, Reader: f.c, Queue: runs.NewQueue(8), Runs: f.runs, EngineKind: engineKind, EngineNamespace: engineNS,
		Interval: 20 * time.Millisecond, GateRetry: 50 * time.Millisecond,
		Caller: f.caller, Canary: f.canary, Recorder: f.rec,
	}
	return f
}

func (f *runnerFixture) start(t *testing.T, queued ...*v1alpha1.TakeCareMaintenance) {
	t.Helper()
	for _, mt := range queued {
		f.w.Queue.Add(client.ObjectKeyFromObject(mt), mt.CreationTimestamp.Time)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = f.w.Start(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

func (f *runnerFixture) wait(t *testing.T, name, what string, cond func(*v1alpha1.TakeCareMaintenance) bool) *v1alpha1.TakeCareMaintenance {
	t.Helper()
	var mt *v1alpha1.TakeCareMaintenance
	eventually(t, name+" "+what, func() (bool, string) {
		var got v1alpha1.TakeCareMaintenance
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &got); err != nil {
			return false, err.Error()
		}
		mt = &got
		return cond(mt), fmt.Sprintf("%+v", got.Status.RunStatus)
	})
	return mt
}

func isEnded(mt *v1alpha1.TakeCareMaintenance) bool { return ended(mt.Status.Phase) }

// An Apprentice's maintenance runs on the collector's facts and records
// the findings (spec 12 §2, §9): the collector's calls pass Allowed, the
// inventory holds the drift, the message names no repository, and the
// maintenance made by hand gets its Mécano as controller.
func TestRunnerApprentice(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
	f.start(t, mt)
	got := f.wait(t, mtName, "ended", isEnded)
	st := got.Status
	if st.Phase != v1alpha1.RunCompleted || st.Reason != "" || st.Engine == nil || st.Engine.TaskID != firstTask {
		t.Fatalf("status %+v", st.RunStatus)
	}
	if st.Inventory == nil || !slices.ContainsFunc(st.Inventory.Components, func(c v1alpha1.InventoryComponent) bool {
		return c.Key == appImage && c.Live == "1.0.0" && c.Declared == "1.1.0" && c.Drift == v1alpha1.DriftVersion
	}) {
		t.Errorf("inventory %+v", st.Inventory)
	}
	if !slices.Equal(mecanoagent.FindingIDs(st.Findings), []string{"Drift/" + appImage}) || st.Plan != nil ||
		st.Counts == nil || *st.Counts != (v1alpha1.MaintenanceCounts{Findings: 1, Now: 1}) {
		t.Errorf("findings %+v plan %+v counts %+v", st.Findings, st.Plan, st.Counts)
	}
	if ctrlRef := metav1.GetControllerOf(got); ctrlRef == nil || ctrlRef.Name != mecanoName {
		t.Errorf("controller %+v", ctrlRef)
	}
	for _, call := range f.caller.seen() {
		if strings.Contains(call, "elsewhere") {
			t.Errorf("a namespace out of scope was read: %s", call)
		}
	}
	_, _, msgs := f.runs.seen()
	if len(msgs) != 1 || !strings.Contains(msgs[0], appImage) || strings.Contains(msgs[0], repoDeploy) {
		t.Errorf("message %q", msgs)
	}
	if len(f.canary.urls) != 0 {
		t.Error("an Apprentice's maintenance sent the propose canary")
	}
	var m v1alpha1.TakeCareMecano
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: mecanoName}, &m); err != nil || m.Status.LastMaintenance != mtName {
		t.Errorf("the Mécano's last maintenance: %q (%v)", m.Status.LastMaintenance, err)
	}
}

// The propose route at a Practitioner's maintenance (spec 12 §6.4): the
// message names the repository only when the gateway enforces the rule
// rendered now and refuses the canary; otherwise no repository, a blind
// spot and a warning event. A pull request in the answer stays only on a
// valid repository and branch, never in a silent maintenance.
func TestRunnerPropose(t *testing.T) {
	m := unitMecano(v1alpha1.LevelPractitioner, practitionerSlots)
	role := RoleOf(m)
	notReady := func(c *v1alpha1.TakeCareConnector) {
		meta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: reasonTest})
	}
	for _, tc := range []struct {
		name    string
		policy  client.Object
		verdict mcp.CanaryVerdict
		silent  bool
		// connector changes the propose connector; none leaves it out.
		connector func(*v1alpha1.TakeCareConnector)
		none      bool
		// mecano changes the Mécano.
		mecano func(*v1alpha1.TakeCareMecano)
		// offered: the message names the repository; kept: the pull
		// request stays; spot: the blind spot on the propose connector;
		// event: the Mécano gets ProposeRuleUnproven.
		offered, kept, event bool
		spot                 string
	}{
		{name: "proven", policy: enforcedPolicy(role, repoDeploy), verdict: mcp.CanaryRefused, offered: true, kept: true},
		{name: "canary let through", policy: enforcedPolicy(role, repoDeploy), verdict: mcp.CanaryLetThrough, kept: true, event: true, spot: "did not refuse the propose route's canary (let-through)"},
		{name: "canary pending", policy: enforcedPolicy(role, repoDeploy), verdict: mcp.CanaryPending, kept: true, event: true, spot: "(pending)"},
		{name: "the rule of other repositories", policy: enforcedPolicy(role, repoDeploy, repoOther), verdict: mcp.CanaryRefused, kept: true, event: true, spot: "does not enforce the rule"},
		{name: "no verdict", verdict: mcp.CanaryRefused, kept: true, event: true, spot: "does not enforce the rule"},
		{name: "silent", policy: enforcedPolicy(role, repoDeploy), verdict: mcp.CanaryRefused, silent: true},
		// A propose connector that cannot be used is said before the rule
		// is read, with no event: the gateway is not in question (spec 12
		// §2).
		{name: "no propose connector", policy: enforcedPolicy(role, repoDeploy), verdict: mcp.CanaryRefused, none: true, spot: proposeMissing},
		{name: "not a propose add-on", policy: enforcedPolicy(role, repoDeploy), verdict: mcp.CanaryRefused,
			connector: func(c *v1alpha1.TakeCareConnector) { c.Spec.Propose = nil }, spot: proposeNotAddon},
		{name: "propose connector not Ready", policy: enforcedPolicy(role, repoDeploy), verdict: mcp.CanaryRefused, connector: notReady, spot: proposeNotReady},
		// A repository without paths is never offered (the Mécano's status
		// names it): the route's rule leaves it out.
		{name: "a repository without paths", policy: enforcedPolicy(role, repoDeploy), verdict: mcp.CanaryRefused,
			connector: func(c *v1alpha1.TakeCareConnector) { c.Spec.Propose.Repositories[0].Paths = nil }},
		// A rule past the gateway's cap has no route (the Mécano's status
		// names it): never offered, no canary, no event.
		{name: "a rule past the gateway's cap", policy: enforcedPolicy(role, repoDeploy), verdict: mcp.CanaryRefused,
			connector: func(c *v1alpha1.TakeCareConnector) {
				c.Spec.Propose.Repositories = append(proposeRepos(repoDeploy), widestRepos(4)...)
			},
			mecano: func(m *v1alpha1.TakeCareMecano) {
				for _, r := range widestRepos(4) {
					m.Spec.Maintenance.Repositories = append(m.Spec.Maintenance.Repositories, v1alpha1.MaintenanceRepository{Connector: connPropose, Repository: r.Repository})
				}
			},
			spot: "more than the gateway's 16384"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, func(mt *v1alpha1.TakeCareMaintenance) { mt.Spec.Silent = tc.silent })
			mm := m.DeepCopy()
			if tc.mecano != nil {
				tc.mecano(mm)
			}
			objs := []client.Object{mm, mt}
			if !tc.none {
				objs = append(objs, readyProposeConnector(tc.connector))
			}
			if tc.policy != nil {
				objs = append(objs, tc.policy.DeepCopyObject().(client.Object))
			}
			f := newRunnerFixture(t, modeDone, tc.verdict, objs...)
			f.runs.calls = []engine.ToolCall{{Name: mecanoagent.ProposeTool,
				Text: `{"repository":"` + repoDeploy + `","url":"https://github.com/team/deploy/pull/7","branch":"takecare/mecano/x"}`}}
			metrics, err := NewMaintenanceMetrics(prometheus.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			f.w.Metrics = metrics
			f.start(t, mt)
			st := f.wait(t, mtName, "ended", isEnded).Status
			if st.Phase != v1alpha1.RunCompleted || st.Plan == nil {
				t.Fatalf("status %+v plan %+v", st.RunStatus, st.Plan)
			}
			// The run's one propose_change call is counted once, from the
			// run's calls (spec 12 §15): read whenever the propose route is
			// open to the agent, offered or not, never from the answer.
			want := 0.0
			if tc.kept {
				want = 1
			}
			eventually(t, "the proposals counted", func() (bool, string) {
				// Counted first: WithLabelValues makes the series it reads.
				ended, n := testutil.CollectAndCount(metrics.Ended), testutil.CollectAndCount(metrics.Proposals)
				if ended != 1 || n != int(want) {
					return false, fmt.Sprintf("ended %d, %d proposal series", ended, n)
				}
				opened := want
				if n > 0 {
					opened = testutil.ToFloat64(metrics.Proposals.WithLabelValues(mecanoName, proposalOpened))
				}
				return opened == want, fmt.Sprintf("opened %v", opened)
			})
			_, _, msgs := f.runs.seen()
			if offered := strings.Contains(msgs[0], "- "+repoDeploy); offered != tc.offered {
				t.Errorf("message names the repository: %v, want %v", offered, tc.offered)
			}
			if kept := len(st.Plan.PullRequests) == 1; kept != tc.kept {
				t.Errorf("pull request kept: %v, want %v (%+v)", kept, tc.kept, st.BlindSpots)
			}
			spot := slices.ContainsFunc(st.BlindSpots, func(n v1alpha1.NotSeen) bool { return n.Ref == connPropose && strings.Contains(n.Reason, tc.spot) })
			if tc.spot != "" && !spot {
				t.Errorf("no blind spot %q: %+v", tc.spot, st.BlindSpots)
			}
			if events := len(f.rec.Events); tc.event != (events > 0) {
				t.Errorf("%d warning events, want %v", events, tc.event)
			}
			if (tc.none || tc.connector != nil) && len(f.canary.urls) != 0 {
				t.Errorf("the canary was sent through an unusable propose connector: %v", f.canary.urls)
			}
			if tc.silent && (len(f.canary.urls) != 0 || !slices.ContainsFunc(st.BlindSpots, func(n v1alpha1.NotSeen) bool { return n.Reason == mecanoagent.SilentPR })) {
				t.Errorf("silent: canary %v, blind spots %+v", f.canary.urls, st.BlindSpots)
			}
		})
	}
}

// The propose server's refusals, read from the run's calls and never from
// the answer, are blind spots naming the repository (spec 12 §6.3.3) and
// are counted refused (spec 12 §15); an unread history is a blind spot
// too and counts nothing; an Apprentice's run reads no calls.
func TestRunnerProposeRefusals(t *testing.T) {
	m := unitMecano(v1alpha1.LevelPractitioner, practitionerSlots)
	for _, tc := range []struct {
		name    string
		calls   []engine.ToolCall
		unread  string
		want    v1alpha1.NotSeen
		refused float64
	}{
		{name: "unprotected", calls: []engine.ToolCall{{Name: mecanoagent.ProposeTool, Arguments: map[string]string{"repository": repoDeploy}, Text: "DefaultBranchUnprotected: main is not protected", IsError: true}},
			want: v1alpha1.NotSeen{Ref: repoDeploy, Reason: "DefaultBranchUnprotected: the default branch is not protected, so no pull request was opened"}, refused: 1},
		{name: "unread", calls: []engine.ToolCall{{Name: mecanoagent.ProposeTool, Text: "Refused", IsError: true}}, unread: "the history could not be read",
			want: v1alpha1.NotSeen{Ref: mecanoagent.ProposeTool, Reason: mecanoagent.CallsUnread}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, m.DeepCopy(), mt, readyProposeConnector(nil), enforcedPolicy(RoleOf(m), repoDeploy))
			f.runs.calls, f.runs.unread = tc.calls, tc.unread
			metrics, err := NewMaintenanceMetrics(prometheus.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			f.w.Metrics = metrics
			f.start(t, mt)
			st := f.wait(t, mtName, "ended", isEnded).Status
			if !slices.Contains(st.BlindSpots, tc.want) {
				t.Errorf("blind spots %+v, want %+v", st.BlindSpots, tc.want)
			}
			// Propose counts right after End, in the same goroutine.
			eventually(t, "the maintenance and its proposals counted", func() (bool, string) {
				// Counted first: WithLabelValues makes the series it reads.
				ended, n := testutil.CollectAndCount(metrics.Ended), testutil.CollectAndCount(metrics.Proposals)
				if ended != 1 || n != int(tc.refused) {
					return false, fmt.Sprintf("ended %d, %d proposal series", ended, n)
				}
				got := tc.refused
				if n > 0 {
					got = testutil.ToFloat64(metrics.Proposals.WithLabelValues(mecanoName, proposalRefused))
				}
				return got == tc.refused, fmt.Sprintf("refused %v", got)
			})
			if f.runs.asked[0] == nil || f.runs.asked[0][0] != mecanoagent.ProposeTool {
				t.Errorf("the run asked the calls of %v, want %s", f.runs.asked[0], mecanoagent.ProposeTool)
			}
		})
	}
	a := unitMecano(v1alpha1.LevelApprentice, nil)
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, a, mt)
	f.start(t, mt)
	f.wait(t, mtName, "ended", isEnded)
	if len(f.runs.asked[0]) != 0 {
		t.Errorf("an Apprentice's run asked the calls of %v", f.runs.asked[0])
	}
}

// A pull request is kept only when a successful propose_change result of
// the run carries its very URL (spec 12 §6.3.3, ADR 0008): the answer is
// the model's word. The server refused and the model claims a pull
// request all the same: nothing is recorded, counted or published, the
// maintenance being otherwise unchanged since the last one posted. With
// the run's results unread, the pull request is kept with a blind spot
// saying so.
func TestRunnerKeepsOnlyThePullRequestsTheServerReturned(t *testing.T) {
	const claimed = "https://github.com/team/deploy/pull/42"
	refused := engine.ToolCall{Name: mecanoagent.ProposeTool, Arguments: map[string]string{argRepository: repoDeploy}, Text: "DefaultBranchUnprotected: main is not protected", IsError: true}
	returned := func(url string) engine.ToolCall {
		return engine.ToolCall{Name: mecanoagent.ProposeTool, Text: `{"repository":"` + repoDeploy + `","url":"` + url + `","branch":"` + mecanoagent.Branch(mtName) + `"}`}
	}
	m := unitMecano(v1alpha1.LevelPractitioner, func(m *v1alpha1.TakeCareMecano) {
		practitionerSlots(m)
		reporting(m)
	})
	for _, tc := range []struct {
		name   string
		calls  []engine.ToolCall
		unread string
		kept   bool
		spot   string
	}{
		{name: "refused, claimed", calls: []engine.ToolCall{refused}, spot: mecanoagent.UnreturnedPR},
		{name: "another URL returned", calls: []engine.ToolCall{returned("https://github.com/team/deploy/pull/41")}, spot: mecanoagent.UnreturnedPR},
		{name: "returned", calls: []engine.ToolCall{refused, returned(claimed)}, kept: true},
		{name: "results unread", calls: []engine.ToolCall{refused}, unread: "the history could not be read", kept: true, spot: mecanoagent.UnconfirmedPR},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := wasPosted(endedMaintenance("week-1", 7, idDrift), platformOp)
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, func(mt *v1alpha1.TakeCareMaintenance) { mt.UID = "uid-" + mtName })
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, m.DeepCopy(), reportConnector(), prev, mt, readyProposeConnector(nil), enforcedPolicy(RoleOf(m), repoDeploy))
			f.runs.answer = strings.Replace(answer(mtName), "https://github.com/team/deploy/pull/7", claimed, 1)
			f.runs.calls, f.runs.unread = tc.calls, tc.unread
			p := &fakePoster{}
			f.w.Poster, f.w.Backoff, f.w.After = p, time.Millisecond, func(time.Duration) <-chan time.Time { return time.After(time.Millisecond) }
			f.start(t, mt)
			got := f.wait(t, mtName, "published", func(mt *v1alpha1.TakeCareMaintenance) bool { return mt.Status.Published != nil })
			st := got.Status
			if st.Phase != v1alpha1.RunCompleted || st.Plan == nil || st.Counts == nil {
				t.Fatalf("status %+v plan %+v", st.RunStatus, st.Plan)
			}
			n := 0
			if tc.kept {
				n = 1
			}
			if len(st.Plan.PullRequests) != n || int(st.Counts.PullRequests) != n || n == 1 && st.Plan.PullRequests[0].URL != claimed {
				t.Errorf("pull requests %+v, counted %d; want %d", st.Plan.PullRequests, st.Counts.PullRequests, n)
			}
			want := v1alpha1.NotSeen{Ref: repoDeploy, Reason: tc.spot}
			if tc.spot != "" && !slices.Contains(st.BlindSpots, want) {
				t.Errorf("blind spots %+v, want %+v", st.BlindSpots, want)
			}
			// Unchanged findings: only a pull request kept makes it news.
			if posted := len(p.posted()) == 1; posted != tc.kept || !tc.kept && st.Published.Reason != reasonUnchanged+"week-1" {
				t.Errorf("posted %v (%+v), want %v", posted, st.Published, tc.kept)
			}
		})
	}
}

// A maintenance runs at the lower of its own level and its Mécano's, the
// level it is published at (spec 12 §10): one made by hand at Practitioner
// on an Apprentice Mécano asks for no plan, sends no canary, and records
// no plan nor pull request.
func TestRunnerRunsAtTheMecanosLevel(t *testing.T) {
	m := unitMecano(v1alpha1.LevelApprentice, practitionerSlots)
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, func(mt *v1alpha1.TakeCareMaintenance) { mt.Spec.Level = v1alpha1.LevelPractitioner })
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, m, mt, readyProposeConnector(nil), enforcedPolicy(RoleOf(m), repoDeploy))
	f.runs.calls = []engine.ToolCall{{Name: mecanoagent.ProposeTool, Text: `{"repository":"` + repoDeploy + `","url":"https://github.com/team/deploy/pull/7","branch":"` + mecanoagent.Branch(mtName) + `"}`}}
	f.start(t, mt)
	st := f.wait(t, mtName, "ended", isEnded).Status
	if st.Phase != v1alpha1.RunCompleted || st.Plan != nil || st.Counts == nil || st.Counts.PullRequests != 0 {
		t.Fatalf("status %+v plan %+v counts %+v: want an Apprentice's record", st.RunStatus, st.Plan, st.Counts)
	}
	_, _, msgs := f.runs.seen()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "You work as an Apprentice: no plan") || strings.Contains(msgs[0], repoDeploy) ||
		len(f.canary.urls) != 0 || len(f.runs.asked[0]) != 0 {
		t.Errorf("message %q, canary %v, asked %v: want an Apprentice's run", msgs, f.canary.urls, f.runs.asked)
	}
}

// practitionerSlots binds the propose connector with repoDeploy.
func practitionerSlots(m *v1alpha1.TakeCareMecano) {
	m.Spec.Connectors.Propose = []string{connPropose}
	m.Spec.Maintenance.Repositories = []v1alpha1.MaintenanceRepository{{Connector: connPropose, Repository: repoDeploy}}
}

// A maintenance whose Mécano does not exist ends Failed naming it, never
// left Queued (spec 12 §3); one whose Mécano is not Ready or suspended
// ends Failed without a run.
func TestRunnerRefuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mecano *v1alpha1.TakeCareMecano
		reason string
	}{
		{"no Mécano", nil, "the Mécano mecano does not exist"},
		{suspended, unitMecano(v1alpha1.LevelApprentice, func(m *v1alpha1.TakeCareMecano) { m.Spec.Suspend = true }), failNotReady},
		{"not Ready", unitMecano(v1alpha1.LevelApprentice, func(m *v1alpha1.TakeCareMecano) {
			meta.SetStatusCondition(&m.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: ReasonNotReady})
		}), failNotReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
			objs := []client.Object{mt}
			if tc.mecano != nil {
				objs = append(objs, tc.mecano)
			}
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, objs...)
			f.start(t, mt)
			st := f.wait(t, mtName, "ended", isEnded).Status
			if st.Phase != v1alpha1.RunFailed || st.Reason != tc.reason {
				t.Errorf("status %+v", st.RunStatus)
			}
			if starts, _, _ := f.runs.seen(); starts != 0 {
				t.Errorf("%d runs started", starts)
			}
		})
	}
}

// An answer that does not parse leaves the maintenance Completed with the
// inventory only and the fixed phrase (spec 12 §9).
func TestRunnerUnreadable(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
	f.runs.answer = "no json block, canary-text"
	f.start(t, mt)
	st := f.wait(t, mtName, "ended", isEnded).Status
	if st.Phase != v1alpha1.RunCompleted || st.Reason != mecanoagent.ErrUnreadable.Error() || st.Inventory == nil || len(st.Findings) != 0 {
		t.Errorf("status %+v findings %+v", st.RunStatus, st.Findings)
	}
}

// A maintenance whose connectors cannot be read from the API server ends
// Failed saying so, not with the collector's timeout, and runs no agent.
func TestRunnerConnectorsUnreadable(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
	f.w.Client = interceptor.NewClient(f.c, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*v1alpha1.TakeCareConnector); ok {
				return errors.New("the API server is unreachable")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	f.start(t, mt)
	st := f.wait(t, mtName, "ended", isEnded).Status
	if st.Phase != v1alpha1.RunFailed || st.Reason != failConnectors {
		t.Errorf("status %+v", st.RunStatus)
	}
	if starts, _, _ := f.runs.seen(); starts != 0 || len(f.caller.seen()) != 0 {
		t.Errorf("%d runs started, collector calls %v", starts, f.caller.seen())
	}
}

// One maintenance at a time per Mécano: the second waits Queued with
// MecanoBusy, then runs once the first ends.
func TestRunnerMecanoBusy(t *testing.T) {
	first := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	second := unitMaintenance("maintenance-second", v1alpha1.RunQueued, func(mt *v1alpha1.TakeCareMaintenance) {
		mt.CreationTimestamp = metav1.NewTime(unitStart.Add(time.Minute))
	})
	f := newRunnerFixture(t, modeWork, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), first, second)
	f.start(t, first, second)
	f.wait(t, mtName, "running", func(mt *v1alpha1.TakeCareMaintenance) bool { return mt.Status.Phase == v1alpha1.RunRunning })
	f.wait(t, second.Name, "waiting", func(mt *v1alpha1.TakeCareMaintenance) bool {
		return mt.Status.Phase == v1alpha1.RunQueued && strings.HasPrefix(mt.Status.Reason, ReasonMecanoBusy+": the Mécano mecano runs maintenance "+mtName)
	})
	f.runs.set(modeDone)
	f.wait(t, second.Name, "ended", isEnded)
}

// A maintenance left Running with its task by a stopped leader is
// followed again, its task and start kept (spec 12 §9).
func TestRunnerResumes(t *testing.T) {
	started := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	mt := unitMaintenance(mtName, v1alpha1.RunRunning, func(mt *v1alpha1.TakeCareMaintenance) {
		mt.Status.StartedAt, mt.Status.Attempts = &started, 1
		mt.Status.Engine = &v1alpha1.EngineRun{Kind: engineKind, Agent: agentMecano, TaskID: "t-old"}
	})
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
	f.start(t)
	st := f.wait(t, mtName, "ended", isEnded).Status
	starts, polled, _ := f.runs.seen()
	if st.Phase != v1alpha1.RunCompleted || starts != 0 || !slices.Contains(polled, "t-old") || st.Attempts != 2 || !st.StartedAt.Equal(&started) {
		t.Errorf("status %+v, starts %d, polled %v", st.RunStatus, starts, polled)
	}
}

// The usage of a maintenance is approximate when its Mécano's last ended
// maintenance did not finish, timed out or abandoned: the engine may still
// run it on the same route. Another Mécano's maintenances do not count.
func TestPreviousUnfinished(t *testing.T) {
	ended := func(name, mecano, reason string, at time.Duration) *v1alpha1.TakeCareMaintenance {
		return unitMaintenance(name, v1alpha1.RunFailed, func(mt *v1alpha1.TakeCareMaintenance) {
			mt.Spec.MecanoRef.Name = mecano
			done := metav1.NewTime(unitStart.Add(at))
			mt.Status.CompletedAt, mt.Status.Reason = &done, reason
		})
	}
	abandoned := v1alpha1.ReasonAbandoned + ": " + v1alpha1.MessageEndNotRecorded
	for _, tc := range []struct {
		name  string
		prior []client.Object
		want  bool
	}{
		{"none", nil, false},
		{"finished", []client.Object{ended("m-1", mecanoName, "", time.Minute)}, false},
		{"timed out", []client.Object{ended("m-1", mecanoName, failNotFinished+": deadline", time.Minute)}, true},
		{"abandoned", []client.Object{ended("m-1", mecanoName, abandoned, time.Minute)}, true},
		{"a later one finished", []client.Object{ended("m-1", mecanoName, abandoned, time.Minute), ended("m-2", mecanoName, "", 2*time.Minute)}, false},
		{"another Mécano's", []client.Object{ended("m-1", "other", abandoned, time.Minute)}, false},
		{"the collector failed", []client.Object{ended("m-1", mecanoName, failCollector, time.Minute)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mt := unitMaintenance(mtName, v1alpha1.RunRunning, nil)
			w := &Runner{Client: fakeAPI(t, append(tc.prior, mt)...)}
			if got := w.previousUnfinished(context.Background(), mt); got != tc.want {
				t.Errorf("previousUnfinished = %v, want %v", got, tc.want)
			}
		})
	}
}
