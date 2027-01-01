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

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// TestRunnerEnds is every end of a review on a fake API server, and
// TestRunnerUnderTheOperatorsRoles the same on a real one, with the
// operator's own rights.
func TestRunnerEnds(t *testing.T) {
	t.Parallel()
	for _, e := range slices.Concat(ends, posts) {
		t.Run(e.name, func(t *testing.T) {
			t.Parallel()
			e.run(fakeStage(t))
		})
	}
}

func TestRunnerUnderTheOperatorsRoles(t *testing.T) {
	t.Parallel()
	admin, operator, live := realServer(t)
	newStage(t, admin, operator, live).build()
	for _, e := range slices.Concat(ends, posts) {
		t.Run(e.name, func(t *testing.T) {
			s := newStage(t, admin, operator, live)
			e.run(s)
			// The next one starts on a ground without this one's objects.
			if s.halt != nil {
				s.halt()
			}
			for _, o := range []client.Object{&v1alpha1.TakeCarePeakReview{}, &v1alpha1.TakeCareCoach{}} {
				if err := admin.DeleteAllOf(context.Background(), o, client.InNamespace(ns)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// play is one story of the runner's.
type play struct {
	name string
	run  func(*stage)
}

// ends are the ends of a review (spec 19 §9).
var ends = []play{
	{"completed", func(s *stage) {
		s.play()
		s.ready("a", nil)
		s.review("r", "a", nil)
		rv := s.phase("r", v1alpha1.RunCompleted, "")
		st := rv.Status
		if st.Reason != "" || len(st.Findings) != 1 || st.Findings[0].Text != goodText || st.Verdicts[0].Summary != "Not ready." ||
			st.StartedAt == nil || st.CompletedAt == nil || st.Attempts != 1 || st.Engine == nil || st.Engine.TaskID != firstTask {
			s.t.Errorf("status %+v", st)
		}
		if !slices.ContainsFunc(st.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool {
			return b.Reason == v1alpha1.PeakBlindUnknownFindingID && b.Ref == "1"
		}) || !slices.ContainsFunc(st.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool { return b.Reason == v1alpha1.PeakBlindMetricsRouteUnproven }) {
			s.t.Errorf("blind spots %+v", st.BlindSpots)
		}
		if c := meta.FindStatusCondition(st.Conditions, v1alpha1.ConditionUsageAttributed); c == nil || c.Status != metav1.ConditionFalse || c.Message != "the operator measures no usage" {
			s.t.Errorf("UsageAttributed = %+v", c)
		}
		s.unpublished(rv)
		sent, canceled := s.engine.seen()
		if len(sent) != 1 || len(canceled) != 0 || sent[0].Agent != coachagent.AgentName(s.getCoach(s.t, "a")) || sent[0].GatewayURL != gwURL ||
			!strings.Contains(sent[0].Message, hReq) || !strings.Contains(sent[0].Message, "Level: Apprentice") {
			s.t.Errorf("sent %+v, canceled %v", sent, canceled)
		}
	}},
	{"an answer that cannot be read", func(s *stage) {
		s.engine.text = "The checkout gives first."
		s.play()
		s.ready("a", nil)
		s.review("r", "a", nil)
		s.factsAlone(s.phase("r", v1alpha1.RunCompleted, coachagent.ErrUnreadable.Error()))
	}},
	{"the engine fails", func(s *stage) {
		s.engine.set(engine.OutcomeFailed)
		s.play()
		s.ready("a", nil)
		s.review("r", "a", nil)
		s.factsAlone(s.phase("r", v1alpha1.RunCompleted, reasonEngine))
	}},
	{"the agent asks", func(s *stage) {
		s.engine.mode, s.engine.reason = engine.OutcomeAsked, engine.ReasonQuestionAsked
		s.play()
		s.ready("a", nil)
		s.review("r", "a", nil)
		s.factsAlone(s.phase("r", v1alpha1.RunCompleted, reasonQuestion))
		if _, canceled := s.engine.seen(); !slices.Equal(canceled, []string{firstTask}) {
			s.t.Errorf("canceled %v", canceled)
		}
	}},
	{"the deadline", func(s *stage) {
		s.engine.set("")
		s.play()
		s.ready("a", nil)
		s.review("r", "a", nil)
		s.following("r")
		s.clock.by.Add(int64(defaultTimeout))
		s.nothing(s.phase("r", v1alpha1.RunFailed, failNotFinished+": "))
		if _, canceled := s.engine.seen(); !slices.Equal(canceled, []string{firstTask}) {
			s.t.Errorf("canceled %v", canceled)
		}
	}},
	{"deleted while its agent works", func(s *stage) {
		s.engine.set("")
		s.play()
		s.ready("a", nil)
		s.review("kept", "a", func(rv *v1alpha1.TakeCarePeakReview) { rv.Finalizers = []string{keeps} })
		rv := s.following("kept")
		s.delete(rv)
		s.nothing(s.phase("kept", v1alpha1.RunFailed, errGone.Error()))
		s.release("kept")
		// One nothing keeps, then another of its name: neither its run nor
		// its end is the first one's.
		s.review("r", "a", nil)
		first := s.following("r")
		s.delete(first)
		s.review("r", "a", func(rv *v1alpha1.TakeCarePeakReview) { rv.UID = secondUID })
		eventually(s.t, "the first one's task canceled", func() (bool, string) {
			_, canceled := s.engine.seen()
			return slices.Equal(canceled, []string{firstTask, secondTask}), strings.Join(canceled, ", ")
		})
		s.engine.set(engine.OutcomeCompleted)
		second := s.phase("r", v1alpha1.RunCompleted, "")
		if second.UID == first.UID || second.Status.Engine.TaskID != "t-3" {
			s.t.Errorf("task %s of %s", second.Status.Engine.TaskID, second.UID)
		}
	}},
	{"a restart while its agent works", func(s *stage) {
		s.engine.set("")
		s.play()
		s.ready("a", nil)
		s.review("r", "a", nil)
		before := s.following("r")
		s.halt()
		if rv := s.following("r"); !collected(&rv.Status) {
			s.t.Fatalf("a stopped operator leaves %+v", rv.Status)
		}
		s.clock.by.Add(int64(defaultTimeout * 6 / 10))
		s.engine.set(engine.OutcomeCompleted)
		s.play()
		rv := s.phase("r", v1alpha1.RunCompleted, "")
		if !rv.Status.StartedAt.Equal(before.Status.StartedAt) || rv.Status.Attempts != 2 || rv.Status.Findings[0].Text != goodText {
			s.t.Errorf("status %+v", rv.Status)
		}
		if sent, _ := s.engine.seen(); len(sent) != 1 || len(s.ground.collections()) != 1 {
			s.t.Errorf("sent %d times, collected %d times", len(sent), len(s.ground.collections()))
		}
		if c := meta.FindStatusCondition(rv.Status.Conditions, v1alpha1.ConditionUsageAttributed); c == nil || c.Message != usageResumed {
			s.t.Errorf("UsageAttributed = %+v", c)
		}
	}},
	{"a restart before the send's answer", func(s *stage) {
		s.engine.set("")
		s.play()
		s.ready("a", nil)
		s.review("r", "a", nil)
		s.following("r")
		s.halt()
		s.status("r", func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Engine = nil })
		s.engine.set(engine.OutcomeCompleted)
		s.play()
		rv := s.phase("r", v1alpha1.RunCompleted, "")
		if sent, _ := s.engine.seen(); len(sent) != 1 || rv.Status.Engine == nil || rv.Status.Engine.TaskID != firstTask {
			s.t.Errorf("sent %d times, engine %+v", len(sent), rv.Status.Engine)
		}
	}},
	{"a finding on the nodes together", nodesTogether},
	{"a pause", func(s *stage) {
		until := func(c *v1alpha1.TakeCareCoach) {
			c.Annotations = map[string]string{v1alpha1.AnnotationPausedUntil: instant(s.clock.Now().Add(time.Hour))}
		}
		s.ready("a", until)
		// One waits; the other ran when the operator stopped.
		s.review("r", "a", nil)
		s.review("adopted", "a", nil)
		s.play()
		s.phase("adopted", v1alpha1.RunQueued, "Paused: the Coach a is paused until ")
		s.halt()
		s.status("adopted", func(st *v1alpha1.TakeCarePeakReviewStatus) {
			st.Phase, st.Reason, st.StartedAt, st.Attempts = v1alpha1.RunRunning, "", &metav1.Time{Time: s.clock.Now().Truncate(time.Second)}, 1
		})
		s.play()
		for _, name := range []string{"r", "adopted"} {
			s.phase(name, v1alpha1.RunQueued, "Paused: the Coach a is paused until ")
		}
		if sent, _ := s.engine.seen(); len(sent) != 0 || len(s.ground.collections()) != 0 {
			s.t.Errorf("sent %d times, collected %d times while paused", len(sent), len(s.ground.collections()))
		}
		s.update(s.t, "a", func(c *v1alpha1.TakeCareCoach) { c.Annotations = nil })
		for _, name := range []string{"r", "adopted"} {
			s.phase(name, v1alpha1.RunCompleted, "")
		}
	}},
	{"two Coaches at once", func(s *stage) {
		open := s.ground.close()
		defer open()
		s.engine.set("")
		s.play()
		s.ready("a", nil)
		s.ready("b", nil)
		s.review("ra", "a", nil)
		s.phase("ra", v1alpha1.RunRunning, "")
		s.review("rb", "b", nil)
		s.review("ra2", "a", nil)
		// One collection at a time in the whole operator: the other waits
		// Queued, its deadline not running.
		if rv := s.phase("rb", v1alpha1.RunQueued, ReasonWaitingForSlot+": review ra collects"); rv.Status.StartedAt != nil {
			s.t.Errorf("rb started at %v", rv.Status.StartedAt)
		}
		s.phase("ra2", v1alpha1.RunQueued, ReasonCoachBusy+": the Coach a runs review ra")
		open()
		// The agents' part is not one at a time.
		s.following("ra")
		s.following("rb")
		s.engine.set(engine.OutcomeCompleted)
		for _, name := range []string{"ra", "rb", "ra2"} {
			s.phase(name, v1alpha1.RunCompleted, "")
		}
	}},
}

func (s *stage) delete(rv *v1alpha1.TakeCarePeakReview) {
	s.t.Helper()
	if err := s.c.Delete(context.Background(), rv); err != nil {
		s.t.Fatal(err)
	}
}

// release takes a review's finalizer away.
func (s *stage) release(name string) {
	s.t.Helper()
	var rv v1alpha1.TakeCarePeakReview
	if err := s.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &rv); err != nil {
		s.t.Fatal(err)
	}
	rv.Finalizers = nil
	if err := s.c.Update(context.Background(), &rv); err != nil {
		s.t.Fatal(err)
	}
}

// A review whose half of the timeout is gone fails, whether it lasted or
// was resumed: no restart gives it a new half (spec 19 §9).
func TestTheCollectorHasHalfTheTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		since time.Duration
		ends  v1alpha1.RunPhase
	}{
		{"within its half", defaultTimeout/2 - 30*time.Second, v1alpha1.RunCompleted},
		{"past its half", defaultTimeout/2 + time.Second, v1alpha1.RunFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := fakeStage(t)
			s.ready("a", nil)
			s.review("r", "a", nil)
			s.play()
			s.phase("r", v1alpha1.RunCompleted, "")
			s.halt()
			s.status("r", func(st *v1alpha1.TakeCarePeakReviewStatus) {
				*st = v1alpha1.TakeCarePeakReviewStatus{}
				st.Phase, st.StartedAt = v1alpha1.RunRunning, &metav1.Time{Time: s.clock.Now().Add(-tc.since).Truncate(time.Second)}
			})
			s.play()
			reason := ""
			if tc.ends == v1alpha1.RunFailed {
				reason = failCollector
			}
			rv := s.phase("r", tc.ends, reason)
			if tc.ends == v1alpha1.RunFailed {
				s.nothing(rv)
			}
		})
	}
}

// left makes a queued review one an operator left Running, before it is
// played.
func (s *stage) left(name string, started time.Time) {
	s.t.Helper()
	s.status(name, func(st *v1alpha1.TakeCarePeakReviewStatus) {
		st.Phase, st.StartedAt, st.Attempts = v1alpha1.RunRunning, &metav1.Time{Time: started.Truncate(time.Second)}, 1
	})
}

// A default baseline is resolved at the review's start, which the
// controller reads it at again, however late the collector reads: here a
// nearer window ends in between.
func TestTheBaselineIsTheStarts(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	now := s.clock.Now()
	started := now.Add(-defaultTimeout / 3).Truncate(time.Second)
	peak, end := v1alpha1.Peak{}, now.Add(7*day).UTC().Truncate(time.Second)
	at := func(when time.Time) string { return collect.Window(collect.Baseline(peak, when)) }
	for peak = peakAt(winter, end.Add(-time.Hour), end); at(started) == at(now.Add(-time.Minute)); end = end.Add(-time.Minute) {
		peak = peakAt(winter, end.Add(-time.Hour), end)
	}
	c := s.ready("a", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = []v1alpha1.Peak{peak} })
	s.review("r", "a", func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)} })
	s.left("r", started)
	s.play()
	rv := s.phase("r", v1alpha1.RunCompleted, "")
	if got := rv.Status.Peaks[0].Baseline; got != at(started) {
		t.Errorf("baseline %s, want %s", got, at(started))
	}
}

// A review resumed keeps its first deadline.
func TestAResumedReviewKeepsItsDeadline(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.engine.set("")
	s.play()
	s.ready("a", nil)
	s.review("r", "a", nil)
	s.following("r")
	s.halt()
	s.clock.by.Add(int64(defaultTimeout * 6 / 10))
	s.play()
	eventually(t, "the review resumed", func() (bool, string) {
		rv := s.following("r")
		return rv.Status.Attempts == 2, fmt.Sprint(rv.Status.Attempts)
	})
	s.clock.by.Add(int64(defaultTimeout * 4 / 10))
	s.nothing(s.phase("r", v1alpha1.RunFailed, failNotFinished))
}

// A review that holds its facts collects nothing more: it waits for no
// collection of another Coach's.
func TestAResumedReviewWaitsForNoCollection(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.engine.set("")
	s.play()
	s.ready("a", nil)
	s.ready("b", nil)
	s.review("ra", "a", nil)
	s.following("ra")
	s.halt()
	s.update(t, "a", func(c *v1alpha1.TakeCareCoach) {
		c.Annotations = map[string]string{v1alpha1.AnnotationPausedUntil: instant(s.clock.Now().Add(time.Hour))}
	})
	open := s.ground.close()
	defer open()
	s.engine.set(engine.OutcomeCompleted)
	s.play()
	s.phase("ra", v1alpha1.RunQueued, "Paused")
	s.review("rb", "b", nil)
	s.phase("rb", v1alpha1.RunRunning, "")
	s.update(t, "a", func(c *v1alpha1.TakeCareCoach) { c.Annotations = nil })
	s.phase("ra", v1alpha1.RunCompleted, "")
	s.phase("rb", v1alpha1.RunRunning, "")
}

// A write is for the very review that ran: one of the same name made since
// is not touched.
func TestAWriteIsForOneReview(t *testing.T) {
	s := fakeStage(t)
	s.review("r", "a", nil)
	s.left("r", s.clock.Now())
	w := &Runner{Client: s.op, Reader: s.live}
	// Of the same attempt number: its UID alone tells it.
	before := unitReview("r", func(rv *v1alpha1.TakeCarePeakReview) { rv.UID, rv.Status.Attempts = "uid-before", 1 })
	if err := w.write(t.Context(), before, recordSend("c")); !errors.Is(err, errNotRunning) {
		t.Errorf("err = %v", err)
	}
	if rv := s.phase("r", v1alpha1.RunRunning, ""); rv.Status.SendContextID != "" {
		t.Error("another review's send is recorded")
	}
	// Nor is another attempt of the same one.
	first := s.phase("r", v1alpha1.RunRunning, "").DeepCopy()
	s.status("r", func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Attempts++ })
	if err := w.write(t.Context(), first, recordSend("c")); !errors.Is(err, errNotRunning) {
		t.Errorf("an earlier attempt's write: %v", err)
	}
}

// A review that another run took up while the agent was followed is that
// run's to end: the first one writes no outcome.
func TestAnEndIsForOneAttempt(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.engine.set("")
	s.play()
	s.ready("a", nil)
	s.review("r", "a", nil)
	rv := s.following("r")
	s.status("r", func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Attempts++ })
	s.engine.set(engine.OutcomeCompleted)
	eventually(t, "the first run's end", func() (bool, string) { return !s.w.Holds(client.ObjectKeyFromObject(rv)), "still held" })
	if err := s.c.Get(t.Context(), client.ObjectKeyFromObject(rv), rv); err != nil {
		t.Fatal(err)
	}
	if st := rv.Status; st.Phase != v1alpha1.RunRunning || st.Attempts != 2 || st.CompletedAt != nil {
		t.Errorf("the first run ended the second's attempt: %+v", st.RunStatus)
	}
}

// A collector that hangs is stopped at half the timeout, and gives its
// place back.
func TestAHungCollectorGivesItsPlaceBack(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	open := s.ground.close()
	defer open()
	s.ready("a", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Reviews.Timeout = &metav1.Duration{Duration: 3 * time.Second}
	})
	s.ready("b", nil)
	s.play()
	s.review("ra", "a", nil)
	s.phase("ra", v1alpha1.RunRunning, "")
	s.review("rb", "b", nil)
	s.phase("rb", v1alpha1.RunQueued, ReasonWaitingForSlot)
	s.nothing(s.phase("ra", v1alpha1.RunFailed, failCollector))
	open()
	s.phase("rb", v1alpha1.RunCompleted, "")
	if sent, _ := s.engine.seen(); len(sent) != 1 {
		t.Errorf("sent %d times", len(sent))
	}
}

// What a review cannot start with fails it, with nothing sent; a Coach
// whose Bib or equipment is awaited keeps it Queued.
func TestAReviewThatCannotStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prepare func(*stage)
		review  func(*v1alpha1.TakeCarePeakReview)
		phase   v1alpha1.RunPhase
		reason  string
	}{
		{"a Coach not Ready", func(s *stage) { s.setCondition("a", v1alpha1.ConditionReady, false, ReasonNotReady) }, nil, v1alpha1.RunFailed, failNotReady},
		{"a suspended Coach", func(s *stage) {
			s.update(s.t, "a", func(c *v1alpha1.TakeCareCoach) { c.Spec.Suspend = true })
		}, nil, v1alpha1.RunFailed, failNotReady},
		{"no gateway", func(s *stage) {
			var p v1alpha1.TakeCarePlatform
			if err := s.c.Get(context.Background(), client.ObjectKey{Name: "main"}, &p); err != nil {
				s.t.Fatal(err)
			}
			p.Status.GatewayURL = ""
			if err := s.c.Status().Update(context.Background(), &p); err != nil {
				s.t.Fatal(err)
			}
		}, nil, v1alpha1.RunFailed, failGateway},
		{"a peak that is gone", func(*stage) {}, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Peaks = []v1alpha1.PeakName{spring} }, v1alpha1.RunFailed, failUnknownPeak},
		{"a replay whose peak was moved ahead", func(*stage) {}, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.Spec.Peaks = afterBy, []v1alpha1.PeakName{winter}
		}, v1alpha1.RunFailed, failPeakMoved},
		{"a connector's name that is none", func(s *stage) {
			s.update(s.t, "a", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Metrics = "prom/x" })
		}, nil, v1alpha1.RunFailed, failConnName},
		{"a Bib to come", func(s *stage) {
			s.setCondition("a", v1alpha1.ConditionEngineReady, false, v1alpha1.ReasonBibPending)
		}, nil, v1alpha1.RunQueued, v1alpha1.ReasonBibPending + ": the Coach a waits "},
		{"instructions not listed", func(s *stage) {
			s.setCondition("a", v1alpha1.ConditionReady, false, v1alpha1.ReasonInstructionsNotListed)
		}, nil, v1alpha1.RunQueued, v1alpha1.ReasonInstructionsNotListed + ": the Coach a waits "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := fakeStage(t)
			c := s.ready("a", nil)
			tc.prepare(s)
			s.review("r", "a", func(rv *v1alpha1.TakeCarePeakReview) {
				if tc.review != nil {
					tc.review(rv)
				}
				if rv.Spec.Trigger == afterBy {
					rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)}
				}
			})
			s.play()
			rv := s.phase("r", tc.phase, tc.reason)
			if tc.phase == v1alpha1.RunFailed {
				s.nothing(rv)
			}
			if sent, _ := s.engine.seen(); len(sent) != 0 {
				t.Errorf("sent %d times", len(sent))
			}
		})
	}
}

// A Coach with no coming peak has nothing to order nor to explain: its
// review completes and no model is called.
func TestNoComingPeakAsksNoAgent(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.ready("a", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = nil })
	s.play()
	s.review("r", "a", nil)
	rv := s.phase("r", v1alpha1.RunCompleted, reasonNoPeak)
	s.unpublished(rv)
	if sent, _ := s.engine.seen(); len(sent) != 0 || rv.Status.Counts == nil {
		t.Errorf("sent %d times, counts %v", len(sent), rv.Status.Counts)
	}
}

// A send that lost its answer is looked up and followed, never made twice.
func TestALostAnswerIsNotSentAgain(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.engine.lose = 1
	s.ready("a", nil)
	s.play()
	s.review("r", "a", nil)
	rv := s.phase("r", v1alpha1.RunCompleted, "")
	if sent, _ := s.engine.seen(); len(sent) != 1 || rv.Status.Reason != "" {
		t.Errorf("sent %d times, %q", len(sent), rv.Status.Reason)
	}
}

// The review runs at the lower of its own level and its Coach's effective
// one; a level nobody knows is Apprentice's.
func TestTheLowerLevel(t *testing.T) {
	const a, p, e = v1alpha1.LevelApprentice, v1alpha1.LevelPractitioner, v1alpha1.LevelExpert
	for _, tc := range []struct{ x, y, want v1alpha1.Level }{
		{a, a, a}, {a, p, a}, {p, a, a}, {p, p, p}, {p, e, p}, {e, p, p}, {e, e, e}, {e, a, a}, {"", e, a}, {e, "Master", a},
	} {
		if got := lower(tc.x, tc.y); got != tc.want {
			t.Errorf("lower(%q, %q) = %s, want %s", tc.x, tc.y, got, tc.want)
		}
	}
	for _, own := range []v1alpha1.Level{"", a, p, e} {
		for _, coach := range []v1alpha1.Level{"", a, p, e} {
			c := unitCoach()
			c.Spec.Level = coach
			rv := unitReview("r", func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Level = own })
			if got := levelOf(rv, c); got != a {
				t.Errorf("a %q review of a %q Coach runs at %s", own, coach, got)
			}
		}
	}
}

// The collector reads the cluster connectors of the spec, each in the
// scope's namespaces it reads, with the tools discovered as state.
func TestClusters(t *testing.T) {
	s := fakeStage(t)
	s.connector(t, connMap, v1alpha1.ConnectorMap, nil, true)
	s.connector(t, "down", v1alpha1.ConnectorCluster, k8sTools, false)
	c := s.ready("a", func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Connectors.Cluster = []string{"down", connK8s, connMap, "missing"}
		c.Spec.Scope.Namespaces = []v1alpha1.Namespace{shop, elsewhere}
	})
	s.w = &Runner{Client: s.op, Reader: s.op}
	got, err := s.w.clusters(context.Background(), c, gwURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Connector != "down" || !got[0].NotReady || got[1].Connector != connK8s || got[1].NotReady {
		t.Fatalf("clusters %+v", got)
	}
	ep := got[1].Endpoint
	if ep.URL != gwURL+"/mcp/"+ns+"/coach.a/"+connK8s || !ep.Coach || ep.Bib || !slices.Equal(ep.Namespaces, []string{string(shop)}) || !slices.Equal(got[1].Namespaces, ep.Namespaces) {
		t.Errorf("endpoint %+v", ep)
	}
	if d := cmp.Diff(map[string]bool{"resources_get": true, listAny: true, podsLog: false}, ep.StateTools); d != "" {
		t.Errorf("state tools:\n%s", d)
	}
}

// The message names, per peak, the newest completed review that said
// something of it, silent ones and the review itself aside.
func TestPrevious(t *testing.T) {
	said := func(name string, age int, change func(*v1alpha1.TakeCarePeakReview)) *v1alpha1.TakeCarePeakReview {
		return unitReview(name, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.CreationTimestamp = metav1.NewTime(clock0.Add(-time.Duration(age) * time.Hour))
			rv.Status.Phase = v1alpha1.RunCompleted
			rv.Status.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: winter, Verdict: v1alpha1.PeakAtRisk}}
			change(rv)
		})
	}
	now := said("now", 0, func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Status.Peaks = []v1alpha1.ReviewedPeak{{Name: winter}, {Name: spring}, {Name: autumn}}
	})
	h := records{now,
		said("silent", 1, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Silent = true }),
		said("failed", 2, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunFailed }),
		said("springs", 3, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Status.Verdicts, rv.Status.Findings = nil, []v1alpha1.PeakFinding{{ID: "f1", Peak: spring}, {ID: "f2", Peak: winter}}
		}),
		said("older", 4, func(*v1alpha1.TakeCarePeakReview) {}),
	}
	want := []coachagent.Previous{
		{Peak: winter, Review: "springs", Findings: []string{"f2"}},
		{Peak: spring, Review: "springs", Findings: []string{"f1"}},
	}
	scope := []v1alpha1.Namespace{shop}
	if d := cmp.Diff(want, previous(h, now, scope)); d != "" {
		t.Error(d)
	}
	h[3].Status.Findings = h[3].Status.Findings[:1]
	if got := previous(h, now, scope); got[0].Review != "older" || got[0].Verdict != v1alpha1.PeakAtRisk || got[0].Findings == nil {
		t.Errorf("winter's %+v", got[0])
	}
	// Each finding on a namespace the scope no longer has is counted, whether
	// its id or its object says so, and a review left with none still stands.
	object := func(on v1alpha1.Namespace) *v1alpha1.ObjectReference {
		return &v1alpha1.ObjectReference{Kind: "Deployment", Namespace: string(on), Name: "x"}
	}
	h[3].Status.Findings = []v1alpha1.PeakFinding{
		{ID: "H-MAX/winter/billing/Deployment/x", Peak: winter, Object: object(billing)},
		{ID: "H-MAX/winter/billing/Deployment/y", Peak: winter},
		{ID: "cut short", Peak: winter, Object: object(billing)},
		{ID: "H-MAX/winter/shop/Deployment/x", Peak: winter, Object: object(shop)},
		{ID: "N-CPU/winter", Peak: winter},
		{ID: "H-MAX/spring/billing/Deployment/x", Peak: spring, Object: object(billing)},
	}
	want = []coachagent.Previous{
		{Peak: winter, Review: h[3].Name, Findings: []string{"H-MAX/winter/shop/Deployment/x", "N-CPU/winter"}, LeftOut: 3},
		{Peak: spring, Review: h[3].Name, Findings: []string{}, LeftOut: 1},
	}
	if d := cmp.Diff(want, previous(h, now, scope)); d != "" {
		t.Error(d)
	}
	if got := previous(h, now, []v1alpha1.Namespace{ns, billing, shop}); len(got[0].Findings) != 5 || got[0].LeftOut+got[1].LeftOut != 0 {
		t.Errorf("a wider scope: %+v", got)
	}
}

// snapshots counts one more model call at each reading.
type snapshots struct{ n float64 }

func (c *snapshots) Snapshot(context.Context) (usage.Counters, error) {
	c.n++
	return usage.Counters{ModelCalls: c.n, Input: 100 * c.n, Output: 10 * c.n}, nil
}

// The usage is the Coach's own model route's, approximate after a review
// the engine may still run.
func TestUsageIsMeasured(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.ready("a", nil)
	s.play(func(w *Runner) {
		w.Usage = func(*v1alpha1.TakeCarePlatform) usage.Source { return &snapshots{} }
	})
	s.review("r1", "a", nil)
	rv := s.phase("r1", v1alpha1.RunCompleted, "")
	if u := rv.Status.Usage; u == nil || u.ModelCalls != 1 || u.Approximate || !meta.IsStatusConditionTrue(rv.Status.Conditions, v1alpha1.ConditionUsageAttributed) {
		t.Errorf("usage %+v, conditions %+v", u, rv.Status.Conditions)
	}
	s.engine.set("")
	s.review("r2", "a", nil)
	s.following("r2")
	s.clock.by.Add(int64(defaultTimeout))
	if rv := s.phase("r2", v1alpha1.RunFailed, failNotFinished); rv.Status.Usage == nil {
		t.Errorf("a review past its deadline says no usage: %+v", rv.Status.Conditions)
	}
	s.engine.set(engine.OutcomeCompleted)
	s.review("r3", "a", nil)
	if u := s.phase("r3", v1alpha1.RunCompleted, "").Status.Usage; u == nil || !u.Approximate {
		t.Errorf("usage %+v", u)
	}
}

// The runner holds every review until its resume is done, and stops the
// run of the one that is gone only.
func TestHoldsAndStop(t *testing.T) {
	w := &Runner{}
	key := types.NamespacedName{Namespace: ns, Name: "r"}
	if !w.Holds(key) {
		t.Error("before the resume, a review is not held")
	}
	w.resumed.Store(true)
	if w.Holds(key) {
		t.Error("a review nobody runs is held")
	}
	ctx, stop := context.WithCancelCause(context.Background())
	w.held = map[types.NamespacedName]run{key: {uid: "u1", stop: stop}}
	w.Stop(key, "u1")
	w.Stop(types.NamespacedName{Namespace: ns, Name: "r2"}, "")
	if !w.Holds(key) || ctx.Err() != nil {
		t.Error("the run of a review that stays is stopped")
	}
	w.Stop(key, "u2")
	if context.Cause(ctx) != errGone { //nolint:errorlint // the very cause
		t.Errorf("cause %v", context.Cause(ctx))
	}
}
