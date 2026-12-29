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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

const (
	automatic = "automatic"
	asked     = "asked"
	pausedFor = "Paused: the Coach a is paused until "
)

// automatic creates the review the Coach's controller makes before a peak.
func (s *stage) automatic(coach string) {
	s.t.Helper()
	c := s.getCoach(s.t, coach)
	s.review(automatic, coach, func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Spec.Trigger, rv.Spec.Peaks = beforeBy, []v1alpha1.PeakName{winter}
		rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)}
	})
}

// pause pauses a Coach for an hour, or ends its pause.
func (s *stage) pause(coach string, on bool) {
	s.t.Helper()
	s.update(s.t, coach, func(c *v1alpha1.TakeCareCoach) {
		c.Annotations = nil
		if on {
			c.Annotations = map[string]string{v1alpha1.AnnotationPausedUntil: instant(s.clock.Now().Add(time.Hour))}
		}
	})
}

func (s *stage) records(coach string) records {
	s.t.Helper()
	h, err := reviewsOf(context.Background(), s.c, s.getCoach(s.t, coach))
	if err != nil {
		s.t.Fatal(err)
	}
	return h
}

// A review on demand whose agent works when the operator stops keeps its
// Coach through the restart, a pause included: an automatic one made
// meanwhile starts after its end, and triggers and renderings are held as
// while it runs (spec 19 §3.3, §9).
func TestAResumedReviewKeepsItsCoach(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.engine.set("")
	s.ready("a", nil)
	s.play()
	s.review(asked, "a", nil)
	s.following(asked)
	s.halt()
	s.pause("a", true)
	s.play()
	s.phase(asked, v1alpha1.RunQueued, pausedFor)
	if h := s.records("a"); !h.inFlight() {
		t.Error("the review that waits to be resumed holds no trigger back")
	} else if name, _ := h.runningUntil(defaultTimeout); name != asked {
		t.Errorf("a new rendering waits for %q", name)
	}
	s.automatic("a")
	s.phase(automatic, v1alpha1.RunQueued, "")
	s.pause("a", false)
	s.following(asked)
	s.phase(automatic, v1alpha1.RunQueued, ReasonCoachBusy+": the Coach a runs review "+asked)
	if sent, _ := s.engine.seen(); len(sent) != 1 {
		t.Fatalf("sent %d times while the first task works", len(sent))
	}
	s.engine.set(engine.OutcomeCompleted)
	first, second := s.phase(asked, v1alpha1.RunCompleted, ""), s.phase(automatic, v1alpha1.RunCompleted, "")
	if first.Status.Engine.TaskID != firstTask || second.Status.Engine.TaskID != secondTask || second.Status.StartedAt.Before(first.Status.StartedAt) {
		t.Errorf("tasks %s and %s", first.Status.Engine.TaskID, second.Status.Engine.TaskID)
	}
}

// The task of a review that waits to be resumed is canceled when the review
// is deleted, before the Coach's next one is sent, whose usage is not
// claimed exact: no run of the first is there to cancel it.
func TestAResumedReviewDeletedWhileItWaits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		do   func(*stage, *v1alpha1.TakeCarePeakReview)
		next string
	}{
		{"deleted", func(s *stage, rv *v1alpha1.TakeCarePeakReview) { s.delete(rv) }, nextReview},
		{"kept by a finalizer", func(s *stage, rv *v1alpha1.TakeCarePeakReview) {
			rv.Finalizers = []string{"test.example/keep"}
			if err := s.c.Update(context.Background(), rv); err != nil {
				s.t.Fatal(err)
			}
			s.delete(rv)
		}, nextReview},
		{"its send not answered", func(s *stage, rv *v1alpha1.TakeCarePeakReview) { s.delete(rv) }, nextReview},
		{"its name taken", func(s *stage, rv *v1alpha1.TakeCarePeakReview) { s.delete(rv) }, asked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := fakeStage(t)
			s.engine.set("")
			s.ready("a", nil)
			s.play()
			s.review(asked, "a", nil)
			s.following(asked)
			s.halt()
			if tc.name == "its send not answered" {
				s.status(asked, func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Engine = nil })
			}
			s.pause("a", true)
			s.play(func(w *Runner) {
				w.Usage = func(*v1alpha1.TakeCarePlatform) usage.Source { return &snapshots{} }
			})
			tc.do(s, s.phase(asked, v1alpha1.RunQueued, pausedFor))
			s.review(tc.next, "a", func(rv *v1alpha1.TakeCarePeakReview) { rv.UID = "uid-next" })
			canceled := func(at string) {
				eventually(t, "its task canceled "+at, func() (bool, string) {
					sent, canceled := s.engine.seen()
					return len(sent) == 1 && slices.Equal(canceled, []string{firstTask}), fmt.Sprint(len(sent), canceled)
				})
			}
			canceled("during the pause")
			s.engine.set(engine.OutcomeCompleted)
			s.pause("a", false)
			rv := s.phase(tc.next, v1alpha1.RunCompleted, "")
			if u := rv.Status.Usage; rv.UID != "uid-next" || rv.Status.Engine.TaskID != secondTask || u == nil || !u.Approximate {
				t.Errorf("task %+v, usage %+v", rv.Status.Engine, u)
			}
			s.review("after", "a", nil)
			if u := s.phase("after", v1alpha1.RunCompleted, "").Status.Usage; u == nil || u.Approximate {
				t.Errorf("the usage of the one after is not exact: %+v", u)
			}
		})
	}
}

// A review resumed keeps its task when nothing ends it.
func TestAResumedReviewKeepsItsTask(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.engine.set("")
	s.ready("a", nil)
	s.play()
	s.review(asked, "a", nil)
	s.following(asked)
	s.halt()
	s.pause("a", true)
	s.play()
	s.phase(asked, v1alpha1.RunQueued, pausedFor)
	// Out of the queue for a moment, as after a read that failed.
	s.w.Queue.Remove(types.NamespacedName{Namespace: ns, Name: asked})
	s.engine.set(engine.OutcomeCompleted)
	s.pause("a", false)
	s.phase(asked, v1alpha1.RunCompleted, "")
	if sent, canceled := s.engine.seen(); len(sent) != 1 || len(canceled) != 0 {
		t.Errorf("sent %d times, canceled %v", len(sent), canceled)
	}
}

// A review that collected when the operator stopped goes on before an
// automatic one already in the queue: it would otherwise lose its half of
// the timeout behind it.
func TestAResumedReviewGoesBeforeTheQueue(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	open := s.ground.close()
	defer open()
	s.ready("a", nil)
	s.play()
	s.review(asked, "a", nil)
	s.phase(asked, v1alpha1.RunRunning, "")
	s.automatic("a")
	s.phase(automatic, v1alpha1.RunQueued, ReasonCoachBusy)
	s.halt()
	c := s.getCoach(t, "a")
	s.play(func(w *Runner) {
		var rv v1alpha1.TakeCarePeakReview
		if err := s.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: automatic}, &rv); err != nil {
			t.Fatal(err)
		}
		w.Queue.Add(client.ObjectKeyFromObject(&rv), turn(&rv))
	})
	eventually(t, "the first one resumed", func() (bool, string) {
		rv := s.phase(asked, v1alpha1.RunRunning, "")
		return rv.Status.Attempts == 2, fmt.Sprint(rv.Status.Attempts)
	})
	if rv := s.phase(automatic, v1alpha1.RunQueued, ""); rv.Status.StartedAt != nil || !controls(c, rv) {
		t.Errorf("the automatic one: %+v", rv.Status.RunStatus)
	}
	open()
	for _, name := range []string{asked, automatic} {
		s.phase(name, v1alpha1.RunCompleted, "")
	}
}

// A review that never started waits for the one underway even when that
// one is not in the queue: its read failed, for one.
func TestAReviewWaitsForTheOneUnderway(t *testing.T) {
	s := fakeStage(t)
	c := s.ready("a", nil)
	s.automatic("a")
	s.status(automatic, func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Phase = v1alpha1.RunQueued })
	s.review(asked, "a", func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)} })
	s.left(asked, s.clock.Now())
	s.status(asked, func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Phase = v1alpha1.RunQueued })
	w := &Runner{Client: s.op, Reader: s.live, Queue: runs.NewQueue(1)}
	owner, _, why := w.admit(t.Context(), types.NamespacedName{Namespace: ns, Name: automatic})
	if owner.Name != "a" || why != ReasonCoachBusy+": the Coach a runs review "+asked {
		t.Errorf("owner %s, why %q", owner, why)
	}
}

// The queue serves the reviews that started, on demand or not, before any
// that never did, however old, then the automatic ones, then the others.
func TestTheStartedReviewsGoFirst(t *testing.T) {
	made := func(name string, by v1alpha1.PeakReviewTrigger, age time.Duration, started bool) *v1alpha1.TakeCarePeakReview {
		return unitReview(name, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.CreationTimestamp = by, metav1.NewTime(clock0.Add(-age))
			if started {
				rv.Status.StartedAt = &metav1.Time{Time: clock0}
			}
		})
	}
	q := runs.NewQueue(4)
	for _, rv := range []*v1alpha1.TakeCarePeakReview{
		made("demanded", demandBy, 3*day, false), made("planned", beforeBy, 2*day, false),
		made("planned-started", beforeBy, time.Hour, true), made("demanded-started", demandBy, time.Minute, true),
	} {
		q.Hold(client.ObjectKeyFromObject(rv), turn(rv))
	}
	for _, want := range []string{"planned-started", "demanded-started", "planned", "demanded"} {
		if key, _, _ := q.NextExcept(t.Context(), nil); key.Name != want {
			t.Errorf("%s goes now, want %s", key.Name, want)
		}
	}
}

// The reviews of paused Coaches take no place from another's: with 16 of
// them waiting, as many as the queue holds, a fifth Coach's review before
// its peak starts at once. None is forgotten: each runs once its Coach is
// free, after a restart too.
func TestHeldReviewsTakeNoPlace(t *testing.T) {
	t.Parallel()
	const places = 16
	s := fakeStage(t)
	held := make([]string, 0, places)
	coaches := []string{"a", "b", "c", "d"}
	for _, coach := range coaches {
		s.ready(coach, nil)
		s.pause(coach, true)
		for i := range maxOnDemand {
			held = append(held, fmt.Sprintf("%s-%d", coach, i))
			s.review(held[len(held)-1], coach, nil)
		}
	}
	// No look again in between: a place freed for an instant is no place.
	s.play(func(w *Runner) { w.Queue, w.GateRetry = runs.NewQueue(places), time.Minute })
	for _, name := range held {
		s.phase(name, v1alpha1.RunQueued, "Paused: ")
	}
	s.ready("e", nil)
	s.automatic("e")
	s.phase(automatic, v1alpha1.RunCompleted, "")
	// One is out for an instant, while the runner looks at it.
	eventually(t, "every held review in the queue", func() (bool, string) {
		n := s.w.Queue.Len()
		return n == len(held), fmt.Sprint(n)
	})
	s.halt()
	for _, coach := range coaches {
		s.pause(coach, false)
	}
	s.play()
	for _, name := range held {
		s.phase(name, v1alpha1.RunCompleted, "")
	}
}

// A held review that is deleted is forgotten: reviews made and deleted
// under new names leave nothing behind in the runner.
func TestDeletedReviewsAreForgotten(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.ready("a", nil)
	s.pause("a", true)
	s.play()
	for i := range 3 {
		name := fmt.Sprintf("r-%d", i)
		s.review(name, "a", nil)
		rv := s.phase(name, v1alpha1.RunQueued, "Paused: ")
		if err := s.c.Delete(context.Background(), rv); err != nil {
			t.Fatal(err)
		}
		eventually(t, name+" out of the queue", func() (bool, string) { return !s.w.Queue.Contains(client.ObjectKeyFromObject(rv)), "" })
	}
	// Held back, then run once the pause ends: the runner looked at its
	// whole queue again in between.
	s.review("stays", "a", nil)
	s.phase("stays", v1alpha1.RunQueued, "Paused: ")
	s.pause("a", false)
	s.phase("stays", v1alpha1.RunCompleted, "")
	s.halt()
	if len(s.w.ownerOf) != 0 {
		t.Errorf("still known: %v", s.w.ownerOf)
	}
}

// A review deleted and made again under its name, for another Coach, does
// not wait for the first one's pause, even when the queue held the name all
// along.
func TestANameTakenByAnotherCoach(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.ready("a", nil)
	s.ready("b", nil)
	s.pause("a", true)
	s.play()
	// One of a's that is looked at first blocks a, and holds the name with it.
	s.review("first", "a", nil)
	s.phase("first", v1alpha1.RunQueued, "Paused: ")
	s.review("r", "a", func(rv *v1alpha1.TakeCarePeakReview) {
		rv.CreationTimestamp = metav1.NewTime(time.Now().Add(time.Second))
	})
	rv := s.phase("r", v1alpha1.RunQueued, "")
	key := client.ObjectKeyFromObject(rv)
	other := owned{uid: rv.UID, coach: types.NamespacedName{Namespace: ns, Name: "a"}}
	s.w.waits(key, other)
	s.w.Stop(key, rv.UID)
	if s.w.mu.Lock(); s.w.ownerOf[key] != other {
		t.Errorf("a review that stays is forgotten: %+v", s.w.ownerOf)
	}
	s.w.mu.Unlock()
	s.delete(rv)
	s.review("r", "b", func(rv *v1alpha1.TakeCarePeakReview) { rv.UID = secondUID })
	if got := s.phase("r", v1alpha1.RunCompleted, ""); got.UID != secondUID {
		t.Errorf("%s ran", got.UID)
	}
	s.phase("first", v1alpha1.RunQueued, "Paused: ")
}

// What the engine's server answers stays out of the operator's log and of
// the review: the log has the review's fixed reason and the error's class.
func TestTheServersTextIsNotLogged(t *testing.T) {
	t.Parallel()
	const canary = "PROMPT-CANARY from the server"
	s := fakeStage(t)
	s.engine.refuse = errors.New(canary)
	s.ready("a", nil)
	s.play()
	s.review("r", "a", nil)
	rv := s.phase("r", v1alpha1.RunCompleted, reasonSendUnknown)
	s.halt()
	s.factsAlone(rv)
	logs := strings.Join(s.logs, "\n")
	if strings.Contains(logs, "CANARY") || strings.Contains(fmt.Sprintf("%+v", rv.Status), "CANARY") {
		t.Errorf("the server's text is told:\n%s", logs)
	}
	if !strings.Contains(logs, "the peak review's run failed") || !strings.Contains(logs, reasonSendUnknown) || !strings.Contains(logs, `"class"="SendUnknown"`) {
		t.Errorf("the failure is not told:\n%s", logs)
	}
}

// The class of an error is from a closed set, whatever its text.
func TestClassOf(t *testing.T) {
	text := errors.New("CANARY")
	for want, err := range map[string]error{
		"CoachUnread": errCoachUnread, "AgentNotCurrent": runs.ErrAgentNotCurrent, "NoTask": runs.ErrNoTask, "SendUnknown": runs.ErrSendUnknown,
		"Timeout": context.DeadlineExceeded, "Read 502": &engine.ReadError{Status: 502, Err: text}, "Other": text,
	} {
		if got := classOf(fmt.Errorf("%w: %w", err, text)); got != want {
			t.Errorf("%v is %q, want %q", err, got, want)
		}
	}
}

// A Coach suspended before the send gets no new run: its review ends with
// the facts alone. A task already sent is followed to its end.
func TestASuspendedCoachIsSentNothingNew(t *testing.T) {
	t.Parallel()
	suspend := func(s *stage) { s.update(s.t, "a", func(c *v1alpha1.TakeCareCoach) { c.Spec.Suspend = true }) }
	t.Run("resumed with its facts, never sent", func(t *testing.T) {
		t.Parallel()
		s := fakeStage(t)
		s.engine.set("")
		s.ready("a", nil)
		s.play()
		s.review("r", "a", nil)
		s.following("r")
		s.halt()
		s.status("r", func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Engine, st.SendContextID = nil, "" })
		suspend(s)
		s.engine.set(engine.OutcomeCompleted)
		s.play()
		s.factsAlone(s.phase("r", v1alpha1.RunCompleted, reasonSuspended))
		if sent, _ := s.engine.seen(); len(sent) != 1 {
			t.Errorf("sent %d times, once before the restart", len(sent))
		}
	})
	t.Run("while it collects", func(t *testing.T) {
		t.Parallel()
		s := fakeStage(t)
		open := s.ground.close()
		defer open()
		s.ready("a", nil)
		s.play()
		s.review("r", "a", nil)
		s.phase("r", v1alpha1.RunRunning, "")
		suspend(s)
		open()
		s.factsAlone(s.phase("r", v1alpha1.RunCompleted, reasonSuspended))
		if sent, _ := s.engine.seen(); len(sent) != 0 {
			t.Errorf("sent %d times", len(sent))
		}
	})
	t.Run("its task lost", func(t *testing.T) {
		t.Parallel()
		s := fakeStage(t)
		s.engine.set("")
		s.ready("a", nil)
		s.play()
		s.review("r", "a", nil)
		s.following("r")
		suspend(s)
		s.engine.set(engine.OutcomeLost)
		s.factsAlone(s.phase("r", v1alpha1.RunCompleted, reasonSuspended))
		if sent, _ := s.engine.seen(); len(sent) != 1 {
			t.Errorf("sent %d times", len(sent))
		}
	})
	t.Run("its task at work", func(t *testing.T) {
		t.Parallel()
		s := fakeStage(t)
		s.engine.set("")
		s.ready("a", nil)
		s.play()
		s.review("r", "a", nil)
		s.following("r")
		s.halt()
		suspend(s)
		s.engine.set(engine.OutcomeCompleted)
		s.play()
		rv := s.phase("r", v1alpha1.RunCompleted, "")
		if sent, canceled := s.engine.seen(); len(sent) != 1 || len(canceled) != 0 || rv.Status.Reason != "" || rv.Status.Findings[0].Text != goodText {
			t.Errorf("sent %d times, canceled %v, %q, %+v", len(sent), canceled, rv.Status.Reason, rv.Status.Findings)
		}
	})
}

// The queuer writes on the review it read only: when its cache is behind,
// another of the same name made since is not touched.
func TestTheQueuerWritesOnItsReviewOnly(t *testing.T) {
	for name, stale := range map[string]func(*v1alpha1.TakeCarePeakReview){
		"past its bound":     func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning },
		"to queue":           func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = "" },
		"that waits":         func(*v1alpha1.TakeCarePeakReview) {},
		"of a Coach gone":    func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.CoachRef.Name = otherCoach },
		"with a bad Coach's": func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.CoachRef.Name = "a/b" },
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 60))
			// Each phase the queuer would change.
			phase := v1alpha1.RunRunning
			if name == "to queue" {
				phase = ""
			} else if name != "past its bound" {
				phase = v1alpha1.RunQueued
			}
			d.add("r", func(rv *v1alpha1.TakeCarePeakReview) { rv.UID, rv.Status.Phase = "uid-new", phase })
			before := d.reviews()[0]
			q := d.queuer(holder(false))
			q.Reader = d.c
			q.Queue.Add(types.NamespacedName{Namespace: ns, Name: "ahead"}, clock0)
			q.Client = interceptor.NewClient(d.c, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if rv, ok := obj.(*v1alpha1.TakeCarePeakReview); ok {
					*rv = *unitReview("r", func(rv *v1alpha1.TakeCarePeakReview) {
						rv.UID, rv.CreationTimestamp = "uid-old", metav1.NewTime(clock0.Add(-day))
						stale(rv)
					})
					return nil
				}
				return c.Get(ctx, key, obj, opts...)
			}})
			res, err := q.Reconcile(t.Context(), ctrl.Request{Namespace: ns, Name: "r"})
			if err != nil || res != (ctrl.Result{}) {
				t.Errorf("%+v, %v", res, err)
			}
			if after := d.reviews()[0]; after.ResourceVersion != before.ResourceVersion {
				t.Errorf("the new one is written: %+v", after.Status.RunStatus)
			}
		})
	}
}

// One review the resume cannot write, or that is gone, holds no other
// back; the first is told with its class.
func TestTheResumeGoesOn(t *testing.T) {
	t.Parallel()
	s := fakeStage(t)
	s.engine.set("")
	for _, coach := range []string{"a", "b", "c"} {
		c := s.ready(coach, nil)
		s.review("r"+coach, coach, func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)} })
		s.left("r"+coach, s.clock.Now())
	}
	ghost := unitReview("ghost", func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning })
	s.op = interceptor.NewClient(s.c.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			err := c.List(ctx, list, opts...)
			if l, ok := list.(*v1alpha1.TakeCarePeakReviewList); ok {
				l.Items = slices.Insert(l.Items, 0, *ghost)
			}
			return err
		},
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			if obj.GetName() == "ra" {
				return errors.New("CANARY")
			}
			return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
		},
	})
	s.play()
	for _, name := range []string{"rb", "rc"} {
		if rv := s.following(name); rv.Status.Attempts != 2 {
			t.Errorf("%s: %d attempts", name, rv.Status.Attempts)
		}
	}
	s.halt()
	logs := strings.Join(s.logs, "\n")
	if strings.Contains(logs, "CANARY") || strings.Contains(logs, "ghost") || !strings.Contains(logs, `"review"="ra" "class"="Other"`) {
		t.Errorf("logs:\n%s", logs)
	}
}
