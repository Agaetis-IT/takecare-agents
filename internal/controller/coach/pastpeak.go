// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"cmp"
	"context"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
)

// The kinds of a record's runs.
const (
	kindInvestigation = "TakeCareInvestigation"
	kindKineReview    = "TakeCareReview"
	kindMaintenance   = "TakeCareMaintenance"
)

// pastPeak is the record of the peak a review replayed (spec 19 §5.1), nil
// when it replayed none.
func (w *Runner) pastPeak(ctx context.Context, c *v1alpha1.TakeCareCoach, lvl v1alpha1.Level, res *collect.Result, clusters []collect.Cluster) *v1alpha1.PastPeakRecord {
	if res.Past == nil {
		return nil
	}
	rec := v1alpha1.PastPeakRecord{
		Coach:      v1alpha1.PastPeakCoach{Namespace: v1alpha1.Namespace(c.Namespace), Kind: v1alpha1.KindTakeCareCoach, Name: c.Name, UID: c.UID},
		Namespaces: c.Spec.Scope.Namespaces, Level: lvl, RecordedAt: metav1.NewTime(w.now()),
	}
	rec.Runs, rec.BlindSpots = w.runsDuring(ctx, c, collect.Covered(c.Spec.Scope.Namespaces, clusters), res.Peaks[0])
	return res.Record(rec)
}

// runsDuring are TakeCare's own runs that started during the peak on the
// namespaces covered of the Coach's scope, the oldest first: an
// investigation on one of them, a Kiné's review of one of those, and a review
// that names none, or a maintenance, of a role whose scope has one of them.
// These last two name no namespace of their own, so one may not have touched
// the peak's workloads. A kind that could not be read is a blind spot.
func (w *Runner) runsDuring(ctx context.Context, c *v1alpha1.TakeCareCoach, covered []v1alpha1.Namespace, peak v1alpha1.ReviewedPeak) ([]v1alpha1.PastPeakRun, []v1alpha1.PeakBlindSpot) {
	var out []v1alpha1.PastPeakRun
	var blind []v1alpha1.PeakBlindSpot
	// read says whether every list of a kind's runs was read. They are the
	// cache's own objects, read only.
	read := func(kind string, lists ...client.ObjectList) bool {
		for _, l := range lists {
			if err := w.Client.List(ctx, l, client.InNamespace(c.Namespace), client.UnsafeDisableDeepCopy); err != nil {
				log.FromContext(ctx).Error(err, "read TakeCare's runs during the past peak", "kind", kind)
				blind = append(blind, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindAnswerUnknown, Peak: peak.Name, Ref: kind})
				return false
			}
		}
		return true
	}
	add := func(kind, name string, started *metav1.Time) {
		if started != nil && !started.Time.Before(peak.Start.Time) && started.Time.Before(peak.End.Time) {
			out = append(out, v1alpha1.PastPeakRun{Kind: kind, Name: name, StartedAt: *started})
		}
	}
	shares := func(s v1alpha1.Scope) bool {
		return slices.ContainsFunc(s.Namespaces, func(ns v1alpha1.Namespace) bool { return slices.Contains(covered, ns) })
	}

	var investigations v1alpha1.TakeCareInvestigationList
	touching := map[string]bool{}
	known := read(kindInvestigation, &investigations)
	for i := range investigations.Items {
		x := &investigations.Items[i]
		if slices.Contains(covered, v1alpha1.Namespace(x.Spec.Alert.Namespace)) {
			touching[x.Name] = true
			add(kindInvestigation, x.Name, x.Status.StartedAt)
		}
	}

	var reviews v1alpha1.TakeCareReviewList
	var kines v1alpha1.TakeCareKineList
	if read(kindKineReview, &reviews, &kines) {
		sharing := map[string]bool{}
		for i := range kines.Items {
			sharing[kines.Items[i].Name] = shares(kines.Items[i].Spec.Scope)
		}
		for i := range reviews.Items {
			x := &reviews.Items[i]
			of := slices.ContainsFunc(x.Spec.Investigations, func(name string) bool { return touching[name] })
			if of || len(x.Spec.Investigations) == 0 && sharing[x.Spec.KineRef.Name] {
				add(kindKineReview, x.Name, x.Status.StartedAt)
			}
		}
		if !known {
			// Those that name investigations could not be told.
			blind = append(blind, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindAnswerUnknown, Peak: peak.Name, Ref: kindKineReview})
		}
	}

	var maintenances v1alpha1.TakeCareMaintenanceList
	var mecanos v1alpha1.TakeCareMecanoList
	if read(kindMaintenance, &maintenances, &mecanos) {
		sharing := map[string]bool{}
		for i := range mecanos.Items {
			sharing[mecanos.Items[i].Name] = shares(mecanos.Items[i].Spec.Scope)
		}
		for i := range maintenances.Items {
			if x := &maintenances.Items[i]; sharing[x.Spec.MecanoRef.Name] {
				add(kindMaintenance, x.Name, x.Status.StartedAt)
			}
		}
	}
	slices.SortFunc(out, func(a, b v1alpha1.PastPeakRun) int {
		return cmp.Or(a.StartedAt.Compare(b.StartedAt.Time), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name))
	})
	return out, blind
}

// pastPeaks are the Coach's ended reviews that carry a record, the latest
// peak first, then the latest record of one peak.
func (h records) pastPeaks() records {
	var out records
	for _, rv := range h {
		if rv.Status.Record != nil && ended(rv.Status.Phase) {
			out = append(out, rv)
		}
	}
	slices.SortStableFunc(out, func(a, b *v1alpha1.TakeCarePeakReview) int {
		x, y := a.Status.Record, b.Status.Record
		return cmp.Or(y.Peak.End.Compare(x.Peak.End.Time), y.RecordedAt.Compare(x.RecordedAt.Time))
	})
	return out
}

// lastRecords are, for each peak of the review, the record of the last one
// of its name that was over when it starts. One that covers a namespace the
// scope no longer has is not given, nor an older one in its place: its peak
// is among the left out.
func lastRecords(h records, rv *v1alpha1.TakeCarePeakReview, scope []v1alpha1.Namespace) (out []v1alpha1.PastPeakRecord, leftOut []v1alpha1.PeakName) {
	past := h.pastPeaks()
	for _, p := range rv.Status.Peaks {
		i := slices.IndexFunc(past, func(x *v1alpha1.TakeCarePeakReview) bool {
			rec := x.Status.Record
			return x.UID != rv.UID && rec.Peak.Name == p.Name && !rec.Peak.End.After(p.Start.Time)
		})
		switch {
		case i < 0:
		case slices.ContainsFunc(past[i].Status.Record.Namespaces, func(ns v1alpha1.Namespace) bool { return !slices.Contains(scope, ns) }):
			leftOut = append(leftOut, p.Name)
		default:
			out = append(out, *past[i].Status.Record)
		}
	}
	return out, leftOut
}
