// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/listtype"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/runtime"
	kvalidation "k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
)

// admittedStatus checks a status as the API server does: against the CRD the
// chart ships, lists' keys included.
func admittedStatus(t *testing.T, st v1alpha1.TakeCarePeakReviewStatus) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "config", "crd", "takecare.agaetis.fr_takecarepeakreviews.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	var props apiextensions.JSONSchemaProps
	if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(crd.Spec.Versions[0].Schema.OpenAPIV3Schema, &props, nil); err != nil {
		t.Fatal(err)
	}
	structural, err := schema.NewStructural(&props)
	if err != nil {
		t.Fatal(err)
	}
	validator, _, err := validation.NewSchemaValidator(&props)
	if err != nil {
		t.Fatal(err)
	}
	r := v1alpha1.TakeCarePeakReview{Status: st}
	object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&r)
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]any{"status": object["status"]}
	errs := append(validation.ValidateCustomResource(nil, status, validator), listtype.ValidateListSetsAndMaps(nil, structural, status)...)
	own := 0
	for _, e := range errs {
		// The spec is the review's, not the collector's.
		if strings.HasPrefix(e.Field, "status") {
			own++
			if own <= 3 {
				t.Errorf("the API server refuses the status: %.300s", e.Error())
			}
		}
	}
}

// admitted checks that the API server takes the status that holds a result,
// and its bounds.
func admitted(t *testing.T, res collect.Result) {
	t.Helper()
	admittedStatus(t, v1alpha1.TakeCarePeakReviewStatus{Peaks: res.Peaks, Findings: res.Findings, Verdicts: res.Verdicts,
		Plan: &v1alpha1.PeakPlan{Changes: res.Changes, Floor: res.Floor, FloorIncomplete: res.FloorIncomplete}, BlindSpots: res.BlindSpots, Notes: res.Notes, Counts: &res.Counts})
	// The floor has a bound of its own.
	if raw, err := json.Marshal([]any{res.Floor, res.FloorIncomplete}); err != nil || len(raw) > v1alpha1.MaxReviewFloorBytes {
		t.Errorf("a floor of %d bytes, %v", len(raw), err)
	}
	res.Counts, res.Floor, res.FloorIncomplete = v1alpha1.PeakReviewCounts{}, nil, nil
	if raw, err := json.Marshal(res); err != nil || len(raw) > v1alpha1.MaxReviewResultBytes {
		t.Errorf("%d bytes, %v", len(raw), err)
	}
}

// padded is a name of n characters.
func padded(name string, n int) string { return name + strings.Repeat("z", n-len(name)) }

// in moves objects to another namespace.
func in(namespace, objects string) string {
	return strings.ReplaceAll(objects, "namespace: shop", "namespace: "+namespace)
}

// The budgets' names stay names: a second object of a name, when its own
// suffix is taken or passes the bound, has one that a digest ends.
func TestBudgetNames(t *testing.T) {
	statefulSet := func(name string) string {
		return strings.Replace(workload(name, requested), "kind: Deployment", "kind: StatefulSet", 1)
	}
	long := padded("api", 253)
	// Its cut falls right after a dot.
	dotted := "api." + padded("x", 231) + "." + padded("y", 17)
	chain, objects := "web", ""
	for ; len(chain) <= 253; chain += "-statefulset" {
		objects += workload(chain, requested)
	}
	res := review(t, input(shop), objects+statefulSet("web")+workload(long, requested)+statefulSet(long)+workload(dotted, requested)+statefulSet(dotted))
	admitted(t, res)
	names := map[string]bool{}
	for _, c := range res.Changes {
		if errs := kvalidation.IsDNS1123Subdomain(c.Target.Name); len(errs) > 0 {
			t.Errorf("%s = %q: %v", c.ID, c.Target.Name, errs)
		}
		names[c.Target.Name] = true
	}
	if len(names) != len(res.Findings) || len(names) < 20 {
		t.Errorf("%d names for %d findings", len(names), len(res.Findings))
	}
	i := slices.IndexFunc(res.Changes, func(c v1alpha1.PeakChange) bool {
		return strings.HasPrefix(c.Target.Name, "web-statefulset-") && len(c.Target.Name) == len("web-statefulset-")+16
	})
	if i < 0 {
		t.Fatal("no budget of the StatefulSet web ends with a digest")
	}

	// Even when a Deployment has that very name.
	taken := res.Changes[i].Target.Name
	res = review(t, input(shop), workload("web", requested)+workload("web-statefulset", requested)+workload(taken, requested)+statefulSet("web"))
	admitted(t, res)
	if last := res.Changes[len(res.Changes)-1].Target.Name; len(res.Changes) != 4 || last == taken || len(last) != len(taken) {
		t.Errorf("%d changes, the last on %s", len(res.Changes), last)
	}
}

// A result as full as the API allows is one the API server stores, and each
// namespace still has in it its worst finding, its change and its blind
// spot, whatever another one holds.
func TestFullResult(t *testing.T) {
	loud := padded("a", 63)
	var objects strings.Builder
	// Two maximums of memory under what every container's policy sets, beside
	// the CPU's of the range the finding is on: each names its own range, and
	// all have the longest names there are.
	memory := strings.Replace(ranged(padded("range-1", 253), "1Gi"), "{cpu:", "{memory:", 1)
	objects.WriteString(in(loud, ranged(padded("range-0", 253), "1")+memory+strings.NewReplacer("type: Container", "type: Pod", "range-1", "range-2").Replace(memory)))
	const many = 12
	boxes, policies := make([]string, 0, many), make([]string, 0, many)
	for i := range many {
		box := padded(fmt.Sprintf("c%02d", i), 63)
		boxes = append(boxes, "{name: "+box+", resources: {requests: {cpu: 500m}}}")
		policies = append(policies, "{containerName: "+box+", minAllowed: {cpu: 4, memory: 8Gi}}")
	}
	for i := range 110 {
		name := padded(fmt.Sprintf("api-%03d", i), 253)
		objects.WriteString(in(loud, workload(name, "containers: ["+strings.Join(boxes, ", ")+"]")+
			strings.Replace(vpa(name, "", strings.Join(policies, ", "), "{}"), "kind: Deployment, name: api", "kind: Deployment, name: "+name, 1)))
	}
	for i := range 60 {
		objects.WriteString(in(loud, strings.Replace(ranged(padded(fmt.Sprintf("bad-%03d", i), 253), "1"), "type: Container", "type: Other", 1)))
	}
	scope := []string{loud, "quiet", "still"}
	for _, ns := range scope[1:] {
		objects.WriteString(in(ns, workload("api", requested)+strings.Replace(ranged("bad", "1"), "type: Container", "type: Other", 1)))
	}
	review1 := input(scope...)
	april := review1.Spec.Peaks[0]
	april.Name, april.Start, april.End = "april", at("2027-04-01T07:00:00Z"), at("2027-04-01T22:00:00Z")
	review1.Spec.Peaks = append(review1.Spec.Peaks, april)
	res := review(t, review1, objects.String())
	admitted(t, res)
	if c := res.Counts; c.FindingsOmitted == 0 || c.ChangesOmitted == 0 || c.BlindSpotsOmitted == 0 || c.NotesOmitted != 0 {
		t.Errorf("the result is not full: %+v", c)
	}
	for _, ns := range scope {
		has := []bool{
			slices.ContainsFunc(res.Findings, func(f v1alpha1.PeakFinding) bool {
				return f.Object.Namespace == ns && (ns != loud || f.Severity == v1alpha1.PeakGives)
			}),
			slices.ContainsFunc(res.Changes, func(c v1alpha1.PeakChange) bool { return c.Target.Namespace == ns }),
			slices.ContainsFunc(res.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool { return strings.Contains(b.Ref, ":"+ns+"/") }),
		}
		if slices.Contains(has, false) {
			t.Errorf("%.10s: a finding, a change, a blind spot = %v", ns, has)
		}
	}
	for i, c := range res.Changes {
		if c.ID != fmt.Sprintf("c-%d", i+1) {
			t.Errorf("change %d is %s", i, c.ID)
		}
	}
}
