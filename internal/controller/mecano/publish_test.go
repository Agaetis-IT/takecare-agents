// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"go.opentelemetry.io/otel/trace"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	mecanoagent "github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/reportslack"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

const (
	postTool   = "post_message"
	platformOp = "platform-team"
	fleetOps   = "fleet-ops"
	idDrift    = "Drift/" + appImage
	idRemoved  = "RemovedAPI/batch/v1beta1/CronJob"
)

// fakePoster records the messages posted; fail fails every call.
type fakePoster struct {
	mu    sync.Mutex
	calls []map[string]any
	fail  bool
}

func (p *fakePoster) Call(_ context.Context, _ mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if tool != postTool {
		return mcp.Result{}, errors.New("unexpected tool " + tool)
	}
	p.calls = append(p.calls, args)
	if p.fail {
		return mcp.Result{}, errors.New("connection refused")
	}
	return mcp.Result{Text: "posted"}, nil
}

func (p *fakePoster) posted() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]map[string]any(nil), p.calls...)
}

// reportConnector is the chart's report add-on.
func reportConnector() *v1alpha1.TakeCareConnector {
	c := &v1alpha1.TakeCareConnector{Name: connRep, Namespace: ns}
	c.Spec.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}
	c.Spec.MCP.Addon = "slack"
	return c
}

// reporting binds a Mécano to the report connector, with both
// destinations.
func reporting(m *v1alpha1.TakeCareMecano) {
	m.Spec.Connectors.Report = connRep
	m.Spec.Report = v1alpha1.ReportDestinations{Apprentice: fleetOps, Practitioner: platformOp}
}

// endedMaintenance is a Completed maintenance of the Mécano, ended days
// before unitStart, with these finding ids.
func endedMaintenance(name string, days int, ids ...string) *v1alpha1.TakeCareMaintenance {
	return unitMaintenance(name, v1alpha1.RunCompleted, func(mt *v1alpha1.TakeCareMaintenance) {
		mt.UID = types.UID("uid-" + name)
		at := metav1.NewTime(unitStart.Add(-time.Duration(days) * 24 * time.Hour))
		mt.CreationTimestamp, mt.Status.CompletedAt = at, &at
		mt.Status.TraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
		for _, id := range ids {
			mt.Status.Findings = append(mt.Status.Findings, v1alpha1.MaintenanceFinding{ID: id, Kind: v1alpha1.FindingDrift, Text: "t", Severity: v1alpha1.SeverityNow})
		}
	})
}

// wasPosted marks a maintenance as posted to dest.
func wasPosted(mt *v1alpha1.TakeCareMaintenance, dest string) *v1alpha1.TakeCareMaintenance {
	mt.Status.Published = &v1alpha1.Publication{Connector: connRep, Destination: dest, OK: true}
	return mt
}

// publisher is a runner over objs that publishes through p.
func publisher(t *testing.T, p *fakePoster, objs ...client.Object) (*Runner, client.Client) {
	t.Helper()
	c := fakeAPI(t, append(objs, reportConnector())...)
	return &Runner{Client: c, Reader: c, Poster: p, Backoff: time.Millisecond, Recorder: kevents.NewFakeRecorder(10)}, c
}

// The level a maintenance is published at and where it goes (spec 12
// §10, §11; invariant 2): the lower of the maintenance's and the
// Mécano's, Expert as Practitioner, so that an Apprentice Mécano never
// reaches the Practitioner's destination.
func TestPublicationDestination(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mecano, maint v1alpha1.Level
		apprentice    string
		want, why     string
	}{
		{"apprentice to its destination", v1alpha1.LevelApprentice, "", fleetOps, fleetOps, ""},
		{"apprentice without one: status only", v1alpha1.LevelApprentice, "", "", "", reasonApprentice},
		{"a Practitioner maintenance on an Apprentice Mécano", v1alpha1.LevelApprentice, v1alpha1.LevelPractitioner, fleetOps, fleetOps, ""},
		{"the same without an Apprentice destination", v1alpha1.LevelApprentice, v1alpha1.LevelPractitioner, "", "", reasonApprentice},
		{"a Mécano not reconciled yet is an Apprentice", "", v1alpha1.LevelPractitioner, "", "", reasonApprentice},
		{"practitioner", v1alpha1.LevelPractitioner, "", fleetOps, platformOp, ""},
		{"an Apprentice maintenance on a Practitioner Mécano", v1alpha1.LevelPractitioner, v1alpha1.LevelApprentice, fleetOps, fleetOps, ""},
		{"an Expert Mécano publishes as Practitioner", v1alpha1.LevelExpert, "", fleetOps, platformOp, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := unitMecano(tc.mecano, reporting)
			m.Spec.Report.Apprentice = tc.apprentice
			mt := unitMaintenance(mtName, v1alpha1.RunCompleted, func(mt *v1alpha1.TakeCareMaintenance) { mt.Spec.Level = tc.maint })
			lvl := publicationLevel(mt, m)
			if lvl == v1alpha1.LevelExpert {
				t.Errorf("published at Expert")
			}
			dest, why := destination(m, lvl)
			if dest != tc.want || why != tc.why {
				t.Errorf("destination %q (%q), want %q (%q)", dest, why, tc.want, tc.why)
			}
		})
	}
}

// Only on change (spec 12 §11): a maintenance is posted when its set of
// finding ids differs from the last posted maintenance of its Mécano, or
// when it opened a pull request; otherwise status.published says
// "unchanged since <record>". The first one is posted; a status-only
// record is no reference; another Mécano's posts do not count; each post
// carries the key maintenance/<uid>, and the new findings are marked.
func TestPublishOnChange(t *testing.T) {
	m := unitMecano(v1alpha1.LevelPractitioner, reporting)
	withPR := func(mt *v1alpha1.TakeCareMaintenance) *v1alpha1.TakeCareMaintenance {
		mt.Status.Plan = &v1alpha1.MaintenancePlan{Tested: v1alpha1.PlanNotTested,
			PullRequests: []v1alpha1.PullRequestRef{{Repository: repoDeploy, URL: "https://github.com/team/deploy/pull/7", Branch: mecanoagent.Branch(mt.Name)}}}
		return mt
	}
	other := func(mt *v1alpha1.TakeCareMaintenance) *v1alpha1.TakeCareMaintenance {
		mt.Spec.MecanoRef.Name = "other"
		return mt
	}
	statusOnly := func(mt *v1alpha1.TakeCareMaintenance) *v1alpha1.TakeCareMaintenance {
		mt.Status.Published = &v1alpha1.Publication{OK: true, Reason: reasonUnchanged + "x"}
		return mt
	}
	failedPost := func(mt *v1alpha1.TakeCareMaintenance) *v1alpha1.TakeCareMaintenance {
		mt.Status.Published.OK, mt.Status.Published.Reason = false, "connection refused"
		return mt
	}
	for _, tc := range []struct {
		name    string
		history []client.Object
		mt      *v1alpha1.TakeCareMaintenance
		post    bool
		reason  string
		newMark string
	}{
		{name: "the first maintenance is news", mt: endedMaintenance(mtName, 0, idDrift), post: true},
		{name: "the first with no finding is news too", mt: endedMaintenance(mtName, 0), post: true},
		{name: "the same ids: unchanged", history: []client.Object{wasPosted(endedMaintenance("week-1", 7, idDrift), platformOp)},
			mt: endedMaintenance(mtName, 0, idDrift), reason: reasonUnchanged + "week-1"},
		{name: "compared with the newest posted, not an older one",
			history: []client.Object{wasPosted(endedMaintenance("week-1", 14, idRemoved), platformOp), wasPosted(endedMaintenance("week-2", 7, idDrift), platformOp)},
			mt:      endedMaintenance(mtName, 0, idDrift), reason: reasonUnchanged + "week-2"},
		{name: "a new id: posted, the new one marked", history: []client.Object{wasPosted(endedMaintenance("week-1", 7, idDrift), platformOp)},
			mt: endedMaintenance(mtName, 0, idDrift, idRemoved), post: true, newMark: idRemoved},
		{name: "an id gone: posted", history: []client.Object{wasPosted(endedMaintenance("week-1", 7, idDrift, idRemoved), platformOp)},
			mt: endedMaintenance(mtName, 0, idDrift), post: true},
		{name: "the same ids with a pull request opened: posted", history: []client.Object{wasPosted(endedMaintenance("week-1", 7, idDrift), platformOp)},
			mt: withPR(endedMaintenance(mtName, 0, idDrift)), post: true},
		{name: "a status-only record is no reference", history: []client.Object{statusOnly(endedMaintenance("week-1", 7, idDrift))},
			mt: endedMaintenance(mtName, 0, idDrift), post: true},
		{name: "another Mécano's post is no reference", history: []client.Object{other(wasPosted(endedMaintenance("week-1", 7, idDrift), platformOp))},
			mt: endedMaintenance(mtName, 0, idDrift), post: true},
		// A destination and a success (spec 12 §11): a post that failed
		// at its destination is no reference.
		{name: "a failed post is no reference", history: []client.Object{failedPost(wasPosted(endedMaintenance("week-1", 7, idDrift), platformOp))},
			mt: endedMaintenance(mtName, 0, idDrift), post: true},
		{name: "a later post is no reference: it supersedes", history: []client.Object{wasPosted(endedMaintenance("later", -1, idDrift), platformOp)},
			mt: endedMaintenance(mtName, 0, idDrift), reason: reasonSuperseded + "later"},
		{name: "a later post supersedes even with other findings", history: []client.Object{wasPosted(endedMaintenance("later", -1, idRemoved), platformOp)},
			mt: endedMaintenance(mtName, 0, idDrift), reason: reasonSuperseded + "later"},
		{name: "a later failed post does not supersede", history: []client.Object{failedPost(wasPosted(endedMaintenance("later", -1, idDrift), platformOp))},
			mt: endedMaintenance(mtName, 0, idDrift), post: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &fakePoster{}
			w, _ := publisher(t, p, append(tc.history, m.DeepCopy(), tc.mt)...)
			got := w.post(context.Background(), tc.mt)
			calls := p.posted()
			if !tc.post {
				if len(calls) != 0 || !got.OK || got.Reason != tc.reason || got.Destination != "" {
					t.Fatalf("posted %d, outcome %+v, want status only %q", len(calls), got, tc.reason)
				}
				return
			}
			if len(calls) != 1 || !got.OK || got.Destination != platformOp || got.Connector != connRep {
				t.Fatalf("posted %d, outcome %+v", len(calls), got)
			}
			if key := calls[0][reportslack.FieldKey]; key != "maintenance/"+string(tc.mt.UID) {
				t.Errorf("idempotency key %v", key)
			}
			text, _ := calls[0]["text"].(string)
			if marked := strings.Contains(text, "(new)"); marked != (tc.newMark != "") ||
				(tc.newMark != "" && !strings.Contains(text, tc.newMark+" · t (new)")) {
				t.Errorf("new marks wrong, want %q:\n%s", tc.newMark, text)
			}
		})
	}
}

// What posts nothing (spec 12 §11): a silent maintenance, a Mécano gone,
// no destination at the level; a missing report connector or a failed
// post is a failure recorded once with a warning event.
func TestPublishStatusOnly(t *testing.T) {
	silent := endedMaintenance(mtName, 0, idDrift)
	silent.Spec.Silent = true
	if got := (&Runner{}).post(context.Background(), silent); !got.OK || got.Reason != reasonSilent {
		t.Errorf("silent: %+v", got)
	}
	p := &fakePoster{}
	w, _ := publisher(t, p)
	if got := w.post(context.Background(), endedMaintenance(mtName, 0, idDrift)); !got.OK || got.Reason != reasonGone {
		t.Errorf("gone: %+v", got)
	}
	noDest := unitMecano(v1alpha1.LevelApprentice, func(m *v1alpha1.TakeCareMecano) { m.Spec.Connectors.Report = connRep })
	w, _ = publisher(t, p, noDest)
	if got := w.post(context.Background(), endedMaintenance(mtName, 0, idDrift)); !got.OK || got.Reason != reasonApprentice {
		t.Errorf("no destination: %+v", got)
	}
	noReport := unitMecano(v1alpha1.LevelPractitioner, func(m *v1alpha1.TakeCareMecano) {
		reporting(m)
		m.Spec.Connectors.Report = ""
	})
	w, _ = publisher(t, p, noReport)
	if got := w.post(context.Background(), endedMaintenance(mtName, 0, idDrift)); got.OK || got.Reason != reasonNoReport {
		t.Errorf("no report connector: %+v", got)
	}
	if len(p.posted()) != 0 {
		t.Errorf("posted %d", len(p.posted()))
	}
	failing := &fakePoster{fail: true}
	mt := endedMaintenance(mtName, 0, idDrift)
	w, c := publisher(t, failing, unitMecano(v1alpha1.LevelPractitioner, reporting), mt)
	w.publish(context.Background(), client.ObjectKeyFromObject(mt), recordedParent(mt.Status.TraceID))
	var got v1alpha1.TakeCareMaintenance
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(mt), &got); err != nil {
		t.Fatal(err)
	}
	if pub := got.Status.Published; pub == nil || pub.OK || pub.Reason == "" || pub.Destination != platformOp {
		t.Errorf("failed publication recorded as %+v", got.Status.Published)
	}
	select {
	case e := <-w.Recorder.(*kevents.FakeRecorder).Events:
		if !strings.Contains(e, "PublicationFailed") {
			t.Errorf("event %q", e)
		}
	default:
		t.Error("no PublicationFailed event")
	}
}

// A completed maintenance is published once its outcome is recorded, and
// one a stopped operator left unpublished is published at the next
// leader's start, oldest first, each compared with the one before (spec
// 12 §11); the runner counts what ended (spec 12 §15).
func TestRunnerPublishes(t *testing.T) {
	prev := wasPosted(endedMaintenance("week-1", 7, idRemoved), fleetOps)
	left := endedMaintenance("week-2", 3, idRemoved) // unchanged since week-1
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, func(mt *v1alpha1.TakeCareMaintenance) { mt.UID = "uid-" + mtName })
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, reporting), reportConnector(), prev, left, mt)
	p := &fakePoster{}
	metrics, err := NewMaintenanceMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	f.w.Poster, f.w.Backoff, f.w.Metrics, f.w.After = p, time.Millisecond, metrics, func(time.Duration) <-chan time.Time { return time.After(time.Millisecond) }
	f.start(t, mt)
	// The resume and the live run race for the Mécano's lock: week-2 is
	// unchanged since week-1 when it goes first, superseded by the live
	// one when that one was posted first; never posted.
	if got := f.wait(t, "week-2", "published", func(mt *v1alpha1.TakeCareMaintenance) bool { return mt.Status.Published != nil }); got.Status.Published.Reason != reasonUnchanged+"week-1" &&
		got.Status.Published.Reason != reasonSuperseded+mtName {
		t.Errorf("the one left unpublished: %+v", got.Status.Published)
	}
	got := f.wait(t, mtName, "published", func(mt *v1alpha1.TakeCareMaintenance) bool { return mt.Status.Published != nil })
	// The run's answer holds the drift, which week-1, its reference since
	// week-2 was status only, did not: posted at Apprentice, marked new.
	if pub := got.Status.Published; got.Status.Phase != v1alpha1.RunCompleted || !pub.OK || pub.Destination != fleetOps || pub.Reason != "" {
		t.Errorf("published %+v, phase %s", pub, got.Status.Phase)
	}
	calls := p.posted()
	if len(calls) != 1 || calls[0][reportslack.FieldKey] != "maintenance/"+string(got.UID) ||
		!strings.Contains(calls[0]["text"].(string), idDrift) || !strings.Contains(calls[0]["text"].(string), "(new)") ||
		!strings.Contains(calls[0]["text"].(string), mecanoagent.ApprenticeBanner) {
		t.Errorf("posted %+v", calls)
	}
	if n := testutil.ToFloat64(metrics.Ended.WithLabelValues(mecanoName, string(v1alpha1.MaintenanceTriggerOnDemand), resultCompleted)); n != 1 {
		t.Errorf("maintenances ended: %v", n)
	}
	if n := testutil.ToFloat64(metrics.Findings.WithLabelValues(mecanoName, "drift")); n != 1 {
		t.Errorf("drift findings: %v", n)
	}
}

// The maintenances ended, by result, and the fleet's gauge from the last
// completed, readable, non-silent maintenance, every kind set (spec 12
// §15); a Mécano's series go with it.
func TestMaintenanceMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := NewMaintenanceMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	again, err := NewMaintenanceMetrics(reg)
	if err != nil || again.Ended != m.Ended || again.Findings != m.Findings {
		t.Fatalf("registered twice: %v", err)
	}
	unreadable := v1alpha1.TakeCareMaintenanceStatus{Phase: v1alpha1.RunCompleted, Reason: mecanoagent.ErrUnreadable.Error()}
	for _, tc := range []struct {
		st   v1alpha1.TakeCareMaintenanceStatus
		want string
	}{
		{v1alpha1.TakeCareMaintenanceStatus{Phase: v1alpha1.RunCompleted}, resultCompleted},
		{unreadable, resultUnreadable},
		{v1alpha1.TakeCareMaintenanceStatus{Phase: v1alpha1.RunFailed, Reason: failNotFinished}, resultFailed},
	} {
		if got := resultOf(&tc.st); got != tc.want {
			t.Errorf("result of %+v = %s, want %s", tc.st.RunStatus, got, tc.want)
		}
	}
	older := endedMaintenance("week-1", 7, idDrift, "Drift/b", "Drift/c")
	newest := endedMaintenance("week-2", 1, idDrift)
	newest.Status.Findings = append(newest.Status.Findings,
		v1alpha1.MaintenanceFinding{ID: idRemoved, Kind: v1alpha1.FindingRemovedAPI},
		v1alpha1.MaintenanceFinding{ID: "EndOfSupport/x", Kind: v1alpha1.FindingEndOfSupport})
	silent := endedMaintenance("silent", 0, idDrift, "Drift/b", "Drift/c", "Drift/d")
	silent.Spec.Silent = true
	unread := endedMaintenance("unread", 0)
	unread.Status.Reason = unreadable.Reason
	m.Seed([]v1alpha1.TakeCareMaintenance{*older, *newest, *silent, *unread})
	want := map[string]float64{"behind": 0, "eos": 1, "removedApi": 1, "cert": 0, "drift": 1}
	for kind, v := range want {
		if got := testutil.ToFloat64(m.Findings.WithLabelValues(mecanoName, kind)); got != v {
			t.Errorf("%s = %v, want %v", kind, got, v)
		}
	}
	m.End(newest, resultCompleted)
	m.Propose(newest, mecanoagent.ProposalCounts{Opened: 2, Refused: 1})
	if n := testutil.CollectAndCount(m.Proposals); n != 2 {
		t.Errorf("%d proposal series, want 2: a result with nothing to count makes none", n)
	}
	m.Propose(newest, mecanoagent.ProposalCounts{Opened: 1, Reused: 3})
	for result, want := range map[string]float64{proposalOpened: 3, proposalReused: 3, proposalRefused: 1} {
		if got := testutil.ToFloat64(m.Proposals.WithLabelValues(mecanoName, result)); got != want {
			t.Errorf("proposals %s = %v, want %v", result, got, want)
		}
	}
	m.Forget(mecanoName)
	if n := testutil.CollectAndCount(m.Ended) + testutil.CollectAndCount(m.Findings) + testutil.CollectAndCount(m.Proposals); n != 0 {
		t.Errorf("%d series left after Forget", n)
	}
}

// The backstop counts the maintenance it abandons, once (spec 12 §15).
func TestBackstopCounts(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunRunning, func(mt *v1alpha1.TakeCareMaintenance) {
		start := metav1.NewTime(unitStart)
		mt.Status.StartedAt = &start
	})
	c := fakeAPI(t, mt)
	metrics, err := NewMaintenanceMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	q := &MaintenanceQueuer{Client: c, Queue: runs.NewQueue(2), Metrics: metrics, Now: func() time.Time { return unitStart.Add(24 * time.Hour) }}
	for range 2 {
		var cur v1alpha1.TakeCareMaintenance
		if err := c.Get(context.Background(), client.ObjectKeyFromObject(mt), &cur); err != nil {
			t.Fatal(err)
		}
		if _, err := q.backstop(context.Background(), &cur); err != nil {
			t.Fatal(err)
		}
	}
	if n := testutil.ToFloat64(metrics.Ended.WithLabelValues(mecanoName, string(v1alpha1.MaintenanceTriggerOnDemand), resultAbandoned)); n != 1 {
		t.Errorf("abandoned counted %v times", n)
	}
}

// gatedPoster holds its first call until open is closed, or its context
// ends; started is closed once that call arrived. Every call is recorded.
type gatedPoster struct {
	fakePoster
	started, open chan struct{}
	first         atomic.Bool
}

func newGatedPoster() *gatedPoster {
	return &gatedPoster{started: make(chan struct{}), open: make(chan struct{})}
}

func (p *gatedPoster) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	res, err := p.fakePoster.Call(ctx, ep, tool, args)
	if p.first.CompareAndSwap(false, true) {
		close(p.started)
		select {
		case <-p.open:
		case <-ctx.Done():
			return mcp.Result{}, ctx.Err()
		}
	}
	return res, err
}

// waitPublishers waits until n publications of the Mécano hold or wait for
// its lock.
func waitPublishers(t *testing.T, w *Runner, n int) {
	t.Helper()
	key := types.NamespacedName{Namespace: ns, Name: mecanoName}
	deadline := time.Now().Add(10 * time.Second)
	for {
		users := w.publishing.Users(key)
		if users == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d publications of the Mécano, want %d", users, n)
		}
		time.Sleep(time.Millisecond)
	}
}

// readPublished is a maintenance's status.published.
func readPublished(t *testing.T, c client.Client, mt *v1alpha1.TakeCareMaintenance) *v1alpha1.Publication {
	t.Helper()
	var got v1alpha1.TakeCareMaintenance
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(mt), &got); err != nil {
		t.Fatal(err)
	}
	return got.Status.Published
}

// One Mécano's publications run one at a time, from reading the reference
// to recording the outcome (spec 12 §11): a publication that starts while
// another one's post is still retrying waits for its record, so that it
// never compares with a stale reference, posts the same findings again,
// marks them "(new)" wrongly, or posts the same maintenance twice; an
// older maintenance whose turn comes after a newer one was posted is
// superseded. The lock goes once no one holds it.
func TestPublishSerialized(t *testing.T) {
	ref := wasPosted(endedMaintenance("week-1", 14, idRemoved), platformOp)
	for _, tc := range []struct {
		name          string
		first, second *v1alpha1.TakeCareMaintenance
		// the second's record, the first being posted
		reason string
	}{
		// A post still retrying, and a newer maintenance with the same
		// findings: unchanged since the first, not posted again.
		{"a newer maintenance waits for the post in flight", endedMaintenance("week-2", 7, idDrift), endedMaintenance("week-3", 0, idDrift), reasonUnchanged + "week-2"},
		// The leader's resume of an older maintenance against a live
		// newer one posted first: the older is superseded, never posted
		// with its findings marked new against week-1.
		{"the resume of an older one after a newer one", endedMaintenance("week-3", 0, idDrift), endedMaintenance("week-2", 7, idDrift), reasonSuperseded + "week-3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newGatedPoster()
			w, c := publisher(t, nil, unitMecano(v1alpha1.LevelPractitioner, reporting), ref.DeepCopy(), tc.first, tc.second)
			w.Poster = p
			ctx := context.Background()
			var wg sync.WaitGroup
			wg.Go(func() { w.publish(ctx, client.ObjectKeyFromObject(tc.first), trace.SpanContext{}) })
			<-p.started
			wg.Go(func() { w.publish(ctx, client.ObjectKeyFromObject(tc.second), trace.SpanContext{}) })
			waitPublishers(t, w, 2)
			close(p.open)
			wg.Wait()
			calls := p.posted()
			if len(calls) != 1 {
				t.Fatalf("posted %d times, want once", len(calls))
			}
			if text, _ := calls[0]["text"].(string); !strings.Contains(text, idDrift+" · t (new)") {
				t.Errorf("the first post does not mark the drift new against week-1:\n%s", text)
			}
			if pub := readPublished(t, c, tc.first); pub == nil || !pub.OK || pub.Destination != platformOp {
				t.Errorf("the first recorded %+v", pub)
			}
			if pub := readPublished(t, c, tc.second); pub == nil || !pub.OK || pub.Destination != "" || pub.Reason != tc.reason {
				t.Errorf("the second recorded %+v, want %q", pub, tc.reason)
			}
			if n := w.publishing.Users(types.NamespacedName{Namespace: ns, Name: mecanoName}); n != -1 {
				t.Errorf("a lock is left, with %d users", n)
			}
		})
	}

	// The same maintenance published twice at once, by the runner and the
	// resume: posted once, the second reads the first's record.
	p := newGatedPoster()
	mt := endedMaintenance(mtName, 0, idDrift)
	w, c := publisher(t, nil, unitMecano(v1alpha1.LevelPractitioner, reporting), mt)
	w.Poster = p
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { w.publish(context.Background(), client.ObjectKeyFromObject(mt), trace.SpanContext{}) })
	}
	<-p.started
	waitPublishers(t, w, 2)
	close(p.open)
	wg.Wait()
	if n := len(p.posted()); n != 1 {
		t.Errorf("the same maintenance posted %d times", n)
	}
	if pub := readPublished(t, c, mt); pub == nil || !pub.OK || pub.Destination != platformOp {
		t.Errorf("recorded %+v", pub)
	}
}

// A publication waiting for its Mécano's lock gives up when the operator
// stops, and records nothing: the next leader publishes it.
func TestPublishWaitStops(t *testing.T) {
	p := newGatedPoster()
	first, second := endedMaintenance("week-2", 7, idDrift), endedMaintenance("week-3", 0, idRemoved)
	w, c := publisher(t, nil, unitMecano(v1alpha1.LevelPractitioner, reporting), first, second)
	w.Poster = p
	var wg sync.WaitGroup
	wg.Go(func() { w.publish(context.Background(), client.ObjectKeyFromObject(first), trace.SpanContext{}) })
	<-p.started
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.publish(ctx, client.ObjectKeyFromObject(second), trace.SpanContext{}); close(done) }()
	waitPublishers(t, w, 2)
	cancel()
	<-done
	close(p.open)
	wg.Wait()
	if pub := readPublished(t, c, second); pub != nil {
		t.Errorf("a publication stopped while waiting recorded %+v", pub)
	}
	if n := len(p.posted()); n != 1 {
		t.Errorf("posted %d times", n)
	}
}

// An operator stopped in the middle of a post records nothing, neither a
// failure nor an event: the next leader publishes the maintenance, with
// the same idempotency key (spec 12 §11).
func TestPublishStopMidPost(t *testing.T) {
	p := newGatedPoster()
	mt := endedMaintenance(mtName, 0, idDrift)
	w, c := publisher(t, nil, unitMecano(v1alpha1.LevelPractitioner, reporting), mt)
	w.Poster = p
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.publish(ctx, client.ObjectKeyFromObject(mt), trace.SpanContext{}); close(done) }()
	<-p.started
	cancel()
	<-done
	if pub := readPublished(t, c, mt); pub != nil {
		t.Errorf("a post stopped midway recorded %+v", pub)
	}
	select {
	case e := <-w.Recorder.(*kevents.FakeRecorder).Events:
		t.Errorf("event %q", e)
	default:
	}
	if n := w.publishing.Users(types.NamespacedName{Namespace: ns, Name: mecanoName}); n != -1 {
		t.Errorf("a lock is left, with %d users", n)
	}
}
