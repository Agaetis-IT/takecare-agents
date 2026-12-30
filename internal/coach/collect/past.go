// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"math"
	"slices"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Where a past peak gave, and a baseline was held back (spec 19 §5.1).
const (
	// longEnough is how long at the maximum, or Pending, in total.
	longEnough = 5 * time.Minute
	// throttledShare is the share of CFS periods above which a container
	// was throttled.
	throttledShare = 0.25
	// nearShare is how much of a quota is near it.
	nearShare = 0.9
	// noise is what the rounding of a float may take from a share: it is
	// given back, so that a share just at a threshold is taken as at it.
	noise = 1e-9

	// What Q-OOM says of a container, beside 0, no kill: killed, or
	// restarted for a reason no series tells.
	killedForMemory = 1
	restartUntold   = 0.5
)

// replayed is what a past peak's window is asked for.
var replayed = reading{empty: v1alpha1.PeakBlindNoDataInWindow, feeds: []feed{
	{QueryAtMaximum, []v1alpha1.PeakCheck{v1alpha1.CheckPastHPA}},
	{QueryQuotas, []v1alpha1.PeakCheck{v1alpha1.CheckPastQuota}},
	{QueryReplicas, []v1alpha1.PeakCheck{v1alpha1.CheckPastPending}},
	{QueryPending, []v1alpha1.PeakCheck{v1alpha1.CheckPastPending}},
	{QueryThrottled, []v1alpha1.PeakCheck{v1alpha1.CheckPastThrottled}},
	{QueryOOMKilled, []v1alpha1.PeakCheck{v1alpha1.CheckPastOOM}},
	{QueryMemory, []v1alpha1.PeakCheck{v1alpha1.CheckPastMemory}},
	{QueryLimits, containerChecks},
	{QueryRequests, containerChecks},
	{QueryCPU, containerChecks},
}}

// containerChecks read a container's use against its limit.
var containerChecks = []v1alpha1.PeakCheck{v1alpha1.CheckPastThrottled, v1alpha1.CheckPastMemory}

// quotaResources are those P-QUO reads; a quota writes the requests under
// two names.
var quotaResources = []corev1.ResourceName{corev1.ResourceRequestsCPU, corev1.ResourceRequestsMemory, corev1.ResourceCPU, corev1.ResourceMemory,
	corev1.ResourceLimitsCPU, corev1.ResourceLimitsMemory, corev1.ResourcePods}

// replay runs the P-* checks on what a namespace did over a past peak. The
// objects are today's: none is read, so a finding names what the series
// name.
func (rv *review) replay(namespace string, u *usage, peak v1alpha1.PeakName) {
	gave := func(check v1alpha1.PeakCheck, severity v1alpha1.PeakSeverity, group, kind, name string, facts ...v1alpha1.PeakFact) {
		rv.findAt(peak, check, severity, v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(namespace), Kind: v1alpha1.PeakWorkloadKind(kind), Name: name},
			v1alpha1.ObjectReference{Group: group, Kind: kind, Namespace: namespace, Name: name}, facts...)
	}
	of := func(id QueryID, s series) string {
		switch {
		case s.container != "":
			return string(id) + "[" + s.container + "]"
		case s.resource != "":
			return string(id) + "[" + s.resource + "]"
		}
		return string(id)
	}

	for _, s := range u.answers[QueryAtMaximum].sorted() {
		if long := u.in.lasted(u.answers[QueryAtMaximum][s]); long >= longEnough {
			gave(v1alpha1.CheckPastHPA, v1alpha1.PeakGave, "autoscaling", kindHPA[1], s.name, count("secondsAtMaximum", int(long.Seconds()), of(QueryAtMaximum, s)))
		}
	}
	for _, s := range u.answers[QueryPending].sorted() {
		if long := u.in.lasted(u.answers[QueryPending][s]); long >= longEnough {
			gave(v1alpha1.CheckPastPending, v1alpha1.PeakGave, "apps", s.kind, s.name, count("secondsPending", int(long.Seconds()), of(QueryPending, s)))
		}
	}
	for _, s := range u.answers[QueryOOMKilled].sorted() {
		if u.answers[QueryOOMKilled][s] == killedForMemory {
			gave(v1alpha1.CheckPastOOM, v1alpha1.PeakGave, "apps", s.kind, s.name, count("oomKilled", 1, of(QueryOOMKilled, s)))
		}
	}
	for _, s := range u.answers[QueryQuotas].sorted() {
		share := u.answers[QueryQuotas][s] + noise
		if !slices.Contains(quotaResources, corev1.ResourceName(s.resource)) {
			continue
		}
		switch {
		case math.IsNaN(share):
			// A quota of zero with nothing used: nothing says whether a pod
			// was refused.
			rv.blindSeries(peak, v1alpha1.PeakBlindNoSeries, namespace+"/"+kindQuota[1], s.name, []v1alpha1.PeakCheck{v1alpha1.CheckPastQuota})
		case math.IsInf(share, 1):
			gave(v1alpha1.CheckPastQuota, v1alpha1.PeakGave, "", kindQuota[1], s.name, count("quotaOfZeroUsed", 1, of(QueryQuotas, s)))
		case share >= 1:
			gave(v1alpha1.CheckPastQuota, v1alpha1.PeakGave, "", kindQuota[1], s.name, count("usedPercent", percent(share), of(QueryQuotas, s)))
		case share >= nearShare:
			gave(v1alpha1.CheckPastQuota, v1alpha1.PeakWouldHaveGiven, "", kindQuota[1], s.name, count("usedPercent", percent(share), of(QueryQuotas, s)))
		}
	}
	for _, s := range u.answers[QueryThrottled].sorted() {
		if share := u.answers[QueryThrottled][s] + noise; share > throttledShare {
			gave(v1alpha1.CheckPastThrottled, v1alpha1.PeakGave, "apps", s.kind, s.name, count("throttledPercent", percent(share), of(QueryThrottled, s)))
		}
	}
	for _, s := range u.answers[QueryMemory].sorted() {
		used, limit := u.answers[QueryMemory][s], s.ofResource(corev1.ResourceMemory)
		if most := u.answers[QueryLimits]; most[limit] > 0 && 10*used >= 9*most[limit] {
			gave(v1alpha1.CheckPastMemory, v1alpha1.PeakWouldHaveGiven, "apps", s.kind, s.name,
				v1alpha1.PeakFact{Name: "workingSet", Value: strconv.FormatInt(int64(math.Ceil(used)), 10), From: of(QueryMemory, s)},
				v1alpha1.PeakFact{Name: factMemoryLimit, Value: strconv.FormatInt(int64(most[limit]), 10), From: of(QueryLimits, s)})
		}
	}
	rv.unmeasured(namespace, u, peak)
	for s := range u.untold() {
		rv.blindWorkload(peak, v1alpha1.PeakBlindNoSeries, v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(namespace), Kind: v1alpha1.PeakWorkloadKind(s.kind), Name: s.name},
			[]v1alpha1.PeakCheck{v1alpha1.CheckPastOOM})
	}
}

// unmeasured declares what the P-* checks could not tell apart from nothing
// wrong: a query without a row, a workload without a container, and a
// container whose limit or whose use no series shows.
func (rv *review) unmeasured(namespace string, u *usage, peak v1alpha1.PeakName) {
	workload := func(s series) v1alpha1.WorkloadRef {
		return v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(namespace), Kind: v1alpha1.PeakWorkloadKind(s.kind), Name: s.name}
	}
	for _, f := range replayed.feeds {
		if slices.Contains([]QueryID{QueryAtMaximum, QueryQuotas, QueryReplicas, QueryLimits, QueryOOMKilled}, f.id) && u.read(f.id) && len(u.answers[f.id]) == 0 {
			// No autoscaler, quota, Running pod, limit or count of restarts,
			// or none that is scraped.
			rv.blindSeries(peak, v1alpha1.PeakBlindNoSeries, namespace, string(f.id), f.checks)
		}
	}
	if u.read(QueryCPU) {
		for s, pods := range u.answers[QueryReplicas] {
			if pods > 0 && !u.answers[QueryCPU].has(s) {
				// It ran, and nothing shows what its containers used.
				rv.blindWorkload(peak, v1alpha1.PeakBlindNoDataInWindow, workload(s), containerChecks)
			}
		}
	}
	for s, part := range u.partly {
		if part {
			rv.blindWorkload(peak, v1alpha1.PeakBlindNoDataInWindow, workload(s), containerChecks)
		}
	}
	limits, requests, memory := u.answers[QueryLimits], u.answers[QueryRequests], u.answers[QueryMemory]
	if !u.read(QueryLimits) || !u.read(QueryRequests) {
		return
	}
	// The containers there when the window ended show a request or a limit;
	// of the others, no series says whether they had a limit.
	there, all := map[series]bool{}, map[series]bool{}
	for _, a := range []answer{limits, requests} {
		for s := range a {
			s.resource = ""
			there[s], all[s] = true, true
		}
	}
	for _, a := range []answer{memory, u.answers[QueryThrottled]} {
		for s := range a {
			all[s] = true
		}
	}
	seen := map[series]bool{}
	for s := range all {
		seen[series{kind: s.kind, name: s.name}] = true
	}
	for s := range u.answers[QueryCPU] {
		if !seen[s] {
			// It used CPU, and no series shows a container of it.
			rv.blindWorkload(peak, v1alpha1.PeakBlindNoSeries, workload(s), containerChecks)
		}
	}
	for s := range all {
		var checks []v1alpha1.PeakCheck
		limited := !there[s] || limits.has(s.ofResource(corev1.ResourceCPU))
		if u.read(QueryThrottled) && limited && !u.answers[QueryThrottled].has(s) {
			checks = append(checks, v1alpha1.CheckPastThrottled)
		}
		if u.read(QueryMemory) && (!there[s] || limits.has(s.ofResource(corev1.ResourceMemory)) && !memory.has(s)) {
			checks = append(checks, v1alpha1.CheckPastMemory)
		}
		if len(checks) > 0 {
			rv.blindWorkload(peak, v1alpha1.PeakBlindNoSeries, workload(s), checks)
		}
	}
}

// untold are the workloads of which Q-OOM does not say whether a container
// was killed: one restarted for a reason no series tells, or ran and has no
// row. A request or a limit alone does not say that it ran: a pod that stays
// Pending has them.
func (u *usage) untold() map[series]bool {
	kills, out := u.answers[QueryOOMKilled], map[series]bool{}
	if len(kills) == 0 {
		// Not read, or a blind spot of the whole namespace.
		return nil
	}
	whole := func(s series) series { return series{kind: s.kind, name: s.name} }
	told := map[series]bool{}
	for s, v := range kills {
		told[s], told[whole(s)] = true, true
		if v == restartUntold {
			out[whole(s)] = true
		}
	}
	running := u.answers[QueryReplicas]
	for _, id := range []QueryID{QueryCPU, QueryReplicas, QueryMemory, QueryThrottled, QueryLimits, QueryRequests} {
		for s, v := range u.answers[id] {
			ran := !math.IsNaN(v)
			switch id {
			case QueryReplicas:
				ran = v > 0
			case QueryLimits, QueryRequests:
				ran = !u.read(QueryReplicas) || running[whole(s)] > 0
			}
			if s.resource = ""; ran && !told[s] {
				out[whole(s)] = true
			}
		}
	}
	return out
}

// percent rounds a share up: the closer to its bound.
func percent(share float64) int { return int(math.Ceil((share - 2*noise) * 100)) }
