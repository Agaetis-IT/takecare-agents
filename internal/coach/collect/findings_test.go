// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// none gives a D-NONE finding at a peak, on a workload.
func none(peak, name string) v1alpha1.PeakFinding {
	h := &hit{
		check: v1alpha1.CheckPDBNone, workload: v1alpha1.WorkloadRef{Namespace: testNS, Kind: v1alpha1.WorkloadDeployment, Name: name},
		severity: v1alpha1.PeakWatch, object: v1alpha1.ObjectReference{Group: "apps", Kind: "Deployment", Namespace: testNS, Name: name},
	}
	return h.at(v1alpha1.PeakName(peak))
}

// A finding's facts stop at the API's bound: the groups past it are counted
// and no longer built, and so do the facts of several objects together.
func TestFactsBound(t *testing.T) {
	group := func(n, size int) []v1alpha1.PeakFact {
		out := make([]v1alpha1.PeakFact, size)
		for i := range out {
			out[i] = count(factPods, 100*n+i, fieldReplicas)
		}
		return out
	}
	var f facts
	built := 0
	for n, size := range []int{18, 2, 1, 1} {
		f.add(func() []v1alpha1.PeakFact {
			built++
			return group(n, size)
		})
	}
	if built != 2 || f.n != 4 || !f.cut || len(f.list) != 18 {
		t.Errorf("%d built, %d counted, %d kept, cut: %t", built, f.n, len(f.list), f.cut)
	}

	rv := &review{}
	for n := range 3 {
		rv.find(v1alpha1.CheckPDBZero, v1alpha1.WorkloadRef{}, v1alpha1.ObjectReference{}, group(n, 9)...)
	}
	if len(rv.hits) != 1 || len(rv.hits[0].facts) != maxFacts {
		t.Errorf("%d findings, the first with %d facts", len(rv.hits), len(rv.hits[0].facts))
	}
}

// Ids are <check>/<peak>/<namespace>/<kind>/<name>, printable ASCII, and at
// most 378 characters at the longest names.
func TestFindingID(t *testing.T) {
	if got := none("winter-sales", "checkout-api").ID; got != "D-NONE/winter-sales/shop/Deployment/checkout-api" {
		t.Errorf("id = %s", got)
	}
	h := &hit{check: v1alpha1.CheckVPAMultiple, workload: v1alpha1.WorkloadRef{
		Namespace: v1alpha1.Namespace(strings.Repeat("n", 63)), Kind: v1alpha1.WorkloadStatefulSet, Name: strings.Repeat("w", 253)}}
	if id := h.at(v1alpha1.PeakName(strings.Repeat("p", 40))).ID; len(id) != 378 || !validID(id) {
		t.Errorf("the longest id has %d characters, valid %t", len(id), validID(id))
	}
	for _, id := range []string{"", "a b", "a\nb", "a\u202eb", "é", strings.Repeat("x", 513)} {
		if validID(id) {
			t.Errorf("%q is taken as an id", id)
		}
	}
}

// closes is sorted and holds each id once.
func TestCloses(t *testing.T) {
	got := changes([]v1alpha1.PeakFinding{none("z", "api"), none("a", "api"), none("z", "api")}, nil)
	if len(got) != 1 || !slices.Equal(got[0].Closes, []string{"D-NONE/a/shop/Deployment/api", "D-NONE/z/shop/Deployment/api"}) {
		t.Errorf("changes = %+v", got)
	}
}

// many is a result with n findings, changes, blind spots and notes.
func many(n int) Result {
	var r Result
	for i := range n {
		name := fmt.Sprintf("api-%04d", i)
		r.Findings = append(r.Findings, none("p", name))
		r.BlindSpots = append(r.BlindSpots, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindAnswerCut, Ref: "k:shop/Deployment/" + name})
		r.Notes = append(r.Notes, v1alpha1.PeakNote{Reason: v1alpha1.NoteProjectionByReplicas, Peak: "p", Workload: v1alpha1.WorkloadRef{Name: name}})
	}
	r.count()
	return r
}

type sizes struct{ Findings, Changes, BlindSpots, Notes int }

// capped is the size of what the byte cap covers: all but the counts.
func capped(r Result) int {
	r.Counts = v1alpha1.PeakReviewCounts{}
	return size(r)
}

func lengths(r Result) sizes {
	return sizes{len(r.Findings), len(r.Changes), len(r.BlindSpots), len(r.Notes)}
}

func omitted(r Result) sizes {
	c := r.Counts
	return sizes{int(c.FindingsOmitted), int(c.ChangesOmitted), int(c.BlindSpotsOmitted), int(c.NotesOmitted)}
}

// Each list is cut to the API's bound, and what is cut is counted.
func TestBounds(t *testing.T) {
	r := many(250)
	r.bound(v1alpha1.MaxReviewResultBytes, nil)
	if diff := cmp.Diff(sizes{100, 50, 200, 100}, lengths(r)); diff != "" {
		t.Errorf("lists (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(sizes{150, 200, 50, 150}, omitted(r)); diff != "" {
		t.Errorf("omitted (-want +got):\n%s", diff)
	}
	if r.Counts.Findings != 250 || r.Changes[49].ID != "c-50" {
		t.Errorf("counts %+v, last change %s", r.Counts, r.Changes[49].ID)
	}
}

// No change closes a finding the review does not show, whatever is cut.
func TestClosesNamesNoCutFinding(t *testing.T) {
	// Each workload at two peaks, one change for both.
	twice := func() Result {
		r := many(60)
		for i := range 60 {
			r.Findings = append(r.Findings, none("q", fmt.Sprintf("api-%04d", i)))
		}
		return r
	}
	full := capped(func() Result { r := twice(); r.bound(1<<30, nil); return r }())
	for _, limit := range []int{1 << 30, full - 1, full / 2, full / 4, full / 20} {
		r := twice()
		r.bound(limit, nil)
		shown := map[string]bool{}
		for _, f := range r.Findings {
			shown[f.ID] = true
		}
		for _, c := range r.Changes {
			for _, id := range c.Closes {
				if !shown[id] {
					t.Errorf("at %d bytes, %s closes %s, which is cut", limit, c.ID, id)
				}
			}
		}
	}
}

// One change closes a finding at every peak: it names those kept only.
func TestClosesAcrossPeaks(t *testing.T) {
	var r Result
	for i := range v1alpha1.MaxPeakFindings + 20 {
		r.Findings = append(r.Findings, none(fmt.Sprintf("p-%03d", i), "api"))
	}
	r.bound(1<<30, nil)
	if len(r.Changes) != 1 || len(r.Changes[0].Closes) != v1alpha1.MaxPeakFindings {
		t.Fatalf("changes = %+v", r.Changes)
	}
	for i, f := range r.Findings {
		if r.Changes[0].Closes[i] != f.ID {
			t.Errorf("closes %s, want %s", r.Changes[0].Closes[i], f.ID)
		}
	}
}

// A finding whose id is not one is counted, not written, nor closed.
func TestBadID(t *testing.T) {
	r := Result{Findings: []v1alpha1.PeakFinding{none("p", "a\u202eb"), none("p", "api")}}
	r.count()
	r.bound(1<<30, nil)
	if len(r.Findings) != 1 || len(r.Changes) != 1 || r.Changes[0].Closes[0] != none("p", "api").ID || r.Counts.FindingsOmitted != 1 || r.Counts.ChangesOmitted != 1 {
		t.Errorf("result = %+v", r)
	}
}

// Past the byte cap, the notes go first, then the changes, the blind spots
// and the findings, but for the namespace's first of each.
func TestByteCap(t *testing.T) {
	whole := many(40)
	whole.bound(1<<30, nil)
	total := capped(whole)
	want := []sizes{{40, 40, 40, 39}, {40, 39, 40, 0}, {40, 1, 35, 0}, {38, 1, 1, 0}}
	drops := []int{1, 0, 0, 0}
	for i, n := range []int{size(whole.Notes), size(whole.Changes), size(whole.BlindSpots)} {
		drops[i+1] = drops[i] + n
	}
	for i, over := range drops {
		r := many(40)
		r.bound(total-over, nil)
		if diff := cmp.Diff(want[i], lengths(r)); diff != "" {
			t.Errorf("%d bytes over (-want +got):\n%s", over, diff)
		}
		if got := capped(r); got > total-over {
			t.Errorf("%d bytes over: %d bytes left, want at most %d", over, got, total-over)
		}
	}
	// The real cap, at the longest facts.
	r := many(100)
	for i := range r.Findings {
		for n := range maxFacts {
			r.Findings[i].Facts = append(r.Findings[i].Facts, v1alpha1.PeakFact{Name: fmt.Sprint("f", n), Value: strings.Repeat("9", 253), From: strings.Repeat("x", 253)})
		}
	}
	r.bound(v1alpha1.MaxReviewResultBytes, nil)
	if n := capped(r); n > v1alpha1.MaxReviewResultBytes || len(r.Findings) < 40 || len(r.Changes) != 1 {
		t.Errorf("%d bytes, %+v", n, lengths(r))
	}
}

// A finding's changes stay or go together, at the API's count as at every
// byte: whatever is cut, a finding a change says it closes has all of its
// own. One too large for the room left is passed over for the next.
func TestWholeFindings(t *testing.T) {
	const each = 3
	build := func(sizes ...int) (Result, map[string][]v1alpha1.PeakChange) {
		var r Result
		fixes := map[string][]v1alpha1.PeakChange{}
		for i, n := range sizes {
			f := none("p", fmt.Sprintf("api-%02d", i))
			f.ID, f.Check = fmt.Sprintf("U-REQ/%02d", i), v1alpha1.CheckRequestUse
			r.Findings = append(r.Findings, f)
			for c := range n {
				fixes[f.ID] = append(fixes[f.ID], v1alpha1.PeakChange{Kind: v1alpha1.ChangeRaiseRequest, Target: f.Object, Field: fmt.Sprint("f", c), To: "1"})
			}
		}
		r.count()
		return r, fixes
	}
	had := func(r Result) map[string]int {
		out := map[string]int{}
		for _, c := range r.Changes {
			for _, id := range c.Closes {
				out[id]++
			}
		}
		return out
	}

	// 60 do not fit, 48 do, 3 no longer do and 2 do.
	r, fixes := build(60, 48, 3, 2)
	r.bound(1<<30, fixes)
	if diff := cmp.Diff(map[string]int{"U-REQ/01": 48, "U-REQ/03": 2}, had(r)); diff != "" {
		t.Errorf("changes by finding (-want +got):\n%s", diff)
	}
	if r.Counts.ChangesOmitted != 63 {
		t.Errorf("changesOmitted = %d", r.Counts.ChangesOmitted)
	}

	// A field two findings raise is one change: 48, and two more of three.
	r, fixes = build(48, 3)
	fixes["U-REQ/01"][0] = fixes["U-REQ/00"][0]
	r.bound(1<<30, fixes)
	if len(r.Changes) != v1alpha1.MaxPeakChanges || r.Counts.ChangesOmitted != 0 {
		t.Errorf("%d changes, %d omitted", len(r.Changes), r.Counts.ChangesOmitted)
	}

	whole, fixes := build(each, each, each, each)
	whole.bound(1<<30, fixes)
	one := size(whole.Changes) / 4
	seen := map[int]bool{}
	for limit := capped(whole); limit > capped(whole)-size(whole.Changes)-200; limit-- {
		r, fixes := build(each, each, each, each)
		r.bound(limit, fixes)
		seen[len(r.Changes)] = true
		for id, n := range had(r) {
			if n != each {
				t.Fatalf("at %d bytes, %s has %d of its %d changes", limit, id, n, each)
			}
		}
		if spare := limit - capped(r); len(r.Changes) < 4*each && len(r.Changes) > 0 && spare > one+10 {
			t.Fatalf("at %d bytes, %d changes are left: %d bytes, another finding's room, are not used", limit, len(r.Changes), spare)
		}
	}
	if len(seen) < 4 {
		t.Errorf("the cap cut no finding's changes: %v", seen)
	}
}

// More objects than one review reads cut whole kinds, never a part of one.
func TestBudgetGets(t *testing.T) {
	names := func(n int) []string { return make([]string, n) }
	bs := []*batch{{names: names(6)}, {names: names(5)}, {names: names(4)}, {names: names(1)}}
	budgetGets(bs, 10)
	got := make([]string, 0, len(bs))
	for _, b := range bs {
		got = append(got, fmt.Sprintf("%d %s", len(b.names), b.why))
	}
	if diff := cmp.Diff([]string{"6 ", "0 AnswerCut", "4 ", "0 AnswerCut"}, got); diff != "" {
		t.Errorf("budgetGets (-want +got):\n%s", diff)
	}
}

// Control and format characters leave every string of a result, wherever
// they are; the times stay.
func TestScrub(t *testing.T) {
	const dirty = "a\x00b\x1b[31m\u202e\u200b\u2028\xffc"
	const cleaned = "ab[31mc"
	start := metav1.NewTime(time.Date(2027, 1, 7, 7, 0, 0, 0, time.UTC))
	rv := &review{
		peaks:  []v1alpha1.ReviewedPeak{{Name: "p", Start: start, End: start, Baseline: dirty}},
		future: []v1alpha1.PeakName{"p"},
	}
	w := v1alpha1.WorkloadRef{Namespace: testNS, Kind: v1alpha1.WorkloadDeployment, Name: dirty}
	rv.find(v1alpha1.CheckPDBNone, w, v1alpha1.ObjectReference{Name: dirty}, v1alpha1.PeakFact{Name: "pods", Value: dirty, From: dirty})
	rv.note("", v1alpha1.NoteProjectionByReplicas, w)
	rv.blind(v1alpha1.PeakBlindAnswerCut, dirty, nil)
	r := rv.result()
	for what, got := range map[string]string{
		"a baseline": r.Peaks[0].Baseline, "an object": r.Findings[0].Object.Name, "a value": r.Findings[0].Facts[0].Value,
		"a source": r.Findings[0].Facts[0].From, "a note": r.Notes[0].Workload.Name, "a ref": r.BlindSpots[0].Ref, "a target": r.Changes[0].Target.Name,
	} {
		if got != cleaned {
			t.Errorf("%s = %q, want %q", what, got, cleaned)
		}
	}
	if want := "D-NONE/p/shop/Deployment/" + cleaned; r.Findings[0].ID != want || r.Changes[0].Closes[0] != want {
		t.Errorf("id %q, closes %q", r.Findings[0].ID, r.Changes[0].Closes)
	}
	if !r.Peaks[0].Start.Equal(&start) {
		t.Errorf("start = %v", r.Peaks[0].Start)
	}
}

// What a reader sees stays whole, accents composed or not, in any
// language; what they do not see goes, and so do the marks piled on a
// character past what a language writes.
func TestClean(t *testing.T) {
	acute := func(n int) string { return "e" + strings.Repeat("\u0301", n) }
	for _, tc := range []struct{ name, in, want string }{
		{"French", "Doc, Kiné — 100 % à l'été, œuvre", ""},
		{"French, decomposed", "Kine\u0301 a\u0300 l'e\u0301te\u0301", ""},
		{"Vietnamese", "Đặt lại giới hạn đỉnh điểm", ""},
		{"Vietnamese, decomposed", "e\u0302\u0301 o\u031b\u0323 a\u0306\u0309", ""},
		{"Hindi", "क्षेत्र में बड़ी माँग, पढ़ीं", ""},
		{"Hebrew, pointed", "שָּׁלוֹם", ""},
		{"Hebrew, pointed and accented", "ש\u05bc\u05c1\u05b8\u0591\u05bd", ""},
		{"Burmese", "\u101c\u103b\u103e\u102d\u102f\u1037", ""},
		{"Persian, its non-joiner", "\u0645\u06cc\u200c\u0631\u0648\u062f", "\u0645\u06cc\u0631\u0648\u062f"},
		{"Hindi, its joiner", "\u0915\u094d\u200d\u0937", "\u0915\u094d\u0937"},
		{"Thai", "น้ำ ที่", ""},
		{"an emoji", "ready ✔ 🚀", ""},
		{"an emoji and its selector", "✔\ufe0f", "✔"},
		{"variation selectors", "a\ufe00b\U000e0100c\U000e01efd\u180be", "abcde"},
		{"a grapheme joiner", "a\u034fb", "ab"},
		{"Hangul fillers", "a\u3164b\u115fc\u1160d\uffa0e", "abcde"},
		{"blank braille", "a\u2800b", "ab"},
		{"a Khitan filler", "a\U00016fe4b", "ab"},
		{"a null notehead", "a\U0001d159b", "ab"},
		{"braille", "\u2813\u2811", ""},
		{"marks at the cap", acute(maxMarks) + "x" + acute(maxMarks), ""},
		{"20 marks", acute(20) + "x" + acute(1), acute(maxMarks) + "x" + acute(1)},
		{"marks around what is dropped", acute(maxMarks) + "\u200b\u0301", acute(maxMarks)},
	} {
		want := tc.want
		if want == "" {
			want = tc.in
		}
		if got := Clean(tc.in); got != want {
			t.Errorf("%s: %+q, want %+q", tc.name, got, want)
		}
	}
}

// A ref longer than the API stores is cut, and says so; two objects whose
// refs differ past the cut stay two.
func TestLongRef(t *testing.T) {
	rv := &review{}
	long := strings.Repeat("r", 300)
	rv.blindObject(v1alpha1.PeakBlindAnswerCut, long, "a", nil)
	rv.blindObject(v1alpha1.PeakBlindAnswerCut, long, "b", nil)
	rv.blind(v1alpha1.PeakBlindAnswerCut, strings.Repeat("s", 253), nil)
	got := rv.spots()
	if len(got) != 3 || got[0].Ref == got[1].Ref || got[2].Ref != strings.Repeat("s", 253) {
		t.Fatalf("blind spots = %+v", got)
	}
	for _, b := range got[:2] {
		if len(b.Ref) != 253 || !strings.Contains(b.Ref, "r...") {
			t.Errorf("ref of %d characters: %s", len(b.Ref), b.Ref)
		}
	}
}

// Past the API's bound, the many objects of one kind are one blind spot
// with their number, and those of each peak are never the ones cut.
func TestManyBlindSpots(t *testing.T) {
	rv := &review{peaks: []v1alpha1.ReviewedPeak{{Name: "p"}, {Name: "q"}}, future: []v1alpha1.PeakName{"p", "q"}}
	rv.alwaysBlind(nil)
	for i := range maxNamed {
		rv.blindObject(v1alpha1.PeakBlindAnswerUnknown, "k:shop/LimitRange", fmt.Sprint("few-", i), nil)
	}
	for i := range 300 {
		rv.blindObject(v1alpha1.PeakBlindAnswerUnknown, "k:shop/PodDisruptionBudget", fmt.Sprint("many-", i), []v1alpha1.PeakCheck{v1alpha1.CheckPDBZero})
	}
	r := rv.result()
	refs := map[string]v1alpha1.PeakBlindSpot{}
	peaks := 0
	for _, b := range r.BlindSpots {
		refs[b.Ref] = b
		if b.Peak != "" {
			peaks++
		}
	}
	folded := refs["k:shop/PodDisruptionBudget: 300 objects"]
	if len(r.BlindSpots) != maxNamed+4 || !slices.Equal(folded.Checks, []v1alpha1.PeakCheck{v1alpha1.CheckPDBZero}) || peaks != 2 || r.Counts.BlindSpotsOmitted != 0 {
		t.Errorf("%d blind spots, %d of a peak, folded %+v, counts %+v", len(r.BlindSpots), peaks, folded, r.Counts)
	}

	// Nothing to fold: the peaks' still stay.
	rv = &review{peaks: rv.peaks, future: rv.future}
	rv.alwaysBlind(nil)
	for i := range 300 {
		rv.blind(v1alpha1.PeakBlindConnectorNotReady, fmt.Sprintf("k:ns-%03d", i), nil)
	}
	r = rv.result()
	if n := len(r.BlindSpots); n != 200 || r.BlindSpots[198].Peak != "p" || r.BlindSpots[199].Peak != "q" || r.Counts.BlindSpotsOmitted != 103 {
		t.Errorf("%d blind spots, the last %+v, %d omitted", n, r.BlindSpots[n-1], r.Counts.BlindSpotsOmitted)
	}
	r.bound(size(r.Peaks)+2000, nil)
	if n := len(r.BlindSpots); n < 2 || n > 50 || r.BlindSpots[n-2].Peak != "p" {
		t.Errorf("past the byte cap, %d blind spots left: %+v", n, r.BlindSpots)
	}
}

// The same thing unread for the same reason is one blind spot.
func TestBlindJoined(t *testing.T) {
	rv := &review{}
	rv.blind(v1alpha1.PeakBlindAnswerUnknown, "x", []v1alpha1.PeakCheck{v1alpha1.CheckVPAWithHPA})
	rv.blind(v1alpha1.PeakBlindAnswerUnknown, "x", []v1alpha1.PeakCheck{v1alpha1.CheckHPAActive, v1alpha1.CheckVPAWithHPA})
	rv.blind(v1alpha1.PeakBlindAnswerCut, "x", nil)
	want := []v1alpha1.PeakCheck{v1alpha1.CheckHPAActive, v1alpha1.CheckVPAWithHPA}
	got := rv.spots()
	if len(got) != 2 || got[0].Reason != v1alpha1.PeakBlindAnswerCut || !slices.Equal(got[1].Checks, want) {
		t.Errorf("blind spots = %+v", got)
	}
}

// Findings lose their facts from the most of them on, no more than needed,
// and what is left of one says how many it lost, its bytes counted.
func TestThin(t *testing.T) {
	pairs := func(n int) []v1alpha1.PeakFact {
		return slices.Repeat([]v1alpha1.PeakFact{count(factPods, 3, fieldReplicas), count(fieldMinAvailable, 3, "spec.minAvailable")}, n)
	}
	requests := facts{list: pairs(4), n: 8}
	budgets := facts{list: pairs(9), n: 24, cut: true}
	all := [][]v1alpha1.PeakFact{nil, pairs(1), pairs(6), pairs(1)[:1], requests.counted(factRequests, "spec.template.spec"), budgets.counted(factBudgets, "spec.selector")}
	lost := []v1alpha1.PeakFact{count(factOmitted, 12, fieldReplicas)}
	for _, tc := range []struct {
		name string
		want [][]v1alpha1.PeakFact
	}{
		{"none", all},
		{"the largest", [][]v1alpha1.PeakFact{all[0], all[1], all[2], all[3], all[4], all[5][:1]}},
		{"two", [][]v1alpha1.PeakFact{all[0], all[1], lost, all[3], all[4], all[5][:1]}},
		{"all", [][]v1alpha1.PeakFact{all[0], {count(factOmitted, 2, fieldReplicas)}, lost, all[3], all[4][:1], all[5][:1]}},
	} {
		list := func(of [][]v1alpha1.PeakFact) (out []v1alpha1.PeakFinding) {
			for _, f := range of {
				out = append(out, v1alpha1.PeakFinding{Facts: f})
			}
			return out
		}
		got, want := list(all), list(tc.want)
		// Exactly what these free: one more would be too many.
		over := size(got) - size(want)
		thin(got, &over)
		if diff := cmp.Diff(want, got); diff != "" || over != 0 {
			t.Errorf("%s: %d bytes over, findings (-want +got):\n%s", tc.name, over, diff)
		}
	}
	// Nothing more to lose: what is over stays over.
	bare := []v1alpha1.PeakFinding{{}, {Facts: pairs(1)[:1]}}
	over := 100
	if thin(bare, &over); over != 100 || len(bare[1].Facts) != 1 {
		t.Errorf("%d bytes over, findings %+v", over, bare)
	}
}

// A baseline held back is said, in a note or in a blind spot of its peak.
func TestHeldBackSaid(t *testing.T) {
	on := func(namespace string, i int) v1alpha1.WorkloadRef {
		return v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(namespace), Kind: v1alpha1.WorkloadDeployment, Name: fmt.Sprintf("w%03d", i)}
	}
	reviewed := func(p1, p2 int) Result {
		rv := &review{future: []v1alpha1.PeakName{"p1", "p2"}, metrics: "prometheus", peaks: []v1alpha1.ReviewedPeak{{Name: "p1"}, {Name: "p2"}}}
		for i := range 200 {
			rv.note("", v1alpha1.NoteProjectionByReplicas, on("a", i))
		}
		for i := range p1 {
			rv.note("p1", v1alpha1.NoteBaselineSaturated, on("loud", i))
		}
		rv.note("p1", v1alpha1.NoteBaselineSaturated, on("silent", 0))
		for i := range p2 {
			rv.note("p2", v1alpha1.NoteBaselineSaturated, on("loud", i))
		}
		return rv.result()
	}
	// In loud then silent, the last by name, at p1, then at p2.
	held := func(r Result) (n [3]int) {
		for _, note := range r.Notes {
			switch {
			case note.Reason != v1alpha1.NoteBaselineSaturated:
			case note.Peak == "p2":
				n[2]++
			case note.Workload.Namespace == "silent":
				n[1]++
			default:
				n[0]++
			}
		}
		return n
	}
	// The others are 200 at each peak, before those of loud and silent.
	for _, tc := range []struct {
		name    string
		p1, p2  int
		held    [3]int
		omitted int32
		blind   []string
	}{
		{"all of them fit", 89, 10, [3]int{89, 1, 10}, 400, nil},
		{"one too many", 90, 10, [3]int{90, 1, 9}, 401, []string{"p2 NoBaselineData prometheus: 1 baselines held back"}},
		{"a peak that takes the room", 150, 10, [3]int{98, 1, 1}, 461,
			[]string{"p1 NoBaselineData prometheus: 52 baselines held back", "p2 NoBaselineData prometheus: 9 baselines held back"}},
	} {
		r := reviewed(tc.p1, tc.p2)
		if diff := cmp.Diff(tc.held, held(r)); diff != "" {
			t.Errorf("%s: notes (-want +got):\n%s", tc.name, diff)
		}
		if len(r.Notes) != v1alpha1.MaxPeakNotes || r.Counts.NotesOmitted != tc.omitted {
			t.Errorf("%s: %d notes, %d omitted, want %d", tc.name, len(r.Notes), r.Counts.NotesOmitted, tc.omitted)
		}
		var blind []string
		for _, b := range r.BlindSpots {
			blind = append(blind, fmt.Sprintf("%s %s %s", b.Peak, b.Reason, b.Ref))
			if !slices.Equal(b.Checks, needChecks) {
				t.Errorf("%s: %s blinds %v", tc.name, b.Ref, b.Checks)
			}
		}
		if diff := cmp.Diff(tc.blind, blind); diff != "" {
			t.Errorf("%s: blind spots (-want +got):\n%s", tc.name, diff)
		}
	}

	// The byte cap takes the others only.
	r := reviewed(30, 0)
	r.bound(capped(r)-5000, nil)
	if diff := cmp.Diff([3]int{30, 1, 0}, held(r)); diff != "" || len(r.Notes) >= v1alpha1.MaxPeakNotes {
		t.Errorf("%d notes past the byte cap, held back (-want +got):\n%s", len(r.Notes), diff)
	}
}

// What names no namespace is said once per peak, however many blind spots
// each peak has before it, and even where the text is the same.
func TestHeldBackStays(t *testing.T) {
	const three = "prometheus: 3 baselines held back"
	var r Result
	for _, peak := range []v1alpha1.PeakName{"p1", "p2", "p3"} {
		for i := range 100 {
			r.BlindSpots = append(r.BlindSpots, v1alpha1.PeakBlindSpot{Peak: peak, Reason: v1alpha1.PeakBlindAnswerCut, Ref: fmt.Sprintf("k:loud/Deployment/api-%03d", i)})
		}
		r.BlindSpots = append(r.BlindSpots, v1alpha1.PeakBlindSpot{Peak: peak, Reason: v1alpha1.PeakBlindNoBaselineData, Ref: three})
	}
	r.bound(v1alpha1.MaxReviewResultBytes, nil)
	said := 0
	for _, b := range r.BlindSpots {
		if b.Ref == three {
			said++
		}
	}
	if said != 3 || len(r.BlindSpots) != v1alpha1.MaxPeakBlindSpots {
		t.Errorf("%d peaks of 3 say what was held back, in %d blind spots", said, len(r.BlindSpots))
	}

	// At the API's bounds on peaks and namespaces, beside as many said for
	// every peak, and past the byte cap too.
	for _, limit := range []int{v1alpha1.MaxReviewResultBytes, 1} {
		r = Result{}
		for ns := range 64 {
			for i := range 4 {
				r.BlindSpots = append(r.BlindSpots, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindAnswerCut, Ref: fmt.Sprintf("k:ns-%02d/kind-%d", ns, i)})
			}
		}
		for p := range 32 {
			peak := v1alpha1.PeakName(fmt.Sprintf("p%02d", p))
			for ns := range 64 {
				r.BlindSpots = append(r.BlindSpots, v1alpha1.PeakBlindSpot{Peak: peak, Reason: v1alpha1.PeakBlindAnswerCut, Ref: fmt.Sprintf("prometheus:ns-%02d/Q-CPU", ns)})
			}
			r.BlindSpots = append(r.BlindSpots, v1alpha1.PeakBlindSpot{Peak: peak, Reason: v1alpha1.PeakBlindNoBaselineData, Ref: fmt.Sprintf("prometheus: %d baselines held back", 40+p)},
				v1alpha1.PeakBlindSpot{Peak: peak, Reason: v1alpha1.PeakBlindNoSeries, Ref: "prometheus"})
		}
		all := len(r.BlindSpots)
		r.bound(limit, nil)
		said = 0
		for _, b := range r.BlindSpots {
			if b.Reason == v1alpha1.PeakBlindNoBaselineData {
				said++
			}
		}
		if n := len(r.BlindSpots); said != 32 || n > v1alpha1.MaxPeakBlindSpots || int(r.Counts.BlindSpotsOmitted) != all-n {
			t.Errorf("under %d bytes, %d peaks of 32 say what was held back, in %d blind spots, %d omitted", limit, said, n, r.Counts.BlindSpotsOmitted)
		}
	}
}

// The namespaces share the blind spots, and at the API's bound on
// namespaces each keeps its own of everything: the facts go first.
func TestNamespacesShare(t *testing.T) {
	var r Result
	for i := range 300 {
		r.BlindSpots = append(r.BlindSpots, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindAnswerCut, Ref: fmt.Sprintf("k:loud/Deployment/api-%03d", i)})
	}
	for _, ref := range []string{"k:quiet/Deployment/api", "k:still", "unread"} {
		r.BlindSpots = append(r.BlindSpots, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindConnectorNotReady, Ref: ref})
	}
	r.bound(v1alpha1.MaxReviewResultBytes, nil)
	if n := len(r.BlindSpots); n != 200 || r.BlindSpots[196].Ref != "k:loud/Deployment/api-196" || r.BlindSpots[197].Ref != "k:quiet/Deployment/api" || r.BlindSpots[199].Ref != "unread" {
		t.Errorf("%d blind spots, the last %+v", n, r.BlindSpots[n-4:])
	}

	r = many(70)
	quiet := none("p", "api")
	quiet.ID, quiet.Object.Namespace = "quiet"+quiet.ID, "quiet"
	r.Findings = append(r.Findings, quiet)
	r.bound(v1alpha1.MaxReviewResultBytes, nil)
	if n := len(r.Changes); n != 50 || r.Changes[49].Target.Namespace != "quiet" || r.Changes[49].ID != "c-50" {
		t.Errorf("%d changes, the last %+v", n, r.Changes[n-1])
	}

	r = Result{}
	const namespaces = 50 // a change each, the API's bound on changes
	name := func(i int) string { return fmt.Sprintf("%02d", i) + strings.Repeat("n", 61) }
	facts := slices.Repeat([]v1alpha1.PeakFact{{Name: "limitRangeMax", Value: strings.Repeat("9", 200), From: strings.Repeat("x", 253)}}, maxFacts)
	for i := range 2 * namespaces {
		f := none("p", fmt.Sprintf("%03d", i)+strings.Repeat("w", 250))
		f.ID, f.Object.Namespace = name(i%namespaces)+f.ID, name(i%namespaces)
		if i < namespaces {
			f.Check, f.Severity, f.Facts = v1alpha1.CheckLimitRange, v1alpha1.PeakGives, facts
		}
		r.Findings = append(r.Findings, f)
		r.BlindSpots = append(r.BlindSpots, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindAnswerCut, Ref: shorten("k:" + name(i%namespaces) + "/Deployment/" + f.Object.Name), Checks: workloadChecks})
	}
	r.count()
	r.bound(v1alpha1.MaxReviewResultBytes, nil)
	kept := map[string]int{}
	thinned := 0
	for _, f := range r.Findings {
		kept[ofFinding(f)]++
		if f.Check == v1alpha1.CheckLimitRange && len(f.Facts) == 1 {
			thinned++
			if f.Facts[0].Name != factOmitted || f.Facts[0].Value != "20" {
				t.Errorf("%s says %+v of its facts", f.ID, f.Facts[0])
			}
		}
	}
	for _, c := range r.Changes {
		kept[c.Target.Namespace]++
	}
	for _, b := range r.BlindSpots {
		kept[ofSpot(b)]++
	}
	for i := range namespaces {
		if kept[name(i)] < 4 {
			t.Errorf("namespace %d keeps %d of 4", i, kept[name(i)])
		}
	}
	if n := capped(r); n > v1alpha1.MaxReviewResultBytes || thinned == 0 || thinned == namespaces {
		t.Errorf("%d bytes, %d findings without their facts", n, thinned)
	}
}
