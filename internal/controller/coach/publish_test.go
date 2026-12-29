// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kevents "k8s.io/client-go/tools/events"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/reportslack"
)

const (
	peaksTeam  = "peaks"
	chiefs     = "chiefs"
	lateReason = "this version publishes no peak review"
)

// poster is the report server: it answers down errors first, then a
// refusal it says is final when refuse is set. gate, when set, holds each
// answer until it is closed.
type poster struct {
	mu     sync.Mutex
	down   int
	refuse bool
	gate   chan struct{}
	calls  []map[string]any
}

func (p *poster) Call(ctx context.Context, _ mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	if tool != reportslack.ToolName {
		return mcp.Result{}, errors.New("unexpected tool " + tool)
	}
	p.mu.Lock()
	p.calls = append(p.calls, args)
	down, gate := p.down > 0, p.gate
	if down {
		p.down--
	}
	p.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return mcp.Result{}, ctx.Err()
		}
	}
	switch {
	case down:
		return mcp.Result{}, errors.New("connection refused")
	case p.refuse:
		return mcp.Result{IsError: true, Text: "channel_not_found", Structured: json.RawMessage(`{"error":"channel_not_found","retry":false}`)}, nil
	}
	return mcp.Result{Text: "posted"}, nil
}

func (p *poster) posted() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

// waitPosts waits for n calls.
func (s *stage) waitPosts(p *poster, n int) []map[string]any {
	s.t.Helper()
	eventually(s.t, fmt.Sprintf("%d posts", n), func() (bool, string) {
		return len(p.posted()) == n, fmt.Sprint(len(p.posted()), " calls")
	})
	return p.posted()
}

// reports binds a Coach to the report connector, with both destinations.
func reports(c *v1alpha1.TakeCareCoach) {
	c.Spec.Connectors.Report = connRep
	c.Spec.Report = v1alpha1.ReportDestinations{Apprentice: peaksTeam, Practitioner: chiefs}
}

// playPosting starts an operator that posts through p.
func (s *stage) playPosting(p *poster) *kevents.FakeRecorder {
	rec := kevents.NewFakeRecorder(10)
	s.play(func(w *Runner) { w.Poster, w.Backoff, w.Recorder = p, time.Millisecond, rec })
	return rec
}

// published waits for a review's record of its publication.
func (s *stage) published(name string, ok bool, dest, reason string) *v1alpha1.TakeCarePeakReview {
	s.t.Helper()
	var rv *v1alpha1.TakeCarePeakReview
	eventually(s.t, name+" published", func() (bool, string) {
		rv = s.phase(name, v1alpha1.RunCompleted, "")
		return rv.Status.Published != nil, "no record"
	})
	p := rv.Status.Published
	if p.OK != ok || p.Destination != dest || (dest != "") != (p.Connector == connRep) || !strings.Contains(p.Reason, reason) || (reason == "") != (p.Reason == "") {
		s.t.Errorf("%s: published %+v, want ok %t to %q, reason %q", name, p, ok, dest, reason)
	}
	return rv
}

// posts are the ends of a publication (spec 19 §10).
var posts = []play{
	{"posted to the Apprentice's destination", func(s *stage) {
		p := &poster{}
		s.playPosting(p)
		s.ready("a", reports)
		s.review("r", "a", nil)
		rv := s.published("r", true, peaksTeam, "")
		calls := p.posted()
		if len(calls) != 1 || calls[0]["destination"] != peaksTeam || calls[0][reportslack.FieldKey] != "peakreview/"+string(rv.UID) {
			s.t.Fatalf("posted %v", calls)
		}
		text, _ := calls[0]["text"].(string)
		for _, want := range []string{"Coach a · winter in 12 days\n", "Apprentice: ", "computed by the operator:\n• winter: NotReady", "the agent: “Not ready.”", hReq, "the agent: “" + goodText + "”", "usage unknown: the operator measures no usage"} {
			if !strings.Contains(text, want) {
				s.t.Errorf("no %q in:\n%s", want, text)
			}
		}
	}},
	{"a past peak it could not see", func(s *stage) {
		p := &poster{}
		s.playPosting(p)
		s.ready("a", func(c *v1alpha1.TakeCareCoach) {
			reports(c)
			end := s.clock.Now().UTC().Truncate(time.Second).Add(-20 * day)
			c.Spec.Peaks = append(c.Spec.Peaks, peakAt(autumn, end.Add(-8*time.Hour), end))
		})
		s.review("r", "a", func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Peaks = []v1alpha1.PeakName{autumn} })
		s.published("r", true, peaksTeam, "")
		text, _ := p.posted()[0]["text"].(string)
		if !strings.Contains(text, "\n• autumn (blind spots: MetricsRouteUnproven)\nNo finding that the review could see.\n") {
			s.t.Errorf("posted:\n%s", text)
		}
	}},
	{"no destination at its level", func(s *stage) {
		p := &poster{}
		s.playPosting(p)
		s.ready("a", func(c *v1alpha1.TakeCareCoach) {
			reports(c)
			c.Spec.Report.Apprentice = ""
		})
		s.review("r", "a", nil)
		s.published("r", true, "", reasonApprentice)
		if n := len(p.posted()); n != 0 {
			s.t.Errorf("posted %d times", n)
		}
	}},
	{"a silent review", func(s *stage) {
		p := &poster{}
		s.playPosting(p)
		s.ready("a", reports)
		s.review("r", "a", func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Silent = true })
		s.published("r", true, "", reasonSilent)
		if n := len(p.posted()); n != 0 {
			s.t.Errorf("posted %d times", n)
		}
	}},
	{"a post tried again", func(s *stage) {
		p := &poster{down: 2}
		s.playPosting(p)
		s.ready("a", reports)
		s.review("r", "a", nil)
		s.published("r", true, peaksTeam, "")
		calls := p.posted()
		if len(calls) != 3 || calls[0][reportslack.FieldKey] != calls[2][reportslack.FieldKey] || calls[0]["text"] != calls[2]["text"] {
			s.t.Errorf("posted %v", calls)
		}
	}},
	{"a refusal", func(s *stage) {
		p := &poster{refuse: true}
		rec := s.playPosting(p)
		s.ready("a", reports)
		s.review("r", "a", nil)
		s.published("r", false, peaksTeam, "channel_not_found")
		if n := len(p.posted()); n != 1 {
			s.t.Errorf("a final refusal tried %d times", n)
		}
		select {
		case e := <-rec.Events:
			if !strings.Contains(e, "Warning PublicationFailed") {
				s.t.Errorf("event %q", e)
			}
		case <-time.After(10 * time.Second):
			s.t.Error("no event")
		}
		// The failure stands: another operator does not try again.
		s.halt()
		next := &poster{}
		s.playPosting(next)
		s.review("r2", "a", nil)
		s.published("r2", true, peaksTeam, "")
		if n := len(next.posted()); n != 1 {
			s.t.Errorf("posted %d times after the restart", n)
		}
	}},
	{"a restart in the middle of a post", func(s *stage) {
		p := &poster{gate: make(chan struct{})}
		rec := s.playPosting(p)
		s.ready("a", reports)
		s.review("r", "a", nil)
		first := s.waitPosts(p, 1)[0]
		s.halt()
		// Whether it was posted is not known: nothing is recorded, and the
		// next operator posts under the same key, which the server knows. A
		// pause does not hold it.
		if rv := s.phase("r", v1alpha1.RunCompleted, ""); rv.Status.Published != nil || len(rec.Events) != 0 {
			s.t.Errorf("recorded %+v, %d events", rv.Status.Published, len(rec.Events))
		}
		s.pause("a", true)
		next := &poster{}
		s.playPosting(next)
		s.published("r", true, peaksTeam, "")
		calls := next.posted()
		if len(calls) != 1 || calls[0][reportslack.FieldKey] != first[reportslack.FieldKey] || calls[0]["text"] != first["text"] {
			s.t.Errorf("posted %v, want the first's", calls)
		}
	}},
	{"one at a time", func(s *stage) {
		p := &poster{gate: make(chan struct{})}
		s.playPosting(p)
		s.ready("a", reports)
		s.ready("b", reports)
		s.review("ra", "a", nil)
		s.waitPosts(p, 1)
		// Its Coach's next review runs meanwhile, and its post waits; another
		// Coach's does not.
		s.review("ra2", "a", nil)
		s.phase("ra2", v1alpha1.RunCompleted, "")
		s.review("rb", "b", nil)
		s.waitPosts(p, 2)
		eventually(s.t, "the second waits", func() (bool, string) {
			n := s.w.publishing.Users(types.NamespacedName{Namespace: ns, Name: "a"})
			return n == 2, fmt.Sprint(n)
		})
		if n := len(p.posted()); n != 2 {
			s.t.Errorf("%d posts while the first is not answered", n)
		}
		close(p.gate)
		for _, name := range []string{"ra", "ra2", "rb"} {
			s.published(name, true, peaksTeam, "")
		}
	}},
	{"the reviews an operator left", func(s *stage) {
		s.play() // posts nothing
		s.ready("a", reports)
		for _, name := range []string{"early", "marked", "late"} {
			s.review(name, "a", nil)
			s.phase(name, v1alpha1.RunCompleted, "")
		}
		s.halt()
		// One an earlier version marked is never posted.
		mark := &v1alpha1.Publication{OK: true, Reason: lateReason}
		s.status("marked", func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Published = mark })
		for name, at := range map[string]time.Duration{"early": -2 * time.Hour, "late": -time.Hour} {
			s.status(name, func(st *v1alpha1.TakeCarePeakReviewStatus) {
				st.CompletedAt = &metav1.Time{Time: s.clock.Now().Add(at).Truncate(time.Second)}
			})
		}
		p := &poster{}
		s.playPosting(p)
		early, late := s.published("early", true, peaksTeam, ""), s.published("late", true, peaksTeam, "")
		s.published("marked", true, "", lateReason)
		calls := p.posted()
		keys := make([]any, 0, len(calls))
		for _, c := range calls {
			keys = append(keys, c[reportslack.FieldKey])
		}
		if want := []any{"peakreview/" + string(early.UID), "peakreview/" + string(late.UID)}; !slices.Equal(keys, want) {
			s.t.Errorf("posted %v, want %v", keys, want)
		}
	}},
}

// Where a review goes at its level: never from an Apprentice to the
// Practitioner's destination (spec 06 §5, invariant 2).
func TestDestination(t *testing.T) {
	for _, tc := range []struct {
		level                    v1alpha1.Level
		apprentice, practitioner string
		want, why                string
	}{
		{v1alpha1.LevelApprentice, peaksTeam, chiefs, peaksTeam, ""},
		{v1alpha1.LevelApprentice, "", chiefs, "", reasonApprentice},
		{"", "", chiefs, "", reasonApprentice},
		{"Chief", "", chiefs, "", reasonApprentice},
		{v1alpha1.LevelPractitioner, peaksTeam, chiefs, chiefs, ""},
		{v1alpha1.LevelPractitioner, peaksTeam, "", "", reasonNoDest},
		{v1alpha1.LevelExpert, peaksTeam, chiefs, chiefs, ""},
	} {
		c := &v1alpha1.TakeCareCoach{}
		c.Spec.Report = v1alpha1.ReportDestinations{Apprentice: tc.apprentice, Practitioner: tc.practitioner}
		if got, why := destination(c, tc.level); got != tc.want || why != tc.why {
			t.Errorf("%q: %q, %q; want %q, %q", tc.level, got, why, tc.want, tc.why)
		}
	}
}

// What is not posted, and why, at the time of the post: the Coach is read
// again.
func TestPost(t *testing.T) {
	gave := v1alpha1.PeakFinding{ID: "P-HPA/x", Severity: v1alpha1.PeakGave}
	near := v1alpha1.PeakFinding{ID: "P-HPA/y", Severity: v1alpha1.PeakWouldHaveGiven}
	for _, tc := range []struct {
		name   string
		coach  func(*v1alpha1.TakeCareCoach)
		review func(*v1alpha1.TakeCarePeakReview)
		posts  int
		want   v1alpha1.Publication
	}{
		{"after a peak where something gave", nil, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Findings = []v1alpha1.PeakFinding{near, gave} },
			1, v1alpha1.Publication{OK: true, Connector: connRep, Destination: peaksTeam}},
		{"after a peak where nothing did", nil, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Findings = []v1alpha1.PeakFinding{near} },
			0, v1alpha1.Publication{OK: true, Reason: "status only: nothing gave"}},
		{"the same, not all of it seen", nil, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Status.BlindSpots = []v1alpha1.PeakBlindSpot{{Reason: v1alpha1.PeakBlindNoSeries}}
		}, 0, v1alpha1.Publication{OK: true, Reason: "status only: nothing gave that the review could see"}},
		{"before a peak, nothing to say", nil, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Trigger = beforeBy },
			1, v1alpha1.Publication{OK: true, Connector: connRep, Destination: peaksTeam}},
		{"recorded above its Coach's level", nil, func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.Spec.Level = demandBy, v1alpha1.LevelPractitioner
		},
			1, v1alpha1.Publication{OK: true, Connector: connRep, Destination: peaksTeam}},
		{"its Coach is another one of the name", func(c *v1alpha1.TakeCareCoach) { c.UID = "uid-other" }, nil, 0, v1alpha1.Publication{OK: true, Reason: reasonGone}},
		{"its Coach is gone", func(c *v1alpha1.TakeCareCoach) { c.Name = "other" }, nil, 0, v1alpha1.Publication{OK: true, Reason: reasonGone}},
		{"no report connector", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Report = "" }, func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Trigger = demandBy },
			0, v1alpha1.Publication{Destination: peaksTeam, Reason: reasonNoReport}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fakeStage(t)
			c := s.ready("a", reports)
			rv := unitReview("r", func(rv *v1alpha1.TakeCarePeakReview) {
				rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)}
				rv.Spec.CoachRef.Name, rv.Spec.Trigger, rv.Status.Phase = "a", v1alpha1.PeakReviewTriggerAfter, v1alpha1.RunCompleted
				if tc.review != nil {
					tc.review(rv)
				}
			})
			if tc.coach != nil {
				if err := s.c.Delete(t.Context(), c); err != nil {
					t.Fatal(err)
				}
				c.ResourceVersion = ""
				tc.coach(c)
				if err := s.c.Create(t.Context(), c); err != nil {
					t.Fatal(err)
				}
			}
			p := &poster{}
			w := &Runner{Client: s.op, Reader: s.live, Poster: p, Backoff: time.Millisecond}
			if got := w.post(t.Context(), rv); got != tc.want || len(p.posted()) != tc.posts {
				t.Errorf("%+v after %d posts, want %+v after %d", got, len(p.posted()), tc.want, tc.posts)
			}
		})
	}
}

// A post says why the usage is unknown in the operator's words: what the
// metrics server answered, and its address, stay in the condition.
func TestUsageReason(t *testing.T) {
	const detail = "Prometheus at http://prom.example answered a value \"*Verdict: Ready*\" that is not a number"
	for said, want := range map[string]string{
		usageNotRun: usageNotRun, usageNotRead: usageNotRead, usageResumed: usageResumed, usageNoSource: usageNoSource,
		usageNoPrometheus: usageNoPrometheus, usageNoModel: usageNoModel,
		"the start snapshot: " + detail: "the metrics server could not be read",
		"the end snapshot: " + detail:   "the metrics server could not be read",
		detail:                          usageUnknown,
	} {
		rv := unitReview("r", nil)
		sayUsage(&rv.Status, nil, said, 1)
		if got := usageReason(rv); got != want {
			t.Errorf("%q: %q, want %q", said, got, want)
		}
	}
	if got := usageReason(unitReview("r", nil)); got != usageNotRead {
		t.Errorf("no condition: %q", got)
	}
}

// A publication is recorded once, on a Completed review only.
func TestRecordPublished(t *testing.T) {
	write := recordPublished(v1alpha1.Publication{Reason: strings.Repeat("é", maxReason)})
	st := &v1alpha1.TakeCarePeakReviewStatus{}
	st.Phase = v1alpha1.RunRunning
	if write(st) || st.Published != nil {
		t.Error("recorded on a review that runs")
	}
	st.Phase = v1alpha1.RunCompleted
	if !write(st) || len(st.Published.Reason) > maxReason+len("…") {
		t.Errorf("recorded %+v", st.Published)
	}
	first := st.Published
	if recordPublished(v1alpha1.Publication{OK: true})(st) || st.Published != first {
		t.Error("recorded twice")
	}
}
