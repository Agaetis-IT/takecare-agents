// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// checkOrder is the API's list of checks: the order of every list of
// checks in a result.
var checkOrder = []v1alpha1.PeakCheck{
	v1alpha1.CheckPastHPA, v1alpha1.CheckPastQuota, v1alpha1.CheckPastPending, v1alpha1.CheckPastThrottled, v1alpha1.CheckPastOOM, v1alpha1.CheckPastMemory,
	v1alpha1.CheckHPAMax, v1alpha1.CheckHPAHeadroom, v1alpha1.CheckHPARequest, v1alpha1.CheckHPAActive, v1alpha1.CheckFixedReplicas,
	v1alpha1.CheckQuota, v1alpha1.CheckQuotaHeadroom, v1alpha1.CheckLimitRange,
	v1alpha1.CheckPDBZero, v1alpha1.CheckPDBNone, v1alpha1.CheckPDBOverlap,
	v1alpha1.CheckNodeCapacity, v1alpha1.CheckNodeHeadroom, v1alpha1.CheckNodeAutoscaling, v1alpha1.CheckPodAddresses, v1alpha1.CheckNodeFit,
	v1alpha1.CheckRequestUse, v1alpha1.CheckLimitUse,
	v1alpha1.CheckVPAMax, v1alpha1.CheckVPAWithHPA, v1alpha1.CheckVPAMultiple,
}

// without is the checks less some, in the API's order.
func without(checks []v1alpha1.PeakCheck, less ...v1alpha1.PeakCheck) []v1alpha1.PeakCheck {
	return slices.DeleteFunc(slices.Clone(checks), func(c v1alpha1.PeakCheck) bool { return slices.Contains(less, c) })
}

var (
	pastChecks = checkOrder[:6]
	// objectChecks are a future peak's: each needs an object.
	objectChecks = checkOrder[6:]
	// usageChecks need the metrics connector. R-LIM, D-ZERO and D-NONE are
	// among them although the objects alone can give one: the projected
	// need could give another.
	usageChecks = without(objectChecks, v1alpha1.CheckHPARequest, v1alpha1.CheckHPAActive, v1alpha1.CheckPDBOverlap,
		v1alpha1.CheckVPAWithHPA, v1alpha1.CheckVPAMultiple)
	hpaChecks      = objectChecks[:5]
	workloadChecks = without(objectChecks, v1alpha1.CheckHPAActive)
	// unbuilt are the checks on usage this version does not run, the
	// nodes': always blind, so that no peak is Ready without them.
	unbuilt = []v1alpha1.PeakCheck{v1alpha1.CheckNodeCapacity, v1alpha1.CheckNodeHeadroom, v1alpha1.CheckNodeAutoscaling, v1alpha1.CheckPodAddresses, v1alpha1.CheckNodeFit}
	// needChecks compare the projected need with a bound, and boxChecks are
	// those that need each container's.
	needChecks = without(usageChecks, unbuilt...)
	boxChecks  = []v1alpha1.PeakCheck{v1alpha1.CheckQuota, v1alpha1.CheckQuotaHeadroom, v1alpha1.CheckLimitRange, v1alpha1.CheckRequestUse, v1alpha1.CheckLimitUse, v1alpha1.CheckVPAMax}
)

// blinds are the checks each kind feeds: what is blind when it is not
// read.
var blinds = map[[2]string][]v1alpha1.PeakCheck{
	kindDeployment:  workloadChecks,
	kindStatefulSet: workloadChecks,
	kindHPA: append(slices.Clone(hpaChecks), v1alpha1.CheckQuota, v1alpha1.CheckQuotaHeadroom, v1alpha1.CheckLimitRange,
		v1alpha1.CheckNodeCapacity, v1alpha1.CheckNodeHeadroom, v1alpha1.CheckNodeAutoscaling, v1alpha1.CheckPodAddresses,
		v1alpha1.CheckRequestUse, v1alpha1.CheckLimitUse, v1alpha1.CheckVPAMax, v1alpha1.CheckVPAWithHPA,
		v1alpha1.CheckPDBZero, v1alpha1.CheckPDBNone),
	kindQuota:      {v1alpha1.CheckQuota, v1alpha1.CheckQuotaHeadroom},
	kindLimitRange: append([]v1alpha1.PeakCheck{v1alpha1.CheckHPARequest}, boxChecks...),
	kindPDB:        {v1alpha1.CheckPDBZero, v1alpha1.CheckPDBNone, v1alpha1.CheckPDBOverlap},
	kindVPA:        {v1alpha1.CheckLimitRange, v1alpha1.CheckVPAMax, v1alpha1.CheckVPAWithHPA, v1alpha1.CheckVPAMultiple},
}

const (
	// maxText is the longest ref, and the longest from of a fact, the API
	// stores.
	maxText = 253
	// maxNamed is how many objects of one kind, unseen for one reason,
	// are still named one by one once the blind spots pass their bound.
	maxNamed = 10
)

// shorten cuts a text to what the API stores. A digest of the whole ends
// it, so that two objects never share one.
func shorten(s string) string {
	if len(s) <= maxText {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	end := "..." + hex.EncodeToString(sum[:8])
	return s[:maxText-len(end)] + end
}

// unseen is a blind spot; kind is the ref of an object's kind, empty when
// it names no object.
type unseen struct {
	v1alpha1.PeakBlindSpot
	kind string
}

// blind declares what the review could not see, at every peak.
func (rv *review) blind(why v1alpha1.PeakBlindSpotReason, ref string, checks []v1alpha1.PeakCheck) {
	rv.blindAt("", why, ref, checks)
}

func (rv *review) blindAt(peak v1alpha1.PeakName, why v1alpha1.PeakBlindSpotReason, ref string, checks []v1alpha1.PeakCheck) {
	rv.unseen = append(rv.unseen, unseen{Peak: peak, Reason: why, Ref: ref, Checks: checks})
}

// blindObject declares one object of a kind, at every peak.
func (rv *review) blindObject(why v1alpha1.PeakBlindSpotReason, kind, name string, checks []v1alpha1.PeakCheck) {
	rv.unseen = append(rv.unseen, unseen{Reason: why, Ref: kind + "/" + name, Checks: checks, kind: kind})
}

// blindSeries declares what of a namespace's series a peak has not: a
// query, a window, or an object they name.
func (rv *review) blindSeries(peak v1alpha1.PeakName, why v1alpha1.PeakBlindSpotReason, path, name string, checks []v1alpha1.PeakCheck) {
	kind := rv.metrics + ":" + path
	rv.unseen = append(rv.unseen, unseen{Peak: peak, Reason: why, Ref: kind + "/" + name, Checks: checks, kind: kind})
}

// blindWorkload declares a workload whose series do not say enough.
func (rv *review) blindWorkload(peak v1alpha1.PeakName, why v1alpha1.PeakBlindSpotReason, w v1alpha1.WorkloadRef, checks []v1alpha1.PeakCheck) {
	rv.unseen = append(rv.unseen, unseen{Peak: peak, Reason: why, Workload: &w, Checks: checks,
		kind: rv.metrics + ":" + string(w.Namespace) + "/" + string(w.Kind)})
}

// spots are the review's blind spots, those of every peak first. The same
// thing unseen for the same reason is one, its checks joined. When they
// pass the API's bound, the many objects of one kind are one too, with
// their number.
func (rv *review) spots() []v1alpha1.PeakBlindSpot {
	out := join(rv.unseen)
	if len(out) > v1alpha1.MaxPeakBlindSpots {
		type group struct {
			peak v1alpha1.PeakName
			why  v1alpha1.PeakBlindSpotReason
			kind string
		}
		objects := map[group]map[spotKey]bool{}
		for _, u := range rv.unseen {
			g := group{u.Peak, u.Reason, u.kind}
			if objects[g] == nil {
				objects[g] = map[spotKey]bool{}
			}
			objects[g][u.key()] = true
		}
		folded := slices.Clone(rv.unseen)
		for i, u := range folded {
			if n := len(objects[group{u.Peak, u.Reason, u.kind}]); u.kind != "" && n > maxNamed {
				folded[i].Ref, folded[i].Workload = fmt.Sprintf("%s: %d objects", u.kind, n), nil
			}
		}
		out = join(folded)
	}
	for i := range out {
		out[i].Ref = shorten(out[i].Ref)
	}
	slices.SortFunc(out, func(a, b v1alpha1.PeakBlindSpot) int {
		return cmp.Or(rv.peakRank(a.Peak)-rv.peakRank(b.Peak), cmp.Compare(a.Reason, b.Reason), cmp.Compare(a.Ref, b.Ref),
			byWorkload(workloadOf(a), workloadOf(b)))
	})
	return out
}

// spotKey is what makes two blind spots the same.
type spotKey struct {
	peak     v1alpha1.PeakName
	why      v1alpha1.PeakBlindSpotReason
	ref      string
	workload v1alpha1.WorkloadRef
}

func (u unseen) key() spotKey {
	return spotKey{u.Peak, u.Reason, u.Ref, workloadOf(u.PeakBlindSpot)}
}

func workloadOf(b v1alpha1.PeakBlindSpot) v1alpha1.WorkloadRef {
	if b.Workload == nil {
		return v1alpha1.WorkloadRef{}
	}
	return *b.Workload
}

func join(all []unseen) []v1alpha1.PeakBlindSpot {
	at := map[spotKey]int{}
	var out []v1alpha1.PeakBlindSpot
	for _, u := range all {
		k := u.key()
		i, known := at[k]
		if !known {
			i, at[k] = len(out), len(out)
			out = append(out, v1alpha1.PeakBlindSpot{Peak: u.Peak, Reason: u.Reason, Workload: u.Workload, Ref: u.Ref})
		}
		for _, c := range u.Checks {
			if !slices.Contains(out[i].Checks, c) {
				out[i].Checks = append(out[i].Checks, c)
			}
		}
	}
	for _, b := range out {
		slices.SortFunc(b.Checks, func(a, b v1alpha1.PeakCheck) int { return checkRank(a) - checkRank(b) })
	}
	return out
}

func checkRank(c v1alpha1.PeakCheck) int { return slices.Index(checkOrder, c) }

// alwaysBlind declares what no review of this version reads, the Map and
// the series of the checks not built yet, and every series when the
// metrics connector cannot be asked.
func (rv *review) alwaysBlind(m *Metrics) {
	rv.blind(v1alpha1.PeakBlindNoMap, "", nil)
	for _, p := range rv.peaks {
		why, checks := v1alpha1.PeakBlindMetricsRouteUnproven, pastChecks
		future := slices.Contains(rv.future, p.Name)
		if future {
			checks = usageChecks
		}
		switch {
		case m == nil:
		case m.NotReady:
			why = v1alpha1.PeakBlindConnectorNotReady
		case !future:
			continue
		default:
			why, checks = v1alpha1.PeakBlindNoSeries, unbuilt
		}
		rv.blindAt(p.Name, why, rv.metrics, checks)
	}
}
