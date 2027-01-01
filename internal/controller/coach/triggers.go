// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/pause"
)

// The coalescing of the peaks' changes (spec 19 §7).
const (
	// coalesceLast: the immediate review waits this long after the last
	// change of the peaks.
	coalesceLast = 5 * time.Minute
	// coalesceFirst: and at most this long after the first one.
	coalesceFirst = 15 * time.Minute
)

const (
	// nameTries bounds the names tried for one review, when another object
	// has the first.
	nameTries = 5
	// namesRetry: a review whose names are all taken is tried again this
	// often.
	namesRetry = time.Minute
	// defaultAfter is reviews.after's default.
	defaultAfter = 2 * time.Hour
)

// ReasonReviewNameTaken is the event of a review whose name another object
// has.
const ReasonReviewNameTaken = "ReviewNameTaken"

// ReasonReplayLost is the event of a past peak moved or removed before its
// replay was made.
const ReasonReplayLost = "ReplayLost"

var errNamesTaken = errors.New("every name of the review is taken")

// due is a review the Coach's peaks plan at a time.
type due struct {
	trigger v1alpha1.PeakReviewTrigger
	peaks   []v1alpha1.Peak
	at      time.Time
	// offset is the reviews.before offset; nil for the others.
	offset *metav1.Duration
	// prefix and parts make its name.
	prefix string
	parts  []string
}

// name is the review's i-th name, <prefix>-<10 hex> of the Coach's UID and
// what the review is: the same trigger gives the same name (spec 19 §7).
// The names after the first are for a review whose name another object
// has.
func (d due) name(coach types.UID, i int) string {
	parts := append([]string{string(coach)}, d.parts...)
	if i > 0 {
		parts = append(parts, strconv.Itoa(i))
	}
	return d.prefix + "-" + digest(parts...)[:10]
}

// names says whether name is one of the review's.
func (d due) names(coach types.UID, name string) bool {
	for i := range nameTries {
		if d.name(coach, i) == name {
			return true
		}
	}
	return false
}

// declared is the immediate review of peaks.
func declared(peaks []v1alpha1.Peak, at time.Time) due {
	d := due{trigger: v1alpha1.PeakReviewTriggerDeclared, peaks: peaks, at: at, prefix: "peakdecl"}
	for _, p := range peaks {
		d.parts = append(d.parts, definition(p))
	}
	return d
}

// planned is what one reconciliation decided about the reviews to come and
// the floor.
type planned struct {
	last       *v1alpha1.TakeCarePeakReview
	next       *metav1.Time
	nextReview *v1alpha1.NextPeakReview
	pending    v1alpha1.PeakReviewTrigger
	change     *v1alpha1.PeaksChange
	floor      floor
	// wake is when to look again, zero for never.
	wake time.Duration
}

// plan creates the review that is due, if any, and says what comes next
// (spec 19 §7). A Coach that is suspended, or whose scope overlaps
// another's, plans nothing: its peaks' changes and offsets start again
// from its return. A due review that meets one not ended, or a Coach not
// Ready, waits in pendingTrigger. While a person's pause is honored no
// review is created: a due offset or replay is skipped, and a change of
// the peaks, which has no other time to be reviewed, waits for the pause's
// end. An offset due behind an immediate review stays due until a review
// covers it. The floor is kept in every case.
//
// What it returns with an error is still what the status says: a review
// that could not be created stays due.
func (r *Reconciler) plan(ctx context.Context, c *v1alpha1.TakeCareCoach, st *status) (*planned, error) {
	h, err := reviewsOf(ctx, r.Client, c)
	if err != nil {
		return nil, err
	}
	r.Metrics.Record(c, h, st.now)
	out := &planned{floor: fill(c, h, st.now)}
	// A new on-demand one is not the Coach's yet: it may be refused.
	if i := slices.IndexFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool { return controls(c, rv) }); i >= 0 {
		out.last = h[i]
	}
	for _, p := range futurePeaks(c, st.now) {
		out.wakeAt(st.now, p.End.Time)
	}
	lost, err := r.lostReplays(ctx, c, h, st.now)
	if err != nil {
		return nil, err
	}
	seen := r.seen(c, st.now)
	stored := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionReady)
	why := st.reason(v1alpha1.ConditionReady)
	if why == "" && stored != nil {
		// This reconcile failed before it could say.
		why = stored.Reason
	}
	if c.Spec.Suspend || why == v1alpha1.ReasonScopeOverlap {
		return out, nil
	}
	r.sayLost(c, lost)
	immediate := unreviewed(c, h, st.level, seen, st.now)
	out.change = coalesce(c, immediate, st.now)
	waiting, given := out.schedule(c, h, st.level, immediate, seen, st.now)
	if st.pause.Honored() {
		return out, nil
	}
	wait := func(due ...due) { out.wait(slices.Concat(due, given)) }
	if out.change != nil {
		if at := startOf(out.change); at.After(st.now) {
			out.wakeAt(st.now, at)
		} else {
			waiting = append(waiting, nextDeclared(immediate, at))
		}
	}
	if len(waiting) == 0 {
		r.unsayTaken(c)
		wait()
		return out, nil
	}
	sortDue(waiting)
	ready := st.isTrue(v1alpha1.ConditionReady) && stored != nil && stored.Status == metav1.ConditionTrue
	busy := h.inFlight()
	if ready && !busy {
		// The cache may not hold the review created a moment ago.
		live, err := reviewsOf(ctx, r.reader(), c)
		if err != nil {
			wait(waiting...)
			return out, err
		}
		busy = live.inFlight()
	}
	if !ready || busy {
		wait(waiting...)
		return out, nil
	}
	// The first that can be created. One whose names are all taken stays
	// due, and gives its turn to the next; the offsets an immediate review
	// would have given are due without it.
	var taken []due
	for len(waiting) > 0 {
		first := waiting[0]
		waiting = waiting[1:]
		rv, err := r.create(ctx, c, h, st.level, first)
		if err != nil && !errors.Is(err, errNamesTaken) {
			wait(slices.Concat(taken, []due{first}, waiting)...)
			return out, err
		}
		if isDeclared(first) {
			if immediate = immediate[len(first.peaks):]; len(immediate) > 0 {
				waiting = append(waiting, nextDeclared(immediate, first.at))
			} else if err == nil && !slices.ContainsFunc(taken, isDeclared) {
				out.change = nil
			}
		}
		if err == nil {
			out.last = rv
			break
		}
		taken = append(taken, first)
		out.wakeAt(st.now, st.now.Add(namesRetry))
		given = slices.DeleteFunc(given, func(d due) bool {
			without := isDeclared(first) && slices.ContainsFunc(first.peaks, func(p v1alpha1.Peak) bool { return p.Name == d.peaks[0].Name })
			if without {
				waiting = append(waiting, d)
			}
			return without
		})
		sortDue(waiting)
	}
	wait(slices.Concat(taken, waiting)...)
	return out, nil
}

func isDeclared(d due) bool { return d.trigger == v1alpha1.PeakReviewTriggerDeclared }

// wakeAt looks again at t, if it is still to come.
func (p *planned) wakeAt(now, t time.Time) {
	if t.After(now) {
		p.wake = pause.Earliest(p.wake, t.Sub(now))
	}
}

// wait keeps the reviews that are due and could not be created: what
// started the first, and the oldest offset or replay as the next review.
func (p *planned) wait(waiting []due) {
	if len(waiting) == 0 {
		return
	}
	sortDue(waiting)
	p.pending = waiting[0].trigger
	if i := slices.IndexFunc(waiting, func(d due) bool { return !isDeclared(d) }); i >= 0 {
		p.setNext(waiting[i])
	}
}

// write sets what the plan says in the Coach's status, the floor and the
// generation it is for together. A nil plan writes nothing.
func (p *planned) write(c *v1alpha1.TakeCareCoach) {
	if p == nil {
		return
	}
	st := &c.Status
	if p.last != nil {
		st.LastReview, st.LastReviewTime = p.last.Name, p.last.Status.StartedAt.DeepCopy()
		if st.LastReviewTime == nil {
			st.LastReviewTime = p.last.CreationTimestamp.DeepCopy()
		}
	}
	st.NextReviewTime, st.NextReview, st.PendingTrigger, st.PeaksChange = p.next, p.nextReview, p.pending, p.change
	st.Floor, st.FloorIncomplete = p.floor.lines, p.floor.incomplete
	st.ObservedGeneration = c.Generation
}

func (p *planned) setNext(d due) {
	p.next = new(metav1.NewTime(d.at))
	p.nextReview = &v1alpha1.NextPeakReview{Peak: d.peaks[0].Name, Offset: d.offset}
}

// schedule plans the offsets before the peaks and the replays after them:
// it sets the next one to come and returns those that are due and not
// skipped, and apart those the immediate review gives. The status's
// nextReviewTime was the first to come at the last reconcile, so
// everything from it to now has become due since. Skipped:
//   - one whose time had passed when its peak was declared or changed;
//   - one already created;
//   - an offset of a peak whose immediate review waits, or that a review
//     created since covers: triggers that pile up for a peak give one
//     review;
//   - every due one while a person's pause is honored (ADR 0023).
func (p *planned) schedule(c *v1alpha1.TakeCareCoach, h records, lvl v1alpha1.Level, immediate []v1alpha1.Peak, seen sights, now time.Time) (waiting, given []due) {
	// In order of time: a peak's last due one stands for the others.
	newest, byImmediate := map[v1alpha1.PeakName]due{}, map[v1alpha1.PeakName]due{}
	from := c.Status.NextReviewTime
	for _, d := range offsets(c, now) {
		peak := d.peaks[0]
		if d.at.After(now) {
			p.setNext(d)
			p.wakeAt(now, d.at)
			break
		}
		before := d.trigger == v1alpha1.PeakReviewTriggerBefore
		switch {
		// The first case is a time that had passed; the others are in the
		// order of the list above.
		case from == nil || d.at.Before(from.Time) || d.at.Before(seen.at[definition(peak)]):
		case h.done(c, lvl, d):
			delete(newest, peak.Name)
			delete(byImmediate, peak.Name)
		case before && h.coveredSince(peak, d.at):
		case before && slices.ContainsFunc(immediate, func(x v1alpha1.Peak) bool { return x.Name == peak.Name }):
			byImmediate[peak.Name] = d
		default:
			newest[peak.Name] = d
		}
	}
	waiting = slices.Collect(maps.Values(newest))
	sortDue(waiting)
	return waiting, slices.Collect(maps.Values(byImmediate))
}

// offsets are the reviews each valid peak plans around it, in order of
// time: one per distinct offset of reviews.before while the peak has not
// ended, and the replay after its end.
func offsets(c *v1alpha1.TakeCareCoach, now time.Time) []due {
	var out []due
	after, replay := replayAfter(c)
	for _, p := range c.Spec.Peaks {
		if len(faults(p, now)) > 0 {
			continue
		}
		if p.End.After(now) {
			done := map[time.Duration]bool{}
			for _, o := range c.Spec.Reviews.Before {
				if done[o.Duration] {
					continue
				}
				// 24h and 1440m are one offset.
				done[o.Duration] = true
				out = append(out, due{
					trigger: v1alpha1.PeakReviewTriggerBefore, peaks: []v1alpha1.Peak{p}, at: p.Start.Add(-o.Duration), offset: &o,
					prefix: "peak", parts: []string{string(p.Name), instant(p.Start.Time), o.Duration.String()},
				})
			}
		}
		if replay {
			out = append(out, replayOf(p, after))
		}
	}
	sortDue(out)
	return out
}

// replayOf is the replay of a peak, this long after its end.
func replayOf(p v1alpha1.Peak, after time.Duration) due {
	return due{
		trigger: v1alpha1.PeakReviewTriggerAfter, peaks: []v1alpha1.Peak{p}, at: p.End.Add(after),
		prefix: "peak", parts: []string{string(p.Name), instant(p.End.Time), "after"},
	}
}

// lostReplays are the replays still owed at the last reconcile, of peaks that
// had ended, which the spec's change since leaves out: the peak was moved or
// removed, and no replay takes the place of that one. One still to come does,
// of the same name for a window that is over or overlaps the old one (an end
// corrected, or an event that runs over), or of another name for the same
// window (a peak renamed). It reads what this operator last saw, so it says
// nothing of a change made while no operator ran.
func (r *Reconciler) lostReplays(ctx context.Context, c *v1alpha1.TakeCareCoach, h records, now time.Time) ([]due, error) {
	r.mu.Lock()
	last := r.peaks[c.UID]
	r.mu.Unlock()
	after, replay := replayAfter(c)
	from := c.Status.NextReviewTime
	if !replay || from == nil {
		return nil, nil
	}
	var out []due
	for _, p := range last.peaks {
		d := replayOf(p, after)
		kept := slices.ContainsFunc(c.Spec.Peaks, func(x v1alpha1.Peak) bool {
			if x.Name == p.Name && definition(x) == definition(p) {
				return true
			}
			if x.End.Add(after).Before(now) {
				return false
			}
			if x.Name != p.Name {
				return x.Start.Equal(&p.Start) && x.End.Equal(&p.End)
			}
			return !x.End.After(now) || x.Start.Before(&p.End) && p.Start.Before(&x.End)
		})
		// The same rules as schedule's for one that is not owed.
		owed := !p.End.After(now) && !d.at.Before(from.Time) && !d.at.Before(last.at[definition(p)]) && len(faults(p, now)) == 0
		if owed && !kept && !h.replayed(c, d) {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	// The cache may not hold the replay created a moment ago.
	live, err := reviewsOf(ctx, r.reader(), c)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(out, func(d due) bool { return live.replayed(c, d) }), nil
}

// sayLost says each replay that is lost, in an event.
func (r *Reconciler) sayLost(c *v1alpha1.TakeCareCoach, lost []due) {
	for _, d := range lost {
		r.Recorder.Eventf(c, nil, corev1.EventTypeWarning, ReasonReplayLost, "Review",
			"the peak %s, which ended at %s, was moved or removed before its replay was made: no replay of it is planned any more", d.peaks[0].Name, instant(d.peaks[0].End.Time))
	}
}

// replayed says whether the records hold the replay d, whatever became of it.
func (h records) replayed(c *v1alpha1.TakeCareCoach, d due) bool {
	return slices.ContainsFunc(h, func(rv *v1alpha1.TakeCarePeakReview) bool {
		return rv.Spec.Trigger == d.trigger && d.names(c.UID, rv.Name)
	})
}

// replayAfter is how long after a peak's end its replay is due: reviews.after,
// and no less than what its last samples take to be there, since the replay
// is made once. False for none.
func replayAfter(c *v1alpha1.TakeCareCoach) (time.Duration, bool) {
	switch c.Spec.Reviews.After {
	case v1alpha1.ReviewAfterNone:
		return 0, false
	case "":
		return defaultAfter, true
	}
	d, err := time.ParseDuration(c.Spec.Reviews.After)
	return max(d, collect.Settle), err == nil
}

func sortDue(ds []due) {
	slices.SortStableFunc(ds, func(a, b due) int {
		return cmp.Or(a.at.Compare(b.at), strings.Compare(string(a.peaks[0].Name), string(b.peaks[0].Name)))
	})
}

// futurePeaks are the peaks that have not ended, the nearest first.
func futurePeaks(c *v1alpha1.TakeCareCoach, now time.Time) []v1alpha1.Peak {
	var out []v1alpha1.Peak
	for _, p := range c.Spec.Peaks {
		if p.End.After(now) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b v1alpha1.Peak) int {
		return cmp.Or(a.Start.Compare(b.Start.Time), strings.Compare(string(a.Name), string(b.Name)))
	})
	return out
}

// unreviewed are the future peaks an immediate review is owed to, the
// nearest first: valid, covered by no completed review as they are
// declared now, and not tried yet.
func unreviewed(c *v1alpha1.TakeCareCoach, h records, lvl v1alpha1.Level, seen sights, now time.Time) []v1alpha1.Peak {
	return slices.DeleteFunc(futurePeaks(c, now), func(p v1alpha1.Peak) bool {
		rv, _ := h.covering(p)
		return rv != nil || len(faults(p, now)) > 0 || h.tried(c, lvl, p.Name, seen.since(p))
	})
}

// nextDeclared is the immediate review of the nearest of peaks, at most
// MaxReviewedPeaks; the others wait for the reviews that follow it.
func nextDeclared(peaks []v1alpha1.Peak, at time.Time) due {
	return declared(peaks[:min(len(peaks), v1alpha1.MaxReviewedPeaks)], at)
}

// coalesce is the change of the peaks not yet given to a review: nil when
// no peak waits for one, else the status's, its last edit moved when the
// spec changed the future peaks since.
func coalesce(c *v1alpha1.TakeCareCoach, immediate []v1alpha1.Peak, now time.Time) *v1alpha1.PeaksChange {
	if len(immediate) == 0 {
		return nil
	}
	future := futurePeaks(c, now)
	parts := make([]string, 0, len(future))
	for _, p := range future {
		parts = append(parts, definition(p))
	}
	hash, at := digest(parts...), metav1.NewTime(now)
	// A time ahead of now would hold the review back until it comes.
	past := func(t metav1.Time) metav1.Time {
		if t.After(now) {
			return at
		}
		return t
	}
	old := c.Status.PeaksChange
	if old == nil {
		return &v1alpha1.PeaksChange{Hash: hash, First: at, Last: at}
	}
	out := v1alpha1.PeaksChange{Hash: old.Hash, First: past(old.First), Last: past(old.Last)}
	if out.Hash != hash {
		out.Hash = hash
		// A peak that ends changes the hash too, and is no edit.
		if c.Generation != c.Status.ObservedGeneration {
			out.Last = at
		}
	}
	return &out
}

// startOf is when the immediate review of a change starts.
func startOf(ch *v1alpha1.PeaksChange) time.Time {
	last, first := ch.Last.Add(coalesceLast), ch.First.Add(coalesceFirst)
	if first.Before(last) {
		return first
	}
	return last
}

// sights is what this operator saw of a Coach's peaks.
type sights struct {
	// at is when each peak was first seen as it is declared now, zero for
	// those the Coach already had at its first reconcile. It tells an
	// offset or a replay that was missed from one whose time had passed
	// when its peak was declared.
	at map[string]time.Time
	// change is the start of the change that waited at that first
	// reconcile, zero for none: which of the peaks it is about is not
	// known.
	change time.Time
	// peaks are those of the last reconcile.
	peaks []v1alpha1.Peak
}

// since is when the peak was declared as it is now, as far as this
// operator knows.
func (s sights) since(p v1alpha1.Peak) time.Time {
	if at := s.at[definition(p)]; !at.IsZero() {
		return at
	}
	return s.change
}

// seen is what this operator saw of the Coach's peaks, now included.
func (r *Reconciler) seen(c *v1alpha1.TakeCareCoach, now time.Time) sights {
	r.mu.Lock()
	defer r.mu.Unlock()
	last, known := r.peaks[c.UID]
	out := sights{at: make(map[string]time.Time, len(c.Spec.Peaks)), change: last.change, peaks: slices.Clone(c.Spec.Peaks)}
	if ch := c.Status.PeaksChange; !known && ch != nil {
		// One ahead of now counts as now (coalesce).
		if out.change = ch.First.Time; out.change.After(now) {
			out.change = now
		}
	} else if !known && c.Generation != c.Status.ObservedGeneration {
		out.change = now
	}
	for _, p := range c.Spec.Peaks {
		key := definition(p)
		at, ok := last.at[key]
		if !ok && known {
			at = now
		}
		out.at[key] = at
	}
	if r.peaks == nil {
		r.peaks = map[types.UID]sights{}
	}
	r.peaks[c.UID] = out
	return out
}

// create creates a due review, under its first name no other object has.
// The create is the deduplication (spec 06 §2): an object of that name
// that is this review, created by a reconcile the cache does not show yet,
// is the answer. One in the records h is an earlier review of the same
// peaks, which have changed and changed back since: the next name is
// tried. Any other object is not the Coach's review and is never touched.
func (r *Reconciler) create(ctx context.Context, c *v1alpha1.TakeCareCoach, h records, lvl v1alpha1.Level, d due) (*v1alpha1.TakeCarePeakReview, error) {
	var taken []string
	left := true
	defer func() {
		msg := fmt.Sprintf("another object has the name of the Coach's %s review: %s", d.trigger, strings.Join(taken, ", "))
		switch {
		case !left:
			// Taken by other objects, by earlier reviews of the same peaks,
			// or by both.
			msg = fmt.Sprintf("no name is left for the Coach's %s review of %s: it waits until %s or a later name is free", d.trigger, d.peaks[0].Name, d.name(c.UID, 0))
		case len(taken) == 0:
			return
		}
		// Per review: two that wait do not say theirs in turn.
		if r.say(c, ReasonReviewNameTaken+"/"+d.name(c.UID, 0), msg) {
			r.Recorder.Eventf(c, nil, corev1.EventTypeWarning, ReasonReviewNameTaken, "Review", "%s", msg)
		}
	}()
	for i := range nameTries {
		rv := newReview(c, lvl, d.name(c.UID, i), d)
		err := r.Create(ctx, rv)
		if err == nil {
			return rv, nil
		}
		if !apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("create peak review %s: %w", rv.Name, err)
		}
		var got v1alpha1.TakeCarePeakReview
		if err := r.reader().Get(ctx, client.ObjectKeyFromObject(rv), &got); err != nil {
			return nil, fmt.Errorf("read peak review %s: %w", rv.Name, err)
		}
		switch {
		case sameReview(&got, rv) && h.has(got.UID):
		case !sameReview(&got, rv) || !d.madeBy(&got):
			taken = append(taken, rv.Name)
		default:
			return &got, nil
		}
	}
	left = false
	return nil, errNamesTaken
}

// sameReview says whether got is the review want: the same Coach, its
// controller reference included, the same trigger, peaks, level and
// silence.
func sameReview(got, want *v1alpha1.TakeCarePeakReview) bool {
	return equality.Semantic.DeepEqual(metav1.GetControllerOf(got), metav1.GetControllerOf(want)) && got.Spec.CoachRef == want.Spec.CoachRef &&
		got.Spec.Trigger == want.Spec.Trigger && got.Spec.Level == want.Spec.Level &&
		got.Spec.Silent == want.Spec.Silent && slices.Equal(got.Spec.Peaks, want.Spec.Peaks)
}

// newReview is a review of the Coach, owned by it, at its level.
func newReview(c *v1alpha1.TakeCareCoach, lvl v1alpha1.Level, name string, d due) *v1alpha1.TakeCarePeakReview {
	rv := &v1alpha1.TakeCarePeakReview{
		Name: name, Namespace: c.Namespace,
		Labels:          map[string]string{"app.kubernetes.io/part-of": "takecare"},
		OwnerReferences: []metav1.OwnerReference{*ownerRef(c)},
	}
	rv.Spec = v1alpha1.TakeCarePeakReviewSpec{CoachRef: v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: c.Name}, Trigger: d.trigger, Level: lvl}
	for _, p := range d.peaks {
		rv.Spec.Peaks = append(rv.Spec.Peaks, p.Name)
	}
	return rv
}

func (r *Reconciler) reader() client.Reader {
	if r.Reader != nil {
		return r.Reader
	}
	return r.Client
}
