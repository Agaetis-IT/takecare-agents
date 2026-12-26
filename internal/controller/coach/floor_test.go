// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// ended0 is a completed review of peaks, n lines each, ended after days.
func ended0(name string, days int, peaks []v1alpha1.Peak, n int, change func(*v1alpha1.TakeCarePeakReview)) *v1alpha1.TakeCarePeakReview {
	at := clock0.Add(time.Duration(days) * day)
	return unitReview(name, func(rv *v1alpha1.TakeCarePeakReview) {
		rv.CreationTimestamp = metav1.NewTime(at)
		complete(rv, v1alpha1.RunCompleted, at, peaks, n)
		if change != nil {
			change(rv)
		}
	})
}

// The floor of a peak comes from the newest completed, non-silent review
// covering it as it is declared now (spec 19 §8).
func TestTheFloorComesFromTheCoveringReview(t *testing.T) {
	w, s := ahead(winter, 60), ahead(spring, 90)
	both := []v1alpha1.Peak{w, s}
	trigger := func(tr v1alpha1.PeakReviewTrigger, peaks ...v1alpha1.PeakName) func(*v1alpha1.TakeCarePeakReview) {
		return func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Trigger, rv.Spec.Peaks = tr, peaks }
	}
	moved := w
	moved.LoadPercent = 900
	for _, tc := range []struct {
		name    string
		reviews []*v1alpha1.TakeCarePeakReview
		// lines is how many the winter peak has, entries the scope-wide
		// ones.
		lines   int
		entries string
	}{
		{"none", nil, 0, unread + ", spring NotReviewed"},
		{"the newest one", []*v1alpha1.TakeCarePeakReview{ended0("old", 1, both, 1, nil), ended0("new", 2, both, 2, nil)}, 2, ""},
		{"a replay is newer", []*v1alpha1.TakeCarePeakReview{ended0("old", 1, both, 1, nil), ended0("new", 2, both, 2, trigger(afterBy, winter))}, 1, ""},
		{"a review of another peak is newer", []*v1alpha1.TakeCarePeakReview{ended0("old", 1, both, 1, nil), ended0("new", 2, both[1:], 2, trigger(beforeBy, spring))}, 1, ""},
		{"a silent one is newer", []*v1alpha1.TakeCarePeakReview{ended0("old", 1, both, 1, nil), ended0("new", 2, both, 2, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Silent = true })}, 1, ""},
		{"a failed one is newer", []*v1alpha1.TakeCarePeakReview{ended0("old", 1, both, 1, nil), ended0("new", 2, both, 2, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunFailed })}, 1, ""},
		{"one with no Plan is newer", []*v1alpha1.TakeCarePeakReview{ended0("old", 1, both, 1, nil), ended0("new", 2, both, 2, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Plan = nil })}, 1, ""},
		{"another Coach's", []*v1alpha1.TakeCarePeakReview{ended0("new", 2, both, 2, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.CoachRef.Name = otherCoach })}, 0, unread + ", spring NotReviewed"},
		{"an earlier Coach's of that name", []*v1alpha1.TakeCarePeakReview{ended0("new", 2, both, 2, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.OwnerReferences = []metav1.OwnerReference{{Name: coachName, UID: "uid-earlier", Controller: new(true)}}
		})}, 0, unread + ", spring NotReviewed"},
		{"the peak changed since", []*v1alpha1.TakeCarePeakReview{ended0("old", 1, []v1alpha1.Peak{moved, s}, 1, nil)}, 0, "winter PeakChanged"},
		{"the peak changed and changed back", []*v1alpha1.TakeCarePeakReview{ended0("old", 1, both, 1, nil), ended0("new", 2, []v1alpha1.Peak{moved}, 2, trigger(declaredBy, winter))}, 1, ""},
		{"nobody's", []*v1alpha1.TakeCarePeakReview{ended0("new", 2, both, 2, func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = nil })}, 0, unread + ", spring NotReviewed"},
		{"the newest says nothing of the peaks", []*v1alpha1.TakeCarePeakReview{ended0("old", 1, both, 1, nil), ended0("new", 2, both, 0, nil)}, 0, "winter ProjectionBlind, spring ProjectionBlind"},
		{"the only one has no Plan", []*v1alpha1.TakeCarePeakReview{ended0("new", 2, both, 2, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Plan = nil })}, 0, unread + ", spring NotReviewed"},
		{"a peak the review never read", []*v1alpha1.TakeCarePeakReview{ended0("new", 2, both[1:], 2, nil)}, 0, unread},
		{"the newest is the last created, not the last ended", []*v1alpha1.TakeCarePeakReview{
			ended0("old", 1, both, 1, func(rv *v1alpha1.TakeCarePeakReview) {
				rv.Status.CompletedAt = new(metav1.NewTime(clock0.Add(2*day + time.Hour)))
			}),
			ended0("new", 2, both, 2, nil),
		}, 2, ""},
		{"created together, the first name", []*v1alpha1.TakeCarePeakReview{ended0("b", 2, both, 2, nil), ended0("a", 2, both, 1, nil)}, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := unitCoach(s, w)
			var items []v1alpha1.TakeCarePeakReview
			for _, rv := range tc.reviews {
				items = append(items, *rv)
			}
			f := fill(c, recordsOf(items, c), clock0.Add(3*day))
			lines := 0
			for _, l := range f.lines {
				if l.Peak == winter {
					lines++
				}
			}
			c.Status.FloorIncomplete = f.incomplete
			if lines != tc.lines || entries(c) != tc.entries {
				t.Errorf("%d lines, entries %q; want %d, %q", lines, entries(c), tc.lines, tc.entries)
			}
		})
	}
}

// Each part of a peak's definition drops its floor when it changes, until
// the next review; the windows follow the warmup with no new review, and a
// peak that ended leaves the floor.
func TestTheFloorFollowsTheSpec(t *testing.T) {
	reviewed := func(t *testing.T) *desk {
		d := newDesk(t, ahead(winter, 60))
		d.at(0)
		d.at(coalesceLast)
		d.end(v1alpha1.RunCompleted)
		if c := d.at(time.Hour); len(c.Status.Floor) != 1 {
			t.Fatalf("floor %+v", c.Status.Floor)
		}
		return d
	}
	for name, change := range map[string]func(*v1alpha1.Peak){
		"start":    func(p *v1alpha1.Peak) { p.Start = metav1.NewTime(p.Start.Add(time.Hour)) },
		"end":      func(p *v1alpha1.Peak) { p.End = metav1.NewTime(p.End.Add(time.Hour)) },
		"load":     func(p *v1alpha1.Peak) { p.LoadPercent = 300 },
		"baseline": func(p *v1alpha1.Peak) { *p = withBaseline(*p, clock0.Add(-2*day), clock0.Add(-day)) },
	} {
		t.Run(name, func(t *testing.T) {
			d := reviewed(t)
			d.edit(func(c *v1alpha1.TakeCareCoach) { change(&c.Spec.Peaks[0]) })
			c := d.at(2 * time.Hour)
			if len(c.Status.Floor) != 0 || entries(c) != "winter PeakChanged" || c.Status.ObservedGeneration != c.Generation {
				t.Fatalf("after the change: %+v", c.Status)
			}
			d.at(2*time.Hour + coalesceLast)
			d.want("after the change", "PeakDeclared [winter], PeakDeclared [winter]")
			d.end(v1alpha1.RunCompleted)
			if c := d.at(3 * time.Hour); len(c.Status.Floor) != 1 || entries(c) != "" {
				t.Errorf("after its review: %+v", c.Status)
			}
		})
	}
	t.Run("warmup", func(t *testing.T) {
		d := reviewed(t)
		start := d.coach().Spec.Peaks[0].Start
		if from := d.coach().Status.Floor[0].Window.From; !from.Time.Equal(start.Add(-defaultWarmup)) {
			t.Errorf("window from %v, want an hour before %v", from, start)
		}
		d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Readiness.Warmup = &metav1.Duration{Duration: 3 * time.Hour} })
		c := d.at(2 * time.Hour)
		if from := c.Status.Floor[0].Window.From; !from.Time.Equal(start.Add(-3 * time.Hour)) {
			t.Errorf("window from %v, want 3 hours before %v", from, start)
		}
		d.at(3 * time.Hour)
		d.want("after the warmup changed", "PeakDeclared [winter]")
	})
	t.Run("its end", func(t *testing.T) {
		d := reviewed(t)
		d.r.Client = d.c
		end := 60*day + 8*time.Hour
		d.edit(func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Reviews.Before = []metav1.Duration{{Duration: time.Hour}}
			c.Spec.Reviews.After = v1alpha1.ReviewAfterNone
		})
		d.at(60 * day)
		d.end(v1alpha1.RunCompleted)
		d.now = clock0.Add(end - time.Second)
		if p := d.tick(); len(p.floor.lines) != 1 || p.wake != time.Second {
			t.Errorf("a second before its end: %d lines, wakes in %v", len(p.floor.lines), p.wake)
		}
		if c := d.at(end); len(c.Status.Floor)+len(c.Status.FloorIncomplete) != 0 {
			t.Errorf("at its end: %+v", c.Status)
		}
	})
}

// A peak PeaksValid refuses keeps its NotReviewed entry, plans nothing, and
// gets its immediate review once it is valid.
func TestAnInvalidPeakWaits(t *testing.T) {
	d := newDesk(t, withBaseline(ahead(winter, 60), clock0.Add(-day), clock0.Add(day)))
	c := d.at(time.Hour)
	if d.want("while its baseline runs", ""); entries(c) != unread || c.Status.NextReview != nil || c.Status.PeaksChange != nil {
		t.Errorf("while its baseline runs: %+v", c.Status)
	}
	d.at(day + time.Second)
	d.at(day + time.Second + coalesceLast)
	d.want("once it is valid", "PeakDeclared [winter]")
}

// floorBytes is the serialized size of what MaxFloorBytes bounds.
func floorBytes(t *testing.T, f floor) int {
	t.Helper()
	n := 0
	for _, v := range []any{f.lines, f.incomplete} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		n += len(b)
	}
	return n
}

// The status's bounds (spec 19 §6.3): 1,000 lines in all, floor lines and
// per-workload entries alike, the nearest peak first; a peak that would
// pass them has one scope-wide entry, and a later one that fits keeps its
// lines.
func TestTheFloorHoldsAThousandLines(t *testing.T) {
	a, b, c3 := ahead("a", 10), ahead("b", 20), ahead("c", 30)
	for _, tc := range []struct {
		name    string
		n       [3]int
		blind   int
		lines   int
		entries string
	}{
		{"exactly at the bound", [3]int{600, 300, 100}, 0, 1000, ""},
		{"one line past it", [3]int{600, 300, 101}, 0, 900, "c FloorTooLarge"},
		{"one per-workload entry past it", [3]int{600, 300, 100}, 1, 600, "b FloorTooLarge"},
		{"the second peak does not fit, the third does", [3]int{600, 401, 400}, 0, 1000, "b FloorTooLarge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Declared in no order of time.
			d := newDesk(t, c3, a, b)
			for i, p := range []v1alpha1.Peak{a, b, c3} {
				d.add("review-"+string(p.Name), func(rv *v1alpha1.TakeCarePeakReview) {
					rv.CreationTimestamp, rv.Spec.Peaks = metav1.NewTime(clock0), []v1alpha1.PeakName{p.Name}
					complete(rv, v1alpha1.RunCompleted, clock0, []v1alpha1.Peak{p}, tc.n[i])
					for range tc.blind {
						if p.Name == "b" {
							// 300 lines and 101 entries are past what a leaves.
							for j := range 101 {
								rv.Status.Plan.FloorIncomplete = append(rv.Status.Plan.FloorIncomplete, v1alpha1.FloorIncomplete{
									Peak: p.Name, Reason: v1alpha1.FloorProjectionBlind, Workload: &v1alpha1.WorkloadRef{Namespace: shop, Kind: v1alpha1.WorkloadStatefulSet, Name: fmt.Sprint("db-", j)},
								})
							}
							rv.Status.Plan.Floor = rv.Status.Plan.Floor[:300]
						}
					}
				})
			}
			c := d.at(0)
			lines := tc.lines
			if tc.blind > 0 {
				// The third peak fits after the second was cut.
				lines += tc.n[2]
			}
			if len(c.Status.Floor) != lines || entries(c) != tc.entries {
				t.Fatalf("%d lines, entries %q; want %d, %q", len(c.Status.Floor), entries(c), lines, tc.entries)
			}
			e := d.events()
			if tc.entries == "" {
				if len(e) != 0 {
					t.Errorf("events %v", e)
				}
				return
			}
			peak, _, _ := strings.Cut(tc.entries, " ")
			needs := map[string]string{"b": "401 lines", "c": "101 lines"}[peak]
			if len(e) != 1 || !strings.HasPrefix(e[0], "Warning FloorTooLarge") || !strings.Contains(e[0], "peak "+peak+" ") || !strings.Contains(e[0], needs) {
				t.Errorf("events %v, want peak %s and %s", e, peak, needs)
			}
			// Said once, also by the operator that takes over.
			d.at(time.Minute)
			d.r = &Reconciler{Client: d.c, Recorder: d.rec}
			d.at(2 * time.Minute)
			if e := d.events(); len(e) != 0 {
				t.Errorf("said again: %v", e)
			}
		})
	}
}

// At the longest names the byte cap cuts before the thousandth line, and
// the serialized lists stay under it with every peak's entry.
func TestTheFloorHoldsItsBytes(t *testing.T) {
	peaks := make([]v1alpha1.Peak, 0, v1alpha1.MaxCoachPeaks)
	items := make([]v1alpha1.TakeCarePeakReview, 0, v1alpha1.MaxCoachPeaks)
	for i := range v1alpha1.MaxCoachPeaks {
		p := ahead(fmt.Sprintf("p%02d-%s", i, strings.Repeat("x", 36)), i+1)
		peaks = append(peaks, p)
		items = append(items, *ended0(fmt.Sprint("review-", i), 0, []v1alpha1.Peak{p}, 31, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Peaks = []v1alpha1.PeakName{p.Name}
			for j := range rv.Status.Plan.Floor {
				l := &rv.Status.Plan.Floor[j]
				l.Workload.Name = strings.Repeat("w", 253)
				for k := range v1alpha1.MaxFloorContainers {
					l.Containers = append(l.Containers, v1alpha1.FloorContainer{Name: fmt.Sprintf("c%02d-%s", k, strings.Repeat("y", 59)), Memory: resource.MustParse("410Mi")})
				}
			}
		}))
	}
	c := unitCoach(peaks...)
	f := fill(c, recordsOf(items, c), clock0)
	got := floorBytes(t, f)
	one := floorBytes(t, floor{lines: f.lines[:31]})
	if got > v1alpha1.MaxFloorBytes || got+one < v1alpha1.MaxFloorBytes {
		t.Errorf("%d bytes for a cap of %d, a peak's lines being %d", got, v1alpha1.MaxFloorBytes, one)
	}
	if len(f.tooLarge) == 0 || len(f.tooLarge) != len(f.incomplete) || len(f.lines)+31*len(f.tooLarge) != 31*len(peaks) {
		t.Errorf("%d lines, %d entries, %d said", len(f.lines), len(f.incomplete), len(f.tooLarge))
	}
	// The nearest peaks keep their lines.
	if f.lines[0].Peak != peaks[0].Name || f.incomplete[0].Peak == peaks[0].Name {
		t.Errorf("first line %s, first entry %s", f.lines[0].Peak, f.incomplete[0].Peak)
	}
}

// The bytes of the later peaks' entries are kept for them: a near peak
// whose lines fit alone, and not beside those entries, is cut.
func TestTheFloorKeepsRoomForTheLaterEntries(t *testing.T) {
	peaks := make([]v1alpha1.Peak, 0, v1alpha1.MaxCoachPeaks)
	for i := range v1alpha1.MaxCoachPeaks {
		peaks = append(peaks, ahead(fmt.Sprintf("p%02d", i), i+1))
	}
	near := peaks[0]
	rv := ended0("review", 0, peaks[:1], 0, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Peaks = []v1alpha1.PeakName{near.Name} })
	line := lineOf(near, "")
	for k := range v1alpha1.MaxFloorContainers {
		line.Containers = append(line.Containers, v1alpha1.FloorContainer{Name: fmt.Sprintf("c%02d-%s", k, strings.Repeat("y", 59)), Memory: resource.MustParse("410Mi")})
	}
	for i := 0; ; i++ {
		l := line
		l.Workload.Name = fmt.Sprintf("w%04d", i)
		l.Window.From = metav1.NewTime(near.Start.Add(-defaultWarmup))
		next := append(rv.Status.Plan.Floor, l)
		if floorBytes(t, floor{lines: next}) > v1alpha1.MaxFloorBytes {
			break
		}
		rv.Status.Plan.Floor = next
	}
	fits := func(c *v1alpha1.TakeCareCoach) (floor, int) {
		f := fill(c, recordsOf([]v1alpha1.TakeCarePeakReview{*rv}, c), clock0)
		return f, floorBytes(t, f)
	}
	if n := len(rv.Status.Plan.Floor); n >= v1alpha1.MaxFloorLines {
		t.Fatalf("%d lines: the line bound cuts first", n)
	}
	if f, n := fits(unitCoach(peaks...)); len(f.lines) != 0 || n > v1alpha1.MaxFloorBytes {
		t.Errorf("beside 31 entries: %d lines, %d bytes for a cap of %d", len(f.lines), n, v1alpha1.MaxFloorBytes)
	}
	// Without its last lines, it fits beside them.
	rv.Status.Plan.Floor = rv.Status.Plan.Floor[:len(rv.Status.Plan.Floor)-6]
	if f, n := fits(unitCoach(peaks...)); len(f.lines) == 0 || n > v1alpha1.MaxFloorBytes {
		t.Errorf("a few lines less: %d lines, %d bytes", len(f.lines), n)
	}
}

// A review that passed its own bound gives its peak's scope-wide entry; the
// event says it was the review's.
func TestAReviewThatPassedItsBound(t *testing.T) {
	w := ahead(winter, 10)
	d := newDesk(t, w)
	d.add("review", func(rv *v1alpha1.TakeCarePeakReview) {
		rv.CreationTimestamp = metav1.NewTime(clock0)
		complete(rv, v1alpha1.RunCompleted, clock0, []v1alpha1.Peak{w}, 0)
		rv.Status.Plan.FloorIncomplete = []v1alpha1.FloorIncomplete{{Peak: winter, Reason: v1alpha1.FloorTooLarge}}
	})
	c := d.at(0)
	if e := d.events(); entries(c) != "winter FloorTooLarge" || len(e) != 1 || !strings.Contains(e[0], "its review review passed a review's bound") {
		t.Errorf("entries %q, events %v", entries(c), e)
	}
	if w := c.Status.FloorIncomplete[0].Window; w.From.IsZero() || !w.To.Time.Equal(clock0.Add(10*day+8*time.Hour)) {
		t.Errorf("window %+v", w)
	}
}

// etcdTooLarge and grpcTooLarge are the messages the API server passes on,
// as an internal error, when etcd or its client refuses an object's size.
var (
	etcdTooLarge = apierrors.NewInternalError(errors.New("etcdserver: request is too large"))
	grpcTooLarge = apierrors.NewInternalError(errors.New("rpc error: code = ResourceExhausted desc = trying to send message larger than max (2100000 vs. 2097152)"))
)

// A status write refused as too large, in each of its forms, is made again
// without the lines: no stale floor stays, the peak that had lines is
// FloorTooLarge and a Warning says so, once (spec 19 §19). Another error is
// returned, and changes nothing.
func TestAStatusRefusedAsTooLarge(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		size bool
	}{
		"the API server's 413": {apierrors.NewRequestEntityTooLargeError("limit is 3145728"), true},
		"etcd's":               {etcdTooLarge, true},
		"its client's":         {grpcTooLarge, true},
		"another error":        {apierrors.NewInternalError(errors.New("etcdserver: leader changed")), false},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 60), ahead(spring, 90))
			d.add("old", func(rv *v1alpha1.TakeCarePeakReview) {
				rv.CreationTimestamp, rv.Spec.Peaks = metav1.NewTime(clock0), []v1alpha1.PeakName{winter}
				complete(rv, v1alpha1.RunCompleted, clock0, d.coach().Spec.Peaks, 2)
			})
			if c := d.at(0); len(c.Status.Floor) != 2 {
				t.Fatalf("floor %+v", c.Status.Floor)
			}
			d.add("new", func(rv *v1alpha1.TakeCarePeakReview) {
				rv.CreationTimestamp, rv.Spec.Peaks = metav1.NewTime(clock0.Add(time.Minute)), []v1alpha1.PeakName{winter}
				complete(rv, v1alpha1.RunCompleted, clock0.Add(time.Minute), d.coach().Spec.Peaks, 3)
			})
			d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Readiness.HeadroomPercent = new(int32(30)) })
			d.refuse, d.now = tc.err, clock0.Add(2*time.Minute)
			_, err := d.tryTick()
			c, e := d.coach(), d.events()
			if !tc.size {
				if err == nil || len(c.Status.Floor) != 2 || c.Status.ObservedGeneration == c.Generation || len(e) != 0 {
					t.Errorf("err %v, %d lines, observedGeneration %d of %d, events %v", err, len(c.Status.Floor), c.Status.ObservedGeneration, c.Generation, e)
				}
				return
			}
			if err != nil || len(c.Status.Floor) != 0 || entries(c) != "spring NotReviewed, winter FloorTooLarge" || c.Status.ObservedGeneration != c.Generation {
				t.Errorf("err %v, status %+v", err, c.Status)
			}
			if len(e) != 1 || !strings.HasPrefix(e[0], "Warning FloorTooLarge") || !strings.Contains(e[0], "winter (3 lines)") {
				t.Errorf("events %v", e)
			}
			if d.tick(); len(d.events()) != 0 {
				t.Error("said again")
			}
			// Accepted again: the lines come back.
			d.refuse = nil
			if c := d.at(3 * time.Minute); len(c.Status.Floor) != 3 || entries(c) != "spring NotReviewed" {
				t.Errorf("once accepted: %+v", c.Status)
			}
		})
	}
}

// observedGeneration is written in the same write as the floor of that
// generation, never before: not when the reviews cannot be read, nor on a
// Coach that changed since it was read.
func TestObservedGenerationComesWithTheFloor(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = append(c.Spec.Peaks, ahead(spring, 90)) })
	known := func() bool { c := d.coach(); return c.Status.ObservedGeneration == c.Generation }

	d.r.Client = interceptor.NewClient(d.c, interceptor.Funcs{List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
		return errors.New("no answer")
	}})
	if _, err := d.tryTick(); err == nil || known() || entries(d.coach()) != unread {
		t.Errorf("reviews not read: err %v, known %t, entries %q", err, known(), entries(d.coach()))
	}

	// The Coach is written between the read and the write.
	edited := d.coach()
	edited.Spec.Peaks[0].LoadPercent = 700
	edited.Generation++
	d.r.Client = interceptor.NewClient(d.c, interceptor.Funcs{List: func(ctx context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
		if err := d.c.Update(ctx, edited); err != nil {
			t.Errorf("edit the Coach: %v", err)
		}
		return nil
	}})
	if _, err := d.tryTick(); !apierrors.IsConflict(err) || known() || entries(d.coach()) != unread {
		t.Errorf("the Coach changed: err %v, known %t, entries %q", err, known(), entries(d.coach()))
	}

	// Every write that carries it carries the floor's entries too.
	writes := 0
	d.r.Client = interceptor.NewClient(d.c, interceptor.Funcs{SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
		data, err := patch.Data(obj)
		if err != nil {
			return err
		}
		writes++
		if body := string(data); !strings.Contains(body, `"observedGeneration":3`) || !strings.Contains(body, `"floorIncomplete":[{"peak":"winter"`) || !strings.Contains(body, `"peak":"spring"`) {
			t.Errorf("write %s", body)
		}
		return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
	}})
	if _, err := d.tryTick(); err != nil || !known() || writes != 1 || entries(d.coach()) != unread+", spring NotReviewed" {
		t.Errorf("err %v, known %t, %d writes, entries %q", err, known(), writes, entries(d.coach()))
	}
}
