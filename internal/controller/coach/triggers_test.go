// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/pause"
)

const (
	uidCoach   = types.UID("uid-coach")
	winter     = "winter"
	spring     = "spring"
	autumn     = "autumn"
	declaredBy = v1alpha1.PeakReviewTriggerDeclared
	beforeBy   = v1alpha1.PeakReviewTriggerBefore
	afterBy    = v1alpha1.PeakReviewTriggerAfter
	demandBy   = v1alpha1.PeakReviewTriggerOnDemand
	// The winter peak's next review, at each of its offsets and its replay.
	atWeek   = "winter 168h0m0s"
	atDay    = "winter 24h0m0s"
	atReplay = "winter -"
	// unread is the floor's entry of a winter peak no review covers.
	unread = "winter NotReviewed"
	// uidOther is another Coach's; planted a review that is another
	// object's.
	uidOther = types.UID("uid-other")
	planted  = "planted"
	// uidNext is a review made again under its name; keeps holds a deleted
	// one.
	uidNext = types.UID("uid-next")
	keeps   = "test.example/keep"
)

// desk drives the plan and the status write of one Coach on a fake API,
// at a clock the test sets.
type desk struct {
	t   *testing.T
	c   client.WithWatch
	r   *Reconciler
	rec *kevents.FakeRecorder
	now time.Time
	// ready, reason and paused are what the reconcile found before the
	// plan.
	ready  bool
	reason string
	paused bool
	// refuse is the error of a status write that holds floor lines.
	refuse error
	// behind is how late the API server's clock is.
	behind time.Duration
	n      int
}

func unitCoach(peaks ...v1alpha1.Peak) *v1alpha1.TakeCareCoach {
	c := &v1alpha1.TakeCareCoach{Name: coachName, Namespace: ns, UID: uidCoach, Generation: 1}
	c.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{shop}}
	c.Spec.Peaks = peaks
	c.Spec.Reviews.Before = []metav1.Duration{{Duration: 7 * day}, {Duration: day}}
	c.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: ReasonReady}}
	return c
}

// newDesk starts at clock0 with a Ready Coach that declares peaks.
func newDesk(t *testing.T, peaks ...v1alpha1.Peak) *desk {
	t.Helper()
	d := &desk{t: t, now: clock0, ready: true, rec: kevents.NewFakeRecorder(100)}
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	d.c = fake.NewClientBuilder().WithScheme(scheme).WithObjects(unitCoach(peaks...)).
		WithStatusSubresource(&v1alpha1.TakeCareCoach{}, &v1alpha1.TakeCarePeakReview{}).
		WithInterceptorFuncs(interceptor.Funcs{
			// The API server's part: a UID and a creation time, cut to the
			// second.
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				d.n++
				if obj.GetUID() == "" {
					obj.SetUID(types.UID(fmt.Sprintf("uid-%d", d.n)))
				}
				if at := obj.GetCreationTimestamp(); at.IsZero() {
					obj.SetCreationTimestamp(metav1.NewTime(d.now.Add(-d.behind).Truncate(time.Second)))
				}
				return c.Create(ctx, obj, opts...)
			},
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if coach, ok := obj.(*v1alpha1.TakeCareCoach); ok && d.refuse != nil && len(coach.Status.Floor) > 0 {
					return d.refuse
				}
				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		}).Build()
	d.r = &Reconciler{Client: d.c, Recorder: d.rec, OperatorNamespace: ns}
	return d
}

func (d *desk) coach() *v1alpha1.TakeCareCoach {
	d.t.Helper()
	var c v1alpha1.TakeCareCoach
	if err := d.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: coachName}, &c); err != nil {
		d.t.Fatal(err)
	}
	return &c
}

// edit changes the Coach's spec, which moves its generation.
func (d *desk) edit(change func(*v1alpha1.TakeCareCoach)) {
	d.t.Helper()
	c := d.coach()
	change(c)
	c.Generation++
	if err := d.c.Update(context.Background(), c); err != nil {
		d.t.Fatal(err)
	}
}

// tryTick is one reconcile's plan and status write, after d.now.
func (d *desk) tryTick() (*planned, error) {
	d.t.Helper()
	c := d.coach()
	st := &status{generation: c.Generation, now: d.now, level: v1alpha1.LevelApprentice}
	reason := d.reason
	if reason == "" {
		reason = ReasonReady
	}
	st.set(v1alpha1.ConditionReady, d.ready, reason, "")
	if d.paused {
		st.pause = pause.State{Reason: v1alpha1.ReasonPaused, Since: d.now, Until: d.now.Add(time.Hour)}
	}
	var err error
	if st.plan, err = d.r.plan(context.Background(), c, st); st.plan == nil {
		return nil, err
	}
	return st.plan, errors.Join(err, d.r.writeStatus(context.Background(), c, st))
}

func (d *desk) tick() *planned {
	d.t.Helper()
	p, err := d.tryTick()
	if err != nil {
		d.t.Fatal(err)
	}
	return p
}

// at moves the clock to clock0 plus after, then reconciles.
func (d *desk) at(after time.Duration) *v1alpha1.TakeCareCoach {
	d.t.Helper()
	d.now = clock0.Add(after)
	d.tick()
	return d.coach()
}

// reviews are the reviews that exist, oldest first.
func (d *desk) reviews() []v1alpha1.TakeCarePeakReview {
	d.t.Helper()
	var list v1alpha1.TakeCarePeakReviewList
	if err := d.c.List(context.Background(), &list); err != nil {
		d.t.Fatal(err)
	}
	slices.SortFunc(list.Items, func(a, b v1alpha1.TakeCarePeakReview) int {
		return a.CreationTimestamp.Compare(b.CreationTimestamp.Time)
	})
	return list.Items
}

// said is each review as "<trigger> <peaks>", oldest first.
func (d *desk) said() string {
	d.t.Helper()
	rvs := d.reviews()
	out := make([]string, 0, len(rvs))
	for _, rv := range rvs {
		out = append(out, fmt.Sprintf("%s %v", rv.Spec.Trigger, rv.Spec.Peaks))
	}
	return strings.Join(out, ", ")
}

func (d *desk) want(when, reviews string) {
	d.t.Helper()
	if got := d.said(); got != reviews {
		d.t.Fatalf("%s: reviews %q, want %q", when, got, reviews)
	}
}

// add creates a review that did not come from the triggers.
func (d *desk) add(name string, change func(*v1alpha1.TakeCarePeakReview)) {
	d.t.Helper()
	rv := unitReview(name, change)
	st := rv.Status
	if err := d.c.Create(context.Background(), rv); err != nil {
		d.t.Fatal(err)
	}
	rv.Status = st
	if err := d.c.Status().Update(context.Background(), rv); err != nil {
		d.t.Fatal(err)
	}
}

func unitReview(name string, change func(*v1alpha1.TakeCarePeakReview)) *v1alpha1.TakeCarePeakReview {
	rv := &v1alpha1.TakeCarePeakReview{Name: name, Namespace: ns, UID: types.UID("uid-" + name)}
	rv.Spec = v1alpha1.TakeCarePeakReviewSpec{CoachRef: v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: coachName}, Trigger: demandBy}
	rv.Status.Phase = v1alpha1.RunQueued
	rv.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(unitCoach(), v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareCoach))}
	if change != nil {
		change(rv)
	}
	return rv
}

// end ends the last review: completed with one floor line per peak it
// covers, as the Coach declares it now, or failed.
func (d *desk) end(phase v1alpha1.RunPhase) {
	d.t.Helper()
	rvs := d.reviews()
	rv := &rvs[len(rvs)-1]
	complete(rv, phase, d.now, d.coach().Spec.Peaks, 1)
	if err := d.c.Status().Update(context.Background(), rv); err != nil {
		d.t.Fatal(err)
	}
}

// complete writes a review's end, with n floor lines per peak it is about.
func complete(rv *v1alpha1.TakeCarePeakReview, phase v1alpha1.RunPhase, at time.Time, peaks []v1alpha1.Peak, n int) {
	rv.Status.Phase, rv.Status.StartedAt, rv.Status.CompletedAt = phase, new(metav1.NewTime(at)), new(metav1.NewTime(at))
	if phase != v1alpha1.RunCompleted {
		return
	}
	rv.Status.Plan = &v1alpha1.PeakPlan{}
	for _, p := range peaks {
		if len(rv.Spec.Peaks) > 0 && !slices.Contains(rv.Spec.Peaks, p.Name) {
			continue
		}
		rv.Status.Peaks = append(rv.Status.Peaks, v1alpha1.ReviewedPeak{Name: p.Name, Start: p.Start, End: p.End, LoadPercent: p.LoadPercent, Baseline: collect.Window(collect.Baseline(p, at))})
		for i := range n {
			rv.Status.Plan.Floor = append(rv.Status.Plan.Floor, lineOf(p, fmt.Sprintf("%s-%04d", checkout, i)))
		}
	}
}

// lineOf is a floor line whose window is not the spec's.
func lineOf(p v1alpha1.Peak, workload string) v1alpha1.FloorLine {
	return v1alpha1.FloorLine{
		Peak: p.Name, Workload: v1alpha1.WorkloadRef{Namespace: shop, Kind: v1alpha1.WorkloadDeployment, Name: workload},
		Window:      v1alpha1.PeakWindow{From: p.Start, To: p.End},
		CPURequests: resource.MustParse("7"), CPURequestPerPodMin: resource.MustParse("875m"),
	}
}

func (d *desk) events() []string {
	var out []string
	for {
		select {
		case e := <-d.rec.Events:
			out = append(out, e)
		default:
			return out
		}
	}
}

// ahead is a peak that starts in days and lasts 8 hours.
func ahead(name string, days int) v1alpha1.Peak {
	start := clock0.Add(time.Duration(days) * day)
	return peakAt(name, start, start.Add(8*time.Hour))
}

// entries are the scope-wide entries, as "<peak> <reason>".
func entries(c *v1alpha1.TakeCareCoach) string {
	var out []string
	for _, i := range c.Status.FloorIncomplete {
		if i.Workload == nil {
			out = append(out, string(i.Peak)+" "+string(i.Reason))
		}
	}
	return strings.Join(out, ", ")
}

// A peak declared 60 days ahead gets its immediate review 5 minutes after
// it is declared, and its floor when that review completes: its
// NotReviewed entry lasts no longer (spec 19 §18, criterion 2).
func TestAPeakDeclaredFarAheadIsReviewedAtOnce(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	c := d.at(0)
	if entries(c) != unread || c.Status.PeaksChange == nil || c.Status.ObservedGeneration != c.Generation {
		t.Fatalf("at the declaration: %+v", c.Status)
	}
	if p := d.tick(); p.wake != 5*time.Minute {
		t.Errorf("wakes in %v, want %v", p.wake, 5*time.Minute)
	}
	d.at(5*time.Minute - time.Second)
	d.want("a second early", "")
	c = d.at(5 * time.Minute)
	d.want("5 minutes after", "PeakDeclared [winter]")
	rv := d.reviews()[0]
	owner := metav1.GetControllerOf(&rv)
	if !strings.HasPrefix(rv.Name, "peakdecl-") || len(rv.Name) != len("peakdecl-")+10 || owner == nil || owner.UID != uidCoach ||
		rv.Spec.Level != v1alpha1.LevelApprentice || rv.Spec.Silent {
		t.Errorf("review %+v", rv)
	}
	if c.Status.PeaksChange != nil || c.Status.LastReview != rv.Name || c.Status.PendingTrigger != "" || entries(c) != unread {
		t.Errorf("after the create: %+v", c.Status)
	}
	d.end(v1alpha1.RunCompleted)
	c = d.at(20 * time.Minute)
	if entries(c) != "" || len(c.Status.Floor) != 1 || c.Status.PeaksChange != nil {
		t.Errorf("once completed: %+v", c.Status)
	}
	d.at(time.Hour)
	d.want("an hour later", "PeakDeclared [winter]")
}

// Changes are coalesced (spec 19 §7): 5 minutes after the last one, at
// most 15 after the first however the edits go on, across operator
// restarts. A change of another field is no change of the peaks.
func TestChangesAreCoalesced(t *testing.T) {
	load := func(percent int32) func(*v1alpha1.TakeCareCoach) {
		return func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].LoadPercent = percent }
	}
	margin := func(c *v1alpha1.TakeCareCoach) { c.Spec.Readiness.HeadroomPercent = new(int32(30)) }
	for _, tc := range []struct {
		name string
		// edits are applied at these minutes, each with a reconcile.
		edits map[int]func(*v1alpha1.TakeCareCoach)
		start time.Duration
	}{
		{"no other edit", nil, 5 * time.Minute},
		{"an edit 3 minutes later", map[int]func(*v1alpha1.TakeCareCoach){3: load(300)}, 3*time.Minute + 5*time.Minute},
		{"another field 3 minutes later", map[int]func(*v1alpha1.TakeCareCoach){3: margin}, 5 * time.Minute},
		{"an edit every 4 minutes", map[int]func(*v1alpha1.TakeCareCoach){4: load(300), 8: load(400), 12: load(500)}, 15 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 60))
			d.at(0)
			for m := 1; time.Duration(m)*time.Minute < tc.start; m++ {
				if change := tc.edits[m]; change != nil {
					d.edit(change)
				}
				// Another operator takes over: the change is in the status.
				d.r = &Reconciler{Client: d.c, Recorder: d.rec}
				d.at(time.Duration(m) * time.Minute)
				d.want(fmt.Sprintf("at %d minutes", m), "")
			}
			d.at(tc.start - time.Second)
			d.want("a second early", "")
			d.at(tc.start)
			d.want("at its time", "PeakDeclared [winter]")
		})
	}
}

// A peak that ends while a change waits is no edit: it does not postpone
// the review.
func TestAPeakThatEndsDoesNotPostponeTheReview(t *testing.T) {
	d := newDesk(t, peakAt("now", clock0.Add(-time.Hour), clock0.Add(3*time.Minute)), ahead(winter, 60))
	d.at(0)
	d.at(4 * time.Minute)
	d.at(coalesceLast)
	d.want("5 minutes after", "PeakDeclared [winter]")
}

// A Coach created with 32 future peaks gives 8 reviews of 4 peaks, the
// nearest first, one at a time; a peak declared meanwhile waits for the
// next one, and pendingTrigger says one waits.
func TestImmediateReviewsCoverFourPeaksEach(t *testing.T) {
	peaks := make([]v1alpha1.Peak, 0, v1alpha1.MaxCoachPeaks)
	for i := range v1alpha1.MaxCoachPeaks {
		// Declared the farthest first.
		peaks = append(peaks, ahead(fmt.Sprintf("p%02d", 31-i), 91-i))
	}
	d := newDesk(t, peaks...)
	d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.After = v1alpha1.ReviewAfterNone })
	d.at(0)
	at := coalesceLast
	for i := range 8 {
		c := d.at(at)
		rvs := d.reviews()
		if len(rvs) != i+1 {
			t.Fatalf("%d reviews after %d ended", len(rvs), i)
		}
		want := fmt.Sprintf("[p%02d p%02d p%02d p%02d]", 4*i, 4*i+1, 4*i+2, 4*i+3)
		if got := fmt.Sprint(rvs[i].Spec.Peaks); got != want {
			t.Errorf("review %d covers %s, want %s", i, got, want)
		}
		if waits := c.Status.PendingTrigger == declaredBy; waits != (i < 7) {
			t.Errorf("after review %d: pendingTrigger %q", i, c.Status.PendingTrigger)
		}
		// Still running a minute later: one at a time.
		d.at(at + time.Minute)
		if n := len(d.reviews()); n != i+1 {
			t.Fatalf("%d reviews while one runs", n)
		}
		d.end(v1alpha1.RunCompleted)
		at += 10 * time.Minute
	}
	c := d.at(at)
	if n := len(d.reviews()); n != 8 || len(c.Status.Floor) != 32 || entries(c) != "" {
		t.Errorf("%d reviews, %d lines, entries %q", n, len(c.Status.Floor), entries(c))
	}
}

// An immediate review that failed is not made again by itself and leaves
// the entry; a change of its peak makes a new one, and changing it back
// makes one more, under the next name: the first is taken by the failed
// one.
func TestAFailedImmediateReviewWaitsForAChange(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	d.at(coalesceLast)
	d.end(v1alpha1.RunFailed)
	c := d.at(time.Hour)
	if d.want("an hour after the failure", "PeakDeclared [winter]"); entries(c) != unread || c.Status.PeaksChange != nil {
		t.Errorf("after the failure: %+v", c.Status)
	}
	for i, load := range []int32{300, 200} {
		start := time.Duration(i+2) * time.Hour
		d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].LoadPercent = load })
		d.at(start)
		d.at(start + coalesceLast)
		if n := len(d.reviews()); n != i+2 {
			t.Fatalf("%d reviews after change %d", n, i+1)
		}
		d.end(v1alpha1.RunFailed)
	}
	rvs := d.reviews()
	if rvs[0].Name == rvs[1].Name || rvs[0].Name == rvs[2].Name || len(d.events()) != 0 {
		t.Errorf("names %s, %s, %s", rvs[0].Name, rvs[1].Name, rvs[2].Name)
	}
}

// runningSince makes a review one that was created at t and runs.
func runningSince(t time.Time) func(*v1alpha1.TakeCarePeakReview) {
	return func(rv *v1alpha1.TakeCarePeakReview) {
		rv.CreationTimestamp, rv.Status.Phase = metav1.NewTime(t), v1alpha1.RunRunning
	}
}

// The offsets before a peak and the replay after it (spec 19 §7): each
// reconcile is at a time, and the reviews that exist after it.
func TestOffsetsAndReplay(t *testing.T) {
	// The peak starts in 10 days: its offsets are at 3 and 9 days, its
	// replay at 10 days and 10 hours.
	const replay = 10*day + 10*time.Hour
	type step struct {
		at time.Duration
		do func(*desk)
		// reviews exist after it; next is nextReview, as "<peak> <offset>",
		// and pending the pendingTrigger.
		reviews, next string
		pending       v1alpha1.PeakReviewTrigger
	}
	end := func(d *desk) { d.end(v1alpha1.RunCompleted) }
	const first = "PeakDeclared [winter]"
	for _, tc := range []struct {
		name   string
		change func(*v1alpha1.TakeCareCoach)
		steps  []step
	}{
		{"each offset, then the replay", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{3*day - time.Second, end, first, atWeek, ""},
			{3 * day, nil, first + ", BeforePeak [winter]", atDay, ""},
			{9 * day, end, first + ", BeforePeak [winter], BeforePeak [winter]", atReplay, ""},
			{replay - time.Second, end, first + ", BeforePeak [winter], BeforePeak [winter]", atReplay, ""},
			{replay, nil, first + ", BeforePeak [winter], BeforePeak [winter], AfterPeak [winter]", "", ""},
			{replay + day, end, first + ", BeforePeak [winter], BeforePeak [winter], AfterPeak [winter]", "", ""},
		}},
		{"no replay", func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.After = v1alpha1.ReviewAfterNone }, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{9 * day, end, first + ", BeforePeak [winter]", "", ""},
			{replay, end, first + ", BeforePeak [winter]", "", ""},
		}},
		{"24h and 1440m are one offset", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Reviews.Before = []metav1.Duration{{Duration: 24 * time.Hour}, {Duration: 1440 * time.Minute}}
		}, []step{
			{coalesceLast, nil, first, atDay, ""},
			{9 * day, end, first + ", BeforePeak [winter]", atReplay, ""},
			{9*day + time.Hour, end, first + ", BeforePeak [winter]", atReplay, ""},
		}},
		{"a due offset waits for the running review", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{3 * day, nil, first, atWeek, beforeBy},
			{4 * day, nil, first, atWeek, beforeBy},
			{5 * day, end, first + ", BeforePeak [winter]", atDay, ""},
		}},
		{"the offsets that pile up give one review, the last", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{9*day + time.Hour, nil, first, atDay, beforeBy},
			{9*day + 2*time.Hour, end, first + ", BeforePeak [winter]", atReplay, ""},
			{9*day + 3*time.Hour, end, first + ", BeforePeak [winter]", atReplay, ""},
		}},
		{"an offset a review made since covers is given by it", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{3 * day, func(d *desk) {
				d.end(v1alpha1.RunCompleted)
				d.add("by-hand", runningSince(clock0.Add(3*day)))
			}, first + ", OnDemand []", atWeek, beforeBy},
			{4 * day, end, first + ", OnDemand []", atDay, ""},
		}},
		{"an offset waits for a review made since, and is due if it fails", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{3 * day, func(d *desk) {
				d.end(v1alpha1.RunCompleted)
				d.add("by-hand", runningSince(clock0.Add(3*day)))
			}, first + ", OnDemand []", atWeek, beforeBy},
			{4 * day, func(d *desk) { d.end(v1alpha1.RunFailed) }, first + ", OnDemand [], BeforePeak [winter]", atDay, ""},
		}},
		{"a silent review gives no offset", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{3 * day, func(d *desk) {
				d.end(v1alpha1.RunCompleted)
				d.add("bench", func(rv *v1alpha1.TakeCarePeakReview) {
					runningSince(clock0.Add(3 * day))(rv)
					rv.Spec.Silent = true
				})
			}, first + ", OnDemand []", atWeek, beforeBy},
			{4 * day, end, first + ", OnDemand [], BeforePeak [winter]", atDay, ""},
		}},
		{"an offset past at the declaration is skipped", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Peaks = []v1alpha1.Peak{ahead(winter, 3)}
		}, []step{
			{0, nil, "", atDay, ""},
			{coalesceLast, nil, first, atDay, ""},
			{time.Hour, end, first, atDay, ""},
			{2 * day, nil, first + ", BeforePeak [winter]", atReplay, ""},
		}},
		{"while paused a due offset is skipped, the next one planned", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{3 * day, func(d *desk) { end(d); d.paused = true }, first, atDay, ""},
			{4 * day, func(d *desk) { d.paused = false }, first, atDay, ""},
			{9 * day, nil, first + ", BeforePeak [winter]", atReplay, ""},
		}},
		{"a Coach not Ready keeps what is due", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{3 * day, func(d *desk) { end(d); d.ready, d.reason = false, ReasonNotReady }, first, atWeek, beforeBy},
			{4 * day, func(d *desk) { d.ready, d.reason = true, "" }, first, atWeek, beforeBy},
			// Ready in its stored status too, which the runner reads.
			{4*day + time.Second, nil, first + ", BeforePeak [winter]", atDay, ""},
		}},
		{"an offset stays due behind an immediate review, which gives it", nil, []step{
			{coalesceLast, func(d *desk) { d.ready, d.reason = false, ReasonNotReady }, "", atWeek, declaredBy},
			{3 * day, nil, "", atWeek, declaredBy},
			{4 * day, func(d *desk) { d.ready, d.reason = true, "" }, "", atWeek, declaredBy},
			{4*day + time.Second, nil, first, atWeek, beforeBy},
			{4*day + time.Minute, nil, first, atWeek, beforeBy},
			{5 * day, end, first, atDay, ""},
		}},
		{"an offset stays due behind an immediate review, and is made if it fails", nil, []step{
			{coalesceLast, func(d *desk) { d.ready, d.reason = false, ReasonNotReady }, "", atWeek, declaredBy},
			{3 * day, func(d *desk) { d.ready, d.reason = true, "" }, "", atWeek, declaredBy},
			{3*day + time.Second, nil, first, atWeek, beforeBy},
			{4 * day, func(d *desk) { d.end(v1alpha1.RunFailed) }, first + ", BeforePeak [winter]", atDay, ""},
		}},
		{"an offset stays due while a change is coalesced", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{3*day - time.Minute, func(d *desk) { end(d); d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].LoadPercent = 300 }) }, first, atWeek, ""},
			{3 * day, nil, first, atWeek, beforeBy},
			{3*day + 4*time.Minute, nil, first + ", PeakDeclared [winter]", atWeek, beforeBy},
			{4 * day, func(d *desk) { d.end(v1alpha1.RunFailed) }, first + ", PeakDeclared [winter], BeforePeak [winter]", atDay, ""},
		}},
		{"an offset behind an immediate review is skipped by a pause", nil, []step{
			{coalesceLast, func(d *desk) { d.ready, d.reason = false, ReasonNotReady }, "", atWeek, declaredBy},
			{3 * day, nil, "", atWeek, declaredBy},
			{4 * day, func(d *desk) { d.ready, d.reason, d.paused = true, "", true }, "", atDay, ""},
			{5 * day, func(d *desk) { d.paused = false }, first, atDay, ""},
			{6 * day, func(d *desk) { d.end(v1alpha1.RunFailed) }, first, atDay, ""},
		}},
		{"a suspended Coach plans nothing, and starts again from its return", nil, []step{
			{coalesceLast, nil, first, atWeek, ""},
			{2 * day, func(d *desk) { end(d); d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Suspend = true }) }, first, "", ""},
			{4 * day, func(d *desk) { d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Suspend = false }) }, first, atDay, ""},
			{5 * day, nil, first, atDay, ""},
		}},
		{"a scope that overlaps another's plans nothing", nil, []step{
			{coalesceLast, func(d *desk) { d.ready, d.reason = false, v1alpha1.ReasonScopeOverlap }, "", "", ""},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 10))
			if tc.change != nil {
				d.edit(tc.change)
			}
			d.at(0)
			for _, s := range tc.steps {
				d.now = clock0.Add(s.at)
				if s.do != nil {
					s.do(d)
				}
				c := d.at(s.at)
				d.want(fmt.Sprintf("at %v", s.at), s.reviews)
				next := ""
				if n := c.Status.NextReview; n != nil {
					next = string(n.Peak) + " -"
					if n.Offset != nil {
						next = string(n.Peak) + " " + n.Offset.Duration.String()
					}
				}
				if next != s.next || (next == "") != (c.Status.NextReviewTime == nil) || c.Status.PendingTrigger != s.pending {
					t.Errorf("at %v: next %q (%v), pending %q; want %q, %q", s.at, next, c.Status.NextReviewTime, c.Status.PendingTrigger, s.next, s.pending)
				}
			}
			for _, e := range d.events() {
				if strings.Contains(e, ReasonReviewNameTaken) || strings.Contains(e, ReasonFloorTooLarge) {
					t.Errorf("event %s", e)
				}
			}
		})
	}
}

// A peak declared once its replay's time has passed has no automatic
// replay, on demand only, even while an older due review waits; one whose
// replay is still to come has it.
func TestAPeakDeclaredTooLateHasNoReplay(t *testing.T) {
	d := newDesk(t, ahead(winter, 10))
	d.at(0)
	d.at(coalesceLast)
	// The offset at 3 days waits for the review that still runs.
	d.at(4 * day)
	d.edit(func(c *v1alpha1.TakeCareCoach) {
		old, recent := clock0.Add(4*day-6*time.Hour), clock0.Add(4*day-time.Hour)
		c.Spec.Peaks = append(c.Spec.Peaks, peakAt("late", old.Add(-time.Hour), old), peakAt("recent", recent.Add(-time.Hour), recent))
	})
	d.at(4*day + time.Minute)
	d.end(v1alpha1.RunCompleted)
	for i := range 6 {
		d.at(4*day + time.Duration(i+1)*2*time.Hour)
		d.end(v1alpha1.RunCompleted)
	}
	d.want("half a day later", "PeakDeclared [winter], BeforePeak [winter], AfterPeak [recent]")
}

// A replay is never due before its last samples are there, as the collector
// counts it: it is made once, and would see nothing (spec 19 §7).
func TestAReplayWaitsForItsLastSamples(t *testing.T) {
	c := unitCoach(ahead(winter, 10))
	end := c.Spec.Peaks[0].End.Time
	c.Spec.Reviews.Before = nil
	for after, want := range map[string]time.Duration{"": 2 * time.Hour, "0s": collect.Settle, "4m59s": collect.Settle, "5m": collect.Settle, "5m1s": collect.Settle + time.Second, "3h": 3 * time.Hour} {
		c.Spec.Reviews.After = after
		got := offsets(c, clock0)
		if len(got) != 1 || got[0].trigger != afterBy || !got[0].at.Equal(end.Add(want)) {
			t.Errorf("after %q: %+v, want %v after the end", after, got, want)
		}
	}
}

// A past peak moved or removed before its replay was made loses it: an event
// says so, once. A change that keeps a replay, or comes when none is owed,
// says nothing (spec 19 §5.1).
func TestAPeakMovedBeforeItsReplay(t *testing.T) {
	// The peak ends at 10 days and 8 hours, its replay is 2 hours later.
	const end = 10*day + 8*time.Hour
	move := func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = []v1alpha1.Peak{ahead(winter, 375)} }
	rename := func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].Name = "winter-again" }
	edit := func(change func(*v1alpha1.TakeCareCoach)) func(*desk) { return func(d *desk) { d.edit(change) } }
	for _, tc := range []struct {
		name string
		at   time.Duration
		do   func(*desk)
		lost bool
	}{
		{"moved an hour after its end", end + time.Hour, edit(move), true},
		{"removed", end + time.Hour, edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = []v1alpha1.Peak{ahead(spring, 90)} }), true},
		{"moved while its replay waits for another review", end + 3*time.Hour, func(d *desk) {
			d.add("by-hand", runningSince(d.now))
			d.at(end + 2*time.Hour)
			d.now = clock0.Add(end + 3*time.Hour)
			d.edit(move)
		}, true},
		{"nothing changed", end + time.Hour, func(*desk) {}, false},
		{"moved before its end", end - time.Hour, edit(move), false},
		{"moved once replayed", end + 3*time.Hour, func(d *desk) { d.at(end + 2*time.Hour); d.edit(move) }, false},
		{"the next one declared beside it", end + time.Hour, edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = append(c.Spec.Peaks, ahead("next-winter", 375)) }), false},
		{"its end corrected, replayed still", end + time.Hour, edit(func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Peaks[0].End = metav1.NewTime(clock0.Add(end - 30*time.Minute))
		}), false},
		{"its end corrected, its replay's time past", end + time.Hour, edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].End = metav1.NewTime(clock0.Add(end - 3*time.Hour)) }), true},
		{"the event runs over, replayed later", end + 5*time.Minute, edit(func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Peaks[0].End = metav1.NewTime(clock0.Add(end + 90*time.Minute))
		}), false},
		{"moved to start at its old end", end + 5*time.Minute, edit(func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Peaks[0].Start, c.Spec.Peaks[0].End = c.Spec.Peaks[0].End, metav1.NewTime(clock0.Add(end+90*time.Minute))
		}), true},
		{"renamed, replayed under the new name", end + 5*time.Minute, edit(rename), false},
		{"renamed and moved", end + 5*time.Minute, edit(func(c *v1alpha1.TakeCareCoach) { move(c); rename(c) }), true},
		{"renamed, its replay's time past", end + 3*time.Hour, func(d *desk) {
			d.add("by-hand", runningSince(d.now))
			d.at(end + 2*time.Hour)
			d.now = clock0.Add(end + 3*time.Hour)
			d.edit(rename)
		}, true},
		{"no replay asked for", end + time.Hour, edit(func(c *v1alpha1.TakeCareCoach) { move(c); c.Spec.Reviews.After = v1alpha1.ReviewAfterNone }), false},
		{"its replay skipped by a pause", end + 4*time.Hour, func(d *desk) {
			d.paused = true
			d.at(end + 3*time.Hour)
			d.paused = false
			d.edit(move)
		}, false},
		{"its replay skipped by a pause, another peak to come", end + 4*time.Hour, func(d *desk) {
			d.paused = true
			d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = append(c.Spec.Peaks, ahead(spring, 90)) })
			if c := d.at(end + 3*time.Hour); c.Status.NextReviewTime == nil {
				d.t.Error("nothing is planned for the other peak")
			}
			d.paused = false
			d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0] = ahead(winter, 375) })
		}, false},
		{"moved while the Coach is suspended", end + time.Hour, edit(func(c *v1alpha1.TakeCareCoach) { move(c); c.Spec.Suspend = true }), false},
		{"another operator since", end + time.Hour, func(d *desk) { d.r = &Reconciler{Client: d.c, Recorder: d.rec, OperatorNamespace: ns}; d.edit(move) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 10))
			d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Before = []metav1.Duration{{Duration: day}} })
			d.at(0)
			d.at(coalesceLast)
			d.end(v1alpha1.RunCompleted)
			d.at(9 * day)
			d.end(v1alpha1.RunCompleted)
			d.at(end - 2*time.Hour)
			if tc.at > end {
				d.at(end + time.Minute)
			}
			d.events()
			d.now = clock0.Add(tc.at)
			tc.do(d)
			d.at(tc.at)
			d.at(tc.at + time.Second)
			var said []string
			for _, e := range d.events() {
				if strings.Contains(e, ReasonReplayLost) {
					said = append(said, e)
				}
			}
			if want := map[bool]int{true: 1}[tc.lost]; len(said) != want || tc.lost && !strings.Contains(said[0], "the peak winter, which ended at "+instant(clock0.Add(end))) {
				t.Errorf("events %q", said)
			}
		})
	}
}

// A replay the cache does not show yet was made: no event says it is lost.
func TestAReplayTheCacheMissesIsNotLost(t *testing.T) {
	const end = 10*day + 8*time.Hour
	d := newDesk(t, ahead(winter, 10))
	d.at(0)
	d.at(coalesceLast)
	d.end(v1alpha1.RunCompleted)
	d.at(end + time.Minute)
	d.end(v1alpha1.RunCompleted)
	before := d.coach().Status
	d.at(end + 2*time.Hour)
	if !strings.Contains(d.said(), "AfterPeak [winter]") {
		t.Fatalf("reviews %q", d.said())
	}
	d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = []v1alpha1.Peak{ahead(winter, 375)} })
	c := d.coach()
	c.Status = before
	d.r.Reader = d.c
	d.r.Client = interceptor.NewClient(d.c, interceptor.Funcs{List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return nil }})
	if lost, err := d.r.lostReplays(context.Background(), c, nil, d.now); err != nil || len(lost) != 0 {
		t.Errorf("lost %v, %v", lost, err)
	}
}

// A change of a peak while a person's pause is honored is not lost: its
// immediate review starts at the pause's end, not before.
func TestAChangeWaitsForThePauseToEnd(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.paused = true
	d.at(0)
	c := d.at(time.Hour)
	if d.want("while paused", ""); c.Status.PeaksChange == nil {
		t.Error("the change is lost")
	}
	d.paused = false
	d.at(2 * time.Hour)
	d.want("after the pause", "PeakDeclared [winter]")
}

// An on-demand review that waits does not hold the triggers back: the
// automatic reviews go first.
func TestAnOnDemandReviewThatWaitsHoldsNoTrigger(t *testing.T) {
	for _, phase := range []v1alpha1.RunPhase{"", v1alpha1.RunQueued} {
		d := newDesk(t, ahead(winter, 60))
		d.at(0)
		d.add("by-hand", func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Status.Phase, rv.CreationTimestamp = phase, metav1.NewTime(clock0)
		})
		c := d.at(coalesceLast)
		if d.want("phase "+string(phase), "OnDemand [], PeakDeclared [winter]"); c.Status.PendingTrigger != "" {
			t.Errorf("pendingTrigger %q", c.Status.PendingTrigger)
		}
	}
}

// One that runs holds them back until it ends.
func TestAnOnDemandReviewThatRunsHoldsTheTriggers(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	d.add("by-hand", func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Spec.Silent, rv.Status.Phase = true, v1alpha1.RunRunning
	})
	c := d.at(time.Hour)
	if d.want("while it runs", "OnDemand []"); c.Status.PendingTrigger != declaredBy {
		t.Errorf("pendingTrigger %q", c.Status.PendingTrigger)
	}
	d.end(v1alpha1.RunCompleted)
	c = d.at(2 * time.Hour)
	if d.want("once it ended", "OnDemand [], PeakDeclared [winter]"); c.Status.PendingTrigger != "" {
		t.Errorf("pendingTrigger %q", c.Status.PendingTrigger)
	}
}

// A review the cache does not show yet holds the triggers back: it is read
// live before a create.
func TestAReviewTheCacheMisses(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	d.add("by-hand", func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning })
	d.r.Reader = d.c
	d.r.Client = interceptor.NewClient(d.c, interceptor.Funcs{List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return nil }})
	c := d.at(time.Hour)
	if d.want("while it runs", "OnDemand []"); c.Status.PendingTrigger != declaredBy {
		t.Errorf("pendingTrigger %q", c.Status.PendingTrigger)
	}
}

// An object that has a review's name: the same review is the
// deduplication, anything else is left alone, with a Warning on the Coach
// and the next name tried, a bounded number of times (spec 19 §7).
func TestAReviewNameAlreadyTaken(t *testing.T) {
	c := unitCoach(ahead(winter, 60))
	want := declared(c.Spec.Peaks, time.Time{})
	own := func(rv *v1alpha1.TakeCarePeakReview) {
		*rv = *newReview(c, v1alpha1.LevelApprentice, rv.Name, want)
		rv.UID = "uid-taken"
		// Ended, so that it holds nothing back, and failed: it covers
		// nothing.
		rv.Status.Phase, rv.Status.StartedAt = v1alpha1.RunFailed, new(metav1.NewTime(clock0))
	}
	for _, tc := range []struct {
		name   string
		change func(*v1alpha1.TakeCarePeakReview)
		taken  int
		// index of the name the review gets, -1 for none created.
		index int
		event bool
	}{
		{"by the review itself", own, 1, -1, false},
		{"by a review with no owner", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.OwnerReferences = nil }, 1, 1, true},
		{"by a review of an earlier Coach of that name", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.OwnerReferences[0].UID = "uid-earlier" }, 1, 1, true},
		{"by a review of another trigger", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.Spec.Trigger = demandBy }, 1, 1, true},
		{"by a review of other peaks", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.Spec.Peaks = []v1alpha1.PeakName{spring} }, 1, 1, true},
		{"by a silent review", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.Spec.Silent = true }, 1, 1, true},
		{"by a review at another level", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.Spec.Level = v1alpha1.LevelExpert }, 1, 1, true},
		{"by a review that never started", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.Status.StartedAt = nil }, 1, 1, true},
		{"by a review of another Coach", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.Spec.CoachRef.Name = otherCoach }, 1, 1, true},
		{"the first four names", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.Spec.Silent = true }, nameTries - 1, nameTries - 1, true},
		{"every name", func(rv *v1alpha1.TakeCarePeakReview) { own(rv); rv.Spec.Silent = true }, nameTries, -1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t, c.Spec.Peaks...)
			d.at(0)
			for i := range tc.taken {
				d.add(want.name(uidCoach, i), func(rv *v1alpha1.TakeCarePeakReview) {
					tc.change(rv)
					rv.UID = types.UID(fmt.Sprintf("uid-taken-%d", i))
				})
			}
			before := d.reviews()
			// The create, as a reconcile whose cache shows no review.
			got, err := d.r.create(context.Background(), d.coach(), nil, v1alpha1.LevelApprentice, want)
			after := d.reviews()
			switch {
			case tc.index >= 0:
				if err != nil || got.Name != want.name(uidCoach, tc.index) || len(after) != tc.taken+1 {
					t.Errorf("created %v (%v), %d reviews", got, err, len(after))
				}
			case tc.event:
				if !errors.Is(err, errNamesTaken) || len(after) != tc.taken {
					t.Errorf("err %v, %d reviews", err, len(after))
				}
			default:
				if err != nil || got.UID != before[0].UID || len(after) != 1 {
					t.Errorf("got %v (%v), %d reviews", got, err, len(after))
				}
			}
			for _, b := range before {
				i := slices.IndexFunc(after, func(a v1alpha1.TakeCarePeakReview) bool { return a.Name == b.Name })
				if i < 0 || after[i].ResourceVersion != b.ResourceVersion {
					t.Errorf("%s was written", b.Name)
				}
			}
			e := d.events()
			if tc.event != (len(e) == 1) || tc.event && !strings.HasPrefix(e[0], "Warning "+ReasonReviewNameTaken) {
				t.Errorf("events %v", e)
			}
		})
	}
	// The whole reconcile, every name taken: the review stays due, looked
	// at again a minute later, said once.
	d := newDesk(t, c.Spec.Peaks...)
	d.at(0)
	for i := range nameTries {
		d.add(want.name(uidCoach, i), func(rv *v1alpha1.TakeCarePeakReview) {
			own(rv)
			rv.UID, rv.Spec.Silent = types.UID(fmt.Sprintf("uid-taken-%d", i)), true
		})
	}
	for range 2 {
		d.now = clock0.Add(coalesceLast)
		p := d.tick()
		if p.pending != declaredBy || p.wake != namesRetry || p.change == nil {
			t.Errorf("pending %q, wake %v, change %v", p.pending, p.wake, p.change)
		}
	}
	if e := d.events(); len(e) != 1 {
		t.Errorf("events %v", e)
	}
}

// A review that cannot be created stays due, and the status is written all
// the same, with the error returned.
func TestACreateThatFailsKeepsTheReviewDue(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	d.now = clock0.Add(coalesceLast)
	d.r.Client = interceptor.NewClient(d.c, interceptor.Funcs{Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
		return errors.New("no answer")
	}})
	if _, err := d.tryTick(); err == nil || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("err %v", err)
	}
	if c := d.coach(); c.Status.PendingTrigger != declaredBy || c.Status.PeaksChange == nil || c.Status.ObservedGeneration != c.Generation {
		t.Errorf("status %+v", c.Status)
	}
	d.r.Client = d.c
	d.tick()
	d.want("once the API answers", "PeakDeclared [winter]")
}

// An error on the way to the immediate review loses no offset it holds
// back: the reviews not read live, or the create refused.
func TestAnErrorKeepsTheOffsetDue(t *testing.T) {
	noAnswer := errors.New("no answer")
	for name, funcs := range map[string]interceptor.Funcs{
		"the live read": {List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return noAnswer
		}},
		"the create": {Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error { return noAnswer }},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 10))
			d.at(0)
			broken := interceptor.NewClient(d.c, funcs)
			if d.r.Reader = broken; funcs.Create != nil {
				d.r.Client, d.r.Reader = broken, nil
			}
			for range 2 {
				d.now = clock0.Add(3 * day)
				if _, err := d.tryTick(); !errors.Is(err, noAnswer) {
					t.Fatalf("err %v", err)
				}
				if c := d.coach(); !c.Status.NextReviewTime.Equal(new(metav1.NewTime(d.now))) || c.Status.PendingTrigger != declaredBy {
					t.Errorf("next %v, pending %q", c.Status.NextReviewTime, c.Status.PendingTrigger)
				}
			}
		})
	}
}
