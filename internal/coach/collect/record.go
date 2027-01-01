// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"context"
	"math"
	"reflect"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	// maxLoadPercent is the highest observedLoadPercent the API holds.
	maxLoadPercent = 1_000_000
	// maxSettingValues bounds the values of one entry of the settings.
	maxSettingValues = 20
)

// recordKinds are the objects whose settings a record keeps.
var recordKinds = [][2]string{kindHPA, kindQuota}

// compared is what a past peak's baseline is asked for: it feeds no check.
var compared = reading{empty: v1alpha1.PeakBlindNoBaselineData, feeds: []feed{{QueryCPU, nil}}}

// Past is what the record of a past peak holds beside the review's results.
type Past struct {
	// ObservedLoadPercent is unset when no workload's CPU was read on both
	// windows, or when it gives no ratio the API holds.
	ObservedLoadPercent *int32
	// ObjectsReadAt is when the objects were read; unset when no setting
	// comes from one.
	ObjectsReadAt *metav1.Time
	// Settings are by workload, then by namespace for the quotas; what gave
	// comes first.
	Settings []v1alpha1.PastPeakSettings
	// BlindSpots are what these figures miss. They blind no check, so the
	// review itself does not hold them.
	BlindSpots []v1alpha1.PeakBlindSpot
}

// keeper gathers a past peak's record while the review replays it.
type keeper struct {
	// own has the peak alone, whose window is there its baseline, and the
	// blind spots of the record alone.
	own  *review
	peak v1alpha1.PeakName
	// used is the CPU of each namespace read over the whole peak.
	used map[v1alpha1.Namespace]*usage
	// values are the settings of a workload, or of a namespace: a reference
	// with neither kind nor name.
	values map[v1alpha1.WorkloadRef][]v1alpha1.PeakFact
	// scaled is the workload each autoscaler scales.
	scaled        map[[2]string]v1alpha1.WorkloadRef
	objectsReadAt *metav1.Time
	load          *int32
}

// keeper starts the record of the review's one peak, nil when it is not a
// past one.
func (rv *review) keeper(in Input) *keeper {
	if !in.Record || len(rv.peaks) != 1 || len(rv.future) > 0 {
		return nil
	}
	p := rv.peaks[0]
	i := slices.IndexFunc(in.Spec.Peaks, func(x v1alpha1.Peak) bool { return x.Name == p.Name })
	from, to := Baseline(in.Spec.Peaks[i], in.Now)
	return &keeper{
		own:  &review{metrics: rv.metrics, peaks: rv.peaks, bounded: true, windows: map[v1alpha1.PeakName][2]time.Time{p.Name: {from, to}}},
		peak: p.Name, used: map[v1alpha1.Namespace]*usage{}, values: map[v1alpha1.WorkloadRef][]v1alpha1.PeakFact{},
		scaled: map[[2]string]v1alpha1.WorkloadRef{},
	}
}

// objects reads the autoscalers' bounds and the quotas, as they are now. The
// end of its time cuts what is left of them; only a canceled ctx is an error.
func (k *keeper) objects(ctx context.Context, caller Caller, in Input) error {
	at := in.Now
	if in.Clock != nil {
		at = in.Clock()
	}
	if in.ObjectsWithin > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, in.ObjectsWithin)
		defer cancel()
	}
	spaces, err := read(ctx, caller, in, recordKinds, k.own)
	if err != nil {
		return err
	}
	for _, s := range spaces {
		for _, h := range s.hpas {
			// One named at another version of apps is scaled all the same.
			target := cmp.Or(h.target, h.named)
			if target == nil {
				k.own.blindObject(v1alpha1.PeakBlindAnswerUnknown, s.ref(kindHPA[1]), h.name, nil)
				continue
			}
			from := kindHPA[1] + "/" + h.name + ": spec."
			k.scaled[[2]string{s.name, h.name}] = *target
			k.keep(*target, count("minReplicas", h.least, shorten(from+"minReplicas")), count("maxReplicas", h.most, shorten(from+"maxReplicas")))
			k.objectsReadAt = new(metav1.NewTime(at))
		}
		for _, q := range s.quotas {
			name := "quotaHard"
			if q.scoped {
				// It counts some pods only.
				name = "scopedQuotaHard"
			}
			for _, a := range counted {
				if hard := q.hard[string(a.name)]; hard != nil {
					k.keep(v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(s.name)}, v1alpha1.PeakFact{Name: name, Value: written(a.r, units(a.r, hard)),
						From: shorten(kindQuota[1] + "/" + q.name + ": status.hard[" + string(a.name) + "]")})
					k.objectsReadAt = new(metav1.NewTime(at))
				}
			}
		}
	}
	return nil
}

func (k *keeper) keep(of v1alpha1.WorkloadRef, values ...v1alpha1.PeakFact) {
	k.values[of] = append(k.values[of], values...)
}

// inUnits is a series' value in thousandths of a core, in bytes or in pods,
// to the nearest. One above zero and under a unit is none of them: it is not
// taken as read.
func inUnits(r corev1.ResourceName, v float64) (n int64, read bool) {
	if r == corev1.ResourceCPU {
		v *= 1000
	}
	return int64(math.Round(v)), v == 0 || v >= 1-noise
}

// series keeps what a namespace's series say of the peak: the requests and
// the limits when it ended, and the most pods that ran. A value no series
// shows is not there, never zero.
func (k *keeper) series(namespace v1alpha1.Namespace, u *usage) {
	of := func(s series) v1alpha1.WorkloadRef {
		return v1alpha1.WorkloadRef{Namespace: namespace, Kind: v1alpha1.PeakWorkloadKind(s.kind), Name: s.name}
	}
	for _, q := range []struct {
		id          QueryID
		cpu, memory string
	}{{QueryRequests, "cpuRequest", "memoryRequest"}, {QueryLimits, "cpuLimit", factMemoryLimit}} {
		for _, s := range u.answers[q.id].sorted() {
			r := corev1.ResourceName(s.resource)
			name := map[corev1.ResourceName]string{corev1.ResourceCPU: q.cpu, corev1.ResourceMemory: q.memory}[r]
			if name == "" {
				continue
			}
			n, read := inUnits(r, u.answers[q.id][s])
			if !read {
				k.own.blindWorkload(k.peak, v1alpha1.PeakBlindAnswerUnknown, of(s), nil)
				continue
			}
			k.keep(of(s), v1alpha1.PeakFact{Name: name, Value: written(r, n), From: string(q.id) + "[" + s.container + "]"})
		}
	}
	for _, s := range u.answers[QueryReplicas].sorted() {
		n, read := inUnits("", u.answers[QueryReplicas][s])
		if !read {
			k.own.blindWorkload(k.peak, v1alpha1.PeakBlindAnswerUnknown, of(s), nil)
			continue
		}
		k.keep(of(s), count("highestRunningPods", int(n), string(QueryReplicas)))
	}
	if u.whole && u.read(QueryCPU) {
		// The CPU alone: the rest is not held to the review's end.
		k.used[namespace] = &usage{answers: map[QueryID]answer{QueryCPU: u.answers[QueryCPU]}, partly: u.partly}
	}
}

// compare reads the baseline of the namespaces read over the whole peak,
// and compares the CPU of the workloads that both windows show throughout.
// What it leaves out is a blind spot: the peak's own are the replay's.
func (k *keeper) compare(ctx context.Context, m *meters, covered []v1alpha1.Namespace, now time.Time) error {
	var before, then int64
	for _, sp := range k.own.spans(compared, now, false) {
		for _, ns := range covered {
			peak := k.used[ns]
			if peak == nil {
				continue
			}
			base, err := m.usage(ctx, k.own, compared, string(ns), sp)
			if err != nil {
				return err
			}
			if base == nil || !base.whole || !base.read(QueryCPU) {
				continue // said by usage
			}
			for _, s := range peak.answers[QueryCPU].sorted() {
				if peak.partly[s] {
					continue
				}
				if !base.answers[QueryCPU].has(s) || base.partly[s] {
					k.own.blindWorkload(k.peak, v1alpha1.PeakBlindNoBaselineData, v1alpha1.WorkloadRef{Namespace: ns, Kind: v1alpha1.PeakWorkloadKind(s.kind), Name: s.name}, nil)
					continue
				}
				before = plus(before, micros(base.answers[QueryCPU][s]))
				then = plus(then, micros(peak.answers[QueryCPU][s]))
			}
		}
	}
	if before > 0 {
		if load := math.Round(100 * float64(then) / float64(before)); load <= maxLoadPercent {
			k.load = new(int32(load))
		}
	}
	return nil
}

// past is what was gathered, in the record's order.
func (k *keeper) past(rv *review) *Past {
	gave := map[v1alpha1.WorkloadRef]bool{}
	for _, h := range rv.hits {
		of := h.workload
		switch h.object.Kind {
		case kindHPA[1]:
			of = k.scaled[[2]string{h.object.Namespace, h.object.Name}]
		case kindQuota[1]:
			of = v1alpha1.WorkloadRef{Namespace: h.workload.Namespace}
		}
		gave[of] = true
	}
	rank := func(of v1alpha1.WorkloadRef) int {
		switch {
		case gave[of]:
			return 0
		case of.Name != "":
			return 1
		}
		return 2
	}
	order := make([]v1alpha1.WorkloadRef, 0, len(k.values))
	for of := range k.values {
		order = append(order, of)
	}
	slices.SortFunc(order, func(a, b v1alpha1.WorkloadRef) int { return cmp.Or(rank(a)-rank(b), byWorkload(a, b)) })
	out := &Past{ObservedLoadPercent: k.load, ObjectsReadAt: k.objectsReadAt}
	for _, of := range order {
		for values := range slices.Chunk(k.values[of], maxSettingValues) {
			entry := v1alpha1.PastPeakSettings{Namespace: of.Namespace, Values: values}
			if of.Name != "" {
				entry.Workload = new(of)
			}
			out.Settings = append(out.Settings, entry)
		}
	}
	// Their checks are those of a coming peak: this one has none of them.
	for i := range k.own.unseen {
		k.own.unseen[i].Peak, k.own.unseen[i].Checks = k.peak, nil
	}
	// A namespace no connector covers is the replay's already.
	k.own.unseen = slices.DeleteFunc(k.own.unseen, func(u unseen) bool {
		return u.Reason == v1alpha1.PeakBlindConnectorNotReady && slices.ContainsFunc(rv.unseen, func(x unseen) bool { return x.Reason == u.Reason && x.Ref == u.Ref })
	})
	out.BlindSpots = k.own.spots()
	for _, v := range []any{&out.Settings, &out.BlindSpots} {
		scrub(reflect.ValueOf(v))
	}
	return out
}

// Record completes the record of the review's past peak, within the API's
// bounds; nil when it replayed none. The caller gives who, where, its date,
// TakeCare's runs, and the blind spots of its own reads.
func (r *Result) Record(rec v1alpha1.PastPeakRecord) *v1alpha1.PastPeakRecord {
	if r.Past == nil {
		return nil
	}
	rec.Peak, rec.ObservedLoadPercent, rec.Settings = r.Peaks[0], r.Past.ObservedLoadPercent, r.Past.Settings
	rec.ObjectsReadAt = r.Past.ObjectsReadAt
	rec.BlindSpots = slices.Concat(rec.BlindSpots, r.BlindSpots, r.Past.BlindSpots)
	rec.Findings = nil
	for _, f := range r.Findings {
		rec.Findings = append(rec.Findings, v1alpha1.PastPeakFinding{Check: f.Check, Severity: f.Severity, Entity: f.Entity, Object: *f.Object, Facts: f.Facts})
	}
	// What the review left out, this record does too.
	rec.Omitted = &v1alpha1.PastPeakOmitted{Findings: r.Counts.FindingsOmitted, BlindSpots: r.Counts.BlindSpotsOmitted}
	return new(Capped(rec, v1alpha1.MaxPastPeakRecordBytes))
}

// Capped is a record within limit bytes and the API's bounds: what gave is
// kept first, then the blind spots, the runs and the settings, each list
// from its start. What it leaves out adds to its omitted counts.
func Capped(rec v1alpha1.PastPeakRecord, limit int) v1alpha1.PastPeakRecord {
	var left v1alpha1.PastPeakOmitted
	if rec.Omitted != nil {
		left = *rec.Omitted
	}
	// The lists' own keys and brackets, and the counts at their longest.
	const keys = len(`"findings":[],"blindSpots":[],"settings":[],"runs":[],`)
	out := rec
	out.Findings, out.BlindSpots, out.Settings, out.Runs = nil, nil, nil, nil
	out.Omitted = &v1alpha1.PastPeakOmitted{Findings: math.MaxInt32, BlindSpots: math.MaxInt32, Settings: math.MaxInt32, Runs: math.MaxInt32}
	room := limit - size(out) - keys
	out.Findings = fitting(rec.Findings, v1alpha1.MaxPastPeakFindings, &room, &left.Findings)
	out.BlindSpots = fitting(rec.BlindSpots, v1alpha1.MaxPastPeakBlindSpots, &room, &left.BlindSpots)
	out.Runs = fitting(rec.Runs, v1alpha1.MaxPastPeakRuns, &room, &left.Runs)
	out.Settings = fitting(rec.Settings, v1alpha1.MaxPastPeakSettings, &room, &left.Settings)
	if out.Omitted = nil; left != (v1alpha1.PastPeakOmitted{}) {
		out.Omitted = &left
	}
	return out
}

// fitting is the start of a list that holds in the room and the bound; the
// rest is added to the omitted.
func fitting[T any](list []T, bound int, room *int, omitted *int32) []T {
	n := 0
	for n < min(len(list), bound) {
		s := size(list[n]) + 1
		if s > *room {
			break
		}
		*room -= s
		n++
	}
	*omitted += int32(len(list) - n) //nolint:gosec // at most what one review reads
	return list[:n:n]
}
