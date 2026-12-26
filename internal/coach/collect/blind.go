// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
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
)

// blinds are the checks each kind feeds: what is blind when it is not
// read.
var blinds = map[[2]string][]v1alpha1.PeakCheck{
	kindDeployment:  workloadChecks,
	kindStatefulSet: workloadChecks,
	kindHPA: append(slices.Clone(hpaChecks), v1alpha1.CheckQuota, v1alpha1.CheckQuotaHeadroom,
		v1alpha1.CheckNodeCapacity, v1alpha1.CheckNodeHeadroom, v1alpha1.CheckNodeAutoscaling, v1alpha1.CheckPodAddresses,
		v1alpha1.CheckRequestUse, v1alpha1.CheckLimitUse, v1alpha1.CheckVPAMax, v1alpha1.CheckVPAWithHPA),
	kindQuota:      {v1alpha1.CheckQuota, v1alpha1.CheckQuotaHeadroom},
	kindLimitRange: {v1alpha1.CheckHPARequest, v1alpha1.CheckLimitRange, v1alpha1.CheckVPAMax},
	kindPDB:        {v1alpha1.CheckPDBZero, v1alpha1.CheckPDBNone, v1alpha1.CheckPDBOverlap},
	kindVPA:        {v1alpha1.CheckLimitRange, v1alpha1.CheckVPAMax, v1alpha1.CheckVPAWithHPA, v1alpha1.CheckVPAMultiple},
}

// maxRef is the longest ref the API stores.
const maxRef = 253

// blind declares what the review could not see, at every peak. The same
// thing unread for the same reason is one blind spot, its checks joined.
func (rv *review) blind(why v1alpha1.PeakBlindSpotReason, ref string, checks []v1alpha1.PeakCheck) {
	rv.blindAt("", why, ref, checks)
}

func (rv *review) blindAt(peak v1alpha1.PeakName, why v1alpha1.PeakBlindSpotReason, ref string, checks []v1alpha1.PeakCheck) {
	if len(ref) > maxRef {
		ref = ref[:maxRef-3] + "..."
	}
	i := slices.IndexFunc(rv.blindSpots, func(b v1alpha1.PeakBlindSpot) bool {
		return b.Peak == peak && b.Reason == why && b.Ref == ref
	})
	if i < 0 {
		rv.blindSpots = append(rv.blindSpots, v1alpha1.PeakBlindSpot{Peak: peak, Reason: why, Ref: ref, Checks: slices.Clone(checks)})
		return
	}
	known := &rv.blindSpots[i].Checks
	for _, c := range checks {
		if !slices.Contains(*known, c) {
			*known = append(*known, c)
		}
	}
	slices.SortFunc(*known, func(a, b v1alpha1.PeakCheck) int { return checkRank(a) - checkRank(b) })
}

func checkRank(c v1alpha1.PeakCheck) int { return slices.Index(checkOrder, c) }

// alwaysBlind declares what no review of this version reads: the Map, and
// every series.
func (rv *review) alwaysBlind(metrics string) {
	rv.blind(v1alpha1.PeakBlindNoMap, "", nil)
	for _, p := range rv.peaks {
		checks := pastChecks
		if slices.Contains(rv.future, p.Name) {
			checks = usageChecks
		}
		rv.blindAt(p.Name, v1alpha1.PeakBlindMetricsRouteUnproven, metrics, checks)
	}
}
