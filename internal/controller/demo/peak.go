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
// check of the Coach away from its edge: internal/coach/collect's bench
// replays them.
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

// peakSince is when the incident in progress started, as checkout-api
// carries it: now for a new one, or when it is not there, rounded up to the
// minute since the Coach reads whole minutes. The peak never moves during an
// incident.
func (r *Reconciler) peakSince(ctx context.Context, d *v1alpha1.TakeCareDemo, incident, action bool) (time.Time, error) {
	now := r.now().UTC().Truncate(time.Minute).Add(time.Minute)
	if !playsPeak(d) || !incident || action {
		return now, nil
	}
	var dep appsv1.Deployment
	err := r.Reader.Get(ctx, client.ObjectKey{Namespace: string(d.Spec.AppNamespace), Name: checkoutName}, &dep)
	if apierrors.IsNotFound(err) {
		return now, nil
	}
	if err != nil {
		return now, fmt.Errorf("read %s: %w", checkoutName, err)
	}
	if c := container(&dep); c != nil && dep.Spec.Template.Annotations[annotationIncident] == d.Status.LastHandled.Incident {
		if i := slices.IndexFunc(c.Env, func(e corev1.EnvVar) bool { return e.Name == envPeakFrom }); i >= 0 {
			if from, err := time.Parse(time.RFC3339, c.Env[i].Value); err == nil {
				return from.Add(-peakLead), nil
			}
		}
	}
	return now, nil
}

// removePeakScenery deletes the peak's scenery once the demo no longer
// plays it: what carries the demo's label only, the namespace being the
// person's too.
func (r *Reconciler) removePeakScenery(ctx context.Context, d *v1alpha1.TakeCareDemo) error {
	var errs []error
	for _, obj := range peakScenery(d, r.AppImage, false, time.Time{}) {
		kind := obj.GetObjectKind().GroupVersionKind().Kind
		err := r.Reader.Get(ctx, client.ObjectKeyFromObject(obj), obj)
		if err == nil && obj.GetLabels()[LabelOwner] == d.Name {
			uid := obj.GetUID()
			err = r.Client.Delete(ctx, obj, client.Preconditions{UID: &uid})
		}
		if client.IgnoreNotFound(err) != nil {
			errs = append(errs, fmt.Errorf("remove %s %s/%s: %w", kind, d.Spec.AppNamespace, obj.GetName(), err))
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
