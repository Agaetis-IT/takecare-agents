// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package demo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/demo/corpus"
	"github.com/agaetis-it/takecare-agents/internal/demoapp"
)

// The scenery of peak-ceiling (spec 19 §13), the Coach's: checkout-api
// behind an autoscaler, the disruption budgets and the namespace's quota.
// It exists only while the demo plays that scenario: a quota would limit the
// rollouts the other scenarios are made of.
//
// Before the incident the ground holds three times the quiet load
// (peak-ready); the incident lowers the autoscaler's maximum and the quota,
// lets no orders-api pod go, and plays one peak. The figures keep every
// check of the Coach away from its edge: TestPeakGroundsThroughTheCollector
// gives both grounds to its collector.
const (
	checkoutName = "checkout-api"
	quotaName    = "demo-apps"
	// checkoutQuiet and checkoutPeak are a pod's CPU, in millicores, for a
	// request of 100: 44 % keeps the autoscaler, at 50 %, on two pods, and
	// 90 % asks it for more than its maximum.
	checkoutRequest = "100m"
	checkoutQuiet   = 44
	checkoutPeak    = 90
	checkoutMin     = 2
	checkoutTarget  = 50
	// peakLead is the way from the incident to the peak: two minutes for
	// the rollout, whose surge pod must not be read, then the quiet window.
	peakLead   = 12 * time.Minute
	peakLength = 15 * time.Minute
)

// playsPeak says whether the demo's scenario has the peak's scenery, its
// incident in progress or not.
func playsPeak(d *v1alpha1.TakeCareDemo) bool { return d.Spec.Scenario == corpus.ScenarioPeakCeiling }

// peakScenery is the scenery of peak-ceiling besides the three workloads;
// the incident started at at.
func peakScenery(d *v1alpha1.TakeCareDemo, image string, incident bool, at time.Time) []client.Object {
	maxPods, pods, cpu, orders := int32(10), "16", "1200m", 1
	if incident {
		maxPods, pods, cpu, orders = 3, "8", "480m", 2
	}
	allowed, kept := intstr.FromInt32(1), intstr.FromInt(orders)
	return []client.Object{
		checkoutDeployment(d, image, incident, at), service(d, checkoutName),
		&autoscalingv2.HorizontalPodAutoscaler{
			APIVersion: "autoscaling/v2", Kind: "HorizontalPodAutoscaler",
			Name: checkoutName, Namespace: string(d.Spec.AppNamespace), Labels: ownerLabels(d),
			Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
				ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Name: checkoutName},
				MinReplicas:    new(int32(checkoutMin)), MaxReplicas: maxPods,
				Metrics: []autoscalingv2.MetricSpec{{Type: autoscalingv2.ResourceMetricSourceType, Resource: &autoscalingv2.ResourceMetricSource{
					Name:   corev1.ResourceCPU,
					Target: autoscalingv2.MetricTarget{Type: autoscalingv2.UtilizationMetricType, AverageUtilization: new(int32(checkoutTarget))},
				}}},
			},
		},
		budget(d, checkoutName, policyv1.PodDisruptionBudgetSpec{MaxUnavailable: &allowed}),
		budget(d, ordersName, policyv1.PodDisruptionBudgetSpec{MinAvailable: &kept}),
		&corev1.ResourceQuota{
			APIVersion: "v1", Kind: "ResourceQuota",
			Name: quotaName, Namespace: string(d.Spec.AppNamespace), Labels: ownerLabels(d),
			Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
				corev1.ResourcePods: resource.MustParse(pods), corev1.ResourceRequestsCPU: resource.MustParse(cpu),
			}},
		},
	}
}

func budget(d *v1alpha1.TakeCareDemo, name string, spec policyv1.PodDisruptionBudgetSpec) *policyv1.PodDisruptionBudget {
	spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{labelApp: name}}
	return &policyv1.PodDisruptionBudget{
		APIVersion: "policy/v1", Kind: "PodDisruptionBudget",
		Name: name, Namespace: string(d.Spec.AppNamespace), Labels: ownerLabels(d), Spec: spec,
	}
}

// checkoutDeployment is checkout-api, its CPU use held at the quiet load
// and, in the incident, at the peak's between two instants every pod knows.
// Its replicas are the autoscaler's: the field is left out.
func checkoutDeployment(d *v1alpha1.TakeCareDemo, image string, incident bool, at time.Time) *appsv1.Deployment {
	env := []corev1.EnvVar{{Name: "CPU_MILLICORES", Value: strconv.Itoa(checkoutQuiet)}}
	if incident {
		from := at.UTC().Add(peakLead)
		env = append(env, corev1.EnvVar{Name: "CPU_PEAK_MILLICORES", Value: strconv.Itoa(checkoutPeak)},
			corev1.EnvVar{Name: envPeakFrom, Value: from.Format(time.RFC3339)},
			corev1.EnvVar{Name: "PEAK_TO", Value: from.Add(peakLength).Format(time.RFC3339)})
	}
	zero, one := intstr.FromInt32(0), intstr.FromInt32(1)
	dep := workload(d, image, incident, workloadSpec{
		name: checkoutName, mode: demoapp.ModeLoad, memoryLimit: 256, env: env,
		strategy: appsv1.DeploymentStrategy{
			Type:          appsv1.RollingUpdateDeploymentStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDeployment{MaxUnavailable: &zero, MaxSurge: &one},
		},
	})
	dep.Spec.Replicas = nil
	dep.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceCPU] = resource.MustParse(checkoutRequest)
	return dep
}

const envPeakFrom = "PEAK_FROM"

// peakStartBound is how long before the incident's start, as the status
// tells it once the new pods run, a peak still in place may have been set:
// past the whole of it, it would be over before they ran.
const peakStartBound = peakLead + peakLength

// peak is what one reconcile knows of the peak's scenery.
type peak struct {
	// at is when the incident in progress started, which dates the peak.
	at time.Time
	// foreign says which of its objects exist and are not the demo's.
	foreign []string
}

// readPeak reads whose the peak's objects are, and when its incident
// started; nothing when the demo plays another scenario.
func (r *Reconciler) readPeak(ctx context.Context, d *v1alpha1.TakeCareDemo, incident, action bool) (peak, error) {
	if !playsPeak(d) {
		return peak{}, nil
	}
	p := peak{}
	for _, obj := range peakScenery(d, r.AppImage, false, time.Time{}) {
		got, err := r.stored(ctx, obj)
		if err != nil {
			return p, err
		}
		if got != nil && !owned(got, d) {
			p.foreign = append(p.foreign, fmt.Sprintf("%s %s/%s is not the demo's (no label %s=%s): it is left alone, and nothing of %s's own scenery is written until it is removed",
				got.Kind, got.Namespace, got.Name, LabelOwner, d.Name, d.Spec.Scenario))
		}
	}
	if len(p.foreign) > 0 {
		return p, nil
	}
	var err error
	p.at, err = r.peakSince(ctx, d, incident, action)
	return p, err
}

// scenery is what the reconcile writes. One foreign object holds back all
// of the peak's: the demo's autoscaler, budget or quota would otherwise act
// on a workload that is not its own.
func (r *Reconciler) scenery(d *v1alpha1.TakeCareDemo, scenario string, p peak) []client.Object {
	if len(p.foreign) > 0 {
		return groundScenery(d, r.AppImage, scenario)
	}
	return scenery(d, r.AppImage, scenario, p.at)
}

// stored reads the metadata of an object as the cluster has it, nil when
// there is none.
func (r *Reconciler) stored(ctx context.Context, obj client.Object) (*metav1.PartialObjectMetadata, error) {
	gvk := obj.GetObjectKind().GroupVersionKind()
	got := &metav1.PartialObjectMetadata{}
	got.SetGroupVersionKind(gvk)
	err := r.Reader.Get(ctx, client.ObjectKeyFromObject(obj), got)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s %s/%s: %w", gvk.Kind, obj.GetNamespace(), obj.GetName(), err)
	}
	got.SetGroupVersionKind(gvk)
	return got, nil
}

func owned(o client.Object, d *v1alpha1.TakeCareDemo) bool {
	return o.GetLabels()[LabelOwner] == d.Name
}

// peakSince is when the incident in progress started, as checkout-api
// carries it: now for a new one, rounded up to the minute since the Coach
// reads whole minutes. The peak never moves during an incident. An instant
// too far from the incident's start was not written by this controller: the
// start is taken instead, as when checkout-api is not there.
func (r *Reconciler) peakSince(ctx context.Context, d *v1alpha1.TakeCareDemo, incident, action bool) (time.Time, error) {
	start := r.now()
	if !incident || action {
		return nextMinute(start), nil
	}
	if d.Status.IncidentStartedAt != nil {
		start = d.Status.IncidentStartedAt.Time
	}
	var dep appsv1.Deployment
	err := r.Reader.Get(ctx, client.ObjectKey{Namespace: string(d.Spec.AppNamespace), Name: checkoutName}, &dep)
	if apierrors.IsNotFound(err) {
		return nextMinute(start), nil
	}
	if err != nil {
		return start, fmt.Errorf("read %s: %w", checkoutName, err)
	}
	if c := container(&dep); c != nil && dep.Spec.Template.Annotations[annotationIncident] == d.Status.LastHandled.Incident {
		if i := slices.IndexFunc(c.Env, func(e corev1.EnvVar) bool { return e.Name == envPeakFrom }); i >= 0 {
			from, err := time.Parse(time.RFC3339, c.Env[i].Value)
			if at := from.Add(-peakLead); err == nil && !at.After(nextMinute(start)) && !at.Before(start.Add(-peakStartBound)) {
				return at, nil
			}
		}
	}
	return nextMinute(start), nil
}

func nextMinute(t time.Time) time.Time { return t.UTC().Truncate(time.Minute).Add(time.Minute) }

// removePeakScenery deletes the peak's scenery once the demo no longer
// plays it: what carries the demo's label only, the namespace being the
// person's too.
func (r *Reconciler) removePeakScenery(ctx context.Context, d *v1alpha1.TakeCareDemo) error {
	var errs []error
	for _, obj := range peakScenery(d, r.AppImage, false, time.Time{}) {
		got, err := r.stored(ctx, obj)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if got == nil || !owned(got, d) {
			continue
		}
		uid := got.GetUID()
		if err := r.Client.Delete(ctx, got, client.Preconditions{UID: &uid}); client.IgnoreNotFound(err) != nil {
			errs = append(errs, fmt.Errorf("remove %s %s/%s: %w", got.Kind, got.Namespace, got.Name, err))
		}
	}
	return errors.Join(errs...)
}

// policyDrift names the autoscaler, budgets and quota whose spec is not
// what the phase writes.
func (r *Reconciler) policyDrift(ctx context.Context, want []client.Object) ([]string, error) {
	var drift []string
	for _, w := range want {
		var got client.Object
		var same func() bool
		switch w := w.(type) {
		case *autoscalingv2.HorizontalPodAutoscaler:
			g := &autoscalingv2.HorizontalPodAutoscaler{}
			got, same = g, func() bool { return equality.Semantic.DeepEqual(g.Spec, w.Spec) }
		case *policyv1.PodDisruptionBudget:
			g := &policyv1.PodDisruptionBudget{}
			got, same = g, func() bool { return equality.Semantic.DeepEqual(g.Spec, w.Spec) }
		case *corev1.ResourceQuota:
			g := &corev1.ResourceQuota{}
			got, same = g, func() bool { return equality.Semantic.DeepEqual(g.Spec, w.Spec) }
		default:
			continue
		}
		kind := w.GetObjectKind().GroupVersionKind().Kind
		err := r.Reader.Get(ctx, client.ObjectKeyFromObject(w), got)
		switch {
		case apierrors.IsNotFound(err):
		case err != nil:
			return nil, fmt.Errorf("read %s %s: %w", kind, w.GetName(), err)
		case !same():
			drift = append(drift, fmt.Sprintf("%s %s differs from what the phase writes", kind, w.GetName()))
		}
	}
	return drift, nil
}
