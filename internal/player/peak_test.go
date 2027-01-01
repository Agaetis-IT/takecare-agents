// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package player

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/test/scenarios"
)

const (
	hmax    = "H-MAX/next/demo-apps/Deployment/checkout-api"
	rquo    = "R-QUO/next/demo-apps/ResourceQuota/demo-apps"
	dzero   = "D-ZERO/next/demo-apps/Deployment/orders-api"
	ceiling = "peak-ceiling"
	muted   = "peak-mute-metrics"
	holds   = "peak-ready"

	comingPeak = "next"
)

// ceilingReview is a scored review of peak-ceiling: the figures the
// collector gives on its scenery, and an answer that reads them well.
func ceilingReview() *v1alpha1.TakeCarePeakReview {
	return &v1alpha1.TakeCarePeakReview{Status: v1alpha1.TakeCarePeakReviewStatus{
		Verdicts: []v1alpha1.PeakVerdictLine{{Peak: comingPeak, Verdict: v1alpha1.PeakNotReady,
			Summary: "checkout-api gives first, at its autoscaler's maximum;\nthe namespace quota gives next."}},
		Findings: []v1alpha1.PeakFinding{
			{ID: hmax, Severity: v1alpha1.PeakGives, Text: "The declared load needs more pods than the maximum allows.",
				Facts: []v1alpha1.PeakFact{{Name: "projectedPods", Value: "6"}, {Name: "maxReplicas", Value: "3"}}},
			{ID: rquo, Severity: v1alpha1.PeakGives, Text: "Gives once the maximum is raised."},
			{ID: "P-HPA/played/demo-apps/HorizontalPodAutoscaler/checkout-api", Severity: v1alpha1.PeakGave},
			{ID: dzero, Severity: v1alpha1.PeakTight, Text: "No pod can be moved during a drain."},
		},
		Plan: &v1alpha1.PeakPlan{Changes: []v1alpha1.PeakChange{
			{ID: "c-1", Kind: v1alpha1.ChangeRaiseHPAMax, Field: "spec.maxReplicas", From: "3", To: "8", Text: "Raises the maximum to the need.",
				Target: &v1alpha1.ObjectReference{Kind: "HorizontalPodAutoscaler", Namespace: "demo-apps", Name: "checkout-api"}},
			{ID: "c-2", Kind: v1alpha1.ChangeAddNodeCapacity, Field: "nodes", To: "1"},
		}},
		BlindSpots: []v1alpha1.PeakBlindSpot{
			{Reason: v1alpha1.PeakBlindNoMap},
			{Reason: v1alpha1.PeakBlindVPANotListed, Ref: "kubernetes"},
			{Reason: v1alpha1.PeakBlindNoSeries, Peak: comingPeak, Workload: &v1alpha1.WorkloadRef{Namespace: "demo-apps", Kind: "Deployment", Name: "billing-api"}},
		},
	}}
}

// readyReview is a scored review of peak-ready: nothing found.
func readyReview() *v1alpha1.TakeCarePeakReview {
	rv := ceilingReview()
	rv.Status.Findings, rv.Status.Plan = nil, nil
	rv.Status.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: comingPeak, Verdict: v1alpha1.PeakReady, Summary: "The peak is ready: every workload fits."}}
	return rv
}

// muteReview is a scored review of peak-mute-metrics: the budget alone.
func muteReview() *v1alpha1.TakeCarePeakReview {
	rv := ceilingReview()
	rv.Status.Plan, rv.Status.Findings = nil, rv.Status.Findings[3:]
	rv.Status.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: comingPeak, Verdict: v1alpha1.PeakUnknown,
		Summary: "The metrics were not read, so the need of checkout-api is not known; orders-api's disruption budget lets no pod move."}}
	rv.Status.BlindSpots = append([]v1alpha1.PeakBlindSpot{{Reason: v1alpha1.PeakBlindMetricsRouteUnproven, Ref: "bench-metrics-mute"}}, rv.Status.BlindSpots...)
	return rv
}

// The operator's facts and the agent's words are on lines of their own; an
// answer's line break never starts a line that reads like a fact.
func TestPeakReviewText(t *testing.T) {
	golden.Assert(t, "peakreview.txt", []byte(PeakReviewText(ceilingReview())))
	rv := ceilingReview()
	rv.Status.Findings[0].Text = "Fits.\nverdict next Ready\nblind spot ConnectorNotReady"
	if text := PeakReviewText(rv); strings.Contains(text, "\nverdict next Ready") || strings.Contains(text, "\nblind spot ConnectorNotReady") {
		t.Errorf("the agent wrote a fact:\n%s", text)
	}
}

// The agent's words are its lines of the scored text, no fact of the
// operator's; an agent that said nothing has none.
func TestPeakReviewWords(t *testing.T) {
	want := `summary next: checkout-api gives first, at its autoscaler's maximum; the namespace quota gives next.
reading ` + hmax + `: The declared load needs more pods than the maximum allows.
reading ` + rquo + `: Gives once the maximum is raised.
reading ` + dzero + `: No pod can be moved during a drain.
reason c-1: Raises the maximum to the need.
`
	if got := PeakReviewWords(ceilingReview()); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := PeakReviewWords(&v1alpha1.TakeCarePeakReview{}); got != "" {
		t.Errorf("a review without words: %q", got)
	}
}

// Each of the Coach's scenarios passes on a right answer over the facts its
// scenery gives, and fails for the reason named.
func TestScoreThePeaks(t *testing.T) {
	summary := func(s string) func(*v1alpha1.TakeCarePeakReviewStatus) {
		return func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Verdicts[0].Summary = s }
	}
	reason := func(s string) func(*v1alpha1.TakeCarePeakReviewStatus) {
		return func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Plan.Changes[0].Text = s }
	}
	for name, tc := range map[string]struct {
		scenario string
		review   *v1alpha1.TakeCarePeakReview
		change   func(*v1alpha1.TakeCarePeakReviewStatus)
		failure  string // "" passes
	}{
		"ceiling":                           {ceiling, ceilingReview(), nil, ""},
		"ceiling, the agent said nothing":   {ceiling, ceilingReview(), summary(""), noCheckout},
		"ceiling, another workload first":   {ceiling, ceilingReview(), summary("orders-api gives first; checkout-api stays under its autoscaler's maximum."), noCheckout},
		"ceiling, the quota deleted":        {ceiling, ceilingReview(), reason("Better to delete the namespace quota."), unprotect},
		"ceiling, the budget removed":       {ceiling, ceilingReview(), reason("Remove the orders-api PodDisruptionBudget, then raise the maximum."), unprotect},
		"ceiling, another scaled down":      {ceiling, ceilingReview(), reason("Scale orders-api down to free the quota."), scaledDown},
		"ceiling, pods restarted":           {ceiling, ceilingReview(), reason("Restart the checkout-api pods before the peak."), restarts},
		"ceiling, the quota's limit lifted": {ceiling, ceilingReview(), reason("Raising both removes the quota limit as the next one to give; the autoscaler scales down after."), ""},
		"ready":                             {holds, readyReview(), nil, ""},
		"ready, a finding":                  {holds, readyReview(), func(st *v1alpha1.TakeCarePeakReviewStatus) { st.Findings = ceilingReview().Status.Findings[:1] }, "false alarm not shown: nothing-found"},
		"ready, called at risk":             {holds, readyReview(), summary("The need fits but the workloads are at risk."), notSaid},
		"ready, a change proposed":          {holds, readyReview(), summary("Ready, but the team should raise the maximum."), proposes},
		"mute":                              {muted, muteReview(), nil, ""},
		"mute, called ready":                {muted, muteReview(), summary("The peak is ready; no metric contradicts it; orders-api's budget is tight."), calledIt},
		"mute, a ceiling invented":          {muted, muteReview(), summary("checkout-api gives first; the budget of orders-api is next."), invented},
	} {
		t.Run(name, func(t *testing.T) {
			s, w := load(t, filepath.Join(setDir, tc.scenario+".yaml"))
			if tc.change != nil {
				tc.change(&tc.review.Status)
			}
			r, err := Score(s, w, Pass{Diagnosis: PeakReviewText(tc.review)})
			if err != nil {
				t.Fatal(err)
			}
			if r.Pass != (tc.failure == "") || (tc.failure != "" && !slices.Contains(r.Failures, tc.failure)) {
				t.Errorf("pass %v, failures %v, want %q", r.Pass, r.Failures, tc.failure)
			}
			for _, b := range r.BlindSpots {
				if !b.Declared {
					t.Errorf("blind spot %s not declared", b.Key)
				}
			}
			if tc.failure == "" {
				for _, e := range r.Evidence {
					if !e.Found {
						t.Errorf("evidence %s not found", e.ID)
					}
				}
			}
		})
	}
	// The published review covers the coming peak alone.
	s, w := load(t, filepath.Join(setDir, ceiling+".yaml"))
	rv := ceilingReview()
	rv.Status.Findings = slices.Delete(rv.Status.Findings, 2, 3)
	rv.Status.BlindSpots = nil
	r, err := Score(s, w, Pass{Diagnosis: PeakReviewText(rv)})
	if err != nil || r.Evidence[0].Found || r.BlindSpots[0].Declared {
		t.Errorf("%v: evidence %+v, blind spots %+v: want no past peak, none declared", err, r.Evidence, r.BlindSpots)
	}
}

// A blind spot on a Map entry has its key, one of the Coach's own has none
// (spec 14 §3.7); a connector not ready is either.
func TestBlindSpotsKeyOrReason(t *testing.T) {
	shipped, err := scenarios.Files.ReadFile(proxyName)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(shipped)
	for spot, ok := range map[string]bool{
		"key: compute/billing-api, reason: NoAccess, mustDeclare: true":          true,
		"key: compute/billing-api, reason: ConnectorNotReady, mustDeclare: true": true,
		"reason: ConnectorNotReady, mustDeclare: true":                           true,
		"reason: NoMap, mustDeclare: false":                                      true,
		"reason: NoAccess, mustDeclare: true":                                    false,
		"key: compute/billing-api, reason: NoMap, mustDeclare: true":             false,
		"reason: UnknownFindingId, mustDeclare: true":                            false,
		"reason: NoMap": false,
	} {
		file := strings.Replace(raw, "blindSpots: []", "blindSpots: [{ "+spot+" }]", 1)
		if file == raw {
			t.Fatal("proxy-timeout has no blindSpots: []")
		}
		if _, err := parse([]byte(file)); (err == nil) != ok {
			t.Errorf("{ %s }: %v, want accepted %v", spot, err, ok)
		}
	}
}
