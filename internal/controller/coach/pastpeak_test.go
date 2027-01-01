// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const (
	replayed = "replayed"
	// formerPeak is a past peak no Coach declares any more.
	formerPeak = "former"
)

// over makes the Coach's winter peak one that ended two hours ago.
func (s *stage) over(name string) v1alpha1.Peak {
	s.t.Helper()
	end := s.clock.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	p := peakAt(winter, end.Add(-8*time.Hour), end)
	s.update(s.t, name, func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = []v1alpha1.Peak{p} })
	return p
}

// replays creates the review the Coach's controller makes after the peak,
// or one of another trigger that names it.
func (s *stage) replays(name, coach string, trigger v1alpha1.PeakReviewTrigger) {
	s.t.Helper()
	c := s.getCoach(s.t, coach)
	s.review(name, coach, func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Spec.Trigger, rv.Spec.Peaks = trigger, []v1alpha1.PeakName{winter}
		rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)}
	})
}

// measured gives the ground the series of a peak at 1.2 cores, on a baseline
// of 0.4.
func (s *stage) measured(p v1alpha1.Peak) {
	s.t.Helper()
	const app = "Deployment/checkout-api"
	from, _ := collect.Baseline(p, s.clock.Now())
	row := func(id collect.QueryID, rows ...string) collecttest.Series {
		return collecttest.Series{Query: id, Namespace: string(shop), Rows: rows}
	}
	before := row(collect.QueryCPU, app+" 0.4")
	before.From, before.To = from.Add(-time.Hour), p.Start.Time
	replay, err := s.ground.replay.With([]collecttest.Series{
		before, row(collect.QueryCPU, app+" 1.2"), row(collect.QuerySamples, "900"), row(collect.QueryReplicas, app+" 6"), row(collect.QueryThrottled, app+"/app 0"),
		row(collect.QueryAtMaximum, "checkout-api 60"), row(collect.QueryPending), row(collect.QueryQuotas), row(collect.QueryOOMKilled, app+"/app 0"),
		row(collect.QueryMemory, app+"/app 1000"), row(collect.QueryRequests, app+"/app/cpu 0.5"), row(collect.QueryLimits, app+"/app/cpu 1"),
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.ground.replay = replay
}

// ran are runs of the other roles around the peak: want are those the
// record names, the oldest first.
func ran(t *testing.T, c client.Client, p v1alpha1.Peak) (want []string) {
	t.Helper()
	ctx := context.Background()
	in := v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{billing, shop}}
	out := v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{billing}}
	put := func(o client.Object) {
		t.Helper()
		o.SetNamespace(ns)
		if err := c.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Delete(ctx, o) })
	}
	started := func(o client.Object, st *v1alpha1.RunStatus, at time.Time) {
		t.Helper()
		put(o)
		st.Phase, st.StartedAt = v1alpha1.RunCompleted, new(metav1.NewTime(at))
		if err := c.Status().Update(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	for name, scope := range map[string]v1alpha1.Scope{"in": in, "out": out} {
		k := &v1alpha1.TakeCareKine{Name: name}
		k.Spec.Scope, k.Spec.Connectors.History = scope, []string{"history"}
		put(k)
		m := &v1alpha1.TakeCareMecano{Name: name}
		m.Spec.Scope, m.Spec.Connectors.Cluster, m.Spec.Connectors.Code = scope, []string{connK8s}, []string{"code"}
		put(m)
	}
	investigation := func(name string, on v1alpha1.Namespace, at time.Time) {
		x := &v1alpha1.TakeCareInvestigation{Name: name}
		x.Spec = v1alpha1.TakeCareInvestigationSpec{RoleRef: v1alpha1.RoleRef{Kind: "TakeCareDoc", Name: "doc"}, Level: v1alpha1.LevelApprentice,
			Alert: v1alpha1.AlertRecord{Name: "HighErrorRate", Namespace: string(on), FiredAt: metav1.NewTime(at)}}
		started(x, &x.Status.RunStatus, at)
	}
	kine := func(name, of string, at time.Time, investigations ...string) {
		x := &v1alpha1.TakeCareReview{Name: name}
		x.Spec = v1alpha1.TakeCareReviewSpec{KineRef: v1alpha1.RoleRef{Kind: "TakeCareKine", Name: of}, Trigger: v1alpha1.ReviewTriggerOnDemand, Investigations: investigations}
		started(x, &x.Status.RunStatus, at)
	}
	mecano := func(name, of string, at time.Time) {
		x := &v1alpha1.TakeCareMaintenance{Name: name}
		x.Spec = v1alpha1.TakeCareMaintenanceSpec{MecanoRef: v1alpha1.RoleRef{Kind: "TakeCareMecano", Name: of}}
		started(x, &x.Status.RunStatus, at)
	}
	start, end := p.Start.Time, p.End.Time
	investigation("at-the-start", shop, start)
	investigation("just-before", shop, start.Add(-time.Second))
	investigation("at-the-end", shop, end)
	investigation("last-second", shop, end.Add(-time.Second))
	investigation("elsewhere", billing, start.Add(time.Hour))
	kine("of-it", "out", start.Add(2*time.Hour), "elsewhere", "at-the-start")
	kine("of-another", "in", start.Add(2*time.Hour), "elsewhere")
	kine("periodic", "in", start.Add(time.Hour))
	kine("periodic-elsewhere", "out", start.Add(time.Hour))
	mecano("upkeep", "in", start.Add(3*time.Hour))
	mecano("upkeep-elsewhere", "out", start.Add(3*time.Hour))
	put(&v1alpha1.TakeCareInvestigation{Name: "not-started", Spec: v1alpha1.TakeCareInvestigationSpec{
		RoleRef: v1alpha1.RoleRef{Kind: "TakeCareDoc", Name: "doc"}, Level: v1alpha1.LevelApprentice, Alert: v1alpha1.AlertRecord{Name: "x", Namespace: string(shop)}}})
	return []string{"TakeCareInvestigation/at-the-start", "TakeCareReview/periodic", "TakeCareReview/of-it", "TakeCareMaintenance/upkeep", "TakeCareInvestigation/last-second"}
}

func runsOf(runs []v1alpha1.PastPeakRun) []string {
	out := make([]string, 0, len(runs))
	for _, r := range runs {
		out = append(out, r.Kind+"/"+r.Name)
	}
	return out
}

// resumedAhead resumes a review stopped between the proof of its metrics
// route and the opening of that route, which the gateway does not say yet.
func (p *proofStage) resumedAhead() {
	p.t.Helper()
	p.stoppedAhead()
	p.start()
	// It waits for that policy.
	eventually(p.t, "the second attempt", func() (bool, string) {
		return p.phase(replayed, v1alpha1.RunRunning, "").Status.Attempts == 2, ""
	})
	// Listed under the operator's own rights.
	p.logged.Lock()
	if slices.ContainsFunc(p.logs, func(l string) bool { return strings.Contains(l, "list the records to resume") }) {
		p.t.Errorf("logs %q", p.logs)
	}
	p.logged.Unlock()
	// A second look: the first found that policy not in force.
	eventually(p.t, "the policies read again", func() (bool, string) { return p.reads.n.Load() >= 2, "" })
	if rv := p.phase(replayed, v1alpha1.RunRunning, ""); collected(&rv.Status) {
		p.t.Error("the review did not wait for the policy")
	}
}

// remade deletes the route's rule, and waits for the controller to make it
// again and for the gateway to enforce it.
func (p *proofStage) remade() {
	name := routes.CallsPolicyName(roleOf(p.getCoach(p.t, p.name)), connProm)
	old, err := p.get(routes.PolicyGVK, ns, name)
	if err != nil {
		p.t.Error(err)
		return
	}
	if err := p.c.Delete(context.Background(), old); err != nil {
		p.t.Error(err)
	}
	eventually(p.t, "the rule remade", func() (bool, string) {
		u, err := p.get(routes.PolicyGVK, ns, name)
		return err == nil && u.GetUID() != old.GetUID(), fmt.Sprint(err)
	})
	p.admits(string(shop))
}

// unproven checks a review resumed that read no series, and the verdict its
// status holds.
func (p *proofStage) unproven(verdict v1alpha1.MetricsRouteVerdict) {
	p.t.Helper()
	rv := p.phase(replayed, v1alpha1.RunCompleted, "")
	if m := rv.Status.MetricsRoute; m == nil || m.Verdict != verdict || rv.Status.Attempts != 2 {
		p.t.Errorf("after %d attempts, proof %+v, want %s", rv.Status.Attempts, m, verdict)
	}
	if !slices.ContainsFunc(rv.Status.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool { return b.Reason == v1alpha1.PeakBlindMetricsRouteUnproven }) {
		p.t.Errorf("blind spots %+v", rv.Status.BlindSpots)
	}
}

// stoppedAhead stops the operator between the proof of the review's metrics
// route and what follows, and has the gateway say nothing of the tool list.
func (p *proofStage) stoppedAhead() {
	p.t.Helper()
	p.measured(p.over(p.name))
	open := p.ground.close()
	defer open()
	p.start()
	p.admits(string(shop))
	p.open(false)
	p.replays(replayed, p.name, afterBy)
	eventually(p.t, "the proof", func() (bool, string) {
		return p.phase(replayed, v1alpha1.RunRunning, "").Status.MetricsRoute != nil, ""
	})
	// Stopped while the route opens on that proof: the gateway does not
	// say yet that it enforces the policy that opens it.
	p.halt()
	name := routes.MCPPolicyName(roleOf(p.getCoach(p.t, p.name)), connProm)
	p.unsaid(name)
	if rv := p.phase(replayed, v1alpha1.RunRunning, ""); rv.Status.Record != nil || collected(&rv.Status) {
		p.t.Errorf("a stopped operator wrote %+v", rv.Status.Record)
	}
	open()
	p.gw.set(func(g *gateway) { g.mute = []string{name} })
}

// settled keeps the route without a runner until it is closed and the
// gateway enforces its policies: a runner that has no proof of its own to
// wait on looks at them once.
func (p *proofStage) settled() {
	p.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	wg.Go(func() { p.render(ctx) })
	p.open(false)
	p.admits(string(shop))
}

// pastPeakPlays are what a replay leaves of its peak (spec 19 §5.1), under
// the operator's Roles.
var pastPeakPlays = []struct {
	name string
	run  func(*proofStage)
}{
	{"a record, written before the agent and kept", func(p *proofStage) {
		peak := p.over(p.name)
		p.measured(peak)
		runs := ran(p.t, p.c, peak)
		p.engine.set("")
		p.start()
		p.admits(string(shop))
		p.open(false)
		p.replays(replayed, p.name, afterBy)
		rec := p.following(replayed).Status.Record
		if rec == nil {
			p.t.Fatal("no record while the agent works")
		}
		c := p.getCoach(p.t, p.name)
		if want := (v1alpha1.PastPeakCoach{Namespace: ns, Kind: v1alpha1.KindTakeCareCoach, Name: p.name, UID: c.UID}); rec.Coach != want || !slices.Equal(rec.Namespaces, c.Spec.Scope.Namespaces) ||
			rec.Level != v1alpha1.LevelApprentice || rec.RecordedAt.IsZero() || rec.ObjectsReadAt == nil || rec.ObjectsReadAt.After(rec.RecordedAt.Time) {
			p.t.Errorf("record of %+v at %v, objects at %v", rec.Coach, rec.RecordedAt, rec.ObjectsReadAt)
		}
		if rec.ObservedLoadPercent == nil || *rec.ObservedLoadPercent != 300 || len(rec.Findings) != 1 || rec.Findings[0].Check != v1alpha1.CheckPastHPA ||
			len(rec.Settings) != 1 || len(rec.Settings[0].Values) != 5 || len(rec.BlindSpots) == 0 {
			p.t.Errorf("record %+v", rec)
		}
		if got := runsOf(rec.Runs); !slices.Equal(got, runs) {
			p.t.Errorf("runs %v, want %v", got, runs)
		}
		// A restart resumes the review: the record is the same to its date.
		p.halt()
		p.clock.by.Add(int64(time.Minute))
		p.start()
		p.phase(replayed, v1alpha1.RunRunning, "")
		p.engine.set(engine.OutcomeCompleted)
		rv := p.phase(replayed, v1alpha1.RunCompleted, "")
		if d := cmp.Diff(rec, rv.Status.Record); d != "" || rv.Status.Attempts != 2 {
			p.t.Errorf("after %d attempts, the record changed:\n%s", rv.Status.Attempts, d)
		}
	}},
	{"a restart before the record", func(p *proofStage) {
		p.resumedAhead()
		p.gw.set(func(g *gateway) { g.mute = nil })
		rv := p.phase(replayed, v1alpha1.RunCompleted, "")
		if rec := rv.Status.Record; rec == nil || rec.ObservedLoadPercent == nil || rv.Status.Attempts != 2 {
			p.t.Errorf("%d attempts, record %+v", rv.Status.Attempts, rec)
		}
	}},
	{"a restart, and a route that never opens", func(p *proofStage) {
		p.resumedAhead()
		p.clock.by.Add(int64(maxProofWait))
		rv := p.phase(replayed, v1alpha1.RunCompleted, "")
		if rec := rv.Status.Record; rec == nil || rec.ObservedLoadPercent != nil ||
			!slices.ContainsFunc(rv.Status.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool { return b.Reason == v1alpha1.PeakBlindMetricsRouteUnproven }) {
			p.t.Errorf("record %+v, blind spots %+v", rec, rv.Status.BlindSpots)
		}
	}},
	{"a restart, and canaries cut short", func(p *proofStage) {
		p.resumedAhead()
		p.gw.set(func(g *gateway) {
			g.mute, g.silent = nil, true
			g.during = func(context.Context) { p.clock.by.Add(int64(maxProofWait)) }
		})
		// They say nothing: the review's earlier proof stands, and the route
		// stays open on it.
		p.unproven(v1alpha1.MetricsRouteProven)
		p.open(true)
		if got := p.said(); slices.Contains(got, saidClosed) {
			p.t.Errorf("events %v", got)
		}
	}},
	{"a restart, and canaries let through as their time ends", func(p *proofStage) {
		p.resumedAhead()
		p.open(true)
		p.gw.set(func(g *gateway) {
			g.mute, g.rule, g.stuck = nil, nil, true
			g.during = func(context.Context) { p.clock.by.Add(int64(maxProofWait)) }
		})
		p.unproven(v1alpha1.MetricsRouteLetThrough)
		p.open(false)
	}},
	{"a restart, and a rule remade while the canaries run", func(p *proofStage) {
		p.resumedAhead()
		p.gw.set(func(g *gateway) { g.mute, g.during = nil, func(context.Context) { p.remade() } })
		// Proven again, on the rule there is now.
		rv := p.phase(replayed, v1alpha1.RunCompleted, "")
		p.found(rv, v1alpha1.MetricsRouteProven, true)
		if got := digestOf(p.t, p.c, p.getCoach(p.t, p.name), connProm); rv.Status.MetricsRoute.RuleDigest != got {
			p.t.Errorf("digest %s, want %s", rv.Status.MetricsRoute.RuleDigest, got)
		}
		// Once by the first attempt, then until nothing changes under them.
		if gone, _ := p.gw.seen(); len(gone) < 3 {
			p.t.Errorf("%d canary runs", len(gone))
		}
	}},
	{"a restart after canaries that proved nothing", func(p *proofStage) {
		p.gw.silent = true
		p.stoppedAhead()
		p.start()
		// No proof opens the route: there is nothing to wait for.
		p.unproven(v1alpha1.MetricsRouteNotChecked)
	}},
	{"a restart after the proof of another connector", func(p *proofStage) {
		p.stoppedAhead()
		rv := p.phase(replayed, v1alpha1.RunRunning, "")
		rv.Status.MetricsRoute.Connector = "another"
		if err := p.c.Status().Update(context.Background(), rv); err != nil {
			p.t.Fatal(err)
		}
		p.gw.set(func(g *gateway) {
			g.mute, g.silent = nil, true
			g.during = func(context.Context) { p.clock.by.Add(int64(maxProofWait)) }
		})
		p.settled()
		p.start()
		// It opens nothing here: canaries cut short replace it all the same.
		p.unproven(v1alpha1.MetricsRouteNotChecked)
	}},
	{"a replay that fails after its facts", func(p *proofStage) {
		p.measured(p.over(p.name))
		p.engine.set("")
		p.start()
		p.admits(string(shop))
		p.open(false)
		p.replays(replayed, p.name, afterBy)
		rec := p.following(replayed).Status.Record
		p.clock.by.Add(int64(defaultTimeout))
		rv := p.phase(replayed, v1alpha1.RunFailed, failNotFinished)
		p.nothing(rv)
		if d := cmp.Diff(rec, rv.Status.Record); d != "" || rec == nil {
			p.t.Errorf("the record did not outlive the review's facts:\n%s", d)
		}
	}},
	{"no record on another trigger", func(p *proofStage) {
		p.measured(p.over(p.name))
		p.start()
		p.admits(string(shop))
		p.open(false)
		for i, trigger := range []v1alpha1.PeakReviewTrigger{demandBy, declaredBy, beforeBy} {
			name := fmt.Sprintf("r%d", i)
			p.replays(name, p.name, trigger)
			rv := p.phase(name, v1alpha1.RunCompleted, "")
			if rv.Status.Record != nil || len(rv.Status.Findings) != 1 {
				p.t.Errorf("%s: %d findings, record %+v", trigger, len(rv.Status.Findings), rv.Status.Record)
			}
		}
	}},
	{"a record of a route not proven", func(p *proofStage) {
		p.over(p.name)
		p.gw.silent = true
		p.start()
		p.admits(string(shop))
		p.replays(replayed, p.name, afterBy)
		rec := p.phase(replayed, v1alpha1.RunCompleted, "").Status.Record
		if rec == nil || rec.ObservedLoadPercent != nil || len(rec.Findings) != 0 || !slices.ContainsFunc(rec.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool {
			return b.Reason == v1alpha1.PeakBlindMetricsRouteUnproven
		}) {
			p.t.Fatalf("record %+v", rec)
		}
		// The objects do not need the route.
		if len(rec.Settings) != 1 || rec.Settings[0].Values[1].Name != "maxReplicas" || rec.ObjectsReadAt == nil {
			p.t.Errorf("settings %+v", rec.Settings)
		}
	}},
}

// A kind of runs that cannot be read is named: no run is not said of it.
func TestRunsNotRead(t *testing.T) {
	const doc, kine, mecano = "TakeCareInvestigation", "TakeCareReview", "TakeCareMaintenance"
	p := peakAt(winter, clock0.Add(-10*time.Hour), clock0.Add(-2*time.Hour))
	for refused, want := range map[string]struct{ blind, runs []string }{
		"":                                    {},
		"*v1alpha1.TakeCareInvestigationList": {[]string{doc, kine}, []string{"TakeCareReview/periodic", "TakeCareMaintenance/upkeep"}},
		"*v1alpha1.TakeCareReviewList":        {[]string{kine}, nil},
		"*v1alpha1.TakeCareKineList":          {[]string{kine}, nil},
		"*v1alpha1.TakeCareMecanoList":        {[]string{mecano}, nil},
	} {
		t.Run(refused, func(t *testing.T) {
			server := fakeServer(t)
			all := ran(t, server, p)
			broken := interceptor.NewClient(server.(client.WithWatch), interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if fmt.Sprintf("%T", list) == refused {
					return errors.New("no answer")
				}
				return c.List(ctx, list, opts...)
			}})
			c := unitCoach(p)
			// No connector covers billing: its runs are not listed.
			c.Spec.Scope.Namespaces = []v1alpha1.Namespace{billing, shop}
			covered := collect.Covered(c.Spec.Scope.Namespaces, []collect.Cluster{{Namespaces: []string{string(shop)}, NotReady: true}})
			runs, blind := (&Runner{Client: broken}).runsDuring(t.Context(), c, covered, v1alpha1.ReviewedPeak{Name: winter, Start: p.Start, End: p.End})
			var names []string
			for _, b := range blind {
				names = append(names, b.Ref)
			}
			if want.runs == nil {
				want.runs = slices.DeleteFunc(slices.Clone(all), func(r string) bool { return slices.Contains(want.blind, strings.Split(r, "/")[0]) })
			}
			if got := runsOf(runs); !slices.Equal(names, want.blind) || !slices.Equal(got, want.runs) {
				t.Errorf("runs %v, blind %v; want %v, %v", got, names, want.runs, want.blind)
			}
		})
	}
}

// recordOn is an ended review with the record of a peak that ended days from
// clock0.
func recordOn(name string, days int, change func(*v1alpha1.TakeCarePeakReview)) *v1alpha1.TakeCarePeakReview {
	return ended0(name, days, nil, 0, func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Spec.Trigger, rv.Spec.Peaks = afterBy, []v1alpha1.PeakName{formerPeak}
		end := metav1.NewTime(clock0.Add(time.Duration(days) * day))
		rv.Status.Record = &v1alpha1.PastPeakRecord{RecordedAt: end, Peak: v1alpha1.ReviewedPeak{Name: formerPeak, Start: metav1.NewTime(end.Add(-time.Hour)), End: end}}
		if change != nil {
			change(rv)
		}
	})
}

// A Coach keeps the records of its 32 latest past peaks, however old, failed
// reviews' too, and the bound of 200 takes others in their place (spec 19
// §16).
func TestTheLatestRecordsAreKept(t *testing.T) {
	names := func(d *desk) map[string]bool {
		out := map[string]bool{}
		for _, rv := range d.reviews() {
			out[rv.Name] = true
		}
		return out
	}
	add := func(d *desk, rv *v1alpha1.TakeCarePeakReview) {
		d.add(rv.Name, func(x *v1alpha1.TakeCarePeakReview) { *x = *rv })
	}
	t.Run("past the retention", func(t *testing.T) {
		d := newDesk(t)
		for i := range 34 {
			add(d, recordOn(fmt.Sprintf("p%02d", i), -400-i, func(rv *v1alpha1.TakeCarePeakReview) {
				if i%2 == 1 {
					rv.Status.Phase = v1alpha1.RunFailed
				}
			}))
		}
		// Replayed long after its peak, the oldest: the peak's end counts.
		add(d, recordOn("late", -399, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Status.Record.Peak.End = metav1.NewTime(clock0.Add(-900 * day))
		}))
		add(d, ended0("newest", -398, nil, 0, nil))
		// One still running takes no place.
		add(d, recordOn("runs", -397, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning }))
		add(d, recordOn("others", -400, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.CoachRef.Name = otherCoach }))
		s := &Sweeper{Client: d.c, Namespace: ns, Clock: fixedClock(clock0)}
		n, err := s.Sweep(t.Context())
		got := names(d)
		if err != nil || n != 4 || len(got) != 34 || !got["p00"] || !got["p31"] || got["p32"] || got["p33"] || got["late"] || got["others"] || !got["runs"] || !got["newest"] {
			t.Errorf("deleted %d (%v), kept %v", n, err, got)
		}
	})
	t.Run("beside the bound of 200", func(t *testing.T) {
		d := newDesk(t)
		for i := range 33 {
			add(d, recordOn(fmt.Sprintf("p%02d", i), -100-i, nil))
		}
		for i := range 180 {
			add(d, ended0(fmt.Sprintf("r%03d", i), -20, nil, 0, func(rv *v1alpha1.TakeCarePeakReview) {
				rv.CreationTimestamp = metav1.NewTime(clock0.Add(-20*day + time.Duration(i)*time.Minute))
			}))
		}
		n, err := (&Sweeper{Client: d.c, Namespace: ns, Clock: fixedClock(clock0)}).Sweep(t.Context())
		got := names(d)
		if err != nil || n != 13 || !got["p00"] || !got["p31"] || got["p32"] || got["r011"] || !got["r012"] {
			t.Errorf("deleted %d (%v), %d left", n, err, len(got))
		}
	})
}

// A review that holds its record and not its facts collects them again, and
// keeps the record: the API server would refuse the whole write.
func TestARecordIsNotWrittenAgain(t *testing.T) {
	s := fakeStage(t)
	c := s.ready(coachName, nil)
	p := s.over(c.Name)
	s.replays(replayed, c.Name, afterBy)
	began := metav1.NewTime(s.clock.Now().Truncate(time.Second))
	first := &v1alpha1.PastPeakRecord{
		Coach: v1alpha1.PastPeakCoach{Namespace: ns, Kind: v1alpha1.KindTakeCareCoach, Name: c.Name, UID: c.UID}, Peak: v1alpha1.ReviewedPeak{Name: p.Name, Start: p.Start, End: p.End},
		Namespaces: c.Spec.Scope.Namespaces, Level: v1alpha1.LevelApprentice, RecordedAt: metav1.NewTime(began.Add(-time.Minute)),
	}
	s.status(replayed, func(st *v1alpha1.TakeCarePeakReviewStatus) {
		st.Phase, st.StartedAt, st.Record = v1alpha1.RunRunning, &began, first
	})
	s.play()
	rv := s.phase(replayed, v1alpha1.RunCompleted, "")
	if got := rv.Status.Record; got == nil || !got.RecordedAt.Equal(&first.RecordedAt) || len(got.Settings) != 0 || !collected(&rv.Status) {
		t.Errorf("the record was written again: %+v", got)
	}
}

// The agent is given the record of the last peak of the same name, of its
// own Coach only.
func TestTheAgentReadsTheLastRecord(t *testing.T) {
	s := fakeStage(t)
	c := s.ready(coachName, nil)
	name := c.Spec.Peaks[0].Name
	for coach, days := range map[string]int{coachName: -300, otherCoach: -200} {
		x := recordOn("of-"+coach, days, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.CoachRef.Name = coach
			rv.Status.Record.Peak.Name, rv.Status.Record.Coach.Name = name, coach
			rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)}
		})
		st := x.Status
		if err := s.c.Create(t.Context(), x); err != nil {
			t.Fatal(err)
		}
		s.status(x.Name, func(to *v1alpha1.TakeCarePeakReviewStatus) { *to = st })
	}
	s.play()
	s.review("r", coachName, nil)
	s.phase("r", v1alpha1.RunCompleted, "")
	sent, _ := s.engine.seen()
	if len(sent) != 1 {
		t.Fatalf("%d messages", len(sent))
	}
	_, facts, _ := strings.Cut(sent[0].Message, "\nRecord of the last peak of the same name:\n")
	if line, rest, _ := strings.Cut(facts, "\n"); !strings.HasPrefix(line, `{"coach":{`) || !strings.Contains(line, `"name":"coach"`) || !strings.HasPrefix(rest, "</facts>") {
		t.Errorf("the records of the message:\n%s", facts)
	}
}

// The record a review's message carries is the one of the last peak of the
// same name, over when this one starts (spec 19 §9).
func TestTheLastRecordOfAPeak(t *testing.T) {
	named := func(name string, days int, peak v1alpha1.PeakName, change func(*v1alpha1.TakeCarePeakReview)) *v1alpha1.TakeCarePeakReview {
		return recordOn(name, days, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Status.Record.Peak.Name, rv.Status.Record.Coach.Name = peak, name
			if change != nil {
				change(rv)
			}
		})
	}
	now := unitReview("now", func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Status.Peaks = []v1alpha1.ReviewedPeak{{Name: winter, Start: metav1.NewTime(clock0)}, {Name: spring, Start: metav1.NewTime(clock0.Add(90 * day))}}
	})
	h := records{
		now,
		named("same-occurrence", 1, winter, nil),
		named("another-peak", -1, formerPeak, nil),
		named("not-ended", -2, winter, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning }),
		named("older", -370, winter, nil),
		named("last-first-replay", -300, winter, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Status.Record.RecordedAt = metav1.NewTime(clock0.Add(-301 * day))
		}),
		named("last", -300, winter, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunFailed }),
	}
	for i := range h[1:] {
		h[i+1].Status.Record.Namespaces = []v1alpha1.Namespace{shop}
	}
	scope := []v1alpha1.Namespace{shop}
	if got, left := lastRecords(h, now, scope); len(got) != 1 || got[0].Coach.Name != "last" || len(left) != 0 {
		t.Errorf("records %+v, left out %v", got, left)
	}
	// Made when the scope had one namespace more, it is left out, and no older
	// one stands for it; it is given again once the scope has them all, and
	// more. The stored one is whole.
	last := h[len(h)-1].Status.Record
	last.Namespaces = []v1alpha1.Namespace{shop, billing}
	before := last.DeepCopy()
	if got, left := lastRecords(h, now, scope); len(got) != 0 || !slices.Equal(left, []v1alpha1.PeakName{winter}) {
		t.Errorf("a narrower scope: records %+v, left out %v", got, left)
	}
	if got, left := lastRecords(h, now, []v1alpha1.Namespace{ns, billing, shop}); len(got) != 1 || got[0].Coach.Name != "last" || len(left) != 0 {
		t.Errorf("a wider scope: records %+v, left out %v", got, left)
	}
	if d := cmp.Diff(before, last); d != "" {
		t.Errorf("the stored record changed:\n%s", d)
	}
}

// What the agent is told of the last peak is of the Coach's scope today: a
// record that covers more is left out, the ids of the previous review one by
// one, and no name of what left the scope is in the message.
func TestTheMessageFollowsTheScope(t *testing.T) {
	const gone = "payroll"
	for _, tc := range []struct {
		name  string
		scope []v1alpha1.Namespace
		given bool
	}{
		{"narrower", []v1alpha1.Namespace{shop}, false},
		{"wider", []v1alpha1.Namespace{shop, gone, billing}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fakeStage(t)
			c := s.ready(coachName, func(c *v1alpha1.TakeCareCoach) { c.Spec.Scope.Namespaces = tc.scope })
			name := c.Spec.Peaks[0].Name
			before := func(name string, change func(*v1alpha1.TakeCarePeakReview)) {
				t.Helper()
				x := recordOn(name, -300, func(rv *v1alpha1.TakeCarePeakReview) {
					rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)}
					change(rv)
				})
				st := x.Status
				if err := s.c.Create(t.Context(), x); err != nil {
					t.Fatal(err)
				}
				s.status(name, func(to *v1alpha1.TakeCarePeakReviewStatus) { *to = st })
			}
			before("recorded", func(rv *v1alpha1.TakeCarePeakReview) {
				rv.Status.Record.Peak.Name, rv.Status.Record.Namespaces = name, []v1alpha1.Namespace{shop, gone}
				rv.Status.Record.Settings = []v1alpha1.PastPeakSettings{{Namespace: gone, Values: []v1alpha1.PeakFact{{Name: "quotaHard", Value: "4", From: "x"}}}}
			})
			before("earlier", func(rv *v1alpha1.TakeCarePeakReview) {
				rv.Status.Record = nil
				rv.Status.Findings = []v1alpha1.PeakFinding{{ID: "H-MAX/" + string(name) + "/" + gone + "/Deployment/ledger", Peak: name}, {ID: hReq, Peak: name}}
			})
			s.play()
			s.review("r", coachName, nil)
			s.phase("r", v1alpha1.RunCompleted, "")
			sent, _ := s.engine.seen()
			if len(sent) != 1 {
				t.Fatalf("%d messages", len(sent))
			}
			_, earlier, _ := strings.Cut(sent[0].Message, "\nPrevious review of each peak:\n")
			earlier, kept, _ := strings.Cut(earlier, "\nRecord of the last peak of the same name:\n")
			if strings.Contains(earlier, gone) != tc.given || !strings.Contains(earlier, hReq) || strings.Contains(earlier, `"findingsLeftOut":1`) == tc.given {
				t.Errorf("the previous review:\n%s", earlier)
			}
			if strings.Contains(kept, `"namespaces":["shop","`+gone+`"]`) != tc.given || strings.Contains(kept, "the Coach's scope changed since") == tc.given {
				t.Errorf("the records:\n%s", kept)
			}
			if !tc.given && strings.Contains(kept, gone) {
				t.Errorf("the message names what left the scope:\n%s", kept)
			}
		})
	}
}

// A record the API server refuses does not take the review's facts with it,
// for its values as for its size; any other failure of the write does fail
// the review, and nothing of the refusal is logged but its class.
func TestARefusedRecordLeavesTheFacts(t *testing.T) {
	const quoted = "a value it quotes"
	for _, tc := range []struct {
		name    string
		refusal error
		kept    bool
	}{
		{"invalid", apierrors.NewInvalid(v1alpha1.GroupVersion.WithKind("TakeCarePeakReview").GroupKind(), replayed,
			field.ErrorList{field.TooLong(field.NewPath("status", "record"), quoted, 253)}), true},
		{"too large", apierrors.NewInternalError(errors.New("etcdserver: request is too large")), true},
		{"forbidden", apierrors.NewForbidden(v1alpha1.GroupVersion.WithResource("takecarepeakreviews").GroupResource(), replayed, errors.New(quoted)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fakeStage(t)
			c := s.ready(coachName, nil)
			s.over(c.Name)
			s.op = interceptor.NewClient(s.op.(client.WithWatch), interceptor.Funcs{SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if rv, ok := obj.(*v1alpha1.TakeCarePeakReview); ok && rv.Status.Record != nil {
					return tc.refusal
				}
				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			}})
			s.play()
			s.replays(replayed, c.Name, afterBy)
			if !tc.kept {
				s.nothing(s.phase(replayed, v1alpha1.RunFailed, failNotFinished))
				return
			}
			rv := s.phase(replayed, v1alpha1.RunCompleted, "")
			refusedSaid(t, rv, recordRefused)
			if st := rv.Status; st.Record != nil || !collected(&st) || len(st.Peaks) != 1 || len(st.BlindSpots) == 0 {
				t.Errorf("after a refused record, the review holds %+v", st)
			}
			s.halt()
			logs := strings.Join(s.logs, "\n")
			if !strings.Contains(logs, "refused the record of the past peak") || strings.Contains(logs, quoted) {
				t.Errorf("the log:\n%s", logs)
			}
		})
	}
}

func refusedSaid(t *testing.T, rv *v1alpha1.TakeCarePeakReview, reason string) {
	t.Helper()
	cond := meta.FindStatusCondition(rv.Status.Conditions, recordKept)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Message != recordRefused || rv.Status.Reason != reason {
		t.Errorf("condition %+v, reason %q, want %q", cond, rv.Status.Reason, reason)
	}
}

// Every end of the review says that its record was refused, after a restart
// too, and its result is the same.
func TestARefusedRecordIsSaid(t *testing.T) {
	refused := metav1.Condition{Type: recordKept, Status: metav1.ConditionFalse, Reason: "Refused", Message: recordRefused}
	for _, tc := range []struct {
		phase        v1alpha1.RunPhase
		reason, want string
		result       string
	}{
		{v1alpha1.RunCompleted, "", recordRefused, resultCompleted},
		{v1alpha1.RunCompleted, reasonEngine, reasonEngine + "; " + recordRefused, resultFailed},
		{v1alpha1.RunCompleted, coachagent.ErrUnreadable.Error(), coachagent.ErrUnreadable.Error() + "; " + recordRefused, resultUnreadable},
		{v1alpha1.RunFailed, failNotFinished, failNotFinished + "; " + recordRefused, resultFailed},
	} {
		rv := unitReview("r", func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning })
		meta.SetStatusCondition(&rv.Status.Conditions, refused)
		if !requeueResumed(&rv.Status) {
			t.Fatal("not resumed")
		}
		rv.Status.Phase = v1alpha1.RunRunning
		out := v1alpha1.TakeCarePeakReviewStatus{}
		out.Phase, out.Reason = tc.phase, tc.reason
		if !recordOutcome(out, metav1.Now())(&rv.Status) {
			t.Fatal("not ended")
		}
		refusedSaid(t, rv, tc.want)
		if got := resultOf(&rv.Status); got != tc.result {
			t.Errorf("%s %q: result %s, want %s", tc.phase, tc.reason, got, tc.result)
		}
	}
	// The backstop's end too.
	ended := v1alpha1.ReasonAbandoned + ": " + v1alpha1.MessageEndNotRecorded + "; the operator ended it at " + instant(clock0)
	rv := unitReview("r", func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning })
	meta.SetStatusCondition(&rv.Status.Conditions, refused)
	if !abandon(ended, metav1.Now())(&rv.Status) {
		t.Fatal("not abandoned")
	}
	refusedSaid(t, rv, ended+"; "+recordRefused)
	for _, reason := range []string{reasonAgentNotReady, reasonSuspended, reasonCoachUnread, reasonNoTask, reasonSendUnknown, reasonQuestion, reasonEngine} {
		if n := len(reason + "; " + recordRefused); n > maxReason {
			t.Errorf("%q takes %d bytes with the refusal", reason, n)
		}
	}
}

// deadlines are the times left to the calls on the record's objects.
type deadlines struct {
	collect.Caller
	mu   sync.Mutex
	left []time.Duration
}

func (d *deadlines) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	if by, ok := ctx.Deadline(); ok && tool != collect.QueryTool {
		d.mu.Lock()
		d.left = append(d.left, time.Until(by))
		d.mu.Unlock()
	}
	return d.Caller.Call(ctx, ep, tool, args)
}

// The objects of a record have an eighth of the review's timeout.
func TestTheRecordsObjectsHaveTheirShare(t *testing.T) {
	s := fakeStage(t)
	c := s.ready(coachName, func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Timeout = &metav1.Duration{Duration: 80 * time.Second} })
	s.over(c.Name)
	calls := &deadlines{Caller: s.ground}
	s.play(func(w *Runner) { w.Caller = calls })
	s.replays(replayed, c.Name, afterBy)
	s.phase(replayed, v1alpha1.RunCompleted, "")
	s.halt()
	if len(calls.left) == 0 || slices.Max(calls.left) > 10*time.Second || slices.Max(calls.left) < time.Second {
		t.Errorf("the calls on the objects had %v", calls.left)
	}
}
