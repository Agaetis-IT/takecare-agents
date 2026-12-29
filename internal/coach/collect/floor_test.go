// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// ahead is a review of future peaks, a day apart.
func ahead(peaks ...v1alpha1.PeakName) *review {
	rv := &review{future: peaks, warmup: time.Hour}
	for i, p := range peaks {
		start := time.Date(2027, 1, 7+i, 7, 0, 0, 0, time.UTC)
		rv.peaks = append(rv.peaks, v1alpha1.ReviewedPeak{Name: p, Start: metav1.NewTime(start), End: metav1.NewTime(start.Add(time.Hour)), LoadPercent: 200})
	}
	return rv
}

// fill gives n workloads a room at a peak, their names this long.
func fill(rv *review, peak v1alpha1.PeakName, n, long int, why v1alpha1.FloorIncompleteReason) {
	for i := range n {
		name := fmt.Sprintf("w-%04d", i)
		w := v1alpha1.WorkloadRef{Namespace: testNS, Kind: v1alpha1.WorkloadDeployment, Name: name + strings.Repeat("z", max(long-len(name), 0))}
		r := room{why: why}
		if why == "" {
			r = room{line: &v1alpha1.FloorLine{Peak: peak, Workload: w, Window: rv.window(peak), CPURequests: resource.MustParse("1"), CPURequestPerPodMin: resource.MustParse("1")}}
			for c := range long / 60 {
				r.line.Containers = append(r.line.Containers, v1alpha1.FloorContainer{Name: strings.Repeat("c", 62) + fmt.Sprint(c), Memory: resource.MustParse("410Mi")})
			}
		}
		rv.keep(peak, w, r)
	}
}

// A review's floor holds at most a thousand lines and entries of a workload,
// the nearest peak first; one that would pass it has a scope-wide entry, and
// a smaller one after it still has its lines (spec 19 §6.3).
func TestFloorLines(t *testing.T) {
	const farBlind, farthest, large = "b ProjectionBlind", "c ProjectionBlind", "a FloorTooLarge"
	type counts struct {
		Lines, Entries int
		Whole          []string
	}
	of := func(rv *review) counts {
		lines, gaps := rv.floor()
		out := counts{Lines: len(lines)}
		for _, g := range gaps {
			if g.Workload != nil {
				out.Entries++
				continue
			}
			out.Whole = append(out.Whole, fmt.Sprintf("%s %s", g.Peak, g.Reason))
		}
		raw, err := json.Marshal([]any{lines, gaps})
		if err != nil || len(raw) > v1alpha1.MaxReviewFloorBytes {
			t.Errorf("%d bytes, %v", len(raw), err)
		}
		return out
	}
	for _, tc := range []struct {
		name string
		fill func(*review)
		want counts
	}{
		{"a thousand on one peak", func(rv *review) { fill(rv, "a", 1000, 0, "") }, counts{1000, 0, []string{farBlind, farthest}}},
		{"one more", func(rv *review) { fill(rv, "a", 1001, 0, "") }, counts{0, 0, []string{large, farBlind, farthest}}},
		{"entries count like lines", func(rv *review) { fill(rv, "a", 1001, 0, v1alpha1.FloorProjectionByReplicas) }, counts{0, 0, []string{large, farBlind, farthest}}},
		{"a thousand on three", func(rv *review) {
			fill(rv, "a", 400, 0, "")
			fill(rv, "b", 400, 0, v1alpha1.FloorProjectionBlind)
			fill(rv, "c", 200, 0, "")
		}, counts{600, 400, nil}},
		{"the farthest passes it", func(rv *review) {
			fill(rv, "a", 400, 0, "")
			fill(rv, "b", 400, 0, "")
			fill(rv, "c", 201, 0, "")
		}, counts{800, 0, []string{"c FloorTooLarge"}}},
		{"a smaller one after it has its lines", func(rv *review) {
			fill(rv, "a", 400, 0, "")
			fill(rv, "b", 601, 0, "")
			fill(rv, "c", 600, 0, "")
		}, counts{1000, 0, []string{"b FloorTooLarge"}}},
		{"a workload the scope does not name", func(rv *review) {
			fill(rv, "a", 2, 0, "")
			rv.unlisted = true
		}, counts{0, 0, []string{"a ProjectionBlind", farBlind, farthest}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rv := ahead("a", "b", "c")
			tc.fill(rv)
			if diff := cmp.Diff(tc.want, of(rv)); diff != "" {
				t.Errorf("floor (-want +got):\n%s", diff)
			}
		})
	}

	// The byte cap, to the last one: the most lines whose bytes, and those
	// kept for each peak's own entry at the longest reason, fit.
	entry := size(v1alpha1.FloorIncomplete{Peak: "a", Window: ahead("a").window("a"), Reason: v1alpha1.FloorProjectionByReplicas}) + 1
	one := ahead("a")
	fill(one, "a", 1, 253, "")
	lines, _ := one.floor()
	fits := (v1alpha1.MaxReviewFloorBytes - 4 - 3*entry) / (size(lines[0]) + 1)
	if fits >= v1alpha1.MaxFloorLines {
		t.Fatalf("%d lines fit: the count binds first", fits)
	}
	for n, want := range map[int]counts{
		fits:     {fits, 0, []string{farBlind, farthest}},
		fits + 1: {0, 0, []string{large, farBlind, farthest}},
	} {
		rv := ahead("a", "b", "c")
		fill(rv, "a", n, 253, "")
		if diff := cmp.Diff(want, of(rv)); diff != "" {
			t.Errorf("%d lines (-want +got):\n%s", n, diff)
		}
	}
	// To the byte: the last line takes what the others leave, then one more.
	left := v1alpha1.MaxReviewFloorBytes - 4 - 3*entry - fits*(size(lines[0])+1)
	for more, want := range map[int]counts{
		left:     {fits, 0, []string{farBlind, farthest}},
		left + 1: {0, 0, []string{large, farBlind, farthest}},
	} {
		rv := ahead("a", "b", "c")
		fill(rv, "a", fits-1, 253, "")
		last := lines[0]
		last.Workload.Name += strings.Repeat("y", more)
		rv.keep("a", last.Workload, room{line: &last})
		if diff := cmp.Diff(want, of(rv)); diff != "" {
			t.Errorf("%d bytes more (-want +got):\n%s", more, diff)
		}
	}
}

// Every workload the scope names has a room, those not read included.
func TestFloorClosed(t *testing.T) {
	ref := func(name string) v1alpha1.WorkloadRef {
		return v1alpha1.WorkloadRef{Namespace: testNS, Kind: v1alpha1.WorkloadDeployment, Name: name}
	}
	rv := ahead("a")
	rv.keep("a", ref("known"), room{why: v1alpha1.FloorProjectionByReplicas})
	rv.close([]*space{{name: testNS, workloads: []*workload{{ref: ref("known")}, {ref: ref("skipped")}}, unread: []v1alpha1.WorkloadRef{ref("unread")}}})
	_, gaps := rv.floor()
	got := make([]string, 0, len(gaps))
	for _, g := range gaps {
		got = append(got, g.Workload.Name+" "+string(g.Reason))
	}
	if diff := cmp.Diff([]string{"known ProjectionByReplicas", "skipped ProjectionBlind", "unread ProjectionBlind"}, got); diff != "" {
		t.Errorf("entries (-want +got):\n%s", diff)
	}
}

// The amounts stay in an integer at the extremes, and are never negative:
// a sum that wrapped would find that nothing gives.
func TestExtremes(t *testing.T) {
	const most = math.MaxInt64
	for _, tc := range []struct {
		name      string
		got, want int64
	}{
		{"a product past an integer", ratio(most, most, 1, true), largest},
		{"one that comes back into it", ratio(largest, 100, 100, true), largest},
		{"rounded up", ratio(10, 1, 3, true), 4},
		{"exact", ratio(9, 1, 3, true), 3},
		{"rounded down", ratio(11, 1, 3, false), 3},
		{"a sum", plus(largest, largest), largest},
		{"a margin", withMargin(largest, 100), largest},
		{"whole mebibytes", whole(largest), largest / mebibyte * mebibyte},
		{"one byte", whole(1), mebibyte},
		{"one mebibyte", whole(mebibyte), mebibyte},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
	for text, want := range map[string][2]int64{
		"0": {0, 0}, "1u": {1, 1}, "1m": {1, 1}, "1500m": {1500, 2}, "1Ei": {largest, largest}, "9E99": {largest, largest},
		"576460752303423486": {largest, 576460752303423486}, "576460752303423487": {largest, largest},
	} {
		q := &quantity{resource.MustParse(text)}
		if got := [2]int64{units(corev1.ResourceCPU, q), units(corev1.ResourceMemory, q)}; got != want {
			t.Errorf("%s = %d, want %d", text, got, want)
		}
	}
	// What a namespace adds, of the largest pods there are.
	s := &space{filled: map[corev1.ResourceName]*quantity{}}
	w := &workload{hpas: []*autoscaler{{least: math.MaxInt32}}}
	figures := []figure{{r: corev1.ResourceCPU, known: true, asked: &quantity{resource.MustParse("9E99")}, peak: largest, marginal: largest}}
	total := &toll{}
	for range 3 {
		s.charge(&review{headroom: 100}, "a", total, w, figures, pods{maxPods, "Q-CPU"})
	}
	if c := *total.of(corev1.ResourceCPU, false); c.added != largest || c.marginal != largest {
		t.Errorf("three such workloads add %+v", c)
	}
	if c := *total.of("", false); c.added != 3*maxPods || c.marginal != 6*maxPods {
		t.Errorf("and pods: %+v", c)
	}
}

// A namespace's ranges are read once, into the bounds the checks compare
// with: none is walked again at each workload and peak.
func TestRangesReduced(t *testing.T) {
	read := func(name, items string) *limitRange {
		o, err := parseObject(object(t, kindLimitRange, "spec: {limits: ["+items+"]}"), kindLimitRange, testNS, testName)
		if err != nil {
			t.Fatal(err)
		}
		l := o.(*limitRange)
		l.name = name
		return l
	}
	s := &space{ranges: []*limitRange{
		read("a", "{type: Container, min: {cpu: 100m}, max: {cpu: 0}}, {type: Pod, max: {cpu: 4}}"),
		read("b", "{type: Container, min: {cpu: 200m}, max: {cpu: 2}, defaultRequest: {cpu: 300m}}"),
	}}
	s.reduce()
	if s.ranges != nil {
		t.Errorf("%d ranges kept", len(s.ranges))
	}
	cpu := corev1.ResourceCPU
	box, pod := s.bars[barred{corev1.LimitTypeContainer, cpu}], s.bars[barred{corev1.LimitTypePod, cpu}]
	got := []string{box.in, text(box.most), box.capIn, text(box.cap), text(box.least), pod.in, text(pod.most), text(s.filled[cpu]), text(s.bounded[cpu])}
	if diff := cmp.Diff([]string{"a", "0", "b", "2", "200m", "a", "4", "0", "0"}, got); diff != "" {
		t.Errorf("bounds (-want +got):\n%s", diff)
	}
	if !s.split[filling{cpu, true}] || !s.split[filling{cpu, false}] {
		t.Errorf("defaults that differ are not told: %v", s.split)
	}
}

// Changes past what a review keeps are counted, never dropped in silence.
func TestChangesKept(t *testing.T) {
	rv := ahead("a")
	rv.raised = maxKept - 1
	w := v1alpha1.WorkloadRef{Namespace: testNS, Kind: v1alpha1.WorkloadDeployment, Name: "api"}
	c := *rv.change("a", v1alpha1.ChangeRaiseLimit, v1alpha1.ObjectReference{}, "f", "1", "2")
	rv.propose("a", v1alpha1.CheckLimitUse, w, c)
	rv.propose("a", v1alpha1.CheckRequestUse, w, c)
	if len(rv.fixes) != 1 || rv.raised != maxKept || rv.unraised != 1 {
		t.Errorf("%d kept, %d counted, %d past", len(rv.fixes), rv.raised, rv.unraised)
	}
	if got := rv.result().Counts.ChangesOmitted; got != 1 {
		t.Errorf("changesOmitted = %d", got)
	}
}
