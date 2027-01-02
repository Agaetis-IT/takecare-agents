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
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	connCost         = "opencost"
	connCostB        = "opencost-b"
	clusterDefault   = "default-cluster"
	wantOneSource    = "a namespace is priced by one cost source"
	wantOneOpen      = "at most one cost source goes without namespaces"
	wantOneClusterID = "every cost source names the same clusterId"
	wantMoneySource  = "ration.monthly needs connectors.cost"
	wantRationLine   = "a line of the ration is a Kubernetes quantity above zero"
	wantMonthly      = "spec.ration.monthly"
	wantMonthlyZero  = "ration.monthly is above zero"
	wantThreshold    = "a threshold is a Kubernetes quantity, zero or more"
	wantWindow       = "a review's window is between 30m and 720h"
	wantNutriTimeout = "review.timeout is positive, at most 2h, in hours, minutes and seconds"
	wantRationNext   = "a line carries its total and its used percent, or is incomplete"
	nutriNamed       = "nutri"
	keyClusterID     = "clusterId"
	ruleDigest       = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	keyConnector     = "connector"
	keyWindow        = "window"
)

func nutriFixture() *v1alpha1.TakeCareNutri {
	return &v1alpha1.TakeCareNutri{
		Name: uniqueName(nutriNamed), Namespace: testNamespace,
		Spec: v1alpha1.TakeCareNutriSpec{
			Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{nsShop, "payments"}},
			Connectors: v1alpha1.NutriConnectors{
				Cluster: []string{connCluster}, Metrics: connPrometheus, Map: connMap, Knowledge: []string{connRunbooks}, Report: connReport,
				Cost: []v1alpha1.NutriCostSource{{Connector: connCost, ClusterID: clusterDefault}},
			},
			Report: v1alpha1.ReportDestinations{Apprentice: destReview},
			Ration: &v1alpha1.NutriRation{
				Resources: &v1alpha1.RationResources{CPU: "40", Memory: "160Gi", Storage: "1Ti"}, Monthly: "4000",
			},
		},
	}
}

// costSource is a cost source; without a namespace, it names none.
func costSource(connector string, namespaces ...v1alpha1.Namespace) v1alpha1.NutriCostSource {
	return v1alpha1.NutriCostSource{Connector: connector, ClusterID: clusterDefault, Namespaces: namespaces}
}

func TestNutriValidation(t *testing.T) {
	type nutri = *v1alpha1.TakeCareNutri
	sources := func(s ...v1alpha1.NutriCostSource) func(nutri) {
		return func(n nutri) { n.Spec.Connectors.Cost = s }
	}
	clusterID := func(id v1alpha1.CostClusterID) func(nutri) {
		return func(n nutri) { n.Spec.Connectors.Cost[0].ClusterID = id }
	}
	monthly := func(m string) func(nutri) { return func(n nutri) { n.Spec.Ration.Monthly = m } }
	ration := func(r *v1alpha1.RationResources) func(nutri) {
		return func(n nutri) { n.Spec.Ration = &v1alpha1.NutriRation{Resources: r} }
	}
	thresholds := func(cpu, memory string) func(nutri) {
		return func(n nutri) {
			n.Spec.Review.Thresholds = v1alpha1.NutriThresholds{CPU: cpu, Memory: memory}
		}
	}
	window := func(d time.Duration) func(nutri) { return func(n nutri) { n.Spec.Review.Window = duration(d) } }
	timeout := func(d time.Duration) func(nutri) { return func(n nutri) { n.Spec.Review.Timeout = duration(d) } }
	schedule := func(s string) func(nutri) { return func(n nutri) { n.Spec.Schedule = s } }

	tests := []struct {
		name   string
		mutate func(nutri)
		want   string
	}{
		{"complete Nutri", func(nutri) {}, ""},
		{"minimal Nutri", func(n nutri) {
			n.Spec = v1alpha1.TakeCareNutriSpec{Scope: n.Spec.Scope, Connectors: v1alpha1.NutriConnectors{Cluster: []string{connCluster}, Metrics: connPrometheus}}
		}, ""},
		{caseUnknownLevel, func(n nutri) { n.Spec.Level = badLevel }, wantLevel},

		{caseNameAtBound, func(n nutri) { n.Name = padded(n.Name, v1alpha1.MaxNutriName) }, ""},
		{caseNamePastBound, func(n nutri) { n.Name = padded(n.Name, v1alpha1.MaxNutriName+1) }, v1alpha1.MessageNutriName},
		{"a dotted name", func(n nutri) { n.Name += ".shop" }, v1alpha1.MessageNutriName},

		{"scope by entity only", func(n nutri) {
			n.Spec.Scope = v1alpha1.Scope{Entities: []v1alpha1.EntityKey{entityBilling}}
		}, ""},
		{caseEmptyScope, func(n nutri) { n.Spec.Scope = v1alpha1.Scope{} }, wantSelector},
		{"64 namespaces", func(n nutri) { n.Spec.Scope.Namespaces = namespaces(64) }, ""},
		{"65 namespaces", func(n nutri) { n.Spec.Scope.Namespaces = namespaces(65) }, "at most 64 namespaces"},

		{"no metrics connector", func(n nutri) { n.Spec.Connectors.Metrics = "" }, "connectors.metrics"},
		{"a metrics connector in upper case", func(n nutri) { n.Spec.Connectors.Metrics = "Prometheus" }, wantPattern},
		{"without a cluster connector", func(n nutri) { n.Spec.Connectors.Cluster = nil }, wantClusterSlot},
		{"16 cluster connectors", func(n nutri) { n.Spec.Connectors.Cluster = names(16) }, ""},
		{"a 17th cluster connector", func(n nutri) { n.Spec.Connectors.Cluster = names(17) }, wantClusterSlot},
		{"a cluster connector with an underscore", func(n nutri) { n.Spec.Connectors.Cluster = []string{"kube_1"} }, wantPattern},
		{case16Knowledge, func(n nutri) { n.Spec.Connectors.Knowledge = names(16) }, ""},
		{case17Knowledge, func(n nutri) { n.Spec.Connectors.Knowledge = names(17) }, wantKnowledge},
		{"a knowledge connector ending in a dash", func(n nutri) { n.Spec.Connectors.Knowledge = []string{"runbooks-"} }, wantPattern},
		{"a map connector past 253", func(n nutri) { n.Spec.Connectors.Map = strings.Repeat("m", 254) }, connMap},
		{"a report connector with a space", func(n nutri) { n.Spec.Connectors.Report = "slack ops" }, wantPattern},

		{"no cost source, a ration in resources", func(n nutri) { n.Spec.Connectors.Cost, n.Spec.Ration.Monthly = nil, "" }, ""},
		{"four cost sources", sources(costSource("a", nsShop), costSource("b", "payments"), costSource("c", "other"), costSource("d")), ""},
		{"five cost sources", sources(costSource("a", "ns-a"), costSource("b", "ns-b"), costSource("c", "ns-c"), costSource("d", "ns-d"), costSource("e")), "connectors.cost"},
		{"a cost connector twice", sources(costSource(connCost, nsShop), costSource(connCost, "payments")), wantDuplicate},
		{"a cost connector with a slash", sources(costSource("a/b")), wantPattern},
		{"two sources without namespaces", sources(costSource(connCost), costSource(connCostB)), wantOneOpen},
		{"one source without namespaces, one with", sources(costSource(connCost), costSource(connCostB, nsShop)), ""},
		{"a namespace in two sources", sources(costSource(connCost, nsShop, "payments"), costSource(connCostB, "payments")), wantOneSource},
		{"a namespace twice in one source", sources(costSource(connCost, nsShop, nsShop)), wantDuplicate},
		{"a source's namespace outside the scope", sources(costSource(connCost, "elsewhere")), ""},
		{"a source's namespace not a DNS label", sources(costSource(connCost, "Shop")), wantPattern},
		{"a source with 64 namespaces", sources(costSource(connCost, namespaces(64)...)), ""},
		{"a source with 65 namespaces", sources(costSource(connCost, namespaces(65)...)), wantNamespace},
		{"two cluster ids", sources(costSource(connCost, nsShop), v1alpha1.NutriCostSource{Connector: connCostB, ClusterID: "west"}), wantOneClusterID},
		{"no cluster id", clusterID(""), keyClusterID},
		{"a cluster id of every character allowed", clusterID("Prod_eu-1.West"), ""},
		{"a cluster id with a quote", clusterID(`a"b`), wantPattern},
		{"a cluster id at 63", clusterID(v1alpha1.CostClusterID(strings.Repeat("c", 63))), ""},
		{"a cluster id past 63", clusterID(v1alpha1.CostClusterID(strings.Repeat("c", 64))), wantTooLong},

		{"a schedule of none", schedule("none"), ""},
		{"a schedule of None", schedule("None"), "no planned review is written 'none'"},
		{"a schedule with a time zone", schedule("CRON_TZ=Europe/Paris 0 6 * * 1"), v1alpha1.MessageScheduleUTC},
		{"a window of 30m", window(30 * time.Minute), ""},
		{"a window under 30m", window(30*time.Minute - time.Second), wantWindow},
		{"a window of 720h", window(720 * time.Hour), ""},
		{"a window past 720h", window(720*time.Hour + time.Second), wantWindow},
		{"a deadline of zero", timeout(0), wantNutriTimeout},
		{"a deadline of 2h", timeout(2 * time.Hour), ""},
		{"a deadline past 2h", timeout(2*time.Hour + time.Second), wantNutriTimeout},
		{"headroom 0", func(n nutri) { n.Spec.Review.Headroom = new(int32(0)) }, ""},
		{"headroom 100", func(n nutri) { n.Spec.Review.Headroom = new(int32(100)) }, ""},
		{"headroom 101", func(n nutri) { n.Spec.Review.Headroom = new(int32(101)) }, "headroom"},
		{"headroom below zero", func(n nutri) { n.Spec.Review.Headroom = new(int32(-1)) }, "headroom"},
		{"thresholds of zero", thresholds("0", "0"), ""},
		{"a CPU threshold below zero", thresholds("-100m", ""), wantThreshold},
		{"a memory threshold below zero", thresholds("", "-1Mi"), wantThreshold},
		{"a CPU threshold that is no quantity", thresholds("much", ""), wantThreshold},
		{"a memory threshold that is no quantity", thresholds("", "1 GiB"), wantThreshold},
		{"a relative threshold of 100", func(n nutri) { n.Spec.Review.Thresholds.Relative = new(int32(100)) }, ""},
		{"a relative threshold past 100", func(n nutri) { n.Spec.Review.Thresholds.Relative = new(int32(101)) }, "relative"},
		{"another currency", func(n nutri) { n.Spec.Currency = "EUR" }, ""},
		{"a currency in lower case", func(n nutri) { n.Spec.Currency = "eur" }, wantPattern},
		{"a currency of four letters", func(n nutri) { n.Spec.Currency = "EURO" }, "currency"},

		{"no ration", func(n nutri) { n.Spec.Ration = nil }, ""},
		{"an empty ration", func(n nutri) { n.Spec.Ration = &v1alpha1.NutriRation{} }, "a ration states resources, monthly or both"},
		{"a ration in money only", func(n nutri) { n.Spec.Ration.Resources = nil }, ""},
		{"a ration in money without a cost source", sources(), wantMoneySource},
		{"a ration of CPU only", ration(&v1alpha1.RationResources{CPU: "500m"}), ""},
		{"a ration of memory only", ration(&v1alpha1.RationResources{Memory: "1Gi"}), ""},
		{"a ration of storage only", ration(&v1alpha1.RationResources{Storage: "1Ti"}), ""},
		{"a ration of no resource", ration(&v1alpha1.RationResources{}), "ration.resources states cpu, memory or storage"},
		{"a ration of zero CPU", ration(&v1alpha1.RationResources{CPU: "0"}), wantRationLine},
		{"a ration of memory below zero", ration(&v1alpha1.RationResources{Memory: "-1Gi"}), wantRationLine},
		{"a ration of storage that is no quantity", ration(&v1alpha1.RationResources{Storage: "1 TB"}), wantRationLine},
		{"a monthly ration with six decimals", monthly("0.000001"), ""},
		{"a monthly ration with seven decimals", monthly("1.0000001"), wantMonthly},
		{"a monthly ration of 0", monthly("0"), wantMonthlyZero},
		{"a monthly ration of 00.00", monthly("00.00"), wantMonthlyZero},
		{"a monthly ration below zero", monthly("-5"), wantMonthly},
		{"a monthly ration with a currency", monthly("4000 USD"), wantMonthly},

		{"an empty contentTools", func(n nutri) { n.Spec.ContentTools = []string{} }, ""},
		{"a content tool", func(n nutri) { n.Spec.ContentTools = []string{toolPodsLog} }, "the Nutri takes no contentTools"},
		{"report destinations at 253", func(n nutri) {
			n.Spec.Report = v1alpha1.ReportDestinations{Apprentice: strings.Repeat("d", 253), Practitioner: strings.Repeat("d", 253)}
		}, ""},
		{"an apprentice destination past 253", func(n nutri) { n.Spec.Report.Apprentice = strings.Repeat("d", 254) }, wantDestination},
		{"a practitioner destination past 253", func(n nutri) { n.Spec.Report.Practitioner = strings.Repeat("d", 254) }, wantDestination},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := nutriFixture()
			tt.mutate(n)
			checkError(t, create(t, n), tt.want)
		})
	}
}

// What a typed object cannot send: a window in days, an empty list of
// namespaces, a quantity written as a number.
func TestNutriValidationAsWritten(t *testing.T) {
	type object = map[string]any
	source := object{keyConnector: connCost, keyClusterID: clusterDefault}
	for _, tc := range []struct {
		name string
		set  func(spec object)
		want string
	}{
		{"a window of a week in hours", func(s object) { s["review"] = object{keyWindow: "168h"} }, ""},
		{"a window of a week in days", func(s object) { s["review"] = object{keyWindow: "7d"} }, "a week is 168h, not 7d"},
		{"a window that is no duration", func(s object) { s["review"] = object{keyWindow: "a week"} }, "a week is 168h, not 7d"},
		{"a window in milliseconds", func(s object) { s["review"] = object{keyWindow: "3600000ms"} }, wantWindow},
		{"a source with an empty list of namespaces", func(s object) {
			s["connectors"].(object)["cost"] = []any{object{keyConnector: connCost, keyClusterID: clusterDefault, "namespaces": []any{}}}
		}, wantNamespace},
		{"a source with its namespaces unset", func(s object) { s["connectors"].(object)["cost"] = []any{source} }, ""},
		{"a ration's CPU as a number", func(s object) { s["ration"] = object{"resources": object{"cpu": 40}} }, "must be of type string"},
		{"a ration's CPU as a string", func(s object) { s["ration"] = object{"resources": object{"cpu": "40"}} }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := nutriFixture()
			n.TypeMeta = metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: v1alpha1.KindTakeCareNutri}
			doc, err := runtime.DefaultUnstructuredConverter.ToUnstructured(n)
			if err != nil {
				t.Fatal(err)
			}
			tc.set(doc["spec"].(object))
			checkError(t, createRaw(t, doc), tc.want)
		})
	}
}

// The defaults the spec states, as the API server writes them.
func TestNutriDefaults(t *testing.T) {
	n := nutriFixture()
	if err := create(t, n); err != nil {
		t.Fatal(err)
	}
	var got v1alpha1.TakeCareNutri
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(n), &got); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got.Spec.Review)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"window":"168h0m0s","timeout":"15m0s","headroom":20,"thresholds":{"cpu":"100m","memory":"128Mi","relative":30}}`; string(raw) != want {
		t.Errorf("review = %s\nwant %s", raw, want)
	}
	if got.Spec.Level != v1alpha1.LevelApprentice || got.Spec.Schedule != "0 6 * * 1" || got.Spec.Currency != currencyUSD {
		t.Errorf("level %q, schedule %q, currency %q: want Apprentice, 0 6 * * 1, USD", got.Spec.Level, got.Spec.Schedule, got.Spec.Currency)
	}
}

// longestNutri fills a Nutri's lists and names at their bounds.
func longestNutri() *v1alpha1.TakeCareNutri {
	long := func(prefix string, i, n int) string { return padded(fmt.Sprintf("%s%03d", prefix, i), n) }
	slot := func() []string {
		out := make([]string, 16)
		for i := range out {
			out[i] = long("c", i, 253)
		}
		return out
	}
	n := nutriFixture()
	n.Name = padded(n.Name, v1alpha1.MaxNutriName)
	n.Spec.Scope = v1alpha1.Scope{}
	for i := range v1alpha1.MaxNutriNamespaces {
		n.Spec.Scope.Namespaces = append(n.Spec.Scope.Namespaces, v1alpha1.Namespace(long("n", i, 63)))
	}
	for i := range 200 {
		n.Spec.Scope.Entities = append(n.Spec.Scope.Entities, v1alpha1.EntityKey(long("compute/e", i, 253)))
	}
	n.Spec.Connectors = v1alpha1.NutriConnectors{Cluster: slot(), Knowledge: slot(), Metrics: long("c", 0, 253), Map: long("c", 0, 253), Report: long("c", 0, 253)}
	for i := range v1alpha1.MaxCostSources {
		s := v1alpha1.NutriCostSource{Connector: long("o", i, 253), ClusterID: v1alpha1.CostClusterID(strings.Repeat("c", 63))}
		for j := range v1alpha1.MaxNutriNamespaces {
			s.Namespaces = append(s.Namespaces, v1alpha1.Namespace(long("n", i*v1alpha1.MaxNutriNamespaces+j, 63)))
		}
		n.Spec.Connectors.Cost = append(n.Spec.Connectors.Cost, s)
	}
	n.Spec.Report = v1alpha1.ReportDestinations{Apprentice: strings.Repeat("d", 253), Practitioner: strings.Repeat("d", 253)}
	n.Spec.Ration.Monthly = strings.Repeat("9", 32)
	return n
}

// A Nutri with every list at its bound passes its CEL rules within the API
// server's cost budget, and a fault in the last namespace of the last
// source is still found.
func TestNutriAtItsBounds(t *testing.T) {
	checkError(t, create(t, longestNutri()), "")
	n := longestNutri()
	last := n.Spec.Connectors.Cost[v1alpha1.MaxCostSources-1].Namespaces
	last[len(last)-1] = n.Spec.Connectors.Cost[0].Namespaces[v1alpha1.MaxNutriNamespaces-1]
	checkError(t, create(t, n), wantOneSource)
}

// A connector of type cost, by URL, with its read tools declared; as every
// type but report, it may be one of several.
func TestCostConnectorType(t *testing.T) {
	connector := func(types ...v1alpha1.ConnectorType) *v1alpha1.TakeCareConnector {
		return &v1alpha1.TakeCareConnector{
			Name: uniqueName(connCost), Namespace: testNamespace,
			Spec: v1alpha1.TakeCareConnectorSpec{
				Types: types,
				MCP:   v1alpha1.MCPSpec{URL: "http://opencost.opencost.svc:8081"},
				Tools: []v1alpha1.ToolOverride{{Name: "get_allocation_costs", Class: v1alpha1.ToolRead}},
			},
		}
	}
	checkError(t, create(t, connector(v1alpha1.ConnectorCost)), "")
	checkError(t, create(t, connector("costs")), "spec.types")
	checkError(t, create(t, connector(v1alpha1.ConnectorCost, v1alpha1.ConnectorReport)), "a report connector has no other type")
}

func costReviewFixture() *v1alpha1.TakeCareCostReview {
	return &v1alpha1.TakeCareCostReview{
		Name: uniqueName("costreview"), Namespace: testNamespace,
		Spec: v1alpha1.TakeCareCostReviewSpec{
			NutriRef: v1alpha1.NutriRef{Kind: v1alpha1.KindTakeCareNutri, Name: nutriNamed},
			Trigger:  v1alpha1.CostReviewTriggerSchedule, Window: duration(168 * time.Hour), Level: v1alpha1.LevelApprentice,
		},
	}
}

func TestCostReviewValidation(t *testing.T) {
	type review = *v1alpha1.TakeCareCostReview
	for _, tt := range []struct {
		name   string
		mutate func(review)
		want   string
	}{
		{"a planned review", func(review) {}, ""},
		{"by hand, the reference only", func(r review) { r.Spec = v1alpha1.TakeCareCostReviewSpec{NutriRef: r.Spec.NutriRef} }, ""},
		{"a trigger outside the list", func(r review) { r.Spec.Trigger = "Alert" }, "trigger: Unsupported value"},
		{caseUnknownLevel, func(r review) { r.Spec.Level = badLevel }, wantLevel},
		{"another role's kind", func(r review) { r.Spec.NutriRef.Kind = v1alpha1.KindTakeCareCoach }, wantKind},
		{"no Nutri's name", func(r review) { r.Spec.NutriRef.Name = "" }, "nutriRef.name"},
		{"a Nutri's name at 47", func(r review) { r.Spec.NutriRef.Name = padded("n", v1alpha1.MaxNutriName) }, ""},
		{"a Nutri's name past 47", func(r review) { r.Spec.NutriRef.Name = padded("n", v1alpha1.MaxNutriName+1) }, wantTooLong},
		{"a Nutri's name with a dot", func(r review) { r.Spec.NutriRef.Name = "nutri.shop" }, wantPattern},
		{"a window of 30m", func(r review) { r.Spec.Window = duration(30 * time.Minute) }, ""},
		{"a window under 30m", func(r review) { r.Spec.Window = duration(time.Minute) }, wantWindow},
		{"a window past 720h", func(r review) { r.Spec.Window = duration(721 * time.Hour) }, wantWindow},
		{caseNameAtBound, func(r review) { r.Name = padded(r.Name, v1alpha1.MaxCostReviewName) }, ""},
		{caseNamePastBound, func(r review) { r.Name = padded(r.Name, v1alpha1.MaxCostReviewName+1) }, v1alpha1.MessageCostReviewName},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := costReviewFixture()
			tt.mutate(r)
			checkError(t, create(t, r), tt.want)
		})
	}

	r := costReviewFixture()
	r.Spec.Trigger = ""
	checkError(t, create(t, r), "")
	if r.Spec.Trigger != v1alpha1.CostReviewTriggerOnDemand {
		t.Errorf("trigger = %q by default, want OnDemand", r.Spec.Trigger)
	}
	r.Spec.Silent = true
	checkError(t, k8sClient.Update(context.Background(), r), "the spec of a cost review is immutable")
}

// pricedStatus is the record of spec 20 §4's example.
func pricedStatus() v1alpha1.TakeCareCostReviewStatus {
	qty := func(s string) *resource.Quantity { q := resource.MustParse(s); return &q }
	return v1alpha1.TakeCareCostReviewStatus{
		Phase: v1alpha1.RunCompleted, EvaluatedAt: ptrAt("2026-12-07T06:00:12Z"),
		Window:        &v1alpha1.CostReviewWindow{Start: at("2026-11-30T06:00:00Z"), End: at("2026-12-07T06:00:00Z"), Covered: new(int32(98))},
		SendContextID: "5b0c1c5e-context",
		MetricsRoute:  &v1alpha1.MetricsRouteProof{Connector: connPrometheus, RuleDigest: ruleDigest, Verdict: v1alpha1.MetricsRouteProven, CheckedAt: at("2026-12-07T06:00:02Z")},
		CostRoutes:    []v1alpha1.CostRouteProof{{Connector: connCost, RuleDigest: ruleDigest, Verdict: v1alpha1.MetricsRouteLetThrough, CheckedAt: at("2026-12-07T06:00:03Z")}},
		Pricing:       v1alpha1.CostPriced,
		CostSources:   []v1alpha1.CostSourceUse{{Connector: connCost, ClusterID: clusterDefault, Namespaces: []v1alpha1.Namespace{nsShop}}},
		Totals: []v1alpha1.CostTotal{
			{Resource: v1alpha1.CostLineCPU, Requested: "38.5", Used: "9.1", Unit: "cores", MonthlyCost: "871.15"},
			{Resource: v1alpha1.CostLineMemory, Requested: "142", Used: "61", Unit: "GiB", MonthlyCost: "414.64"},
			{Resource: v1alpha1.CostLineStorage, Requested: "900", Unit: "GiB", MonthlyCost: "96.00"},
			{Resource: v1alpha1.CostLineOther, MonthlyCost: "-54.75"},
		},
		MonthlyCost: "1327.04",
		Savings: &v1alpha1.CostSavings{
			Resources: v1alpha1.CostQuantities{CPU: "12.4", Memory: "38", Storage: "0"},
			Monthly:   "512.30", Currency: currencyUSD, MonthlyIncomplete: new(false), Label: "512.30 USD/mo",
		},
		Ration: &v1alpha1.CostRation{Label: "96% cpu", Lines: []v1alpha1.CostRationLine{
			{Line: v1alpha1.CostLineCPU, Ration: "40", Total: "38.5", Used: new(int64(96))},
			{Line: v1alpha1.CostLineMonthly, Ration: "4000", Incomplete: true},
		}},
		Agents: []v1alpha1.CostAgent{{Role: v1alpha1.KindTakeCareMecano, Name: "ops", Tokens: 1840000, Cost: "4.12", Currency: currencyUSD}},
		Findings: []v1alpha1.CostFinding{{
			ID: "NUT-01/shop/Deployment/cart/app", Check: v1alpha1.CostCheckCPU, Reason: v1alpha1.CostCPURequestAboveUsage,
			Object:    v1alpha1.ObjectReference{Group: "apps", Kind: "Deployment", Namespace: nsShop, Name: "cart"},
			Container: "app", Replicas: new(int32(4)),
			Requested: &v1alpha1.CostAmounts{CPU: qty("2")}, Used: &v1alpha1.CostAmounts{CPU: qty("210m")},
			Recommended: &v1alpha1.CostRecommendation{CPU: qty("300m")}, UnitPrice: &v1alpha1.CostUnitPrice{CPUCoreHour: "0.0316"},
			Saving: &v1alpha1.CostSaving{Quantity: v1alpha1.CostWonBack{CPU: "6.8"}, Monthly: "155.24", Currency: currencyUSD},
			Floor:  v1alpha1.CostFloorNone, FirstSeen: ptrAt("2026-12-07T06:00:12Z"), Text: "cart reserves ten times what it uses.",
		}},
		FindingsTotal: new(int32(1)), Top: []string{"NUT-01/shop/Deployment/cart/app"}, Ignored: 2, Summary: "One workload to resize.",
		BlindSpots: []v1alpha1.CostBlindSpot{{Namespace: nsShop, Family: "requests", Reason: v1alpha1.CostBlindAnswerCut}},
		Published:  &v1alpha1.Publication{Connector: connReport, Destination: destReview, OK: true},
	}
}

// unpriced makes of the example the record of a Nutri with no cost source:
// quantities, and no money field (spec 20 §4).
func unpriced(s *v1alpha1.TakeCareCostReviewStatus) {
	s.Pricing, s.CostSources, s.CostRoutes, s.MonthlyCost = v1alpha1.CostNoSource, nil, nil, ""
	s.Totals = s.Totals[:3]
	for i := range s.Totals {
		s.Totals[i].MonthlyCost = ""
	}
	s.Savings.Monthly, s.Savings.Currency, s.Savings.MonthlyIncomplete, s.Savings.Label = "", "", nil, "12.4 CPU, 38Gi"
	s.Ration.Lines = s.Ration.Lines[:1]
	for i := range s.Findings {
		s.Findings[i].UnitPrice, s.Findings[i].Saving.Monthly, s.Findings[i].Saving.Currency = nil, "", ""
	}
}

// Every reason the Coach gives for a floor it does not know can be written
// on a finding, and CoachNotReconciled beside them.
func TestCostFloorReasonsTakeTheCoachs(t *testing.T) {
	r := costReviewFixture()
	if err := create(t, r); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []v1alpha1.FloorIncompleteReason{v1alpha1.FloorNotReviewed, v1alpha1.FloorPeakChanged,
		v1alpha1.FloorProjectionBlind, v1alpha1.FloorTooLarge, v1alpha1.FloorProjectionByReplicas} {
		r.Status = pricedStatus()
		r.Status.Findings[0].FloorReason = v1alpha1.CostFloorReason(reason)
		if err := k8sClient.Status().Update(context.Background(), r); err != nil {
			t.Errorf("%s: %v", reason, err)
		}
	}
}

func TestCostReviewStatusValidation(t *testing.T) {
	type status = *v1alpha1.TakeCareCostReviewStatus
	rationLine := func(l v1alpha1.CostRationLine) func(status) {
		return func(s status) { s.Ration.Lines = []v1alpha1.CostRationLine{l} }
	}
	for _, tt := range []struct {
		name   string
		mutate func(status)
		want   string
	}{
		{"the spec's example", func(status) {}, ""},
		{"no cost source", unpriced, ""},
		{"a coverage not measured", func(s status) { s.Window.Covered = nil }, ""},
		{"a coverage of zero", func(s status) { s.Window.Covered = new(int32(0)) }, ""},
		{"a phase of another run", func(s status) { s.Phase = "Diagnosing" }, "phase"},
		{"a pricing outside the list", func(s status) { s.Pricing = "Free" }, "pricing"},
		{"a window covered past 100", func(s status) { s.Window.Covered = new(int32(101)) }, "covered"},
		{"a figure with seven decimals", func(s status) { s.MonthlyCost = "1.0000001" }, wantPattern},
		{"a figure with a unit", func(s status) { s.Totals[0].Requested = "38 cores" }, wantPattern},
		{"a total twice", func(s status) { s.Totals[1].Resource = v1alpha1.CostLineCPU }, wantDuplicate},
		{"a total of another resource", func(s status) { s.Totals[0].Resource = v1alpha1.CostLineMonthly }, "resource"},
		{"a currency in lower case", func(s status) { s.Savings.Currency = "usd" }, wantPattern},
		{"a ration line neither known nor incomplete", rationLine(v1alpha1.CostRationLine{Line: v1alpha1.CostLineCPU, Ration: "40"}), wantRationNext},
		{"an incomplete line with a total", rationLine(v1alpha1.CostRationLine{Line: v1alpha1.CostLineCPU, Ration: "40", Total: "12", Incomplete: true}), wantRationNext},
		{"a total without its percent", rationLine(v1alpha1.CostRationLine{Line: v1alpha1.CostLineCPU, Ration: "40", Total: "12"}), wantRationNext},
		{"a ration line of other", rationLine(v1alpha1.CostRationLine{Line: v1alpha1.CostLineOther, Ration: "40", Incomplete: true}), "line"},
		{"an id past 253, shortened", func(s status) { s.Findings[0].ID = "NUT-01/0123456789abcdef" }, ""},
		{"an id of no check", func(s status) { s.Findings[0].ID = "cart" }, wantPattern},
		{"a check kept for later", func(s status) { s.Findings[0].Check = "NUT-06" }, "check"},
		{"a reason outside the list", func(s status) { s.Findings[0].Reason = "Big" }, "reason"},
		{"a floor outside the list", func(s status) { s.Findings[0].Floor = "Nutri" }, "floor"},
		{"the Coach's floor not known", func(s status) {
			f := &s.Findings[0]
			f.Recommended, f.Floor, f.FloorReason = nil, v1alpha1.CostFloorCoach, v1alpha1.CostFloorCoachNotReconciled
		}, ""},
		{"a floor's reason outside the list", func(s status) { s.Findings[0].FloorReason = "Coach" }, "floorReason"},
		{"a proof without a digest", func(s status) { s.MetricsRoute.RuleDigest = "" }, wantPattern},
		{"a cost route's proof of another digest", func(s status) { s.CostRoutes[0].RuleDigest = "sha256:abc" }, wantPattern},
		{"a cost route's verdict outside the list", func(s status) { s.CostRoutes[0].Verdict = "Open" }, "verdict"},
		{"a cost route twice", func(s status) { s.CostRoutes = repeated(s.CostRoutes[0], 2) }, wantDuplicate},
		{"past the cost routes' bound", func(s status) {
			s.CostRoutes = nil
			for i := range v1alpha1.MaxCostSources + 1 {
				s.CostRoutes = append(s.CostRoutes, v1alpha1.CostRouteProof{Connector: fmt.Sprintf("o%d", i), RuleDigest: ruleDigest, Verdict: v1alpha1.MetricsRouteProven, CheckedAt: at("2026-12-07T06:00:03Z")})
			}
		}, "status.costRoutes"},
		{"a send's context with a space", func(s status) { s.SendContextID = "a context" }, wantPattern},
		{"past the ten findings of the report", func(s status) { s.Top = repeated("NUT-01/a", 11) }, "status.top"},
		{"a text past 512", func(s status) { s.Findings[0].Text = strings.Repeat("t", 513) }, wantTooLong},
		{"a summary past 2048", func(s status) { s.Summary = strings.Repeat("s", 2049) }, wantTooLong},
		{"a blind spot outside the list", func(s status) { s.BlindSpots[0].Reason = "Unknown" }, "reason"},
		{"an agent of no role", func(s status) { s.Agents[0].Role = "Doc" }, wantPattern},
		{"past the findings' bound", func(s status) { s.Findings = repeated(s.Findings[0], v1alpha1.MaxCostFindings+1) }, "status.findings"},
		{"past the agents' bound", func(s status) { s.Agents = repeated(s.Agents[0], v1alpha1.MaxCostAgents+1) }, "status.agents"},
		{"past the blind spots' bound", func(s status) { s.BlindSpots = repeated(s.BlindSpots[0], v1alpha1.MaxCostBlindSpots+1) }, "status.blindSpots"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := costReviewFixture()
			if err := create(t, r); err != nil {
				t.Fatal(err)
			}
			r.Status = pricedStatus()
			tt.mutate(&r.Status)
			checkError(t, k8sClient.Status().Update(context.Background(), r), tt.want)
		})
	}
}

// A review at every bound of its lists and texts is taken by the API
// server and stays under 1.25 MiB, managedFields included. The free text
// is filled with the character JSON writes the longest.
func TestCostReviewStatusSizeAtItsBound(t *testing.T) {
	figure := v1alpha1.CostFigure(strings.Repeat("9", 32))
	ns := v1alpha1.Namespace(strings.Repeat("n", 63))
	qty := resource.MustParse("999999999999999Ki")
	amounts := &v1alpha1.CostAmounts{CPU: &qty, Memory: &qty, Storage: &qty}
	name := strings.Repeat("o", 253)

	r := costReviewFixture()
	r.Name = padded(r.Name, v1alpha1.MaxCostReviewName)
	r.Spec.NutriRef.Name = padded("n", v1alpha1.MaxNutriName)
	r.Spec.Silent = true
	lastApplied(t, r)
	if err := create(t, r); err != nil {
		t.Fatal(err)
	}
	st := pricedStatus()
	st.SendContextID = strings.Repeat("c", 64)
	proof := v1alpha1.MetricsRouteProof{Connector: name, RuleDigest: ruleDigest, Verdict: v1alpha1.MetricsRouteToolListRefused, CheckedAt: at("2026-12-07T06:00:02Z")}
	st.MetricsRoute = &proof
	st.CostSources, st.CostRoutes = nil, nil
	for i := range v1alpha1.MaxCostSources {
		st.CostSources = append(st.CostSources, v1alpha1.CostSourceUse{
			Connector: padded(fmt.Sprintf("o%d", i), 253), ClusterID: v1alpha1.CostClusterID(strings.Repeat("c", 63)),
			Namespaces: repeated(ns, v1alpha1.MaxNutriNamespaces), Ignored: repeated(ns, v1alpha1.MaxNutriNamespaces),
		})
		st.CostRoutes = append(st.CostRoutes, v1alpha1.CostRouteProof{Connector: padded(fmt.Sprintf("o%d", i), 253), RuleDigest: proof.RuleDigest, Verdict: proof.Verdict, CheckedAt: proof.CheckedAt})
	}
	st.Agents = repeated(v1alpha1.CostAgent{Role: "TakeCare" + strings.Repeat("R", 55), Name: name, Tokens: 1 << 62, Cost: figure, Currency: currencyUSD}, v1alpha1.MaxCostAgents)
	st.Findings = repeated(v1alpha1.CostFinding{
		ID: padded("NUT-02/", 253), Check: v1alpha1.CostCheckMemory, Reason: v1alpha1.CostMemoryRequestAboveUsage,
		Object:    v1alpha1.ObjectReference{Group: wide("", 253), Kind: wide("", 63), Namespace: wide("", 63), Name: wide("", 253)},
		Container: strings.Repeat("c", 63), Replicas: new(int32(1 << 30)),
		Requested: amounts, Used: amounts, Recommended: &v1alpha1.CostRecommendation{CPU: &qty, Memory: &qty, Replicas: new(int32(1 << 30))},
		UnitPrice: &v1alpha1.CostUnitPrice{CPUCoreHour: figure, MemoryGiBHour: figure},
		Saving:    &v1alpha1.CostSaving{Quantity: v1alpha1.CostWonBack{CPU: figure, Memory: figure, Storage: figure}, Monthly: figure, Currency: currencyUSD},
		Floor:     v1alpha1.CostFloorMinimum, FloorReason: v1alpha1.CostFloorReason(v1alpha1.FloorProjectionByReplicas), PeakWindow: true, FirstSeen: ptrAt("2026-12-07T06:00:12Z"), Text: wide("", 512),
	}, v1alpha1.MaxCostFindings)
	st.BlindSpots = repeated(v1alpha1.CostBlindSpot{Namespace: ns, Family: strings.Repeat("f", 63), Reason: v1alpha1.CostBlindContainerMetricsMissing}, v1alpha1.MaxCostBlindSpots)
	st.Top = repeated(wide("", 253), 10)
	st.AgentsOmitted, st.FindingsOmitted, st.BlindSpotsOmitted = 1<<30, 1<<30, 1<<30
	st.Summary = wide("", 2048)
	st.Savings.Label = wide("", 253)
	r.Status = st
	if err := k8sClient.Status().Update(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	var got v1alpha1.TakeCareCostReview
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(r), &got); err != nil {
		t.Fatal(err)
	}
	n := jsonSize(t, &got)
	t.Logf("a cost review at its bounds: %d bytes", n)
	if n > maxStoredBytes {
		t.Errorf("a cost review at its bounds is %d bytes, past %d", n, maxStoredBytes)
	}
}
