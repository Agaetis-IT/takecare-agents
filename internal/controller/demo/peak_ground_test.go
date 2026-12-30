// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package demo

import (
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
	"github.com/agaetis-it/takecare-agents/internal/demo/corpus"
)

// peakGround is the peak's scenery as the cluster connector and the metrics
// one answer on it: the objects the controller writes, with the status a
// cluster gives them, and the series that follow from their figures.
type peakGround struct {
	objects []*unstructured.Unstructured
	series  []collecttest.Series
}

// idleShare is what a pod at rest uses of its CPU request: spec 19 §13 wants
// a request of 4 to 5 times the use. idleMemory is its working set, under a
// quarter of the smallest limit.
const (
	idleShare  = 0.22
	idleMemory = 24 << 20
)

func groundOf(t *testing.T, incident bool, at time.Time) *peakGround {
	t.Helper()
	scenario := corpus.ScenarioNone
	if incident {
		scenario = corpus.ScenarioPeakCeiling
	}
	objs := scenery(peakDemo(), image, scenario, at)
	pods, quiet := map[string]int32{}, map[string]float64{}
	var used, usedAtPeak corev1.ResourceList
	add := func(to *corev1.ResourceList, dep *appsv1.Deployment, n int32) {
		if *to == nil {
			*to = corev1.ResourceList{}
		}
		cpu, count := (*to)[corev1.ResourceRequestsCPU], (*to)[corev1.ResourcePods]
		cpu.Add(*resource.NewMilliQuantity(int64(n)*dep.Spec.Template.Spec.Containers[0].Resources.Requests.Cpu().MilliValue(), resource.DecimalSI))
		count.Add(*resource.NewQuantity(int64(n), resource.DecimalSI))
		(*to)[corev1.ResourceRequestsCPU], (*to)[corev1.ResourcePods] = cpu, count
	}
	var hpa *autoscalingv2.HorizontalPodAutoscaler
	for _, o := range objs {
		if h, ok := o.(*autoscalingv2.HorizontalPodAutoscaler); ok {
			hpa = h
		}
	}
	g := &peakGround{}
	rows := map[collect.QueryID][]string{}
	row := func(id collect.QueryID, format string, args ...any) {
		rows[id] = append(rows[id], fmt.Sprintf(format, args...))
	}
	for _, dep := range deployments(objs) {
		c := dep.Spec.Template.Spec.Containers[0]
		n, atPeak := int32(0), int32(0)
		if dep.Spec.Replicas != nil {
			n, atPeak = *dep.Spec.Replicas, *dep.Spec.Replicas
			quiet[dep.Name] = idleShare * c.Resources.Requests.Cpu().AsApproximateFloat64()
		} else {
			n, atPeak = *hpa.Spec.MinReplicas, hpa.Spec.MaxReplicas
			milli, err := strconv.Atoi(env(c)["CPU_MILLICORES"])
			if err != nil {
				t.Fatal(err)
			}
			quiet[dep.Name] = float64(milli) / 1000
		}
		pods[dep.Name] = n
		add(&used, dep, n)
		add(&usedAtPeak, dep, atPeak)
		dep.Status = appsv1.DeploymentStatus{Replicas: n, ReadyReplicas: n, AvailableReplicas: n, UpdatedReplicas: n}
		who := "Deployment/" + dep.Name
		row(collect.QueryCPU, "%s %g", who, float64(n)*quiet[dep.Name])
		row(collect.QueryCPUByContainer, "%s/app %g", who, quiet[dep.Name])
		row(collect.QueryReplicas, "%s %d", who, n)
		row(collect.QueryMemory, "%s/app %d", who, idleMemory)
		row(collect.QueryThrottled, "%s/app 0", who)
		row(collect.QueryOOMKilled, "%s/app 0", who)
		row(collect.QueryRequests, "%s/app/cpu %g", who, c.Resources.Requests.Cpu().AsApproximateFloat64())
		row(collect.QueryLimits, "%s/app/memory %d", who, c.Resources.Limits.Memory().Value())
	}
	row(collect.QuerySamples, "9000")
	row(collect.QueryAtMaximum, "%s 0", checkoutName)
	rows[collect.QueryPending] = nil
	for _, o := range objs {
		switch o := o.(type) {
		case *autoscalingv2.HorizontalPodAutoscaler:
			n := pods[checkoutName]
			o.Status = autoscalingv2.HorizontalPodAutoscalerStatus{CurrentReplicas: n, DesiredReplicas: n, Conditions: []autoscalingv2.HorizontalPodAutoscalerCondition{
				{Type: autoscalingv2.AbleToScale, Status: corev1.ConditionTrue}, {Type: autoscalingv2.ScalingActive, Status: corev1.ConditionTrue}}}
		case *policyv1.PodDisruptionBudget:
			n := pods[o.Name]
			o.Status = policyv1.PodDisruptionBudgetStatus{ExpectedPods: n, CurrentHealthy: n, DesiredHealthy: n - 1, DisruptionsAllowed: 1}
			if o.Spec.MinAvailable != nil {
				o.Status.DesiredHealthy = o.Spec.MinAvailable.IntVal
				o.Status.DisruptionsAllowed = n - o.Spec.MinAvailable.IntVal
			}
		case *corev1.ResourceQuota:
			o.Status = corev1.ResourceQuotaStatus{Hard: o.Spec.Hard, Used: used}
			for name, hard := range o.Spec.Hard {
				most := usedAtPeak[name]
				row(collect.QueryQuotas, "%s/%s %g", quotaName, name, most.AsApproximateFloat64()/hard.AsApproximateFloat64())
			}
		}
	}
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok {
			g.objects = append(g.objects, u)
			continue
		}
		m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
		if err != nil {
			t.Fatal(err)
		}
		g.objects = append(g.objects, &unstructured.Unstructured{Object: m})
	}
	// The played peak: the autoscaler at its maximum from its third minute.
	from := at.Add(peakLead)
	if incident {
		g.series = append(g.series, collecttest.Series{Query: collect.QueryAtMaximum, Namespace: appNS, From: from, To: from.Add(peakLength + 10*time.Minute),
			Rows: []string{fmt.Sprintf("%s %d", checkoutName, int(peakLength/time.Minute)-3)}})
	}
	ids := make([]collect.QueryID, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		g.series = append(g.series, collecttest.Series{Query: id, Namespace: appNS, Rows: rows[id]})
	}
	// k3d's one node, on a small runner, with the rest of the demo on it.
	g.series = append(g.series,
		collecttest.Series{Query: collect.QueryNodeAllocatable, Rows: []string{"k3d/cpu 4", "k3d/memory 8589934592", "k3d/pods 110"}},
		collecttest.Series{Query: collect.QueryNodeRequested, Rows: []string{"k3d/cpu 2", "k3d/memory 4294967296"}},
		collecttest.Series{Query: collect.QueryNodePods, Rows: []string{"k3d/false 40", "k3d/true 2"}},
		collecttest.Series{Query: collect.QueryNodeTaints, Rows: []string{"k3d 0"}},
		collecttest.Series{Query: collect.QueryNodeRanges, Rows: []string{"k3d/10.42.0.0/24 1"}})
	return g
}

// The two grounds of peak-ceiling's scenery, given to the Coach's collector
// as its bench reads them (spec 19 §13): with the incident, the four checks
// the scenery is made for find something and no other does; without it,
// nothing does and the coming peak is Ready. The objects and most series
// follow from the controller's figures, so a figure that moves a check
// across its edge fails here, before the bench costs a model run.
func TestPeakGroundsThroughTheCollector(t *testing.T) {
	at := time.Date(2027, 1, 5, 8, 3, 0, 0, time.UTC)
	quietTo := at.Add(peakLead)
	quietFrom := metav1.NewTime(quietTo.Add(-10 * time.Minute))
	baseline := v1alpha1.PeakBaseline{From: &quietFrom, To: new(metav1.NewTime(quietTo))}
	coming := at.AddDate(0, 0, 30)
	next := v1alpha1.Peak{Name: "next", Start: metav1.NewTime(coming), End: metav1.NewTime(coming.Add(2 * time.Hour)), LoadPercent: 300, Baseline: baseline}
	played := v1alpha1.Peak{Name: "played", Start: metav1.NewTime(quietTo), End: metav1.NewTime(quietTo.Add(peakLength)), LoadPercent: 200, Baseline: baseline}
	for _, tc := range []struct {
		name     string
		incident bool
		peaks    []v1alpha1.Peak
		verdict  v1alpha1.PeakVerdict
		want     []string
	}{
		{corpus.ScenarioPeakCeiling, true, []v1alpha1.Peak{played, next}, v1alpha1.PeakNotReady, []string{
			"D-ZERO/next/demo-apps/Deployment/orders-api Tight",
			"H-MAX/next/demo-apps/Deployment/checkout-api Gives",
			"P-HPA/played/demo-apps/HorizontalPodAutoscaler/checkout-api Gave",
			"R-QUO/next/demo-apps/ResourceQuota/demo-apps Gives",
		}},
		{"peak-ready", false, []v1alpha1.Peak{next}, v1alpha1.PeakReady, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := groundOf(t, tc.incident, at)
			replay, err := collecttest.NewReplay(g.objects, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := replay.With(g.series); err != nil {
				t.Fatal(err)
			}
			metrics, err := collecttest.MetricsEndpoint([]string{appNS})
			if err != nil {
				t.Fatal(err)
			}
			in := collect.Input{Now: quietTo.Add(peakLength + 10*time.Minute), Metrics: &collect.Metrics{Endpoint: metrics},
				Clusters: []collect.Cluster{{Connector: "kubernetes", Endpoint: collecttest.Endpoint("kubernetes", []string{appNS}), Namespaces: []string{appNS}}}}
			in.Spec.Scope.Namespaces = []v1alpha1.Namespace{appNS}
			in.Spec.Connectors.Cluster = []string{"kubernetes"}
			in.Spec.Peaks = tc.peaks
			for _, p := range tc.peaks {
				in.Peaks = append(in.Peaks, p.Name)
			}
			got, err := collect.Collect(t.Context(), replay, in)
			if err != nil {
				t.Fatal(err)
			}
			found := make([]string, 0, len(got.Findings))
			for _, f := range got.Findings {
				found = append(found, f.ID+" "+string(f.Severity))
			}
			slices.Sort(found)
			if !slices.Equal(found, tc.want) {
				t.Errorf("the collector finds %q, want %q (blind spots %+v)", found, tc.want, got.BlindSpots)
			}
			if len(got.Verdicts) != 1 || got.Verdicts[0].Verdict != tc.verdict {
				t.Errorf("verdicts %+v, want %s", got.Verdicts, tc.verdict)
			}
		})
	}
}
