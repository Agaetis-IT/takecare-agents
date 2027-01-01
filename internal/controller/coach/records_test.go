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

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/pause"
)

// reconcile is one whole reconcile of the Coach on the fake API, with no
// platform: it is not Ready, and is looked at again within 30 seconds.
func (d *desk) reconcile() (ctrl.Result, error) {
	d.r.Now = func() time.Time { return d.now }
	return d.r.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: coachName})
}

// A review counts only once the Coach controls it (spec 19 §7, §8): one
// with no controller gives no floor, holds no trigger back and stands for
// none.
func TestOnlyTheCoachsReviewsCount(t *testing.T) {
	w := ahead(winter, 60)
	completed := func(trigger v1alpha1.PeakReviewTrigger) func(*v1alpha1.TakeCarePeakReview) {
		return func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.Spec.Peaks = trigger, []v1alpha1.PeakName{winter}
			complete(rv, v1alpha1.RunCompleted, clock0, []v1alpha1.Peak{w}, 1)
		}
	}
	for _, tc := range []struct {
		name   string
		review string
		change func(*v1alpha1.TakeCarePeakReview)
	}{
		{"completed, on demand", planted, completed(demandBy)},
		{"completed, before the peak", planted, completed(beforeBy)},
		{"the immediate review, failed", declared([]v1alpha1.Peak{w}, time.Time{}).name(uidCoach, 0), func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.Spec.Peaks, rv.Status.Phase = declaredBy, []v1alpha1.PeakName{winter}, v1alpha1.RunFailed
		}},
		{"queued", planted, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Trigger = beforeBy }},
		{"running", planted, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning }},
		{"new, before the peak", planted, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.Spec.Peaks, rv.Status.Phase = beforeBy, []v1alpha1.PeakName{winter}, ""
		}},
		{"new, on demand", planted, byHand},
		{"new, no trigger", planted, func(rv *v1alpha1.TakeCarePeakReview) { byHand(rv); rv.Spec.Trigger = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t, w)
			d.add(tc.review, func(rv *v1alpha1.TakeCarePeakReview) {
				rv.CreationTimestamp = metav1.NewTime(clock0)
				if tc.change != nil {
					tc.change(rv)
				}
				rv.OwnerReferences = nil
			})
			d.at(0)
			c := d.at(coalesceLast)
			if entries(c) != unread || len(c.Status.Floor) != 0 {
				t.Errorf("%d lines, entries %q", len(c.Status.Floor), entries(c))
			}
			if n := len(d.reviews()); n != 2 || c.Status.PendingTrigger != "" {
				t.Errorf("%d reviews, pending %q: the immediate one is held back", n, c.Status.PendingTrigger)
			}
			if c.Status.LastReview == tc.review {
				t.Error("it is the Coach's last review")
			}
		})
	}
}

// A review is the Coach's only with the controller reference the operator
// writes, every field of it.
func TestControls(t *testing.T) {
	for name, change := range map[string]func(*metav1.OwnerReference){
		"the operator's":        nil,
		"another API":           func(o *metav1.OwnerReference) { o.APIVersion = "v1" },
		"another kind":          func(o *metav1.OwnerReference) { o.Kind = v1alpha1.KindTakeCareDoc },
		"another name":          func(o *metav1.OwnerReference) { o.Name = otherCoach },
		"another UID":           func(o *metav1.OwnerReference) { o.UID = uidOther },
		"not the controller":    func(o *metav1.OwnerReference) { o.Controller = nil },
		"no blockOwnerDeletion": func(o *metav1.OwnerReference) { o.BlockOwnerDeletion = nil },
	} {
		rv := unitReview(planted, func(rv *v1alpha1.TakeCarePeakReview) {
			if change != nil {
				change(&rv.OwnerReferences[0])
			}
		})
		if got := controls(unitCoach(), rv); got != (change == nil) {
			t.Errorf("%s: %t", name, got)
		}
	}
}

// The review a planned trigger gives is recognized whole, never by its name
// and trigger alone: any other object of that name is left, with a Warning,
// and the trigger gets its review under the next name.
func TestAPlannedReviewIsRecognizedWhole(t *testing.T) {
	for trigger, at := range map[v1alpha1.PeakReviewTrigger]time.Duration{beforeBy: 3 * day, afterBy: 10*day + 10*time.Hour} {
		for name, change := range map[string]func(*v1alpha1.TakeCarePeakReview){
			"silent":        func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Silent = true },
			"other peaks":   func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Peaks = []v1alpha1.PeakName{spring} },
			"no owner":      func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = nil },
			"another owner": func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences[0].UID = uidOther },
			"an owner reference that is not the operator's": func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences[0].BlockOwnerDeletion = nil },
			"an owner of another kind":                      func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences[0].Kind = v1alpha1.KindTakeCareDoc },
			"an owner of another API":                       func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences[0].APIVersion = "v1" },
			"an owner of another name":                      func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences[0].Name = otherCoach },
			"another level":                                 func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Level = v1alpha1.LevelExpert },
			beforeItsTime: func(rv *v1alpha1.TakeCarePeakReview) {
				rv.CreationTimestamp = metav1.NewTime(clock0.Add(at - pause.Tolerance - time.Second))
			},
			neverStarted: func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.StartedAt = nil },
			"itself":     nil,
		} {
			t.Run(string(trigger)+", "+name, func(t *testing.T) {
				d := newDesk(t, ahead(winter, 10))
				d.at(0)
				d.at(coalesceLast)
				d.end(v1alpha1.RunCompleted)
				d.at(at - time.Second)
				// The offsets before are done.
				for d.reviews()[len(d.reviews())-1].Status.Phase == "" {
					d.end(v1alpha1.RunCompleted)
					d.at(at - time.Second)
				}
				d.events()
				all := offsets(d.coach(), clock0)
				want := all[slices.IndexFunc(all, func(x due) bool { return x.at.Equal(clock0.Add(at)) })]
				d.add(want.name(uidCoach, 0), func(rv *v1alpha1.TakeCarePeakReview) {
					*rv = *newReview(unitCoach(), v1alpha1.LevelApprentice, rv.Name, want)
					rv.UID, rv.CreationTimestamp, rv.Status.Phase = "uid-planted", metav1.NewTime(clock0.Add(at)), v1alpha1.RunFailed
					rv.Status.StartedAt = &rv.CreationTimestamp
					if change != nil {
						change(rv)
					}
				})
				before := len(d.reviews())
				d.at(at)
				made := slices.ContainsFunc(d.reviews(), func(rv v1alpha1.TakeCarePeakReview) bool {
					return rv.Name == want.name(uidCoach, 1) && sameReview(&rv, newReview(unitCoach(), v1alpha1.LevelApprentice, "", want))
				})
				// One of the Coach's own that does not stand for this one is
				// no other object: nothing to warn about.
				warned := change != nil && name != beforeItsTime && name != neverStarted
				if made != (change != nil) || (len(d.events()) == 1) != warned || made != (len(d.reviews()) > before) {
					t.Errorf("made %t, %d reviews after %d", made, len(d.reviews()), before)
				}
			})
		}
	}
}

const (
	beforeItsTime = "created before its time"
	neverStarted  = "failed without starting"
)

// A planned review is made once when the API server's clock is behind the
// operator's, once the reviews end.
func TestAnAPIServerBehindMakesNoReviewTwice(t *testing.T) {
	const behind = 50 * time.Millisecond
	declaredAt := func(t *testing.T, peaks ...v1alpha1.Peak) *desk {
		t.Helper()
		d := newDesk(t, peaks...)
		d.behind = behind
		d.at(0)
		d.at(coalesceLast)
		d.end(v1alpha1.RunCompleted)
		return d
	}
	// again looks three more times, each review ended before.
	again := func(d *desk, from time.Duration) {
		for i := range 3 {
			d.end(v1alpha1.RunCompleted)
			d.at(from + time.Duration(i+1)*10*time.Minute)
		}
	}
	t.Run("two peaks due together", func(t *testing.T) {
		d := declaredAt(t, ahead(winter, 10), ahead(spring, 10))
		d.at(3 * day)
		again(d, 3*day)
		d.want("once both are made", "PeakDeclared [spring winter], BeforePeak [spring], BeforePeak [winter]")
	})
	t.Run("a status write that failed after the create", func(t *testing.T) {
		d := declaredAt(t, ahead(winter, 10))
		d.at(time.Hour)
		d.now, d.refuse = clock0.Add(3*day), errors.New("no answer")
		if _, err := d.tryTick(); !errors.Is(err, d.refuse) {
			t.Fatalf("err %v", err)
		}
		d.refuse = nil
		again(d, 3*day)
		d.want("once the status is written", "PeakDeclared [winter], BeforePeak [winter]")
	})
	t.Run("an offset the immediate review gives", func(t *testing.T) {
		// The offset of a day falls due with the immediate review.
		start := clock0.Add(day + coalesceLast)
		d := declaredAt(t, peakAt(winter, start, start.Add(8*time.Hour)))
		again(d, coalesceLast)
		d.want("once it completed", "PeakDeclared [winter]")
	})
	t.Run("a review the cache does not show", func(t *testing.T) {
		d := newDesk(t, ahead(winter, 10))
		want := offsets(d.coach(), clock0)[0]
		for _, tc := range []struct {
			before time.Duration
			name   int
		}{{pause.Tolerance, 0}, {pause.Tolerance + time.Second, 1}} {
			d.add(want.name(uidCoach, 0), func(rv *v1alpha1.TakeCarePeakReview) {
				*rv = *newReview(unitCoach(), v1alpha1.LevelApprentice, rv.Name, want)
				rv.UID, rv.CreationTimestamp = "uid-made", metav1.NewTime(want.at.Add(-tc.before))
				complete(rv, v1alpha1.RunCompleted, want.at, d.coach().Spec.Peaks, 1)
			})
			got, err := d.r.create(context.Background(), d.coach(), nil, v1alpha1.LevelApprentice, want)
			if err != nil || got.Name != want.name(uidCoach, tc.name) {
				t.Errorf("made %v before: got %v (%v)", tc.before, got, err)
			}
			if err := d.c.Delete(context.Background(), unitReview(want.name(uidCoach, 0), nil)); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// The times are compared to the second, as the API server writes them: a
// time due within a second is met by a review stamped at its start.
func TestTimesAreComparedToTheSecond(t *testing.T) {
	c := unitCoach(ahead(winter, 10))
	c.Spec.Reviews.Before, c.Spec.Reviews.After = nil, "301500ms"
	replay := offsets(c, clock0)[0]
	if replay.trigger != afterBy || replay.at.Equal(replay.at.Truncate(time.Second)) {
		t.Fatalf("due at %v", replay.at)
	}
	made := newReview(c, v1alpha1.LevelApprentice, replay.name(uidCoach, 0), replay)
	second := replay.at.Truncate(time.Second)
	for _, tc := range []struct {
		created time.Time
		// since is for madeSince at the due time itself, done for the
		// records, which leave the clocks their tolerance.
		since, done bool
	}{
		{second, true, true},
		{second.Add(-time.Second), false, true},
		{second.Add(-pause.Tolerance), false, true},
		{second.Add(-pause.Tolerance - time.Second), false, false},
	} {
		made.CreationTimestamp = metav1.NewTime(tc.created)
		if got := madeSince(made, replay.at); got != tc.since {
			t.Errorf("created at %v: made since %t", tc.created, got)
		}
		if got := (records{made}).done(c, v1alpha1.LevelApprentice, replay); got != tc.done {
			t.Errorf("created at %v: done %t", tc.created, got)
		}
	}
}

// Two offsets closer than the clocks' tolerance keep a review each: the
// first one's does not give the second.
func TestCloseOffsetsAreEachReviewed(t *testing.T) {
	d := newDesk(t, ahead(winter, 10))
	d.edit(func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Reviews.Before = []metav1.Duration{{Duration: day}, {Duration: day - 2*time.Minute}}
	})
	d.at(0)
	d.at(coalesceLast)
	d.end(v1alpha1.RunCompleted)
	d.at(9 * day)
	d.end(v1alpha1.RunCompleted)
	d.at(9*day + 2*time.Minute)
	d.want("at the second offset", "PeakDeclared [winter], BeforePeak [winter], BeforePeak [winter]")
}

// The immediate review of a changed peak is recognized the same way: one
// created before the change, at another level, or that failed without
// starting does not stand for it, whichever operator looks.
func TestAnImmediateReviewIsRecognizedWhole(t *testing.T) {
	w := ahead(winter, 60)
	want := declared([]v1alpha1.Peak{w}, time.Time{})
	const change = time.Hour
	declare := func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = append(c.Spec.Peaks, w) }
	for _, tc := range []struct {
		name string
		// created is when the review of that name is, restarted whether
		// another operator takes over once the peak is declared, down
		// whether none runs when it is.
		created         time.Duration
		restarted, down bool
		edit            func(*v1alpha1.TakeCarePeakReview)
		made            bool
	}{
		{"itself", change, false, false, nil, false},
		{"itself, after a restart", change, true, false, nil, false},
		{"itself, by a clock behind", change - pause.Tolerance, false, false, nil, false},
		{beforeItsTime, change - pause.Tolerance - time.Second, false, false, nil, true},
		{beforeItsTime + ", then a restart", change - pause.Tolerance - time.Second, true, false, nil, true},
		{beforeItsTime + ", no operator running", change - pause.Tolerance - time.Second, false, true, nil, true},
		{neverStarted, change, false, false, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.StartedAt = nil }, true},
		{"another level", change, false, false, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Level = v1alpha1.LevelExpert }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t)
			d.at(0)
			takeOver := func() { d.r = &Reconciler{Client: d.c, Recorder: d.rec} }
			d.add(want.name(uidCoach, 0), func(rv *v1alpha1.TakeCarePeakReview) {
				*rv = *newReview(unitCoach(), v1alpha1.LevelApprentice, rv.Name, want)
				rv.UID, rv.CreationTimestamp, rv.Status.Phase = "uid-planted", metav1.NewTime(clock0.Add(tc.created)), v1alpha1.RunFailed
				rv.Status.StartedAt = &rv.CreationTimestamp
				if tc.edit != nil {
					tc.edit(rv)
				}
			})
			d.edit(declare)
			if tc.down {
				takeOver()
			}
			d.at(change)
			if tc.restarted {
				takeOver()
			}
			d.at(change + time.Minute)
			d.at(change + coalesceLast)
			if n := len(d.reviews()); (n == 2) != tc.made {
				t.Errorf("%d reviews, change %v", n, d.coach().Status.PeaksChange)
			}
			// Made once: it is recognized in turn, even when it fails.
			if tc.made {
				d.end(v1alpha1.RunFailed)
			}
			n := len(d.reviews())
			d.at(change + time.Hour)
			d.at(change + 2*time.Hour)
			if got := len(d.reviews()); got != n {
				t.Errorf("%d reviews after %d", got, n)
			}
		})
	}
}

// A peak declared beside one whose immediate review failed does not have
// that one made again.
func TestAnotherPeakDoesNotRetryAFailedReview(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	d.at(coalesceLast)
	d.end(v1alpha1.RunFailed)
	d.r = &Reconciler{Client: d.c, Recorder: d.rec}
	d.at(time.Hour)
	d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = append(c.Spec.Peaks, ahead(spring, 90)) })
	d.at(2 * time.Hour)
	d.at(2*time.Hour + coalesceLast)
	d.want("with a new peak", "PeakDeclared [winter], PeakDeclared [spring]")
}

// A reconcile that failed before it looked at the scopes keeps to what the
// status says of them: a Coach whose scope overlapped plans nothing.
func TestAStoredOverlapPlansNothing(t *testing.T) {
	d := newDesk(t, ahead(winter, 10))
	d.ready, d.reason = false, v1alpha1.ReasonScopeOverlap
	d.at(0)
	d.r.Client = interceptor.NewClient(d.c, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*v1alpha1.TakeCareCoachList); ok {
			return errors.New("no answer")
		}
		return c.List(ctx, list, opts...)
	}})
	if _, err := d.reconcile(); err == nil || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("err %v", err)
	}
	if st := d.coach().Status; st.PeaksChange != nil || st.NextReview != nil || entries(d.coach()) != unread {
		t.Errorf("status %+v", st)
	}
}

// What was said of a review's names is forgotten once nothing is due.
func TestATakenNameIsForgotten(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	d.takeNames(declared(d.coach().Spec.Peaks, time.Time{}))
	held := func() (n int) {
		for key := range d.r.said {
			if strings.Contains(key, ReasonReviewNameTaken) {
				n++
			}
		}
		return n
	}
	if d.at(coalesceLast); held() != 1 {
		t.Fatalf("said %v", d.r.said)
	}
	for _, rv := range d.reviews() {
		if err := d.c.Delete(context.Background(), &rv); err != nil {
			t.Fatal(err)
		}
	}
	d.at(coalesceLast + time.Minute)
	d.want("once the names are free", "PeakDeclared [winter]")
	if d.at(coalesceLast + 2*time.Minute); held() != 0 {
		t.Errorf("said %v", d.r.said)
	}
}

// takeNames plants another object under every name of a due review.
func (d *desk) takeNames(want due) {
	for i := range nameTries {
		d.add(want.name(uidCoach, i), func(rv *v1alpha1.TakeCarePeakReview) {
			rv.UID, rv.CreationTimestamp = types.UID(fmt.Sprintf("uid-%s-%d", want.peaks[0].Name, i)), metav1.NewTime(clock0.Add(-day))
			rv.Spec.Silent, rv.Status.Phase = true, v1alpha1.RunFailed
		})
	}
}

// madeBy is the reviews of the triggers' names, those of takeNames aside.
func (d *desk) madeBy() string {
	var out []string
	for _, rv := range d.reviews() {
		if !rv.Spec.Silent {
			out = append(out, fmt.Sprintf("%s %v", rv.Spec.Trigger, rv.Spec.Peaks))
		}
	}
	return strings.Join(out, ", ")
}

// A due review whose names are all taken gives its turn to the next one:
// it stays due, looked at again a minute later and said once, and the one
// made in its place is made once, even when it fails.
func TestATakenReviewDoesNotStopTheOthers(t *testing.T) {
	d := newDesk(t, ahead(winter, 10), ahead(spring, 11))
	d.at(0)
	d.at(coalesceLast)
	d.end(v1alpha1.RunCompleted)
	for _, want := range offsets(d.coach(), clock0) {
		if want.at.Equal(clock0.Add(3 * day)) {
			d.takeNames(want)
		}
	}
	const made = "PeakDeclared [winter spring], BeforePeak [spring]"
	d.now = clock0.Add(4 * day)
	p := d.tick()
	if got := d.madeBy(); got != made || p.pending != beforeBy || p.nextReview == nil || p.nextReview.Peak != winter {
		t.Fatalf("made %s; pending %q, next %+v", got, p.pending, p.nextReview)
	}
	if e := d.events(); len(e) != 1 || !strings.HasPrefix(e[0], "Warning "+ReasonReviewNameTaken) || !strings.Contains(e[0], "no name is left") {
		t.Errorf("events %v", e)
	}
	// The spring review fails: it was made, and is not made again.
	for _, rv := range d.reviews() {
		if rv.Spec.Trigger == beforeBy {
			rv.Status.Phase, rv.Status.StartedAt = v1alpha1.RunFailed, new(metav1.NewTime(d.now))
			if err := d.c.Status().Update(context.Background(), &rv); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := range 2 {
		d.now = clock0.Add(4*day + time.Duration(i+1)*time.Minute)
		if p := d.tick(); p.wake != namesRetry || p.pending != beforeBy {
			t.Errorf("wakes in %v, pending %q", p.wake, p.pending)
		}
	}
	if got, e := d.madeBy(), d.events(); got != made || len(e) != 0 {
		t.Errorf("made %s, events %v", got, e)
	}
}

// An immediate review whose names are all taken stops neither the peaks
// that come after its four nor the offset it would have given.
func TestATakenImmediateReviewDoesNotStopTheOthers(t *testing.T) {
	peaks := make([]v1alpha1.Peak, 0, 5)
	for i := range 5 {
		peaks = append(peaks, ahead(fmt.Sprint("p", i), 10+i))
	}
	d := newDesk(t, peaks...)
	d.at(0)
	d.takeNames(declared(peaks[:4], time.Time{}))
	c := d.at(coalesceLast)
	if got := d.madeBy(); got != "PeakDeclared [p4]" || c.Status.PeaksChange == nil || c.Status.PendingTrigger != declaredBy {
		t.Fatalf("made %s, change %v, pending %q", got, c.Status.PeaksChange, c.Status.PendingTrigger)
	}

	d = newDesk(t, ahead(winter, 10))
	d.at(0)
	d.takeNames(declared(d.coach().Spec.Peaks, time.Time{}))
	c = d.at(3 * day)
	if got := d.madeBy(); got != "BeforePeak [winter]" || c.Status.PeaksChange == nil {
		t.Errorf("made %s, change %v", got, c.Status.PeaksChange)
	}
}

// The Coach's own earlier reviews can hold every name too: that is said as
// well, once.
func TestNoNameLeftIsSaid(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	want := declared(d.coach().Spec.Peaks, time.Time{})
	for i := range nameTries {
		d.add(want.name(uidCoach, i), func(rv *v1alpha1.TakeCarePeakReview) {
			*rv = *newReview(unitCoach(), v1alpha1.LevelApprentice, rv.Name, want)
			rv.UID, rv.Status.Phase = types.UID(fmt.Sprint("uid-earlier-", i)), v1alpha1.RunFailed
		})
	}
	h, err := reviewsOf(context.Background(), d.c, d.coach())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := d.r.create(context.Background(), d.coach(), h, v1alpha1.LevelApprentice, want); !errors.Is(err, errNamesTaken) {
			t.Fatalf("err %v", err)
		}
	}
	if e := d.events(); len(e) != 1 || !strings.HasPrefix(e[0], "Warning "+ReasonReviewNameTaken) || !strings.Contains(e[0], "no name is left") {
		t.Errorf("events %v", e)
	}
}

// A peak's reviews due before a time are given by a review created since
// only once it completed, with a Plan, on the peak as it is declared now.
func TestCoveredSince(t *testing.T) {
	w := ahead(winter, 60)
	moved := w
	moved.LoadPercent = 900
	for _, tc := range []struct {
		name  string
		since time.Duration
		peak  v1alpha1.Peak
		edit  func(*v1alpha1.TakeCarePeakReview)
		want  bool
	}{
		{"completed", day, w, nil, true},
		{"created before, within the clocks' tolerance", day + pause.Tolerance + time.Second/2, w, nil, true},
		{"created before", day + pause.Tolerance + time.Second, w, nil, false},
		{"another offset's", day, w, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.Spec.Peaks = beforeBy, []v1alpha1.PeakName{winter}
		}, true},
		{"another offset's, created before", day + time.Second, w, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.Spec.Peaks = beforeBy, []v1alpha1.PeakName{winter}
		}, false},
		{"running", day, w, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning }, false},
		{"no Plan", day, w, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Plan = nil }, false},
		{"the peak changed", day, moved, nil, false},
		{"the peak was not read", day, w, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Peaks = nil }, false},
		{"silent", day, w, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Silent = true }, false},
	} {
		h := records{ended0("review", 1, []v1alpha1.Peak{w}, 1, tc.edit)}
		if got := h.coveredSince(tc.peak, clock0.Add(tc.since)); got != tc.want {
			t.Errorf("%s: %t", tc.name, got)
		}
	}
}

// Each value a review read of a peak counts, the explicit baseline being
// the same.
func TestSameAsRead(t *testing.T) {
	p := withBaseline(ahead(winter, 60), clock0.Add(-2*day), clock0.Add(-day))
	read := v1alpha1.ReviewedPeak{Name: p.Name, Start: p.Start, End: p.End, LoadPercent: p.LoadPercent, Baseline: collect.Window(collect.Baseline(p, clock0))}
	if !sameAsRead(p, read, clock0) {
		t.Fatal("the same peak is another")
	}
	for name, change := range map[string]func(*v1alpha1.Peak){
		"name":     func(p *v1alpha1.Peak) { p.Name = spring },
		"start":    func(p *v1alpha1.Peak) { p.Start = metav1.NewTime(p.Start.Add(time.Hour)) },
		"end":      func(p *v1alpha1.Peak) { p.End = metav1.NewTime(p.End.Add(time.Hour)) },
		"load":     func(p *v1alpha1.Peak) { p.LoadPercent++ },
		"baseline": func(p *v1alpha1.Peak) { *p = withBaseline(*p, clock0.Add(-3*day), clock0.Add(-day)) },
	} {
		q := p
		if change(&q); sameAsRead(q, read, clock0) {
			t.Errorf("another %s is the same peak", name)
		}
	}
}

// A review covers a peak with no baseline whatever week the collector
// resolved for it, and goes on covering it as the peak nears: the baseline
// written out here is what the collector records (spec 19 §3.2), 3 days
// ahead the week before the peak, 20 days ahead the third week before it.
func TestADefaultBaselineCoversItsPeak(t *testing.T) {
	const week = 7 * day
	for days, weeks := range map[int]time.Duration{3: 1, 20: 3} {
		p := ahead(winter, days)
		earlier := func(n time.Duration) string {
			return instant(p.Start.Add(-n*week)) + "/" + instant(p.End.Add(-n*week))
		}
		res, err := collect.Collect(context.Background(), nil, collect.Input{Spec: v1alpha1.TakeCareCoachSpec{Peaks: []v1alpha1.Peak{p}}, Now: clock0})
		if err != nil || len(res.Peaks) != 1 || res.Peaks[0].Baseline != earlier(weeks) {
			t.Fatalf("%d days ahead: the collector read %+v (%v), want %s", days, res.Peaks, err, earlier(weeks))
		}
		rv := ended0("review", 0, []v1alpha1.Peak{p}, 1, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Status.StartedAt, rv.Status.Peaks = new(metav1.NewTime(clock0)), res.Peaks
		})
		if got, changed := (records{rv}).covering(p); got == nil || changed {
			t.Errorf("%d days ahead: covered %t, changed %t", days, got != nil, changed)
		}
		rv.Status.Peaks[0].Baseline = earlier(weeks + 1)
		if got, changed := (records{rv}).covering(p); got != nil || !changed {
			t.Errorf("%d days ahead, another week read: covered %t, changed %t", days, got != nil, changed)
		}
	}
}

// An error before the plan does not leave an old floor under the current
// generation: the floor is written, no review is created, and the error is
// returned.
func TestTheFloorIsWrittenDespiteAnEarlierError(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	d.at(coalesceLast)
	d.end(v1alpha1.RunCompleted)
	d.at(time.Hour)
	// A newer review, and a peak whose immediate review is due.
	d.add("newer", func(rv *v1alpha1.TakeCarePeakReview) {
		rv.CreationTimestamp = metav1.NewTime(clock0.Add(2 * time.Hour))
		complete(rv, v1alpha1.RunCompleted, clock0.Add(2*time.Hour), d.coach().Spec.Peaks, 3)
	})
	d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = append(c.Spec.Peaks, ahead(spring, 90)) })
	before := d.said()
	d.r.Client = interceptor.NewClient(d.c, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*v1alpha1.TakeCarePlatformList); ok {
			return errors.New("no answer")
		}
		return c.List(ctx, list, opts...)
	}})
	for i := range 2 {
		d.now = clock0.Add(time.Duration(3+i) * time.Hour)
		_, err := d.reconcile()
		c := d.coach()
		if err == nil || !strings.Contains(err.Error(), "no answer") {
			t.Fatalf("err %v", err)
		}
		if len(c.Status.Floor) != 3 || entries(c) != "spring NotReviewed" || c.Status.ObservedGeneration != c.Generation {
			t.Errorf("%d lines, entries %q, observedGeneration %d of %d", len(c.Status.Floor), entries(c), c.Status.ObservedGeneration, c.Generation)
		}
	}
	d.want("despite the error", before)
}

// Whatever a peak's dates, the wakes are above zero and at most a day, and
// one far ahead cancels no other.
func TestWakesAreBounded(t *testing.T) {
	far := peakAt("far", time.Date(9000, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(9000, 1, 2, 0, 0, 0, 0, time.UTC))
	if _, wake := readPeaks([]v1alpha1.Peak{far}, clock0); wake <= 0 {
		t.Errorf("PeaksValid wakes in %v", wake)
	}
	for _, tc := range []struct {
		waits []time.Duration
		want  time.Duration
	}{
		{nil, 0},
		{[]time.Duration{0, time.Minute, 0}, time.Minute},
		{[]time.Duration{-time.Hour, time.Minute}, time.Minute},
		{[]time.Duration{time.Minute, -time.Hour}, time.Minute},
		{[]time.Duration{-1, 0}, 0},
		{[]time.Duration{1<<63 - 1}, 24 * time.Hour},
	} {
		if got := soonest(tc.waits...); got != tc.want {
			t.Errorf("soonest(%v) = %v, want %v", tc.waits, got, tc.want)
		}
	}
	d := newDesk(t, far)
	if res, err := d.reconcile(); err != nil || res.RequeueAfter != requeueNotReady {
		t.Errorf("looked at again in %v (%v), want %v", res.RequeueAfter, err, requeueNotReady)
	}
}

// A Coach stored with a name the API now refuses, too long or with a dot:
// its conditions say why with the rule's sentence, and nothing is done for
// it. It has no floor, so its status says that it is not known: no
// observedGeneration.
func TestARefusedNameHasNoKnownFloor(t *testing.T) {
	for name, reason := range map[string]string{
		strings.Repeat("c", v1alpha1.MaxCoachName+1): v1alpha1.ReasonNameTooLong,
		"team.shop": v1alpha1.ReasonNameInvalid,
	} {
		t.Run(reason, func(t *testing.T) {
			d := newDesk(t)
			c := unitCoach(ahead(winter, 60))
			c.Name, c.UID = name, "uid-refused"
			if err := d.c.Create(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			key := client.ObjectKeyFromObject(c)
			if res, err := d.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil || res.RequeueAfter != 0 {
				t.Fatalf("%+v, %v", res, err)
			}
			if err := d.c.Get(context.Background(), key, c); err != nil {
				t.Fatal(err)
			}
			for _, typ := range []string{v1alpha1.ConditionEngineReady, v1alpha1.ConditionReady} {
				if got := meta.FindStatusCondition(c.Status.Conditions, typ); got == nil || got.Status != metav1.ConditionFalse || got.Reason != reason || got.Message != v1alpha1.MessageCoachName {
					t.Errorf("%s %+v, want False %s", typ, got, reason)
				}
			}
			if len(c.Finalizers) != 0 || c.Status.ObservedGeneration != 0 {
				t.Errorf("finalizers %v, status %+v", c.Finalizers, c.Status)
			}
		})
	}
}

// The bytes kept for the later peaks' entries hold the longest reason one
// can have.
func TestTheFloorKeepsRoomForTheLongestReason(t *testing.T) {
	peaks := make([]v1alpha1.Peak, 0, v1alpha1.MaxCoachPeaks)
	for i := range v1alpha1.MaxCoachPeaks {
		peaks = append(peaks, ahead(fmt.Sprintf("p%02d", i), i+1))
	}
	near := peaks[0]
	room := v1alpha1.MaxFloorBytes - 4
	items := make([]v1alpha1.TakeCarePeakReview, 0, len(peaks))
	for _, p := range peaks {
		w := v1alpha1.PeakWindow{From: metav1.NewTime(p.Start.Add(-defaultWarmup)), To: p.End}
		// What a shorter reason would keep.
		room -= size(scopeWide(p.Name, w, v1alpha1.FloorTooLarge))
		items = append(items, *ended0("review-"+string(p.Name), 0, []v1alpha1.Peak{p}, 0, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Peaks = []v1alpha1.PeakName{p.Name}
			if p.Name != near.Name {
				rv.Status.Plan.FloorIncomplete = []v1alpha1.FloorIncomplete{{Peak: p.Name, Reason: v1alpha1.FloorProjectionByReplicas}}
			}
		}))
	}
	// Lines of the near peak that fill that room to the last byte.
	line := lineOf(near, "w")
	line.Window.From = metav1.NewTime(near.Start.Add(-defaultWarmup))
	for k := range v1alpha1.MaxFloorContainers {
		line.Containers = append(line.Containers, v1alpha1.FloorContainer{Name: fmt.Sprintf("c%02d-%s", k, strings.Repeat("y", 59)), Memory: resource.MustParse("410Mi")})
	}
	lines := &items[0].Status.Plan.Floor
	for room > 0 {
		l := line
		for len(l.Containers) > 0 && size(l) > room {
			l.Containers = l.Containers[:len(l.Containers)-1]
		}
		if size(l) > room {
			break
		}
		if rest := room - size(l); rest < size(line) {
			l.Workload.Name += strings.Repeat("w", min(rest, 252))
		}
		room -= size(l)
		*lines = append(*lines, l)
	}
	if room > 31*len("ByReplicas")/2 || len(*lines) >= v1alpha1.MaxFloorLines {
		t.Fatalf("%d bytes left after %d lines: the case is not at the bound", room, len(*lines))
	}
	c := unitCoach(peaks...)
	if n := floorBytes(t, fill(c, recordsOf(items, c), clock0)); n > v1alpha1.MaxFloorBytes {
		t.Errorf("%d bytes for a cap of %d", n, v1alpha1.MaxFloorBytes)
	}
}

// A time of the peaks' change ahead of the clock counts as now: it holds no
// review back.
func TestAChangeDatedAheadDoesNotHoldTheReview(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	c := d.coach()
	c.Status.PeaksChange.First, c.Status.PeaksChange.Last = metav1.NewTime(clock0.Add(90*day)), metav1.NewTime(clock0.Add(90*day))
	if err := d.c.Status().Update(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	d.at(time.Minute)
	d.at(time.Minute + coalesceLast)
	d.want("5 minutes after", "PeakDeclared [winter]")
}

// A peak that leaves the spec and comes back too large is said again.
func TestAPeakRemovedAndAddedAgainIsSaidAgain(t *testing.T) {
	w := ahead(winter, 10)
	d := newDesk(t, w)
	d.add("review", func(rv *v1alpha1.TakeCarePeakReview) {
		rv.CreationTimestamp = metav1.NewTime(clock0)
		complete(rv, v1alpha1.RunCompleted, clock0, []v1alpha1.Peak{w}, 0)
		rv.Status.Plan.FloorIncomplete = []v1alpha1.FloorIncomplete{{Peak: winter, Reason: v1alpha1.FloorTooLarge}}
	})
	for i, want := range []int{1, 0, 1} {
		d.edit(func(c *v1alpha1.TakeCareCoach) {
			if c.Spec.Peaks = nil; i != 1 {
				c.Spec.Peaks = []v1alpha1.Peak{w}
			}
		})
		if d.at(time.Duration(i) * time.Second); len(d.events()) != want {
			t.Errorf("step %d: not %d events", i, want)
		}
	}
}
