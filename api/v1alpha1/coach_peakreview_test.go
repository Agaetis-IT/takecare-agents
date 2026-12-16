// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	peakWinter       = "winter-sales"
	peakAutumn       = "autumn-sales"
	nsShop           = "shop"
	wantNamespaces   = "the Coach needs scope.namespaces"
	wantPeakOrder    = "a peak ends after it starts"
	wantPeakLength   = "a peak lasts at most 7 days"
	wantBaselineBoth = "a baseline sets both from and to, or neither"
	wantOneDeclared  = "a PeakDeclared review names the peaks it covers"
	wantOnePeak      = "a BeforePeak or AfterPeak review covers exactly one peak"
	wantClusterSlot  = "connectors.cluster"
	wantLoad         = "loadPercent"
	connChanges      = "deployments"
	nsProduction     = "shop-production"
	peakFirst        = "winter-sales-00"
	wlCheckout       = "checkout-api"
	kindHPA          = "HorizontalPodAutoscaler"
	groupAutoscaling = "autoscaling"
)

func at(s string) metav1.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return metav1.NewTime(t)
}

func ptrAt(s string) *metav1.Time { t := at(s); return &t }

func coachFixture() *v1alpha1.TakeCareCoach {
	return &v1alpha1.TakeCareCoach{
		Name: uniqueName("coach"), Namespace: testNamespace,
		Spec: v1alpha1.TakeCareCoachSpec{
			Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{nsShop, "payments"}},
			Connectors: v1alpha1.CoachConnectors{
				Cluster: []string{connCluster}, Metrics: connPrometheus, Map: connMap,
				Changes: []string{connChanges}, History: connHistory, Knowledge: []string{connRunbooks}, Report: "slack",
			},
			Report: v1alpha1.ReportDestinations{Apprentice: destReview},
			Peaks: []v1alpha1.Peak{
				{Name: peakWinter, Start: at("2027-01-07T07:00:00Z"), End: at("2027-01-07T22:00:00Z"), LoadPercent: 300},
				{Name: peakAutumn, Start: at("2026-11-27T07:00:00Z"), End: at("2026-11-27T23:00:00Z"), LoadPercent: 280,
					Baseline: v1alpha1.PeakBaseline{From: ptrAt("2026-11-20T07:00:00Z"), To: ptrAt("2026-11-20T23:00:00Z")}},
			},
		},
	}
}

// createRaw creates obj from a JSON document, so that a test can send what
// a Go type would rewrite (a time with an offset).
func createRaw(t *testing.T, doc map[string]any) error {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	u := &unstructured.Unstructured{}
	if err := json.Unmarshal(raw, &u.Object); err != nil {
		t.Fatal(err)
	}
	return create(t, u)
}

func TestCoachValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCareCoach)
		want   string
	}{
		{"complete Coach", func(*v1alpha1.TakeCareCoach) {}, ""},
		{"minimal Coach", func(c *v1alpha1.TakeCareCoach) {
			c.Spec = v1alpha1.TakeCareCoachSpec{Scope: c.Spec.Scope, Connectors: v1alpha1.CoachConnectors{Cluster: []string{connCluster}, Metrics: connPrometheus}}
		}, ""},
		{"scope by entity only", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Scope = v1alpha1.Scope{Entities: []v1alpha1.EntityKey{entityBilling}}
		}, wantNamespaces},
		{"namespaces and entities", func(c *v1alpha1.TakeCareCoach) { c.Spec.Scope.Entities = []v1alpha1.EntityKey{entityBilling} }, ""},
		{"64 namespaces", func(c *v1alpha1.TakeCareCoach) { c.Spec.Scope.Namespaces = namespaces(64) }, ""},
		{"65 namespaces", func(c *v1alpha1.TakeCareCoach) { c.Spec.Scope.Namespaces = namespaces(65) }, "at most 64 namespaces"},
		{"no cluster connector", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Cluster = nil }, wantClusterSlot},
		{"cluster slot past 16", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Cluster = names(17) }, wantClusterSlot},
		{"no metrics connector", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Metrics = "" }, "connectors.metrics"},
		{case17Knowledge, func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Knowledge = names(17) }, wantKnowledge},
		{"changes slot past 16", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Changes = names(17) }, "connectors.changes"},
		{"map name past 253", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Map = strings.Repeat("m", 254) }, connMap},
		{caseUnknownLevel, func(c *v1alpha1.TakeCareCoach) { c.Spec.Level = badLevel }, wantLevel},
		{caseNameAtBound, func(c *v1alpha1.TakeCareCoach) { c.Name = padded(c.Name, v1alpha1.MaxCoachName) }, ""},
		{caseNamePastBound, func(c *v1alpha1.TakeCareCoach) { c.Name = padded(c.Name, v1alpha1.MaxCoachName+1) }, v1alpha1.MessageCoachName},
		{"32 peaks", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = peaks(32) }, ""},
		{"33 peaks", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = peaks(33) }, "spec.peaks"},
		{"a peak twice", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[1].Name = peakWinter }, wantDuplicate},
		{"peak name past 40", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].Name = v1alpha1.PeakName(strings.Repeat("p", 41)) }, wantName},
		{"peak name not a DNS label", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].Name = "Winter_Sales" }, wantPattern},
		{"end before start", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].End = at("2027-01-07T06:00:00Z") }, wantPeakOrder},
		{"end equal to start", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].End = c.Spec.Peaks[0].Start }, wantPeakOrder},
		{"a peak of 7 days", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].End = at("2027-01-14T07:00:00Z") }, ""},
		{"a peak of 7 days and a second", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].End = at("2027-01-14T07:00:01Z") }, wantPeakLength},
		{"load 100", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].LoadPercent = 100 }, ""},
		{"load 99", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].LoadPercent = 99 }, wantLoad},
		{"load 2000", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].LoadPercent = 2000 }, ""},
		{"load 2001", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].LoadPercent = 2001 }, wantLoad},
		{"baseline from alone", func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[1].Baseline.To = nil }, wantBaselineBoth},
		{"baseline ends before it starts", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Peaks[1].Baseline.To = ptrAt("2026-11-19T07:00:00Z")
		}, "a baseline ends after it starts"},
		{"baseline of 8 days", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Peaks[1].Baseline.To = ptrAt("2026-11-28T07:00:00Z")
		}, "a baseline lasts at most 7 days"},
		{"headroom 0", func(c *v1alpha1.TakeCareCoach) { c.Spec.Readiness.HeadroomPercent = new(int32(0)) }, ""},
		{"headroom 101", func(c *v1alpha1.TakeCareCoach) { c.Spec.Readiness.HeadroomPercent = new(int32(101)) }, "headroomPercent"},
		{"warmup 0", func(c *v1alpha1.TakeCareCoach) { c.Spec.Readiness.Warmup = duration(0) }, ""},
		{"warmup 24h", func(c *v1alpha1.TakeCareCoach) { c.Spec.Readiness.Warmup = duration(24 * time.Hour) }, ""},
		{"warmup past 24h", func(c *v1alpha1.TakeCareCoach) { c.Spec.Readiness.Warmup = duration(25 * time.Hour) }, "readiness.warmup is between 0 and 24h"},
		{"four offsets", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Reviews.Before = []metav1.Duration{{Duration: time.Hour}, {Duration: 24 * time.Hour}, {Duration: 168 * time.Hour}, {Duration: 720 * time.Hour}}
		}, ""},
		{"five offsets", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Reviews.Before = []metav1.Duration{{Duration: time.Hour}, {Duration: 2 * time.Hour}, {Duration: 3 * time.Hour}, {Duration: 4 * time.Hour}, {Duration: 5 * time.Hour}}
		}, "reviews.before"},
		{"an offset under 1h", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Reviews.Before = []metav1.Duration{{Duration: 59 * time.Minute}}
		}, "each reviews.before offset is between 1h and 720h"},
		{"an offset past 720h", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Reviews.Before = []metav1.Duration{{Duration: 721 * time.Hour}}
		}, "each reviews.before offset is between 1h and 720h"},
		{"no replay", func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.After = v1alpha1.ReviewAfterNone }, ""},
		{"replay at the end", func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.After = "0s" }, ""},
		{"replay in upper case none", func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.After = "None" }, "reviews.after is none, or between 0 and 720h"},
		{"replay not a duration", func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.After = "tomorrow" }, "reviews.after"},
		{"a review deadline of zero", func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Timeout = duration(0) }, "reviews.timeout must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := coachFixture()
			tt.mutate(c)
			checkError(t, create(t, c), tt.want)
		})
	}
}

// The defaults the spec states, as the API server writes them.
func TestCoachDefaults(t *testing.T) {
	c := coachFixture()
	if err := create(t, c); err != nil {
		t.Fatal(err)
	}
	var got v1alpha1.TakeCareCoach
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(c), &got); err != nil {
		t.Fatal(err)
	}
	r, s := got.Spec.Readiness, got.Spec.Reviews
	if got.Spec.Level != v1alpha1.LevelApprentice || r.HeadroomPercent == nil || *r.HeadroomPercent != 20 || r.Warmup == nil || r.Warmup.Duration != time.Hour {
		t.Errorf("level %q, readiness %+v: want Apprentice, 20 %%, 1h", got.Spec.Level, r)
	}
	if len(s.Before) != 2 || s.Before[0].Duration != 168*time.Hour || s.Before[1].Duration != 24*time.Hour || s.After != "2h" || s.Timeout == nil || s.Timeout.Duration != 15*time.Minute {
		t.Errorf("reviews %+v: want [168h 24h], 2h, 15m", s)
	}
}

// A peak's times are in UTC with the Z suffix: an offset is refused, even
// for the same instant.
func TestCoachPeakTimesInUTC(t *testing.T) {
	doc := func(start string) map[string]any {
		c := coachFixture()
		c.TypeMeta = metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: v1alpha1.KindTakeCareCoach}
		c.Spec.Peaks = c.Spec.Peaks[:1]
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]any
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		d["spec"].(map[string]any)["peaks"].([]any)[0].(map[string]any)["start"] = start
		return d
	}
	checkError(t, createRaw(t, doc("2027-01-07T07:00:00Z")), "")
	checkError(t, createRaw(t, doc("2027-01-07T08:00:00+01:00")), wantPattern)
	checkError(t, createRaw(t, doc("2027-01-07T07:00:00.5Z")), wantPattern)
	checkError(t, createRaw(t, doc("2027-13-07T07:00:00Z")), "start")
}

func peakReviewFixture() *v1alpha1.TakeCarePeakReview {
	return &v1alpha1.TakeCarePeakReview{
		Name: uniqueName("peakreview"), Namespace: testNamespace,
		Spec: v1alpha1.TakeCarePeakReviewSpec{
			CoachRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareCoach, Name: "coach"},
			Trigger:  v1alpha1.PeakReviewTriggerBefore,
			Peaks:    []v1alpha1.PeakName{peakWinter},
			Level:    v1alpha1.LevelApprentice,
		},
	}
}

func TestPeakReviewValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCarePeakReview)
		want   string
	}{
		{"before a peak", func(*v1alpha1.TakeCarePeakReview) {}, ""},
		{"on demand, every future peak", func(r *v1alpha1.TakeCarePeakReview) {
			r.Spec.Trigger, r.Spec.Peaks, r.Spec.Level = "", nil, ""
		}, ""},
		{"on demand, four peaks", func(r *v1alpha1.TakeCarePeakReview) {
			r.Spec.Trigger, r.Spec.Peaks = v1alpha1.PeakReviewTriggerOnDemand, []v1alpha1.PeakName{"a", "b", "c", "d"}
		}, ""},
		{"five peaks", func(r *v1alpha1.TakeCarePeakReview) {
			r.Spec.Trigger, r.Spec.Peaks = v1alpha1.PeakReviewTriggerOnDemand, []v1alpha1.PeakName{"a", "b", "c", "d", "e"}
		}, "spec.peaks"},
		{"declared, four peaks", func(r *v1alpha1.TakeCarePeakReview) {
			r.Spec.Trigger, r.Spec.Peaks = v1alpha1.PeakReviewTriggerDeclared, []v1alpha1.PeakName{"a", "b", "c", "d"}
		}, ""},
		{"declared, no peak", func(r *v1alpha1.TakeCarePeakReview) {
			r.Spec.Trigger, r.Spec.Peaks = v1alpha1.PeakReviewTriggerDeclared, nil
		}, wantOneDeclared},
		{"before, two peaks", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.Peaks = []v1alpha1.PeakName{"a", "b"} }, wantOnePeak},
		{"after, no peak", func(r *v1alpha1.TakeCarePeakReview) {
			r.Spec.Trigger, r.Spec.Peaks = v1alpha1.PeakReviewTriggerAfter, nil
		}, wantOnePeak},
		{"a peak twice", func(r *v1alpha1.TakeCarePeakReview) {
			r.Spec.Trigger, r.Spec.Peaks = v1alpha1.PeakReviewTriggerOnDemand, []v1alpha1.PeakName{"a", "a"}
		}, wantDuplicate},
		{"another role's kind", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Kind = v1alpha1.KindTakeCareMecano }, "a peak review belongs to a TakeCareCoach"},
		{caseUnknownRoleKind, func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Kind = "TakeCareNutri" }, wantKind},
		{"a trigger outside the list", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.Trigger = "Schedule" }, "spec.trigger"},
		{caseNameAtBound, func(r *v1alpha1.TakeCarePeakReview) { r.Name = padded(r.Name, v1alpha1.MaxPeakReviewName) }, ""},
		{caseNamePastBound, func(r *v1alpha1.TakeCarePeakReview) { r.Name = padded(r.Name, v1alpha1.MaxPeakReviewName+1) }, v1alpha1.MessagePeakReviewName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := peakReviewFixture()
			tt.mutate(r)
			checkError(t, create(t, r), tt.want)
		})
	}
}

func TestPeakReviewSpecImmutable(t *testing.T) {
	r := peakReviewFixture()
	if err := create(t, r); err != nil {
		t.Fatal(err)
	}
	r.Spec.Silent = true
	checkError(t, k8sClient.Update(context.Background(), r), "the spec of a peak review is immutable")
}

// A review's Plan at every bound of its lists is stored.
func TestPeakReviewStatusAtItsBounds(t *testing.T) {
	r := peakReviewFixture()
	if err := create(t, r); err != nil {
		t.Fatal(err)
	}
	wl := v1alpha1.WorkloadRef{Namespace: nsShop, Kind: v1alpha1.WorkloadDeployment, Name: wlCheckout}
	win := v1alpha1.PeakWindow{From: at("2027-01-07T06:00:00Z"), To: at("2027-01-07T22:00:00Z")}
	hpa := &v1alpha1.ObjectReference{Group: groupAutoscaling, Kind: kindHPA, Namespace: nsShop, Name: wlCheckout}
	st := &r.Status
	st.Phase = v1alpha1.RunCompleted
	st.Peaks = []v1alpha1.ReviewedPeak{{Name: peakWinter, Start: at("2027-01-07T07:00:00Z"), End: at("2027-01-07T22:00:00Z"), LoadPercent: 300,
		Baseline: "2026-12-31T07:00:00Z/2026-12-31T22:00:00Z"}}
	for i := range v1alpha1.MaxPeakFindings {
		facts := make([]v1alpha1.PeakFact, 20)
		for j := range facts {
			facts[j] = v1alpha1.PeakFact{Name: fmt.Sprintf("fact%d", j), Value: "14", From: "Q-CPU"}
		}
		st.Findings = append(st.Findings, v1alpha1.PeakFinding{
			ID: fmt.Sprintf("H-MAX/%s/shop/Deployment/w%d", peakWinter, i), Check: v1alpha1.CheckHPAMax, Layer: v1alpha1.LayerAutoscaling,
			Peak: peakWinter, Severity: v1alpha1.PeakGives, Object: hpa, Facts: facts, Text: strings.Repeat("t", 512),
		})
	}
	st.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: peakWinter, Verdict: v1alpha1.PeakNotReady, Summary: strings.Repeat("s", 1024)}}
	st.Plan = &v1alpha1.PeakPlan{}
	for i := range v1alpha1.MaxPeakChanges {
		st.Plan.Changes = append(st.Plan.Changes, v1alpha1.PeakChange{
			ID: fmt.Sprintf("c-%d", i+1), Kind: v1alpha1.ChangeRaiseHPAMax, Closes: []string{st.Findings[0].ID},
			Target: hpa, Field: "spec.maxReplicas", From: "8", To: "17", Window: &win, Class: v1alpha1.ActionReversible,
		})
	}
	for range v1alpha1.MaxFloorLines {
		st.Plan.Floor = append(st.Plan.Floor, floorLine(peakWinter, wl, win))
	}
	for range v1alpha1.MaxFloorIncomplete {
		st.Plan.FloorIncomplete = append(st.Plan.FloorIncomplete, v1alpha1.FloorIncomplete{Peak: peakWinter, Workload: &wl, Window: win, Reason: v1alpha1.FloorTooLarge})
	}
	for range v1alpha1.MaxPeakBlindSpots {
		st.BlindSpots = append(st.BlindSpots, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindNoBaselineData, Peak: peakWinter, Workload: &wl,
			Checks: []v1alpha1.PeakCheck{v1alpha1.CheckHPAMax, v1alpha1.CheckHPAHeadroom}})
	}
	for range v1alpha1.MaxPeakNotes {
		st.Notes = append(st.Notes, v1alpha1.PeakNote{Reason: v1alpha1.NoteBaselineSaturated, Peak: peakWinter, Workload: wl})
	}
	st.BlindSpots[0] = v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindUnknownFindingID, Ref: "2 ids"}
	st.Counts = &v1alpha1.PeakReviewCounts{Verdict: v1alpha1.PeakNotReady, Findings: 140, Gives: 100, FindingsOmitted: 40}
	if err := k8sClient.Status().Update(context.Background(), r); err != nil {
		t.Fatalf("write the status at its bounds: %v", err)
	}
	for _, tc := range []struct {
		name, want string
		mutate     func(*v1alpha1.TakeCarePeakReviewStatus)
	}{
		{"a finding more", "status.findings", func(st *v1alpha1.TakeCarePeakReviewStatus) {
			f := st.Findings[0]
			f.ID += "-more"
			st.Findings = append(st.Findings, f)
		}},
		{"a floor line more", "status.plan.floor", func(st *v1alpha1.TakeCarePeakReviewStatus) {
			st.Plan.Floor = append(st.Plan.Floor, st.Plan.Floor[0])
		}},
		{"a summary of 1,025 characters", "status.verdicts[0].summary", func(st *v1alpha1.TakeCarePeakReviewStatus) {
			st.Verdicts[0].Summary += "s"
		}},
		{"an unknown blind-spot reason", "status.blindSpots[0].reason", func(st *v1alpha1.TakeCarePeakReviewStatus) {
			st.BlindSpots[0].Reason = "Guess"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			over := r.DeepCopy()
			tc.mutate(&over.Status)
			checkError(t, k8sClient.Status().Update(context.Background(), over), tc.want)
		})
	}
}

func floorLine(peak v1alpha1.PeakName, wl v1alpha1.WorkloadRef, win v1alpha1.PeakWindow) v1alpha1.FloorLine {
	return v1alpha1.FloorLine{
		Peak: peak, Workload: wl, Entity: "compute/checkout-api", Window: win,
		CPURequests: resource.MustParse("7"), CPURequestPerPodMin: resource.MustParse("875m"),
		Containers: []v1alpha1.FloorContainer{{Name: "app", Memory: resource.MustParse("410Mi")}},
	}
}

// The Coach's status at its bound (spec 19 §6.3): 1,000 floor lines of
// realistic names, then the byte cap at the longest names CEL admits,
// written through the status subresource. The stored object, managedFields
// included, stays under 1.25 MiB.
func TestCoachStatusSizeAtItsBound(t *testing.T) {
	ctx := context.Background()
	win := v1alpha1.PeakWindow{From: at("2027-01-07T06:00:00Z"), To: at("2027-01-07T22:00:00Z")}

	realistic := func(c *v1alpha1.TakeCareCoach) {
		st := &c.Status
		for i := range v1alpha1.MaxFloorLines - 2*v1alpha1.MaxCoachPeaks {
			wl := v1alpha1.WorkloadRef{Namespace: nsProduction, Kind: v1alpha1.WorkloadDeployment, Name: fmt.Sprintf("checkout-api-%03d", i)}
			l := floorLine(v1alpha1.PeakName(fmt.Sprintf("winter-sales-%02d", i%v1alpha1.MaxCoachPeaks)), wl, win)
			l.Entity = v1alpha1.EntityKey("compute/" + wl.Name)
			l.Containers = append(l.Containers, v1alpha1.FloorContainer{Name: "istio-proxy", Memory: resource.MustParse("128Mi")})
			st.Floor = append(st.Floor, l)
		}
		for i := range 2 * v1alpha1.MaxCoachPeaks {
			wl := v1alpha1.WorkloadRef{Namespace: nsProduction, Kind: v1alpha1.WorkloadStatefulSet, Name: fmt.Sprintf("cart-db-%03d", i)}
			st.FloorIncomplete = append(st.FloorIncomplete, v1alpha1.FloorIncomplete{Peak: peakFirst, Workload: &wl, Window: win, Reason: v1alpha1.FloorProjectionByReplicas})
		}
		for i := range v1alpha1.MaxCoachPeaks {
			st.FloorIncomplete = append(st.FloorIncomplete, v1alpha1.FloorIncomplete{Peak: v1alpha1.PeakName(fmt.Sprintf("winter-sales-%02d", i)), Window: win, Reason: v1alpha1.FloorNotReviewed})
		}
	}
	// The longest names CEL admits, as many lines as fit under the byte
	// cap the controller holds.
	longest := func(c *v1alpha1.TakeCareCoach) {
		st := &c.Status
		for i := 0; ; i++ {
			l := longestFloorLine(i, win)
			next := append(st.Floor, l)
			if jsonSize(t, next)+jsonSize(t, st.FloorIncomplete) > v1alpha1.MaxFloorBytes || len(next) > v1alpha1.MaxFloorLines {
				return
			}
			st.Floor = next
		}
	}
	for _, tc := range []struct {
		name string
		spec func(*testing.T, *v1alpha1.TakeCareCoach)
		fill func(*v1alpha1.TakeCareCoach)
	}{
		{"1,000 realistic lines", func(*testing.T, *v1alpha1.TakeCareCoach) {}, realistic},
		{"the byte cap at the longest names, under the longest spec", longestCoachSpec, longest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := coachFixture()
			tc.spec(t, c)
			if err := createIn(ctx, t, c); err != nil {
				t.Fatal(err)
			}
			tc.fill(c)
			if err := k8sClient.Status().Update(ctx, c); err != nil {
				t.Fatalf("write the status: %v", err)
			}
			// A second writer's field manager, as the controller and a
			// person's edit would leave.
			c.Status.LastReview = "peakdecl-0123456789"
			if err := k8sClient.Status().Update(ctx, c, client.FieldOwner("takecare-operator")); err != nil {
				t.Fatalf("write the status again: %v", err)
			}
			var stored v1alpha1.TakeCareCoach
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(c), &stored); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(&stored)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%d floor lines, %d floorIncomplete entries, spec %d bytes, annotations %d bytes, managedFields %d bytes: %d bytes stored",
				len(stored.Status.Floor), len(stored.Status.FloorIncomplete), jsonSize(t, stored.Spec), jsonSize(t, stored.Annotations), jsonSize(t, stored.ManagedFields), len(raw))
			if len(raw) >= maxStoredBytes {
				t.Errorf("the stored Coach is %d bytes, want under %d", len(raw), maxStoredBytes)
			}
		})
	}
}

// A review's status at its bounds (spec 19 §6.3), written through the status
// subresource: 1,000 floor lines of realistic names beside full lists, then
// both byte caps at the longest values CEL admits, filled with findings and
// with the ids changes close. The stored object, managedFields included,
// stays under 1.25 MiB.
func TestPeakReviewStatusSizeAtItsBound(t *testing.T) {
	ctx := context.Background()
	win := v1alpha1.PeakWindow{From: at("2027-01-07T06:00:00Z"), To: at("2027-01-07T22:00:00Z")}
	long := func(i, n int) string { return fmt.Sprintf("%04d%s", i, strings.Repeat("x", n-4)) }
	longObject := &v1alpha1.ObjectReference{Group: groupAutoscaling, Kind: kindHPA, Namespace: strings.Repeat("n", 63), Name: strings.Repeat("o", 253)}

	realistic := func(t *testing.T, st *v1alpha1.TakeCarePeakReviewStatus) {
		for i := range v1alpha1.MaxCoachPeaks {
			peak := v1alpha1.PeakName(fmt.Sprintf("winter-sales-%02d", i))
			st.Peaks = append(st.Peaks, v1alpha1.ReviewedPeak{Name: peak, Start: win.From, End: win.To, LoadPercent: 300, Baseline: "2026-12-31T07:00:00Z/2026-12-31T22:00:00Z"})
			st.Verdicts = append(st.Verdicts, v1alpha1.PeakVerdictLine{Peak: peak, Verdict: v1alpha1.PeakNotReady, Summary: strings.Repeat("s", 1024)})
		}
		st.Plan = &v1alpha1.PeakPlan{}
		for i := range v1alpha1.MaxFloorLines {
			wl := v1alpha1.WorkloadRef{Namespace: nsProduction, Kind: v1alpha1.WorkloadDeployment, Name: fmt.Sprintf("checkout-api-%03d", i)}
			l := floorLine(st.Peaks[i%len(st.Peaks)].Name, wl, win)
			l.Containers = append(l.Containers, v1alpha1.FloorContainer{Name: "istio-proxy", Memory: resource.MustParse("128Mi")})
			st.Plan.Floor = append(st.Plan.Floor, l)
		}
		for i := range v1alpha1.MaxPeakFindings {
			name := fmt.Sprintf("checkout-api-%03d", i)
			facts := make([]v1alpha1.PeakFact, 6)
			for j := range facts {
				facts[j] = v1alpha1.PeakFact{Name: fmt.Sprintf("projectedPods%d", j), Value: "14", From: "spec.template.spec.containers"}
			}
			st.Findings = append(st.Findings, v1alpha1.PeakFinding{
				ID: "H-MAX/winter-sales-00/shop-production/Deployment/" + name, Check: v1alpha1.CheckHPAMax, Layer: v1alpha1.LayerAutoscaling,
				Peak: peakFirst, Severity: v1alpha1.PeakGives, Entity: v1alpha1.EntityKey("compute/" + name),
				Object: &v1alpha1.ObjectReference{Group: groupAutoscaling, Kind: kindHPA, Namespace: nsProduction, Name: name},
				Facts:  facts, Text: strings.Repeat("t", 512),
			})
		}
		for i := range v1alpha1.MaxPeakChanges {
			f := st.Findings[i]
			st.Plan.Changes = append(st.Plan.Changes, v1alpha1.PeakChange{ID: fmt.Sprintf("c-%d", i+1), Kind: v1alpha1.ChangeRaiseHPAMax, Closes: []string{f.ID},
				Target: f.Object, Field: "spec.maxReplicas", From: "8", To: "17", Window: &win, Class: v1alpha1.ActionReversible, Text: strings.Repeat("t", 512)})
		}
		for i := range v1alpha1.MaxPeakBlindSpots {
			wl := st.Plan.Floor[i].Workload
			st.BlindSpots = append(st.BlindSpots, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindNoBaselineData, Peak: peakFirst, Workload: &wl, Checks: []v1alpha1.PeakCheck{v1alpha1.CheckHPAMax, v1alpha1.CheckHPAHeadroom}})
		}
		for i := range v1alpha1.MaxPeakNotes {
			st.Notes = append(st.Notes, v1alpha1.PeakNote{Reason: v1alpha1.NoteBaselineSaturated, Peak: peakFirst, Workload: st.Plan.Floor[i].Workload})
		}
	}
	// As many of the longest floor lines as their cap admits.
	longestFloor := func(t *testing.T, plan *v1alpha1.PeakPlan) {
		for i := range v1alpha1.MaxFloorLines {
			next := append(plan.Floor, longestFloorLine(i, win))
			if jsonSize(t, next) > v1alpha1.MaxReviewFloorBytes {
				return
			}
			plan.Floor = next
		}
	}
	// Findings at their longest, up to the cap on the results.
	longestFindings := func(t *testing.T, st *v1alpha1.TakeCarePeakReviewStatus) {
		st.Plan = &v1alpha1.PeakPlan{}
		longestFloor(t, st.Plan)
		facts := make([]v1alpha1.PeakFact, 20)
		for j := range facts {
			facts[j] = v1alpha1.PeakFact{Name: strings.Repeat("f", 63), Value: strings.Repeat("v", 253), From: strings.Repeat("q", 253)}
		}
		for i := range v1alpha1.MaxPeakFindings {
			next := append(st.Findings, v1alpha1.PeakFinding{ID: long(i, 512), Check: v1alpha1.CheckHPAMax, Layer: v1alpha1.LayerAutoscaling,
				Peak: v1alpha1.PeakName(strings.Repeat("p", 40)), Severity: v1alpha1.PeakWouldHaveGiven, Object: longObject, Facts: facts, Text: strings.Repeat("t", 512)})
			if jsonSize(t, next) > v1alpha1.MaxReviewResultBytes {
				return
			}
			st.Findings = next
		}
	}
	// Every finding with the longest id, and changes that close as many as
	// the cap admits: the most managedFields can hold.
	longestCloses := func(t *testing.T, st *v1alpha1.TakeCarePeakReviewStatus) {
		st.Plan = &v1alpha1.PeakPlan{}
		longestFloor(t, st.Plan)
		ids := make([]string, v1alpha1.MaxPeakFindings)
		for i := range ids {
			ids[i] = long(i, 512)
			st.Findings = append(st.Findings, v1alpha1.PeakFinding{ID: ids[i], Check: v1alpha1.CheckHPAMax, Layer: v1alpha1.LayerAutoscaling, Peak: peakWinter, Severity: v1alpha1.PeakGives})
		}
		for i := range v1alpha1.MaxPeakChanges {
			next := append(st.Plan.Changes, v1alpha1.PeakChange{ID: long(i, 63), Kind: v1alpha1.ChangeAddNodeCapacity, Closes: ids, Class: v1alpha1.ActionReversible})
			if jsonSize(t, st.Findings)+jsonSize(t, next) > v1alpha1.MaxReviewResultBytes {
				return
			}
			st.Plan.Changes = next
		}
	}
	for _, tc := range []struct {
		name string
		spec func(*testing.T, *v1alpha1.TakeCarePeakReview)
		fill func(*testing.T, *v1alpha1.TakeCarePeakReviewStatus)
	}{
		{"1,000 realistic lines and full lists", func(*testing.T, *v1alpha1.TakeCarePeakReview) {}, realistic},
		{"the byte caps at the longest findings, under the longest spec", longestReviewSpec, longestFindings},
		{"the byte caps at the longest closes, under the longest spec", longestReviewSpec, longestCloses},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := peakReviewFixture()
			tc.spec(t, r)
			if err := createIn(ctx, t, r); err != nil {
				t.Fatal(err)
			}
			tc.fill(t, &r.Status)
			floor := jsonSize(t, r.Status.Plan.Floor) + jsonSize(t, r.Status.Plan.FloorIncomplete)
			results := jsonSize(t, r.Status) - floor
			// The collector's cap counts the result lists' values. What is
			// left of the status beside them is the slack: the keys "peaks",
			// "findings", "verdicts", "plan" with its "changes", "floor" and
			// "floorIncomplete", "blindSpots" and "notes", their commas and
			// braces, and the run's own fields (phase, counts,
			// sendContextID, published), small or unset here.
			if floor > v1alpha1.MaxReviewFloorBytes || results > v1alpha1.MaxReviewResultBytes+1024 {
				t.Fatalf("the fixture passes its own caps: floor %d, results %d", floor, results)
			}
			if err := k8sClient.Status().Update(ctx, r); err != nil {
				t.Fatalf("write the status: %v", err)
			}
			r.Status.Phase = v1alpha1.RunCompleted
			if err := k8sClient.Status().Update(ctx, r, client.FieldOwner("takecare-operator")); err != nil {
				t.Fatalf("write the status again: %v", err)
			}
			var stored v1alpha1.TakeCarePeakReview
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(r), &stored); err != nil {
				t.Fatal(err)
			}
			size := jsonSize(t, &stored)
			t.Logf("%d floor lines (%d bytes), %d findings, %d changes (results %d bytes), spec %d bytes, annotations %d bytes, managedFields %d bytes: %d bytes stored",
				len(stored.Status.Plan.Floor), floor, len(stored.Status.Findings), len(stored.Status.Plan.Changes), results,
				jsonSize(t, stored.Spec), jsonSize(t, stored.Annotations), jsonSize(t, stored.ManagedFields), size)
			if size >= maxStoredBytes {
				t.Errorf("the stored review is %d bytes, want under %d", size, maxStoredBytes)
			}
		})
	}
}

// maxStoredBytes is what a stored Coach or review stays under, 1.25 MiB:
// etcd refuses a request past 1.5 MiB by default.
const maxStoredBytes = 5 << 18

// createIn is create with the caller's context.
func createIn(ctx context.Context, t *testing.T, obj client.Object) error {
	t.Helper()
	if err := k8sClient.Create(ctx, obj); err != nil {
		return err
	}
	t.Cleanup(func() { _ = k8sClient.Delete(context.WithoutCancel(ctx), obj) })
	return nil
}

func jsonSize(t *testing.T, v any) int {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return len(raw)
}

// longestCoachSpec fills a Coach's name and spec at their bounds, applied
// with kubectl. The API puts no length on a report destination nor on a
// content tool's name: they take 253 and 63 characters here.
func longestCoachSpec(t *testing.T, c *v1alpha1.TakeCareCoach) {
	t.Helper()
	long := func(prefix string, i, n int) string { return padded(fmt.Sprintf("%s%03d", prefix, i), n) }
	slot := func() []string {
		out := make([]string, 16)
		for i := range out {
			out[i] = long("c", i, 253)
		}
		return out
	}
	c.Name = padded(c.Name, v1alpha1.MaxCoachName)
	c.Spec = v1alpha1.TakeCareCoachSpec{
		Connectors: v1alpha1.CoachConnectors{
			Cluster: slot(), Metrics: long("c", 0, 253), Map: long("c", 0, 253), Changes: slot(),
			History: long("c", 0, 253), Knowledge: slot(), Report: long("c", 0, 253),
		},
		Report: v1alpha1.ReportDestinations{Apprentice: long("d", 0, 253), Practitioner: long("d", 1, 253)},
		Peaks:  peaks(v1alpha1.MaxCoachPeaks),
		Reviews: v1alpha1.CoachReviewSettings{Before: []metav1.Duration{
			{Duration: 168 * time.Hour}, {Duration: 72 * time.Hour}, {Duration: 24 * time.Hour}, {Duration: time.Hour},
		}},
	}
	c.Spec.Level, c.Spec.Model = v1alpha1.LevelPractitioner, &v1alpha1.ModelRef{Name: long("m", 0, 63)}
	c.Spec.DisplayName = v1alpha1.DisplayName(strings.Repeat("🏔", 32))
	for i := range v1alpha1.MaxCoachNamespaces {
		c.Spec.Scope.Namespaces = append(c.Spec.Scope.Namespaces, v1alpha1.Namespace(long("n", i, 63)))
	}
	for i := range 200 {
		c.Spec.Scope.Entities = append(c.Spec.Scope.Entities, v1alpha1.EntityKey(long("compute/e", i, 253)))
	}
	for i := range 50 {
		c.Spec.ContentTools = append(c.Spec.ContentTools, long("t", i, 63))
	}
	for i := range c.Spec.Peaks {
		p := &c.Spec.Peaks[i]
		p.Name = v1alpha1.PeakName(long("p", i, 40))
		p.Baseline = v1alpha1.PeakBaseline{From: ptrAt("2026-11-20T07:00:00Z"), To: ptrAt("2026-11-27T07:00:00Z")}
	}
	lastApplied(t, c)
}

// longestReviewSpec fills a review's name and spec at their bounds, applied
// with kubectl.
func longestReviewSpec(t *testing.T, r *v1alpha1.TakeCarePeakReview) {
	t.Helper()
	r.Name = padded(r.Name, 63)
	r.Spec.CoachRef.Name = strings.Repeat("c", v1alpha1.MaxCoachName)
	r.Spec.Trigger, r.Spec.Level, r.Spec.Silent = v1alpha1.PeakReviewTriggerOnDemand, v1alpha1.LevelPractitioner, true
	r.Spec.Peaks = nil
	for i := range 4 {
		r.Spec.Peaks = append(r.Spec.Peaks, v1alpha1.PeakName(padded(fmt.Sprintf("p%d", i), 40)))
	}
	lastApplied(t, r)
}

// lastApplied adds the copy of the object kubectl apply keeps on it.
func lastApplied(t *testing.T, obj client.Object) {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	obj.SetAnnotations(map[string]string{"kubectl.kubernetes.io/last-applied-configuration": string(raw)})
}

// longestFloorLine is a floor line at the longest values CEL admits.
func longestFloorLine(i int, win v1alpha1.PeakWindow) v1alpha1.FloorLine {
	wl := v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(strings.Repeat("n", 63)), Kind: v1alpha1.WorkloadStatefulSet, Name: fmt.Sprintf("%04d%s", i, strings.Repeat("w", 249))}
	l := floorLine(v1alpha1.PeakName(strings.Repeat("p", 40)), wl, win)
	l.Entity = v1alpha1.EntityKey("compute/" + strings.Repeat("e", 245))
	l.MinPods = new(int32(2147483647))
	l.CPURequests, l.CPURequestPerPodMin = resource.MustParse("123456789012345m"), resource.MustParse("123456789012345m")
	l.Containers = nil
	for j := range v1alpha1.MaxFloorContainers {
		l.Containers = append(l.Containers, v1alpha1.FloorContainer{Name: fmt.Sprintf("%02d%s", j, strings.Repeat("c", 61)), Memory: resource.MustParse("999999999999999Ki")})
	}
	return l
}

// The Coach's status refuses more lines than its bounds.
func TestCoachStatusBounds(t *testing.T) {
	c := coachFixture()
	if err := create(t, c); err != nil {
		t.Fatal(err)
	}
	win := v1alpha1.PeakWindow{From: at("2027-01-07T06:00:00Z"), To: at("2027-01-07T22:00:00Z")}
	wl := v1alpha1.WorkloadRef{Namespace: nsShop, Kind: v1alpha1.WorkloadDeployment, Name: wlCheckout}
	l := floorLine(peakWinter, wl, win)
	for range v1alpha1.MaxFloorContainers {
		l.Containers = append(l.Containers, l.Containers[0])
	}
	c.Status.Floor = []v1alpha1.FloorLine{l}
	checkError(t, k8sClient.Status().Update(context.Background(), c), "containers")
	c.Status.Floor = make([]v1alpha1.FloorLine, v1alpha1.MaxFloorLines+1)
	for i := range c.Status.Floor {
		c.Status.Floor[i] = floorLine(peakWinter, wl, win)
	}
	checkError(t, k8sClient.Status().Update(context.Background(), c), "status.floor")
}

func namespaces(n int) []v1alpha1.Namespace {
	out := make([]v1alpha1.Namespace, n)
	for i := range out {
		out[i] = v1alpha1.Namespace(fmt.Sprintf("ns-%d", i))
	}
	return out
}

func peaks(n int) []v1alpha1.Peak {
	out := make([]v1alpha1.Peak, n)
	start := at("2027-01-01T07:00:00Z").Time
	for i := range out {
		s := start.Add(time.Duration(i) * 24 * time.Hour)
		out[i] = v1alpha1.Peak{Name: v1alpha1.PeakName(fmt.Sprintf("peak-%d", i)), Start: metav1.NewTime(s), End: metav1.NewTime(s.Add(8 * time.Hour)), LoadPercent: 150}
	}
	return out
}
