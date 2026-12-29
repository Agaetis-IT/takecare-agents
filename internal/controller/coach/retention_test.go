// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

type fixedClock time.Time

func (c fixedClock) Now() time.Time                       { return time.Time(c) }
func (fixedClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// A review that failed, was dropped or is silent never replaces the last
// real one: both are kept, whether its peak has changed since, or left the
// spec.
func TestTheLastRealReviewIsKept(t *testing.T) {
	w := ahead(winter, 60)
	changed := w
	changed.LoadPercent = 900
	const last, newer = "last-real", "newer"
	for name, change := range map[string]func(*v1alpha1.TakeCarePeakReview){
		"failed":       func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunFailed },
		"dropped":      func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunDropped },
		"a silent one": func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Silent = true },
		"failed, no peaks named": func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Peaks, rv.Status.Peaks, rv.Status.Phase = nil, nil, v1alpha1.RunFailed
		},
		"silent, no peaks named": func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Silent, rv.Spec.Peaks = true, nil },
	} {
		for spec, peaks := range map[string][]v1alpha1.Peak{
			"its peak changed": {changed},
			"its peak left":    nil,
			// Another peak's real review is the newest: the winter one is
			// kept for its peak.
			"another peak's is newer": {changed, ahead(spring, 90)},
		} {
			t.Run(name+", "+spec, func(t *testing.T) {
				d := newDesk(t, peaks...)
				want := []string{last, newer}
				for i, n := range []string{"older", last, newer} {
					d.add(n, func(rv *v1alpha1.TakeCarePeakReview) {
						*rv = *ended0(n, -372+i, []v1alpha1.Peak{w}, 1, func(rv *v1alpha1.TakeCarePeakReview) {
							rv.Spec.Peaks = []v1alpha1.PeakName{winter}
							if n == newer {
								change(rv)
							}
						})
					})
				}
				if len(peaks) == 2 {
					want = append(want, spring)
					d.add(spring, func(rv *v1alpha1.TakeCarePeakReview) {
						*rv = *ended0(spring, -369, peaks[1:], 1, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Peaks = []v1alpha1.PeakName{spring} })
					})
				}
				_, err := (&Sweeper{Client: d.c, Namespace: ns, Clock: fixedClock(clock0)}).Sweep(context.Background())
				rvs := d.reviews()
				got := make([]string, 0, len(rvs))
				for _, rv := range rvs {
					got = append(got, rv.Name)
				}
				if name == "failed, no peaks named" && len(peaks) == 2 {
					// About no peak, and no longer the newest.
					want = []string{last, spring}
				}
				if err != nil || !slices.Equal(got, want) {
					t.Errorf("kept %v (%v), want %v", got, err, want)
				}
			})
		}
	}
}

// The review that checked the metrics route last is kept however old: an
// older proof, on a review kept for its peak, would count again.
func TestTheLastRouteCheckIsKept(t *testing.T) {
	w := ahead(winter, 60)
	d := newDesk(t, w)
	const digest = "sha256:" + "0"
	add := func(name string, days int, v v1alpha1.MetricsRouteVerdict) {
		d.add(name, func(rv *v1alpha1.TakeCarePeakReview) {
			*rv = *ended0(name, days, []v1alpha1.Peak{w}, 1, func(rv *v1alpha1.TakeCarePeakReview) {
				rv.Spec.Silent = v != v1alpha1.MetricsRouteProven
				if v != "" {
					rv.Status.MetricsRoute = &v1alpha1.MetricsRouteProof{Connector: connProm, RuleDigest: digest, Verdict: v, CheckedAt: metav1.NewTime(clock0.Add(time.Duration(days) * day))}
				}
			})
		})
	}
	add("proven", -372, v1alpha1.MetricsRouteProven)
	add("let-through", -371, v1alpha1.MetricsRouteLetThrough)
	add("later", -370, "")
	var c v1alpha1.TakeCareCoach
	if err := d.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: coachName}, &c); err != nil {
		t.Fatal(err)
	}
	c.Spec.Connectors.Metrics = connProm
	if err := d.c.Update(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	if n, err := (&Sweeper{Client: d.c, Namespace: ns, Clock: fixedClock(clock0)}).Sweep(context.Background()); n != 0 || err != nil {
		t.Errorf("deleted %d (%v): the last check, or the review its peak keeps, is gone", n, err)
	}
	if got := recordsOf(d.reviews(), &c).routeRecord(&c, connProm, digest); got.Proven || !got.Problem() {
		t.Errorf("the route's record is %+v", got)
	}
}

// A Coach has at most 200 ended reviews after a sweep, however recent: the
// oldest go first, but never the ones it keeps, which count, nor one that
// has not ended, which does not.
func TestAtMost200EndedReviews(t *testing.T) {
	w := ahead(winter, 60)
	d := newDesk(t, w)
	// The oldest gives the peak's floor: every later one is silent.
	d.add("covering", func(rv *v1alpha1.TakeCarePeakReview) { *rv = *ended0("covering", -30, []v1alpha1.Peak{w}, 1, nil) })
	d.add("waiting", func(rv *v1alpha1.TakeCarePeakReview) { rv.CreationTimestamp = metav1.NewTime(clock0.Add(-29 * day)) })
	d.add("others", func(rv *v1alpha1.TakeCarePeakReview) {
		*rv = *ended0("others", -29, nil, 0, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.CoachRef.Name = otherCoach })
	})
	for i := range 201 {
		name := fmt.Sprintf("r%03d", i)
		d.add(name, func(rv *v1alpha1.TakeCarePeakReview) {
			*rv = *ended0(name, -20, []v1alpha1.Peak{w}, 0, func(rv *v1alpha1.TakeCarePeakReview) {
				rv.Spec.Silent, rv.CreationTimestamp = true, metav1.NewTime(clock0.Add(-20*day+time.Duration(i)*time.Minute))
			})
		})
	}
	s := &Sweeper{Client: d.c, Namespace: ns, Clock: fixedClock(clock0)}
	n, err := s.Sweep(context.Background())
	got := make([]string, 0, 4)
	for _, rv := range d.reviews()[:4] {
		got = append(got, rv.Name)
	}
	slices.Sort(got[1:3])
	if want := []string{"covering", "others", "waiting", "r002"}; err != nil || n != 2 || !slices.Equal(got, want) {
		t.Errorf("deleted %d (%v), the oldest left %v, want 2 and %v", n, err, got, want)
	}
	if n, err := s.Sweep(context.Background()); n != 0 || err != nil {
		t.Errorf("a second sweep deleted %d (%v)", n, err)
	}
}

// A review that no Coach took, refused before it started, is kept a week;
// one that started, or that a Coach took, the whole retention.
func TestARefusedReviewExpiresSooner(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	add := func(name string, age time.Duration, change func(*v1alpha1.TakeCarePeakReview)) {
		d.add(name, func(rv *v1alpha1.TakeCarePeakReview) {
			byHand(rv)
			rv.CreationTimestamp = metav1.NewTime(clock0.Add(-age))
			rv.Status.Phase, rv.Status.CompletedAt = v1alpha1.RunFailed, new(metav1.NewTime(clock0.Add(-age)))
			if change != nil {
				change(rv)
			}
		})
	}
	owned := func(uid types.UID) func(*v1alpha1.TakeCarePeakReview) {
		return func(rv *v1alpha1.TakeCarePeakReview) {
			rv.OwnerReferences = unitReview("x", nil).OwnerReferences
			rv.OwnerReferences[0].UID = uid
		}
	}
	add("refused-old", 7*day, nil)
	add("refused-recent", 7*day-time.Second, nil)
	add("another-object's", 7*day, owned(uidOther))
	add("no-such-coach", 7*day, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.CoachRef.Name = otherCoach })
	add("waits", 30*day, func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Status.Phase, rv.Status.CompletedAt = v1alpha1.RunQueued, nil
	})
	add("started", 30*day, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.StartedAt = rv.Status.CompletedAt })
	add("taken", 30*day, owned(uidCoach))
	add("taken-newest", 29*day, owned(uidCoach))
	n, err := (&Sweeper{Client: d.c, Namespace: ns, Clock: fixedClock(clock0)}).Sweep(t.Context())
	got := map[string]bool{}
	for _, rv := range d.reviews() {
		got[rv.Name] = true
	}
	if want := map[string]bool{"refused-recent": true, "waits": true, "started": true, "taken": true, "taken-newest": true}; err != nil || n != 3 || !maps.Equal(got, want) {
		t.Errorf("deleted %d (%v), kept %v", n, err, got)
	}
	// A shorter retention is not lengthened.
	n, err = (&Sweeper{Client: d.c, Namespace: ns, Retention: 6 * day, Clock: fixedClock(clock0)}).Sweep(t.Context())
	if err != nil || n != 3 {
		t.Errorf("a retention of 6 days deleted %d (%v), want refused-recent, started and taken", n, err)
	}
}

// Retention (spec 19 §16): however old, a Coach keeps its newest ended
// review and, per peak still in its spec, the newest review of that peak
// and the one its floor comes from, with the newest real one beside a
// newest that was dropped; a Queued or Running review is never deleted.
func TestSweep(t *testing.T) {
	w := ahead(winter, 60)
	d := newDesk(t, w)
	// old adds an ended review of peak, days before clock0.
	old := func(name string, days int, peak v1alpha1.PeakName, phase v1alpha1.RunPhase, change func(*v1alpha1.TakeCarePeakReview)) {
		d.add(name, func(rv *v1alpha1.TakeCarePeakReview) {
			*rv = *ended0(name, -days, []v1alpha1.Peak{w}, 1, func(rv *v1alpha1.TakeCarePeakReview) {
				rv.Spec.Trigger, rv.Spec.Peaks, rv.Status.Phase = beforeBy, []v1alpha1.PeakName{peak}, phase
				if peak != winter {
					rv.Status.Peaks = nil
				}
			})
			if change != nil {
				change(rv)
			}
		})
	}
	const gone = "last-year"
	old("covering-older", 500, winter, v1alpha1.RunCompleted, nil)
	old("covering", 490, winter, v1alpha1.RunCompleted, nil)
	old("silent", 480, winter, v1alpha1.RunCompleted, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Silent = true })
	// Nobody's: it gives no floor, so it is not kept, however recent.
	old("nobodys", 435, winter, v1alpha1.RunCompleted, func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = nil })
	// Created before the covering one and ended after it: not the newest.
	old("ended-late", 495, winter, v1alpha1.RunCompleted, func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Status.CompletedAt = new(metav1.NewTime(clock0.Add(-436 * day)))
	})
	old("failed", 470, winter, v1alpha1.RunFailed, nil)
	old("replay-newest-of-the-peak", 460, winter, v1alpha1.RunCompleted, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Trigger = afterBy })
	old("gone-older", 450, gone, v1alpha1.RunCompleted, nil)
	old("newest-ended", 440, gone, v1alpha1.RunDropped, nil)
	old("running", 600, winter, v1alpha1.RunRunning, nil)
	old("queued", 600, winter, v1alpha1.RunQueued, nil)
	old("no-coach", 400, winter, v1alpha1.RunFailed, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.CoachRef.Name = otherCoach })
	old("no-coach-recent", 364, winter, v1alpha1.RunFailed, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.CoachRef.Name = otherCoach })

	names := func() string {
		rvs := d.reviews()
		out := make([]string, 0, len(rvs))
		for _, rv := range rvs {
			out = append(out, rv.Name)
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	all := names()
	// The Coaches cannot be read: nothing is known to be kept, nothing is
	// deleted.
	broken := interceptor.NewClient(d.c, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*v1alpha1.TakeCareCoachList); ok {
			return errors.New("no answer")
		}
		return c.List(ctx, list, opts...)
	}})
	if n, err := (&Sweeper{Client: broken, Namespace: ns, Clock: fixedClock(clock0)}).Sweep(context.Background()); err == nil || n != 0 || names() != all {
		t.Errorf("Coaches not read: deleted %d, %v", n, err)
	}
	s := &Sweeper{Client: d.c, Namespace: ns, Clock: fixedClock(clock0)}
	n, err := s.Sweep(context.Background())
	const want = "covering gone-older newest-ended no-coach-recent queued replay-newest-of-the-peak running"
	if got := names(); err != nil || n != 6 || got != want {
		t.Errorf("deleted %d (%v), kept %s, want %s", n, err, got, want)
	}
	// The floor still comes from the review kept for it.
	if c := d.at(0); len(c.Status.Floor) != 1 {
		t.Errorf("floor %+v, entries %q", c.Status.Floor, entries(c))
	}
}
