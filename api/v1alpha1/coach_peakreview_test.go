// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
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
	wantCoachName    = "coachRef.name is a Coach's name"
	wantClusterSlot  = "connectors.cluster"
	wantLoad         = "loadPercent"
	wantDestination  = "a report destination is at most 253 characters"
	wantContentTool  = "a content tool's name is made of A-Z, a-z, 0-9, _, - and ."
	wantTimeout      = "reviews.timeout is positive, at most 2h"
	connChanges      = "deployments"
	nsProduction     = "shop-production"
	peakFirst        = "winter-sales-00"
	wlCheckout       = "checkout-api"
	kindHPA          = "HorizontalPodAutoscaler"
	groupAutoscaling = "autoscaling"
	keyTimeout       = "timeout"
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
		{"connector names at 253, with dots", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Connectors.Metrics, c.Spec.Connectors.Report = padded("prom.team-a.", 253), "slack.ops"
		}, ""},
		{"a metrics connector in upper case", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Metrics = "Prometheus" }, wantPattern},
		{"a cluster connector with an underscore", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Cluster = []string{"kube_1"} }, wantPattern},
		{"a knowledge connector ending in a dash", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Knowledge = []string{"runbooks-"} }, wantPattern},
		{"a report connector with a space", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Report = "slack ops" }, wantPattern},
		{"a history connector with a slash", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.History = "a/b" }, wantPattern},
		{"a changes connector with a leading dot", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Changes = []string{".deploys"} }, wantPattern},
		{"a map connector in upper case", func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Map = "Map" }, wantPattern},
		{"report destinations at 253", func(c *v1alpha1.TakeCareCoach) {
			c.Spec.Report = v1alpha1.ReportDestinations{Apprentice: strings.Repeat("é", 253), Practitioner: strings.Repeat("d", 253)}
		}, ""},
		{"an apprentice destination past 253", func(c *v1alpha1.TakeCareCoach) { c.Spec.Report.Apprentice = strings.Repeat("d", 254) }, wantDestination},
		{"a practitioner destination past 253", func(c *v1alpha1.TakeCareCoach) { c.Spec.Report.Practitioner = strings.Repeat("é", 254) }, wantDestination},
		{"a content tool at 128", func(c *v1alpha1.TakeCareCoach) { c.Spec.ContentTools = []string{toolPodsLog, strings.Repeat("t", 128)} }, ""},
		{"a content tool past 128", func(c *v1alpha1.TakeCareCoach) { c.Spec.ContentTools = []string{"pods_log", strings.Repeat("t", 129)} }, wantTooLong},
		{"a content tool with dots and dashes", func(c *v1alpha1.TakeCareCoach) { c.Spec.ContentTools = []string{"admin.tools-list_v2"} }, ""},
		{"a content tool with a slash", func(c *v1alpha1.TakeCareCoach) { c.Spec.ContentTools = []string{"pods/log"} }, wantContentTool},
		{"a content tool with a letter outside ASCII", func(c *v1alpha1.TakeCareCoach) { c.Spec.ContentTools = []string{"journalé"} }, wantContentTool},
		{caseUnknownLevel, func(c *v1alpha1.TakeCareCoach) { c.Spec.Level = badLevel }, wantLevel},
		{caseNameAtBound, func(c *v1alpha1.TakeCareCoach) { c.Name = padded(c.Name, v1alpha1.MaxCoachName) }, ""},
		{caseNamePastBound, func(c *v1alpha1.TakeCareCoach) { c.Name = padded(c.Name, v1alpha1.MaxCoachName+1) }, v1alpha1.MessageCoachName},
		{"a name with a dot", func(c *v1alpha1.TakeCareCoach) { c.Name += ".shop" }, v1alpha1.MessageCoachName},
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
		{"a review deadline of zero", func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Timeout = duration(0) }, wantTimeout},
		{"a review deadline of 2h", func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Timeout = duration(2 * time.Hour) }, ""},
		{"a review deadline past 2h", func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Timeout = duration(2*time.Hour + time.Second) }, wantTimeout},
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

// The Coach's durations are at most 32 characters, the longest a valid
// value padded with zeros can take: the size of the stored object is
// measured at that bound.
func TestCoachDurationsAtMost32Characters(t *testing.T) {
	doc := func(set func(spec map[string]any, d string), d string) map[string]any {
		c := coachFixture()
		c.TypeMeta = metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: v1alpha1.KindTakeCareCoach}
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		set(m["spec"].(map[string]any), d)
		return m
	}
	at32, at33 := strings.Repeat("0", 30)+"1h", strings.Repeat("0", 31)+"1h"
	for _, f := range []struct {
		name string
		set  func(spec map[string]any, d string)
	}{
		{"readiness.warmup", func(s map[string]any, d string) { s["readiness"] = map[string]any{"warmup": d} }},
		{"reviews.before", func(s map[string]any, d string) { s["reviews"] = map[string]any{"before": []any{d}} }},
		{"reviews.timeout", func(s map[string]any, d string) { s["reviews"] = map[string]any{keyTimeout: d} }},
	} {
		t.Run(f.name, func(t *testing.T) {
			checkError(t, createRaw(t, doc(f.set, at32)), "")
			checkError(t, createRaw(t, doc(f.set, at33)), wantTooLong)
		})
	}
}

func peakReviewFixture() *v1alpha1.TakeCarePeakReview {
	return &v1alpha1.TakeCarePeakReview{
		Name: uniqueName("peakreview"), Namespace: testNamespace,
		Spec: v1alpha1.TakeCarePeakReviewSpec{
			CoachRef: v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: "coach"},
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
		{"a Coach's name at 253, with dots", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = padded("coach.team-a.", 253) }, ""},
		{"a Coach's name of one digit", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = "1" }, ""},
		{"a Coach's name with a slash", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = "a/b" }, wantCoachName},
		{"a Coach's name of dots", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = ".." }, wantCoachName},
		{"a Coach's name with a percent", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = "a%2fb" }, wantCoachName},
		{"a Coach's name in upper case", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = "Coach" }, wantCoachName},
		{"a Coach's name ending with a hyphen", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = "coach-" }, wantCoachName},
		{"a Coach's name with an empty label", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = "a..b" }, wantCoachName},
		{"a Coach's name with a line break", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = "coach\n" }, wantCoachName},
		{"a Coach's name past 253", func(r *v1alpha1.TakeCarePeakReview) { r.Spec.CoachRef.Name = strings.Repeat("c", 254) }, "spec.coachRef.name: Too long"},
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
// written through the status subresource, as the real Coach is stored:
// every condition it writes with its message at the controller's cap,
// every other status field at its bound, a person's pause annotation and
// the controller's finalizer, each written by its own field manager. The
// stored object, managedFields included, stays under 1.25 MiB. The Coach
// never writes RoleStatus's blind spots (its reviews hold them, spec 19
// §6.4), so they are left out. Any new field of the Coach, spec or status,
// runs this test again with the field at its bound.
//
// Every value of a Coach or a peak review has a bound in characters: a
// name or a connector's at its pattern's longest, a duration at 32, a
// content tool's name at 128 of MCP's characters, a report destination
// and a review's coachRef.name at 253 of any character. A bound counts
// characters, not bytes: the free text is filled with "<", which JSON
// writes as < (six bytes, more than any UTF-8 character's four), and
// the durations' 32 characters are added to what a typed object writes.
// This corrects #555's open question 19, which named two unbounded fields
// where six were.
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
			c.Finalizers = []string{"takecare.agaetis.fr/engine-objects"}
			if err := createIn(ctx, t, c); err != nil {
				t.Fatal(err)
			}
			// Runs before createIn's deletion: the finalizer goes first.
			t.Cleanup(func() {
				_ = k8sClient.Patch(context.WithoutCancel(ctx), c.DeepCopy(), client.RawPatch(types.MergePatchType, []byte(`{"metadata":{"finalizers":null}}`)))
			})
			// A person's pause, written by the command's own field manager.
			pause := fmt.Sprintf(`{"metadata":{"annotations":{%q:"2027-01-07T22:00:00Z"}}}`, v1alpha1.AnnotationPausedUntil)
			if err := k8sClient.Patch(ctx, c, client.RawPatch(types.MergePatchType, []byte(pause)), client.FieldOwner("takecare")); err != nil {
				t.Fatalf("pause the Coach: %v", err)
			}
			tc.fill(c)
			if err := k8sClient.Status().Update(ctx, c); err != nil {
				t.Fatalf("write the status: %v", err)
			}
			// A second writer's field manager, as the controller and a
			// person's edit would leave, with every status field at its
			// bound.
			fullStatus(c)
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
			if len(stored.Status.Conditions) != len(coachConditions) || stored.Status.PeaksChange == nil || stored.Annotations[v1alpha1.AnnotationPausedUntil] == "" || len(stored.Finalizers) != 1 {
				t.Fatalf("the stored Coach is not at its bound: %d conditions, peaksChange %v, annotations %v, finalizers %v",
					len(stored.Status.Conditions), stored.Status.PeaksChange, stored.Annotations, stored.Finalizers)
			}
			size := len(raw) + durationSlack(&stored)
			t.Logf("%d floor lines, %d floorIncomplete entries, spec %d bytes, annotations %d bytes, conditions %d bytes, managedFields %d bytes, durations at 32 characters %d bytes: %d bytes stored, %d under %d",
				len(stored.Status.Floor), len(stored.Status.FloorIncomplete), jsonSize(t, stored.Spec), jsonSize(t, stored.Annotations), jsonSize(t, stored.Status.Conditions),
				jsonSize(t, stored.ManagedFields), durationSlack(&stored), size, maxStoredBytes-size, maxStoredBytes)
			if size >= maxStoredBytes {
				t.Errorf("the stored Coach is %d bytes, want under %d", size, maxStoredBytes)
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
	// A replay under the longest spec, with its record at the cap. The floor
	// is filled too, which a real replay never has.
	longestReplay := func(t *testing.T, r *v1alpha1.TakeCarePeakReview) {
		longestReviewSpec(t, r)
		r.Annotations = nil
		r.Spec.Trigger, r.Spec.Peaks = v1alpha1.PeakReviewTriggerAfter, r.Spec.Peaks[:1]
		lastApplied(t, r)
	}
	recorded := func(fill func(*testing.T, *v1alpha1.TakeCarePeakReviewStatus)) func(*testing.T, *v1alpha1.TakeCarePeakReviewStatus) {
		return func(t *testing.T, st *v1alpha1.TakeCarePeakReviewStatus) {
			fill(t, st)
			st.Record = longestRecord(t)
		}
	}
	for _, tc := range []struct {
		name string
		spec func(*testing.T, *v1alpha1.TakeCarePeakReview)
		fill func(*testing.T, *v1alpha1.TakeCarePeakReviewStatus)
	}{
		{"every byte cap at the longest findings, the record's included", longestReplay, recorded(longestFindings)},
		{"every byte cap at the longest closes, the record's included", longestReplay, recorded(longestCloses)},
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
			r.Status.MetricsRoute = &v1alpha1.MetricsRouteProof{Connector: strings.Repeat("c", 253), RuleDigest: "sha256:" + strings.Repeat("a", 64),
				Verdict: v1alpha1.MetricsRouteToolListRefused, CheckedAt: win.From}
			floor := jsonSize(t, r.Status.Plan.Floor) + jsonSize(t, r.Status.Plan.FloorIncomplete)
			record := 0
			if r.Status.Record != nil {
				record = jsonSize(t, r.Status.Record)
			}
			results := jsonSize(t, r.Status) - floor - record
			// The collector's cap counts the result lists' values. What is
			// left of the status beside them is the slack: the keys "peaks",
			// "findings", "verdicts", "plan" with its "changes", "floor" and
			// "floorIncomplete", "blindSpots" and "notes", their commas and
			// braces, and the run's own fields (phase, counts,
			// sendContextID, published), small or unset here, and the
			// metrics route's proof at its bound.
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
			t.Logf("record %d bytes, %d floor lines (%d bytes), %d findings, %d changes (results %d bytes), spec %d bytes, annotations %d bytes, managedFields %d bytes: %d bytes stored",
				record, len(stored.Status.Plan.Floor), floor, len(stored.Status.Findings), len(stored.Status.Plan.Changes), results,
				jsonSize(t, stored.Spec), jsonSize(t, stored.Annotations), jsonSize(t, stored.ManagedFields), size)
			if size >= maxStoredBytes {
				t.Errorf("the stored review is %d bytes, want under %d", size, maxStoredBytes)
			}
		})
	}
}

// pastRecord is a record of the winter peak, one entry in each list.
func pastRecord() *v1alpha1.PastPeakRecord {
	facts := []v1alpha1.PeakFact{{Name: "maxReplicas", Value: "8", From: "HorizontalPodAutoscaler/checkout: spec.maxReplicas"}}
	wl := v1alpha1.WorkloadRef{Namespace: nsShop, Kind: v1alpha1.WorkloadDeployment, Name: wlCheckout}
	return &v1alpha1.PastPeakRecord{
		Coach: v1alpha1.PastPeakCoach{Namespace: testNamespace, Kind: v1alpha1.KindTakeCareCoach, Name: "coach", UID: "0b0f3c1e-1b7a-4c0e-9f0e-2f6d8a7c5b4d"},
		Peak: v1alpha1.ReviewedPeak{Name: peakWinter, Start: at("2027-01-07T07:00:00Z"), End: at("2027-01-07T22:00:00Z"), LoadPercent: 300,
			Baseline: "2026-12-24T07:00:00Z/2026-12-24T22:00:00Z"},
		Namespaces: []v1alpha1.Namespace{nsShop}, Level: v1alpha1.LevelApprentice, RecordedAt: at("2027-01-08T00:01:00Z"),
		ObservedLoadPercent: new(int32(270)), ObjectsReadAt: ptrAt("2027-01-08T00:00:00Z"),
		Findings: []v1alpha1.PastPeakFinding{{Check: v1alpha1.CheckPastHPA, Severity: v1alpha1.PeakGave,
			Object: v1alpha1.ObjectReference{Group: groupAutoscaling, Kind: kindHPA, Namespace: nsShop, Name: wlCheckout}, Facts: facts}},
		BlindSpots: []v1alpha1.PeakBlindSpot{{Reason: v1alpha1.PeakBlindNoSeries, Workload: &wl, Checks: []v1alpha1.PeakCheck{v1alpha1.CheckPastThrottled}}},
		Settings:   []v1alpha1.PastPeakSettings{{Namespace: nsShop, Workload: &wl, Values: facts}},
		Runs:       []v1alpha1.PastPeakRun{{Kind: string(v1alpha1.VerdictOnInvestigation), Name: "inv-1", StartedAt: at("2027-01-07T09:00:00Z")}},
	}
}

// longestRecord is a record at its longest values, filled up to its cap.
func longestRecord(t *testing.T) *v1alpha1.PastPeakRecord {
	t.Helper()
	r := pastRecord()
	r.Coach.Namespace, r.Coach.Name = v1alpha1.Namespace(strings.Repeat("n", 63)), padded("coach", 253)
	r.Peak.Name, r.Level = v1alpha1.PeakName(strings.Repeat("p", 40)), v1alpha1.LevelPractitioner
	r.Namespaces = nil
	for i := range 64 {
		r.Namespaces = append(r.Namespaces, v1alpha1.Namespace(padded(fmt.Sprintf("n%02d", i), 63)))
	}
	r.Omitted = &v1alpha1.PastPeakOmitted{Findings: 1 << 30, BlindSpots: 1 << 30, Settings: 1 << 30, Runs: 1 << 30}
	facts := make([]v1alpha1.PeakFact, 20)
	for i := range facts {
		facts[i] = v1alpha1.PeakFact{Name: strings.Repeat("f", 63), Value: strings.Repeat(costliest, 253), From: strings.Repeat("q", 253)}
	}
	r.Settings = []v1alpha1.PastPeakSettings{{Namespace: r.Namespaces[0], Values: facts}}
	for range v1alpha1.MaxPastPeakSettings - 1 {
		r.Settings = append(r.Settings, r.Settings[0])
		if jsonSize(t, r) > v1alpha1.MaxPastPeakRecordBytes {
			r.Settings = r.Settings[:len(r.Settings)-1]
			break
		}
	}
	// Then runs, down to the last entry the cap admits.
	r.Runs = nil
	for range v1alpha1.MaxPastPeakRuns {
		r.Runs = append(r.Runs, v1alpha1.PastPeakRun{Kind: string(v1alpha1.VerdictOnInvestigation), Name: strings.Repeat("r", 253), StartedAt: r.RecordedAt})
		if jsonSize(t, r) > v1alpha1.MaxPastPeakRecordBytes {
			r.Runs = r.Runs[:len(r.Runs)-1]
			break
		}
	}
	return r
}

// The record of a past peak (spec 19 §5.1): on an AfterPeak review only,
// written once, within its lists' bounds.
func TestPastPeakRecordValidation(t *testing.T) {
	ctx := context.Background()
	const wantAfter, wantOnce = "only an AfterPeak review carries a record", "the record of a past peak is written once"
	write := func(t *testing.T, r *v1alpha1.TakeCarePeakReview, trigger v1alpha1.PeakReviewTrigger, rec *v1alpha1.PastPeakRecord) error {
		t.Helper()
		r.Spec.Trigger = trigger
		if err := k8sClient.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = k8sClient.Delete(ctx, r) })
		r.Status.Phase, r.Status.Record = v1alpha1.RunRunning, rec
		return k8sClient.Status().Update(ctx, r)
	}
	for _, tc := range []struct {
		trigger v1alpha1.PeakReviewTrigger
		want    string
	}{
		{v1alpha1.PeakReviewTriggerAfter, ""},
		{v1alpha1.PeakReviewTriggerBefore, wantAfter},
		{v1alpha1.PeakReviewTriggerDeclared, wantAfter},
		{v1alpha1.PeakReviewTriggerOnDemand, wantAfter},
	} {
		t.Run(string(tc.trigger), func(t *testing.T) {
			checkError(t, write(t, peakReviewFixture(), tc.trigger, pastRecord()), tc.want)
			// Without a record, every trigger takes a status.
			checkError(t, write(t, peakReviewFixture(), tc.trigger, nil), "")
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*v1alpha1.PastPeakRecord)
		want   string
	}{
		{"every list at its bound", func(r *v1alpha1.PastPeakRecord) {
			r.Findings = repeated(r.Findings[0], v1alpha1.MaxPastPeakFindings)
			r.BlindSpots = repeated(r.BlindSpots[0], v1alpha1.MaxPastPeakBlindSpots)
			r.Settings = repeated(r.Settings[0], v1alpha1.MaxPastPeakSettings)
			r.Runs = repeated(r.Runs[0], v1alpha1.MaxPastPeakRuns)
		}, ""},
		{"a finding too many", func(r *v1alpha1.PastPeakRecord) {
			r.Findings = repeated(r.Findings[0], v1alpha1.MaxPastPeakFindings+1)
		}, "status.record.findings"},
		{"a blind spot too many", func(r *v1alpha1.PastPeakRecord) {
			r.BlindSpots = repeated(r.BlindSpots[0], v1alpha1.MaxPastPeakBlindSpots+1)
		}, "status.record.blindSpots"},
		{"a setting too many", func(r *v1alpha1.PastPeakRecord) {
			r.Settings = repeated(r.Settings[0], v1alpha1.MaxPastPeakSettings+1)
		}, "status.record.settings"},
		{"a run too many", func(r *v1alpha1.PastPeakRecord) { r.Runs = repeated(r.Runs[0], v1alpha1.MaxPastPeakRuns+1) }, "status.record.runs"},
		{"a future peak's check", func(r *v1alpha1.PastPeakRecord) { r.Findings[0].Check = v1alpha1.CheckHPAMax }, "comes from a check of the past peaks"},
		{"a future peak's severity", func(r *v1alpha1.PastPeakRecord) { r.Findings[0].Severity = v1alpha1.PeakGives }, "is Gave or WouldHaveGiven"},
		{"another role", func(r *v1alpha1.PastPeakRecord) { r.Coach.Kind = v1alpha1.KindTakeCareMecano }, "status.record.coach.kind"},
		{"no scope", func(r *v1alpha1.PastPeakRecord) { r.Namespaces = []v1alpha1.Namespace{} }, "status.record.namespaces"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := pastRecord()
			tc.change(rec)
			checkError(t, write(t, peakReviewFixture(), v1alpha1.PeakReviewTriggerAfter, rec), tc.want)
		})
	}
	t.Run("written once", func(t *testing.T) {
		r := peakReviewFixture()
		checkError(t, write(t, r, v1alpha1.PeakReviewTriggerAfter, nil), "")
		r.Status.Record = pastRecord()
		checkError(t, k8sClient.Status().Update(ctx, r), "")
		r.Status.Phase = v1alpha1.RunFailed
		checkError(t, k8sClient.Status().Update(ctx, r), "")
		changed := r.DeepCopy()
		changed.Status.Record.ObservedLoadPercent = new(int32(100))
		checkError(t, k8sClient.Status().Update(ctx, changed), wantOnce)
		gone := r.DeepCopy()
		gone.Status.Record = nil
		checkError(t, k8sClient.Status().Update(ctx, gone), wantOnce)
	})
}

// repeated is n times x.
func repeated[T any](x T, n int) []T { return slices.Repeat([]T{x}, n) }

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

// costliest is the character JSON writes the longest: "<" is written
// <, six bytes, more than any UTF-8 character (four at most). A
// bound counts characters, so the free-text fields are filled with it.
const costliest = "<"

// coachConditions are the conditions the Coach's controller writes, each
// with the reason of its longest message (internal/controller/coach).
var coachConditions = map[string]string{
	v1alpha1.ConditionReady:           "InstructionsNotListed",
	v1alpha1.ConditionLevelSupported:  "NotImplemented",
	v1alpha1.ConditionModelResolved:   "ModelNotResolved",
	v1alpha1.ConditionConnectorsReady: "ClusterConnectorMissing",
	v1alpha1.ConditionEngineReady:     "TooManyToolServers",
	v1alpha1.ConditionPeaksValid:      "BaselineOutOfRange",
	v1alpha1.ConditionPaused:          "PauseIgnored",
	v1alpha1.ConditionEquipped:        "ConnectorLeftOut",
}

// fullStatus sets every status field but the floor at its bound: each
// condition with a message at the controller's cap (equipment.MaxMessage,
// which the Coach's controller and the equipment list hold), the review
// fields at their longest. RoleStatus's blind spots stay unset: the Coach
// never writes them.
func fullStatus(c *v1alpha1.TakeCareCoach) {
	st := &c.Status
	when := metav1.NewTime(time.Date(2027, 1, 7, 22, 0, 0, 0, time.UTC))
	line := "connector c000aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa is not Ready; "
	message := strings.Repeat(line, equipment.MaxMessage/len(line)+1)[:equipment.MaxMessage]
	st.Conditions = nil
	for condType, reason := range coachConditions {
		st.Conditions = append(st.Conditions, metav1.Condition{
			Type: condType, Status: metav1.ConditionFalse, Reason: reason, Message: message,
			ObservedGeneration: 1 << 62, LastTransitionTime: when,
		})
	}
	st.ObservedGeneration = 1 << 62
	st.Level = v1alpha1.LevelPractitioner
	st.Pause = &v1alpha1.PauseStatus{Until: when, Since: when}
	st.LastReview = strings.Repeat("r", 63)
	st.LastReviewTime, st.NextReviewTime, st.RenderPendingSince = &when, &when, &when
	st.NextReview = &v1alpha1.NextPeakReview{Peak: v1alpha1.PeakName(strings.Repeat("p", 40)), Offset: &metav1.Duration{Duration: 720 * time.Hour}}
	st.PendingTrigger = v1alpha1.PeakReviewTriggerDeclared
	st.PeaksChange = &v1alpha1.PeaksChange{Hash: strings.Repeat("0", 64), First: when, Last: when}
}

// wide is n characters of free text, starting with prefix, at the most
// bytes each.
func wide(prefix string, n int) string {
	return prefix + strings.Repeat(costliest, n-len([]rune(prefix)))
}

// durationSlack is what the Coach's durations would add at 32 characters
// each: a typed object writes them in their shortest form, so the measure
// adds the difference. A spec duration is written in the spec and in
// kubectl's copy; a reviews.before offset a third time, as the key of its
// entry in managedFields (a set's values are its keys); the next review's
// offset once, in the status.
func durationSlack(c *v1alpha1.TakeCareCoach) int {
	short := func(d *metav1.Duration) int {
		if d == nil {
			return 0
		}
		return 32 - len(d.Duration.String())
	}
	n := 2 * (32 - len(c.Spec.Reviews.After) + short(c.Spec.Readiness.Warmup) + short(c.Spec.Reviews.Timeout))
	for i := range c.Spec.Reviews.Before {
		n += 3 * short(&c.Spec.Reviews.Before[i])
	}
	if c.Status.NextReview != nil {
		n += short(c.Status.NextReview.Offset)
	}
	return n
}

// longestCoachSpec fills a Coach's name and spec at their bounds, applied
// with kubectl. Every field has a bound in characters: a name or a
// connector's or a content tool's at its pattern's longest, a duration at
// 32 characters (added by durationSlack), and the free text (the nickname,
// the report destinations) at its bound in the costliest character.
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
		Report: v1alpha1.ReportDestinations{Apprentice: wide("d0", 253), Practitioner: wide("d1", 253)},
		Peaks:  peaks(v1alpha1.MaxCoachPeaks),
		// Every defaulted field written explicitly, so that kubectl's copy
		// holds it too.
		Reviews: v1alpha1.CoachReviewSettings{
			Before: []metav1.Duration{{Duration: 168 * time.Hour}, {Duration: 72 * time.Hour}, {Duration: 24 * time.Hour}, {Duration: time.Hour}},
			After:  "720h", Timeout: &metav1.Duration{Duration: 2 * time.Hour},
		},
		Readiness: v1alpha1.CoachReadiness{HeadroomPercent: new(int32(100)), Warmup: &metav1.Duration{Duration: 24 * time.Hour}},
	}
	c.Spec.Level, c.Spec.Model, c.Spec.Suspend = v1alpha1.LevelPractitioner, &v1alpha1.ModelRef{Name: long("m", 0, 63)}, true
	c.Spec.DisplayName = v1alpha1.DisplayName(wide("", 32))
	for i := range v1alpha1.MaxCoachNamespaces {
		c.Spec.Scope.Namespaces = append(c.Spec.Scope.Namespaces, v1alpha1.Namespace(long("n", i, 63)))
	}
	for i := range 200 {
		c.Spec.Scope.Entities = append(c.Spec.Scope.Entities, v1alpha1.EntityKey(long("compute/e", i, 253)))
	}
	for i := range 50 {
		c.Spec.ContentTools = append(c.Spec.ContentTools, long("t", i, 128))
	}
	for i := range c.Spec.Peaks {
		p := &c.Spec.Peaks[i]
		p.Name = v1alpha1.PeakName(long("p", i, 40))
		p.Baseline = v1alpha1.PeakBaseline{From: ptrAt("2026-11-20T07:00:00Z"), To: ptrAt("2026-11-27T07:00:00Z")}
	}
	lastApplied(t, c)
}

// longestReviewSpec fills a review's name and spec at their bounds, applied
// with kubectl: the Coach's name, an object's name, at 253 characters.
func longestReviewSpec(t *testing.T, r *v1alpha1.TakeCarePeakReview) {
	t.Helper()
	r.Name = padded(r.Name, 63)
	r.Spec.CoachRef.Name = padded("coach.team-a.", 253)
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
