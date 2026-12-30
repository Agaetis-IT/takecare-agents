// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package demo

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/demo/corpus"
	"github.com/agaetis-it/takecare-agents/internal/demoapp"
)

func peakDemo() *v1alpha1.TakeCareDemo {
	d := testDemo()
	d.Spec.Scenario = corpus.ScenarioPeakCeiling
	d.Status.LastHandled.Incident = "7"
	return d
}

func named(objs []client.Object) []string {
	out := make([]string, 0, len(objs))
	for _, o := range objs {
		out = append(out, o.GetObjectKind().GroupVersionKind().Kind+"/"+o.GetName())
	}
	return out
}

// peak-ceiling adds its own objects to the three workloads' and changes
// four of them; the other scenarios have none of it, and one orders-api pod.
func TestPeakSceneryIsPeakCeilingsAlone(t *testing.T) {
	d, at := peakDemo(), time.Date(2027, 1, 5, 8, 3, 0, 0, time.UTC)
	healthy, broken := scenery(d, image, "", at), scenery(d, image, corpus.ScenarioPeakCeiling, at)
	want := []string{"Deployment/checkout-api", "Service/checkout-api", "HorizontalPodAutoscaler/checkout-api",
		"PodDisruptionBudget/checkout-api", "PodDisruptionBudget/orders-api", "ResourceQuota/demo-apps"}
	if got := named(healthy)[8:]; !slices.Equal(got, want) {
		t.Errorf("the peak's scenery %v, want %v", got, want)
	}
	var changed []string
	for i := range broken {
		if !reflect.DeepEqual(broken[i], healthy[i]) {
			changed = append(changed, named(broken)[i])
		}
	}
	if want := []string{"Deployment/checkout-api", "HorizontalPodAutoscaler/checkout-api", "PodDisruptionBudget/orders-api", "ResourceQuota/demo-apps"}; !slices.Equal(changed, want) {
		t.Errorf("the incident changes %v, want %v", changed, want)
	}
	for _, scenario := range corpus.Scenarios {
		d.Spec.Scenario = scenario
		objs := scenery(d, image, scenario, at)
		if len(objs) != 8 || *deployments(objs)[1].Spec.Replicas != 1 {
			t.Errorf("%s: %v, %d orders-api pods", scenario, named(objs), *deployments(objs)[1].Spec.Replicas)
		}
	}
}

const envMode, envService = "MODE", "SERVICE"

// The figures spec 19 §13 gives for each ground.
func TestPeakFigures(t *testing.T) {
	at := time.Date(2027, 1, 5, 8, 3, 0, 0, time.UTC)
	for _, tc := range []struct {
		incident     bool
		maxPods      int32
		orders, pods string
		cpu          string
		env          map[string]string
	}{
		{false, 10, "1", "16", "1200m", map[string]string{envMode: demoapp.ModeLoad, envService: "checkout-api", "CPU_MILLICORES": "44"}},
		{true, 3, "2", "8", "480m", map[string]string{envMode: demoapp.ModeLoad, envService: "checkout-api", "CPU_MILLICORES": "44", "CPU_PEAK_MILLICORES": "90",
			"PEAK_FROM": "2027-01-05T08:15:00Z", "PEAK_TO": "2027-01-05T08:30:00Z"}},
	} {
		objs := peakScenery(peakDemo(), image, tc.incident, at)
		dep, _ := objs[0].(*appsv1.Deployment)
		hpa, _ := objs[2].(*autoscalingv2.HorizontalPodAutoscaler)
		own, _ := objs[3].(*policyv1.PodDisruptionBudget)
		orders, _ := objs[4].(*policyv1.PodDisruptionBudget)
		quota, _ := objs[5].(*corev1.ResourceQuota)
		c := dep.Spec.Template.Spec.Containers[0]
		if dep.Spec.Replicas != nil {
			t.Errorf("incident %v: checkout-api sets %d replicas, the autoscaler's", tc.incident, *dep.Spec.Replicas)
		}
		if got := env(c); !reflect.DeepEqual(got, tc.env) {
			t.Errorf("incident %v: env %v, want %v", tc.incident, got, tc.env)
		}
		if c.Resources.Requests.Cpu().String() != "100m" || !c.Resources.Limits.Cpu().IsZero() {
			t.Errorf("incident %v: resources %+v", tc.incident, c.Resources)
		}
		if *hpa.Spec.MinReplicas != 2 || hpa.Spec.MaxReplicas != tc.maxPods || *hpa.Spec.Metrics[0].Resource.Target.AverageUtilization != 50 {
			t.Errorf("incident %v: autoscaler %+v", tc.incident, hpa.Spec)
		}
		if own.Spec.MaxUnavailable.String() != "1" || orders.Spec.MinAvailable.String() != tc.orders {
			t.Errorf("incident %v: budgets %+v %+v", tc.incident, own.Spec, orders.Spec)
		}
		if quota.Spec.Hard.Pods().String() != tc.pods || !quota.Spec.Hard[corev1.ResourceRequestsCPU].Equal(resource.MustParse(tc.cpu)) {
			t.Errorf("incident %v: quota %v", tc.incident, quota.Spec.Hard)
		}
	}
}

// No alert starts the scenario: it has an injection and no alert window.
func TestPeakHasNoAlertWindow(t *testing.T) {
	if _, _, err := AlertWindow(corpus.ScenarioPeakCeiling, time.Minute); err == nil {
		t.Error("peak-ceiling has an alert window")
	}
	got, err := Injection(corpus.ScenarioPeakCeiling)
	if err != nil || len(got) != 5 {
		t.Errorf("injection %v, %v", got, err)
	}
}

// The scenery under the operator's own Role: it comes with the scenario,
// carries one peak that never moves through the incident, is written again
// when it drifts, and goes with the scenario, but for what is not the
// demo's.
func TestPeakSceneryLifecycle(t *testing.T) {
	t.Parallel()
	f := start(t, nil)
	theirs := &corev1.Service{Name: checkoutName, Namespace: appNS}
	theirs.Spec.Ports = []corev1.ServicePort{{Port: 80}}
	if err := f.c.Create(f.ctx, theirs); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Create(f.ctx, testDemo()); err != nil {
		t.Fatal(err)
	}
	f.rollOutHealthy(time.Now())
	f.eventually("phase Ready", func() bool { return f.demo().Status.Phase == v1alpha1.DemoReady })
	if err := f.c.Get(f.ctx, client.ObjectKeyFromObject(theirs), theirs); err != nil {
		t.Fatalf("a Service that is not the demo's was removed: %v", err)
	}
	if err := f.c.Delete(f.ctx, theirs); err != nil {
		t.Fatal(err)
	}

	// With a reset, as make demo-scenario does: without one, the demo is
	// Degraded until its rollouts end, and looked at every 30 s only.
	f.play(corpus.ScenarioPeakCeiling)
	f.annotate(v1alpha1.AnnotationReset, "1")
	quota := func(want string) func() bool {
		return func() bool {
			var q corev1.ResourceQuota
			return f.c.Get(f.ctx, client.ObjectKey{Namespace: appNS, Name: quotaName}, &q) == nil && q.Spec.Hard.Pods().String() == want
		}
	}
	f.eventually("the ground with room", quota("16"))
	f.scale(2)
	f.rollOutHealthy(time.Now())
	f.rollOutWorkload(checkoutName, demoapp.ModeLoad, "", time.Now())
	f.eventually("phase Ready with checkout-api on two pods", func() bool { return f.demo().Status.Phase == v1alpha1.DemoReady })

	f.annotate(v1alpha1.AnnotationIncident, "1")
	f.eventually("the ceiling", quota("8"))
	f.eventually("the incident starting until the new pods run", func() bool {
		c := ready(f.demo())
		return c != nil && c.Reason == ReasonIncidentStarting
	})
	f.rollOutWorkload(checkoutName, demoapp.ModeLoad, "1", time.Now().Add(-time.Hour))
	f.eventually("the incident started", func() bool { return f.demo().Status.IncidentStartedAt != nil })
	if d := f.demo(); d.Status.ExpectedAlertWindow != nil || time.Since(d.Status.IncidentStartedAt.Time) > time.Minute {
		t.Errorf("window %v, started %v: want none, and now", d.Status.ExpectedAlertWindow, d.Status.IncidentStartedAt)
	}
	from := env(f.deployment(checkoutName).Spec.Template.Spec.Containers[0])[envPeakFrom]
	at, err := time.Parse(time.RFC3339, from)
	if lead := time.Until(at); err != nil || lead < peakLead-time.Minute || lead > peakLead+time.Minute {
		t.Errorf("the peak starts at %q, in %s", from, lead)
	}

	// Moved again until it is told: a reconcile in progress may write it
	// back after its comparison.
	f.eventually("the autoscaler's drift told", func() bool {
		var hpa autoscalingv2.HorizontalPodAutoscaler
		if err := f.c.Get(f.ctx, client.ObjectKey{Namespace: appNS, Name: checkoutName}, &hpa); err != nil {
			t.Fatal(err)
		}
		if hpa.Spec.MaxReplicas == 3 && len(f.driftEvents()) == 0 {
			hpa.Spec.MaxReplicas = 9
			if err := f.c.Update(f.ctx, &hpa); client.IgnoreNotFound(err) != nil && !apierrors.IsConflict(err) {
				t.Fatal(err)
			}
			f.poke()
		}
		return hpa.Spec.MaxReplicas == 3 && len(f.driftEvents()) > 0
	})
	for _, m := range f.driftEvents() {
		if !strings.HasSuffix(m, ": HorizontalPodAutoscaler checkout-api differs from what the phase writes") {
			t.Errorf("another drift told: %s", m)
		}
	}
	if got := env(f.deployment(checkoutName).Spec.Template.Spec.Containers[0])[envPeakFrom]; got != from {
		t.Errorf("the peak moved from %s to %s during the incident", from, got)
	}

	f.play(corpus.ScenarioProxyTimeout)
	f.eventually("the peak's scenery gone, one orders-api pod", func() bool {
		return len(f.peakObjects()) == 0 && *f.deployment(ordersName).Spec.Replicas == 1
	})
	f.play(corpus.ScenarioPeakCeiling)
	f.eventually("the peak's scenery back", func() bool { return len(f.peakObjects()) == 6 })
	if err := f.c.Delete(f.ctx, f.demo()); err != nil {
		t.Fatal(err)
	}
	f.eventually("everything gone with the demo", func() bool { return len(f.peakObjects()) == 0 && f.workloadsGone() })
}

// An object of the peak's that somebody else made is theirs: it is neither
// taken over nor deleted, and SceneryReady names it, whatever the demo does.
// Nothing else of the peak is written beside it: the demo's autoscaler would
// scale a checkout-api that is not the demo's.
func TestPeakLeavesWhatIsNotTheDemos(t *testing.T) {
	t.Parallel()
	f := start(t, nil)
	theirs := &corev1.ResourceQuota{Name: quotaName, Namespace: appNS}
	theirs.Spec.Hard = corev1.ResourceList{corev1.ResourcePods: resource.MustParse("40")}
	if err := f.c.Create(f.ctx, theirs); err != nil {
		t.Fatal(err)
	}
	untouched := func(when string) {
		t.Helper()
		var q corev1.ResourceQuota
		if err := f.c.Get(f.ctx, client.ObjectKeyFromObject(theirs), &q); err != nil {
			t.Fatalf("%s, the quota that is not the demo's: %v", when, err)
		}
		if q.UID != theirs.UID || q.Spec.Hard.Pods().String() != "40" || len(q.Labels) != 0 || !q.DeletionTimestamp.IsZero() {
			t.Fatalf("%s, the quota that is not the demo's changed: %+v", when, q)
		}
	}
	named := func() bool {
		c := meta.FindStatusCondition(f.demo().Status.Conditions, v1alpha1.ConditionSceneryReady)
		return c != nil && c.Status == metav1.ConditionFalse && strings.Contains(c.Message, "ResourceQuota demo-apps/demo-apps is not the demo's")
	}
	if err := f.c.Create(f.ctx, testDemo()); err != nil {
		t.Fatal(err)
	}
	f.rollOutHealthy(time.Now())
	f.eventually("phase Ready", func() bool { return f.demo().Status.Phase == v1alpha1.DemoReady })

	f.play(corpus.ScenarioPeakCeiling)
	f.eventually("the quota named in SceneryReady", named)
	f.annotate(v1alpha1.AnnotationIncident, "1")
	f.eventually("the incident handled, the quota still named", func() bool { return f.demo().Status.LastHandled.Incident == "1" && named() })
	untouched("under peak-ceiling")
	if got := f.peakObjects(); len(got) != 1 {
		t.Errorf("the peak's objects beside a quota that is not the demo's: %v, want the quota alone", got)
	}

	f.play(corpus.ScenarioProxyTimeout)
	f.eventually("the quota no longer named", func() bool { return f.demo().Status.Scenario == corpus.ScenarioProxyTimeout && !named() })
	untouched("under another scenario")

	f.play(corpus.ScenarioPeakCeiling)
	f.eventually("the quota named again", named)
	if err := f.c.Delete(f.ctx, f.demo()); err != nil {
		t.Fatal(err)
	}
	f.eventually("the demo gone", func() bool {
		return apierrors.IsNotFound(f.c.Get(f.ctx, client.ObjectKey{Namespace: ns, Name: demoName}, &v1alpha1.TakeCareDemo{})) && f.workloadsGone()
	})
	untouched("after the demo")
}

// The peak read back from checkout-api is kept near the incident's start
// only: a far one would have the bench wait for it.
func TestPeakSinceIsBounded(t *testing.T) {
	started := time.Date(2027, 1, 5, 8, 3, 20, 0, time.UTC)
	minute := started.Truncate(time.Minute).Add(time.Minute)
	for name, tc := range map[string]struct {
		running bool          // the incident's start is in the status
		after   time.Duration // now, after the start
		from    string        // PEAK_FROM; "" without checkout-api
		want    time.Time
	}{
		"kept while the new pods start":     {false, 5 * time.Minute, "2027-01-05T08:16:00Z", minute},
		"kept hours later":                  {true, 5 * time.Hour, "2027-01-05T08:16:00Z", minute},
		"kept after a slow rollout":         {true, time.Hour, "2027-01-05T07:55:00Z", started.Truncate(time.Minute).Add(-20 * time.Minute)},
		"a year ahead":                      {true, time.Hour, "2028-01-05T08:16:00Z", minute},
		"an hour ahead, no start yet":       {false, 0, "2027-01-05T09:16:00Z", minute},
		"a day before":                      {true, time.Hour, "2027-01-04T08:16:00Z", minute},
		"not an instant":                    {true, time.Hour, "soon", minute},
		"checkout-api deleted, hours later": {true, 5 * time.Hour, "", minute},
	} {
		t.Run(name, func(t *testing.T) {
			d := peakDemo()
			if tc.running {
				d.Status.IncidentStartedAt = &metav1.Time{Time: started}
			}
			b := fake.NewClientBuilder()
			if tc.from != "" {
				dep := checkoutDeployment(d, image, true, minute)
				for i, e := range dep.Spec.Template.Spec.Containers[0].Env {
					if e.Name == envPeakFrom {
						dep.Spec.Template.Spec.Containers[0].Env[i].Value = tc.from
					}
				}
				b = b.WithObjects(dep)
			}
			r := &Reconciler{Reader: b.Build(), Now: func() time.Time { return started.Add(tc.after) }}
			got, err := r.peakSince(t.Context(), d, true, false)
			if err != nil || !got.Equal(tc.want) {
				t.Errorf("the incident started at %v (%v), want %v", got, err, tc.want)
			}
		})
	}
}

func (f *fixture) play(scenario string) {
	f.t.Helper()
	patch := fmt.Sprintf(`{"spec":{"scenario":%q}}`, scenario)
	if err := f.c.Patch(f.ctx, f.demo(), client.RawPatch("application/merge-patch+json", []byte(patch))); err != nil {
		f.t.Fatal(err)
	}
}

// scale plays the autoscaler envtest lacks.
func (f *fixture) scale(n int32) {
	f.t.Helper()
	f.eventually(checkoutName, func() bool { return f.deployment(checkoutName) != nil })
	patch := fmt.Sprintf(`{"spec":{"replicas":%d}}`, n)
	if err := f.c.Patch(f.ctx, f.deployment(checkoutName), client.RawPatch("application/merge-patch+json", []byte(patch))); err != nil {
		f.t.Fatal(err)
	}
}

// peakObjects are the peak's objects there are.
func (f *fixture) peakObjects() []client.Object {
	f.t.Helper()
	var out []client.Object
	for _, o := range peakScenery(peakDemo(), image, false, time.Time{}) {
		err := f.c.Get(f.ctx, client.ObjectKeyFromObject(o), o)
		if err == nil {
			out = append(out, o)
		} else if client.IgnoreNotFound(err) != nil {
			f.t.Fatal(err)
		}
	}
	return out
}

func (f *fixture) driftEvents() []string {
	f.t.Helper()
	var events corev1.EventList
	if err := f.c.List(f.ctx, &events, client.InNamespace(ns)); err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, e := range events.Items {
		if e.Reason == ReasonSceneryDrift {
			out = append(out, e.Message)
		}
	}
	return out
}
