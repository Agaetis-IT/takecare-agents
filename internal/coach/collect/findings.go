// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	// maxFacts and maxID bound a finding's facts and its id, as the API
	// does.
	maxFacts = 20
	maxID    = 512
	// The first facts that count a finding's others, and the one left in
	// place of those the byte cap takes.
	factRequests  = "missingRequests"
	factConflicts = "limitRangeConflicts"
	factOmitted   = "factsOmitted"
)

// rules give each check its layer and severity.
var rules = map[v1alpha1.PeakCheck]struct {
	layer    v1alpha1.PeakLayer
	severity v1alpha1.PeakSeverity
}{
	v1alpha1.CheckPastHPA:       {v1alpha1.LayerPast, v1alpha1.PeakGave},
	v1alpha1.CheckPastQuota:     {v1alpha1.LayerPast, v1alpha1.PeakGave},
	v1alpha1.CheckPastPending:   {v1alpha1.LayerPast, v1alpha1.PeakGave},
	v1alpha1.CheckPastThrottled: {v1alpha1.LayerPast, v1alpha1.PeakGave},
	v1alpha1.CheckPastOOM:       {v1alpha1.LayerPast, v1alpha1.PeakGave},
	v1alpha1.CheckPastMemory:    {v1alpha1.LayerPast, v1alpha1.PeakWouldHaveGiven},
	v1alpha1.CheckHPAMax:        {v1alpha1.LayerAutoscaling, v1alpha1.PeakGives},
	v1alpha1.CheckHPAHeadroom:   {v1alpha1.LayerAutoscaling, v1alpha1.PeakTight},
	v1alpha1.CheckHPARequest:    {v1alpha1.LayerAutoscaling, v1alpha1.PeakGives},
	v1alpha1.CheckHPAActive:     {v1alpha1.LayerAutoscaling, v1alpha1.PeakGives},
	v1alpha1.CheckFixedReplicas: {v1alpha1.LayerAutoscaling, v1alpha1.PeakTight},
	v1alpha1.CheckQuota:         {v1alpha1.LayerQuota, v1alpha1.PeakGives},
	v1alpha1.CheckQuotaHeadroom: {v1alpha1.LayerQuota, v1alpha1.PeakTight},
	v1alpha1.CheckLimitRange:    {v1alpha1.LayerQuota, v1alpha1.PeakGives},
	v1alpha1.CheckRequestUse:    {v1alpha1.LayerRequests, v1alpha1.PeakTight},
	v1alpha1.CheckLimitUse:      {v1alpha1.LayerRequests, v1alpha1.PeakGives},
	v1alpha1.CheckVPAMax:        {v1alpha1.LayerVertical, v1alpha1.PeakTight},
	v1alpha1.CheckPDBZero:       {v1alpha1.LayerDisruption, v1alpha1.PeakTight},
	v1alpha1.CheckPDBNone:       {v1alpha1.LayerDisruption, v1alpha1.PeakWatch},
	v1alpha1.CheckPDBOverlap:    {v1alpha1.LayerDisruption, v1alpha1.PeakTight},
	v1alpha1.CheckVPAWithHPA:    {v1alpha1.LayerVertical, v1alpha1.PeakTight},
	v1alpha1.CheckVPAMultiple:   {v1alpha1.LayerVertical, v1alpha1.PeakTight},

	v1alpha1.CheckNodeCapacity:    {v1alpha1.LayerNodes, v1alpha1.PeakGives},
	v1alpha1.CheckNodeHeadroom:    {v1alpha1.LayerNodes, v1alpha1.PeakTight},
	v1alpha1.CheckNodeAutoscaling: {v1alpha1.LayerNodes, v1alpha1.PeakWatch},
	v1alpha1.CheckPodAddresses:    {v1alpha1.LayerNodes, v1alpha1.PeakTight},
	v1alpha1.CheckNodeFit:         {v1alpha1.LayerNodes, v1alpha1.PeakGives},
}

// severities, the worst first.
var severities = []v1alpha1.PeakSeverity{v1alpha1.PeakGives, v1alpha1.PeakGave, v1alpha1.PeakTight, v1alpha1.PeakWouldHaveGiven, v1alpha1.PeakWatch}

// review gathers what the checks say.
type review struct {
	peaks []v1alpha1.ReviewedPeak
	// future are the names of the peaks to come, in order.
	future []v1alpha1.PeakName
	// windows are what is read of each peak: a future one's baseline, a
	// past one's own time.
	windows map[v1alpha1.PeakName][2]time.Time
	hits    []*hit
	at      map[place]*hit
	// notes without a peak are the same at every future one.
	notes  []v1alpha1.PeakNote
	unseen []unseen
	// metrics is the metrics connector's name, in blind spots.
	metrics string
	// headroom is the spec's margin in percent, and warmup the peak's
	// preparation.
	headroom int
	warmup   time.Duration
	// fixes are the changes that raise a value, by the id of the finding
	// they close; raised counts them, and unraised those past maxKept.
	fixes            map[string][]v1alpha1.PeakChange
	raised, unraised int
	// partly says that the baseline of the workload at hand does not hold
	// its whole use: what it finds holds, and no value is proposed from it.
	partly bool
	// floors are the peaks', and unlisted says that some of the scope's
	// workloads are not even named.
	floors   map[v1alpha1.PeakName]*ledger
	unlisted bool
	// bounded says that the end of the time for its objects cuts those left,
	// where it otherwise ends the review.
	bounded bool
	// demands are what each peak asks of the nodes.
	demands map[v1alpha1.PeakName]*demand
}

// place is what one finding is about. No peak is every future one, and no
// workload the nodes together.
type place struct {
	peak     v1alpha1.PeakName
	check    v1alpha1.PeakCheck
	workload v1alpha1.WorkloadRef
}

// id is the finding's at a peak.
func (p place) id(peak v1alpha1.PeakName) string {
	if p.workload == (v1alpha1.WorkloadRef{}) {
		return fmt.Sprintf("%s/%s", p.check, peak)
	}
	return fmt.Sprintf("%s/%s/%s/%s/%s", p.check, peak, p.workload.Namespace, p.workload.Kind, p.workload.Name)
}

// hit is one check that found something on a workload.
type hit struct {
	place
	severity v1alpha1.PeakSeverity
	object   v1alpha1.ObjectReference
	// facts are at most maxFacts of the n it has.
	facts []v1alpha1.PeakFact
	n     int
}

// facts gathers a finding's facts by groups that are kept whole. One place
// of the API's bound is left for their number: past it, the groups are
// counted and no longer built.
type facts struct {
	list []v1alpha1.PeakFact
	n    int
	cut  bool
}

func (f *facts) add(group func() []v1alpha1.PeakFact) {
	f.n++
	if f.cut {
		return
	}
	more := group()
	if f.cut = len(f.list)+len(more) >= maxFacts; !f.cut {
		f.list = append(f.list, more...)
	}
}

// counted are the facts after how many there are in all.
func (f *facts) counted(name, from string) []v1alpha1.PeakFact {
	return append([]v1alpha1.PeakFact{count(name, f.n, from)}, f.list...)
}

// find records a finding, the same at every future peak.
func (rv *review) find(check v1alpha1.PeakCheck, w v1alpha1.WorkloadRef, object v1alpha1.ObjectReference, facts ...v1alpha1.PeakFact) {
	rv.findAt("", check, rules[check].severity, w, object, facts...)
}

// findAt records a peak's finding. Several objects that give the same one
// on the same workload are one finding: the first object by name, as the
// checks go through them, every fact, and the worst severity.
func (rv *review) findAt(peak v1alpha1.PeakName, check v1alpha1.PeakCheck, severity v1alpha1.PeakSeverity, w v1alpha1.WorkloadRef,
	object v1alpha1.ObjectReference, facts ...v1alpha1.PeakFact) {
	where := place{peak, check, w}
	h := rv.at[where]
	if h == nil {
		if rv.at == nil {
			rv.at = map[place]*hit{}
		}
		h = &hit{place: where, severity: severity, object: object, facts: facts, n: len(facts)}
		rv.hits, rv.at[where] = append(rv.hits, h), h
		return
	}
	if slices.Index(severities, severity) < slices.Index(severities, h.severity) {
		h.severity = severity
	}
	for _, f := range facts {
		if slices.Contains(h.facts, f) {
			continue
		}
		if h.n++; len(h.facts) < maxFacts {
			h.facts = append(h.facts, f)
		}
	}
}

func (rv *review) note(peak v1alpha1.PeakName, reason v1alpha1.PeakNoteReason, w v1alpha1.WorkloadRef) {
	rv.notes = append(rv.notes, v1alpha1.PeakNote{Reason: reason, Peak: peak, Workload: w})
}

func byWorkload(a, b v1alpha1.WorkloadRef) int {
	return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
}

// result is what the review found: sorted, then bounded.
func (rv *review) result() Result {
	out := Result{Peaks: rv.peaks, Notes: rv.listed()}
	rv.unsaid(out.Notes)
	out.BlindSpots = rv.spots()
	// Before a finding is written once per peak: they share its facts.
	for _, h := range rv.hits {
		if h.n > maxFacts {
			// The first says how many there are. 18 holds whole groups of the
			// two or three facts an object gives.
			h.facts = append([]v1alpha1.PeakFact{count(factOmitted, h.n, h.facts[0].From)}, h.facts[:maxFacts-2]...)
		}
		for _, v := range []any{&h.workload, &h.object, &h.facts} {
			scrub(reflect.ValueOf(v))
		}
	}
	for _, v := range []any{&out.Peaks, &out.BlindSpots, &out.Notes, &rv.future} {
		scrub(reflect.ValueOf(v))
	}
	slices.SortFunc(rv.hits, func(a, b *hit) int {
		return cmp.Or(byWorkload(a.workload, b.workload), checkRank(a.check)-checkRank(b.check), cmp.Compare(a.peak, b.peak))
	})
	for _, p := range rv.peaks {
		future := slices.Contains(rv.future, p.Name)
		for _, h := range rv.hits {
			if h.peak == p.Name || h.peak == "" && future {
				out.Findings = append(out.Findings, h.at(p.Name))
			}
		}
	}
	slices.SortStableFunc(out.Findings, func(a, b v1alpha1.PeakFinding) int {
		return slices.Index(severities, a.Severity) - slices.Index(severities, b.Severity)
	})
	for _, peak := range rv.future {
		out.Verdicts = append(out.Verdicts, v1alpha1.PeakVerdictLine{Peak: peak, Verdict: verdict(peak, out.Findings, rv.unseen)})
	}
	out.count()
	out.bound(v1alpha1.MaxReviewResultBytes, rv.fixes)
	out.Counts.ChangesOmitted += int32(rv.unraised) //nolint:gosec // see count
	out.Floor, out.FloorIncomplete = rv.floor()
	return out
}

// listed are the notes, in the order of the peaks they are written at.
func (rv *review) listed() []v1alpha1.PeakNote {
	slices.SortFunc(rv.notes, func(a, b v1alpha1.PeakNote) int {
		return cmp.Or(byWorkload(a.Workload, b.Workload), cmp.Compare(a.Reason, b.Reason))
	})
	var out []v1alpha1.PeakNote
	for _, peak := range rv.future {
		for _, n := range rv.notes {
			if n.Peak == "" || n.Peak == peak {
				n.Peak = peak
				out = append(out, n)
			}
		}
	}
	return out
}

// heldBack ends the ref of a peak's blind spot on them. No name holds a
// space, so no other ref ends so.
const heldBack = " baselines held back"

// unsaid declares, by peak, the baselines held back whose note the API's
// bound cuts: no finding says it, and a projection from one is too low.
func (rv *review) unsaid(notes []v1alpha1.PeakNote) {
	lost := map[v1alpha1.PeakName]int{}
	for _, n := range notes {
		if ofHeld(n) != "" {
			lost[n.Peak]++
		}
	}
	for _, n := range shareNotes(notes) {
		if ofHeld(n) != "" {
			lost[n.Peak]--
		}
	}
	for _, peak := range rv.future {
		if n := lost[peak]; n > 0 {
			rv.blindAt(peak, v1alpha1.PeakBlindNoBaselineData, fmt.Sprintf("%s: %d%s", rv.metrics, n, heldBack), needChecks)
		}
	}
}

// shareNotes keeps the notes to the API's bound, in their order: those of
// a baseline held back have the room first. Each peak has its share of it,
// then each namespace.
func shareNotes(notes []v1alpha1.PeakNote) []v1alpha1.PeakNote {
	if len(notes) <= v1alpha1.MaxPeakNotes {
		return notes
	}
	var held, others []v1alpha1.PeakNote
	for _, n := range notes {
		if ofHeld(n) != "" {
			held = append(held, n)
		} else {
			others = append(others, n)
		}
	}
	peak := func(n v1alpha1.PeakNote) string { return string(n.Peak) }
	namespace := func(n v1alpha1.PeakNote) string { return string(n.Workload.Namespace) }
	held = share(held, v1alpha1.MaxPeakNotes, peak, namespace)
	stays := map[v1alpha1.PeakNote]bool{}
	for _, n := range slices.Concat(held, share(others, v1alpha1.MaxPeakNotes-len(held), peak, namespace)) {
		stays[n] = true
	}
	return slices.DeleteFunc(slices.Clone(notes), func(n v1alpha1.PeakNote) bool { return !stays[n] })
}

func (h *hit) at(peak v1alpha1.PeakName) v1alpha1.PeakFinding {
	out := v1alpha1.PeakFinding{
		ID:    h.id(peak),
		Check: h.check, Layer: rules[h.check].layer, Peak: peak, Severity: h.severity, Facts: h.facts,
	}
	if object := h.object; object != (v1alpha1.ObjectReference{}) {
		out.Object = &object
	}
	return out
}

// verdicts, the worst first.
var verdicts = []v1alpha1.PeakVerdict{v1alpha1.PeakNotReady, v1alpha1.PeakUnknown, v1alpha1.PeakAtRisk, v1alpha1.PeakReady}

// known are the reasons of the blind spots that leave a verdict as it is
// (spec 19 §6.2).
var known = []v1alpha1.PeakBlindSpotReason{v1alpha1.PeakBlindVPANotListed, v1alpha1.PeakBlindPodIPsNotRead, v1alpha1.PeakBlindNoMap,
	v1alpha1.PeakBlindDependencyNotRead}

// verdict is NotReady when something gives, Unknown when a layer one of
// whose checks could have given was not wholly seen, AtRisk when something
// is tight, and Ready then only. It looks at all of them, before any cut.
func verdict(peak v1alpha1.PeakName, findings []v1alpha1.PeakFinding, blind []unseen) v1alpha1.PeakVerdict {
	has := func(s v1alpha1.PeakSeverity) bool {
		return slices.ContainsFunc(findings, func(f v1alpha1.PeakFinding) bool { return f.Peak == peak && f.Severity == s })
	}
	gives := map[v1alpha1.PeakLayer]bool{}
	for _, r := range rules {
		gives[r.layer] = gives[r.layer] || r.severity == v1alpha1.PeakGives
	}
	switch {
	case has(v1alpha1.PeakGives):
		return v1alpha1.PeakNotReady
	case slices.ContainsFunc(blind, func(b unseen) bool {
		return (b.Peak == "" || b.Peak == peak) && !slices.Contains(known, b.Reason) &&
			slices.ContainsFunc(b.Checks, func(c v1alpha1.PeakCheck) bool { return gives[rules[c].layer] })
	}):
		return v1alpha1.PeakUnknown
	case has(v1alpha1.PeakTight):
		return v1alpha1.PeakAtRisk
	}
	return v1alpha1.PeakReady
}

// count counts every finding, before any cut.
func (r *Result) count() {
	r.Counts.Findings = int32(len(r.Findings)) //nolint:gosec // at most 2,000 objects times 32 peaks
	for _, f := range r.Findings {
		if f.Severity == v1alpha1.PeakGives {
			r.Counts.Gives++
		}
	}
	for _, v := range r.Verdicts {
		if r.Counts.Verdict == "" || slices.Index(verdicts, v.Verdict) < slices.Index(verdicts, r.Counts.Verdict) {
			r.Counts.Verdict = v.Verdict
		}
	}
}

// bound cuts the lists to the API's bounds, then to limit bytes in all.
// The changes follow the findings kept, so that no change closes a finding
// the review does not show. The floor has bounds of its own.
func (r *Result) bound(limit int, fixes map[string][]v1alpha1.PeakChange) {
	// The namespace of a finding that a change closes.
	ofClosed := func(f v1alpha1.PeakFinding) string {
		if f.Check != v1alpha1.CheckPDBNone && len(fixes[f.ID]) == 0 {
			return ""
		}
		return ofFinding(f)
	}
	all := len(changes(r.Findings, fixes))
	// An id no list key could hold is never written.
	r.Findings = slices.DeleteFunc(r.Findings, func(f v1alpha1.PeakFinding) bool { return !validID(f.ID) })
	r.Findings = share(r.Findings, v1alpha1.MaxPeakFindings, ofFinding, ofClosed)
	r.Changes = changes(r.Findings, fixes)
	closed, served := closable(r.Changes, r.Findings, v1alpha1.MaxPeakChanges)
	r.Changes = closing(r.Changes, closed)
	blind, notes := len(r.BlindSpots), len(r.Notes)
	// Those of one peak, which come last, are the last to go, but leave the
	// others half of the room.
	first := slices.IndexFunc(r.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool { return b.Peak != "" })
	if first < 0 {
		first = blind
	}
	spots, own := r.BlindSpots[:first], r.BlindSpots[first:]
	// A peak's baselines held back stay said before anything else of its own.
	lost := map[v1alpha1.PeakName]bool{}
	for _, b := range own {
		lost[b.Peak] = lost[b.Peak] || strings.HasSuffix(b.Ref, heldBack)
	}
	ofPeak := func(b v1alpha1.PeakBlindSpot) string {
		if lost[b.Peak] && !strings.HasSuffix(b.Ref, heldBack) {
			return ""
		}
		return string(b.Peak)
	}
	own = share(own, v1alpha1.MaxPeakBlindSpots-min(len(spots), v1alpha1.MaxPeakBlindSpots/2), ofPeak, ofSpot)
	spots = share(spots, v1alpha1.MaxPeakBlindSpots-len(own), ofSpot)
	r.BlindSpots = slices.Concat(spots, own)
	r.Notes = shareNotes(r.Notes)

	// The counts are outside the cap (spec 19 §6.3).
	lists := *r
	lists.Counts = v1alpha1.PeakReviewCounts{}
	over := size(lists) - limit
	// A baseline held back stays said: a hundred such notes are a small part
	// of the cap.
	r.Notes = cut(r.Notes, &over, ofHeld)
	// Each namespace's own first, whatever the others hold.
	r.reopen(closed, served, &over)
	spots = cut(spots, &over, ofSpot)
	own = cut(own, &over, ofPeak, ofSpot)
	r.Findings = cut(r.Findings, &over, ofFinding, func(f v1alpha1.PeakFinding) string {
		if !closed[f.ID] {
			return ""
		}
		return ofFinding(f)
	})
	thin(r.Findings, &over)
	r.reopen(closed, nil, &over)
	spots = cut(spots, &over)
	r.BlindSpots = slices.Concat(spots, cut(own, &over, ofPeak))
	r.Findings = cut(r.Findings, &over)
	shown := map[string]bool{}
	for _, f := range r.Findings {
		shown[f.ID] = closed[f.ID]
	}
	r.Changes = closing(r.Changes, shown)

	r.Counts.FindingsOmitted = r.Counts.Findings - int32(len(r.Findings)) //nolint:gosec // see count
	r.Counts.ChangesOmitted = int32(all - len(r.Changes))                 //nolint:gosec // see count
	r.Counts.BlindSpotsOmitted = int32(blind - len(r.BlindSpots))         //nolint:gosec // see count
	r.Counts.NotesOmitted = int32(notes - len(r.Notes))                   //nolint:gosec // see count
}

// The shares a list's items belong to: each namespace's, which one with
// many of them does not take from the others. An empty one is none.
func ofFinding(f v1alpha1.PeakFinding) string {
	if f.Object == nil {
		return ""
	}
	return f.Object.Namespace
}

// ofHeld makes each note of a baseline held back its own share.
func ofHeld(n v1alpha1.PeakNote) string {
	if n.Reason != v1alpha1.NoteBaselineSaturated {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s/%s", n.Peak, n.Workload.Namespace, n.Workload.Kind, n.Workload.Name)
}

// ofSpot is the workload's namespace, or the one in the ref; what names
// none is its own share, at each peak.
func ofSpot(b v1alpha1.PeakBlindSpot) string {
	if b.Workload != nil {
		return string(b.Workload.Namespace)
	}
	_, in, _ := strings.Cut(b.Ref, ":")
	namespace, _, _ := strings.Cut(in, "/")
	if len(validation.IsDNS1123Label(namespace)) > 0 {
		return fmt.Sprintf("%s:%s:%s", b.Reason, b.Peak, b.Ref)
	}
	return namespace
}

// firsts marks the first item of each share, at most limit in all and those
// of the first kind of share before the next's, and counts them.
func firsts[T any](list []T, limit int, of []func(T) string) (stays []bool, n int) {
	stays = make([]bool, len(list))
	for _, share := range of {
		seen := map[string]bool{"": true}
		for i, item := range list {
			if s := share(item); !seen[s] {
				seen[s] = true
				if !stays[i] && n < limit {
					stays[i] = true
					n++
				}
			}
		}
	}
	return stays, n
}

// share cuts a list, the worst first, to limit: each share's first stays,
// then the first of all.
func share[T any](list []T, limit int, of ...func(T) string) []T {
	if len(list) <= limit {
		return list
	}
	stays, n := firsts(list, limit, of)
	room := limit - n
	out := make([]T, 0, limit)
	for i, item := range list {
		if !stays[i] {
			if room == 0 {
				continue
			}
			room--
		}
		out = append(out, item)
	}
	return out
}

// changes are what would close the findings, numbered in their order: one
// per field and peak, whose value closes all those that raise it, and one
// budget per workload. Two workloads of the same name but of another kind
// need a budget each: the second one's is named after its kind too.
func changes(findings []v1alpha1.PeakFinding, fixes map[string][]v1alpha1.PeakChange) []v1alpha1.PeakChange {
	var out []v1alpha1.PeakChange
	at := map[v1alpha1.ObjectReference]int{}
	named := map[v1alpha1.ObjectReference]bool{}
	type field struct {
		peak   v1alpha1.PeakName
		target v1alpha1.ObjectReference
		path   string
	}
	fields := map[field]int{}
	for _, f := range findings {
		for _, c := range fixes[f.ID] {
			k := field{peak: f.Peak, path: c.Field}
			if c.Target != nil {
				k.target = *c.Target
			}
			i, known := fields[k]
			if !known {
				i, c.ID = len(out), "c-"+strconv.Itoa(len(out)+1)
				fields[k], out = i, append(out, c)
			}
			if higher(c.To, out[i].To) {
				out[i].To = c.To
			}
			out[i].Closes = append(out[i].Closes, f.ID)
		}
		if f.Check != v1alpha1.CheckPDBNone {
			continue
		}
		i, known := at[*f.Object]
		if !known {
			c := addPDB(f)
			for try := 0; named[*c.Target]; try++ {
				c.Target.Name = budgetName(f.Object, try)
			}
			named[*c.Target] = true
			i, c.ID = len(out), "c-"+strconv.Itoa(len(out)+1)
			at[*f.Object] = i
			out = append(out, c)
		}
		out[i].Closes = append(out[i].Closes, f.ID)
	}
	for i := range out {
		// The list is atomic: the API server refuses no duplicate.
		slices.Sort(out[i].Closes)
		out[i].Closes = slices.Compact(out[i].Closes)
	}
	return out
}

// higher compares two values the collector wrote itself.
func higher(a, b string) bool {
	x, errX := resource.ParseQuantity(a)
	y, errY := resource.ParseQuantity(b)
	return errX == nil && errY == nil && x.Cmp(y) > 0
}

// budgetName is <name>-<kind>, in lower case. When another budget has that
// name or an object's cannot be that long, a digest ends it.
func budgetName(o *v1alpha1.ObjectReference, try int) string {
	name := o.Name + "-" + strings.ToLower(o.Kind)
	if try == 0 && len(name) <= maxText {
		return name
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s %d", name, try))
	end := "-" + hex.EncodeToString(sum[:8])
	// A part of a name ends with a letter or a digit.
	return strings.TrimRight(name[:min(len(name), maxText-len(end))], "-.") + end
}

// closable are the ids of the findings whose changes, all of them, fit in
// limit: one with a part of its changes would not be closed, and a request
// could pass the limit its other change raises. Each namespace's first that
// fits comes first, which it returns apart, then the others in their order.
func closable(all []v1alpha1.PeakChange, findings []v1alpha1.PeakFinding, limit int) (closed, first map[string]bool) {
	by := map[string][]int{}
	for i, c := range all {
		for _, id := range c.Closes {
			by[id] = append(by[id], i)
		}
	}
	closed, first = map[string]bool{}, map[string]bool{}
	used, served := map[int]bool{}, map[string]bool{}
	take := func(id string) bool {
		more := 0
		for _, i := range by[id] {
			if !used[i] {
				more++
			}
		}
		if len(by[id]) == 0 || len(used)+more > limit {
			return false
		}
		for _, i := range by[id] {
			used[i] = true
		}
		closed[id] = true
		return true
	}
	for _, f := range findings {
		if in := ofFinding(f); in != "" && !served[in] && take(f.ID) {
			served[in], first[f.ID] = true, true
		}
	}
	for _, f := range findings {
		if !closed[f.ID] {
			take(f.ID)
		}
	}
	return closed, first
}

// reopen drops the changes of the last findings, all of each one's together,
// until over bytes are gone, but for those that stay.
func (r *Result) reopen(closed, stay map[string]bool, over *int) {
	for i := len(r.Findings) - 1; i >= 0 && *over > 0; i-- {
		id := r.Findings[i].ID
		if !closed[id] || stay[id] {
			continue
		}
		delete(closed, id)
		had := size(r.Changes)
		r.Changes = closing(r.Changes, closed)
		*over -= had - size(r.Changes)
	}
}

// closing keeps of the changes those of the findings closed, numbered again
// in their order.
func closing(changes []v1alpha1.PeakChange, closed map[string]bool) []v1alpha1.PeakChange {
	var out []v1alpha1.PeakChange
	for _, c := range changes {
		if c.Closes = slices.DeleteFunc(c.Closes, func(id string) bool { return !closed[id] }); len(c.Closes) > 0 {
			c.ID = "c-" + strconv.Itoa(len(out)+1)
			out = append(out, c)
		}
	}
	return out
}

// size is how many bytes a value takes in the status.
func size(v any) int {
	// Strings, numbers and times only: nothing json.Marshal refuses.
	raw, _ := json.Marshal(v)
	return len(raw)
}

// cut drops a list's last items until over bytes are gone, but for each
// share's first.
func cut[T any](list []T, over *int, of ...func(T) string) []T {
	stays, _ := firsts(list, len(list), of)
	for i := len(list) - 1; i >= 0 && *over > 0; i-- {
		if !stays[i] {
			*over -= size(list[i]) + 1
			list = slices.Delete(list, i, i+1)
		}
	}
	return list
}

// thinned is the one fact left of several: the first when it counts the
// others, else how many there were, at the first one's field.
func thinned(facts []v1alpha1.PeakFact) []v1alpha1.PeakFact {
	first := facts[0]
	if !slices.Contains([]string{factRequests, factBudgets, factConflicts, factPassed, factOmitted}, first.Name) {
		first = count(factOmitted, len(facts), first.From)
	}
	return []v1alpha1.PeakFact{first}
}

// thin leaves one fact to the findings that hold the most, until over bytes
// are gone: such a finding still says what gives, where, and that it lost
// its facts.
func thin(findings []v1alpha1.PeakFinding, over *int) {
	bySize := func(a, b int) int { return size(findings[b].Facts) - size(findings[a].Facts) }
	order := make([]int, len(findings))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, bySize)
	for _, i := range order {
		if *over <= 0 {
			return
		}
		all := findings[i].Facts
		if len(all) < 2 {
			continue
		}
		findings[i].Facts = thinned(all)
		*over -= size(all) - size(findings[i].Facts)
	}
}

// validID says whether an id is printable ASCII within the API's bound.
func validID(id string) bool {
	return id != "" && len(id) <= maxID && !strings.ContainsFunc(id, func(r rune) bool { return r < '!' || r > '~' })
}

// scrub passes every string of a result through Clean.
func scrub(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			scrub(v.Elem())
		}
	case reflect.Slice:
		for i := range v.Len() {
			scrub(v.Index(i))
		}
	case reflect.Struct:
		for _, f := range v.Fields() {
			// A time's own fields cannot be set.
			if f.CanSet() {
				scrub(f)
			}
		}
	case reflect.String:
		v.SetString(Clean(v.String()))
	}
}

// maxMarks is how many combining marks in a row Clean leaves on a
// character: above what a written language stacks (Hindi has 3, Burmese 5,
// Hebrew pointed and accented 5); past it they only hide the text around
// them.
const maxMarks = 8

// blanks are visible characters to Unicode, and empty on the screen: blank
// braille, the Khitan script's filler, the music notation's null notehead.
const blanks = "\u2800\U00016fe4\U0001d159"

// Clean drops what a reader would not see: control and format characters,
// the other characters Unicode says to ignore, variation selectors, blanks,
// combining marks past maxMarks, and bytes that are not UTF-8. A written
// language keeps its letters and its marks; it loses the zero-width joiner
// and non-joiner, which Hindi and Persian use to choose a letter's shape,
// and an emoji its selector. Wide spaces stay.
func Clean(s string) string {
	marks := 0
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(blanks, r) || unicode.In(r, unicode.C, unicode.Zl, unicode.Zp, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			return -1
		}
		if !unicode.Is(unicode.M, r) {
			marks = 0
		} else if marks++; marks > maxMarks {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}
