// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// SetupWithManager watches the Pisteur, and, as change triggers debounced
// into one sweep (spec 17 §3), what its checks read: the connectors, the
// platform, the Ranger, the engine's agents and ModelConfigs, the pods of
// TakeCare's two namespaces, the NetworkPolicies and the gateway policies
// the operator renders. SandboxAgents are read at each sweep, not watched:
// an engine without their CRD still runs the Pisteur. Roles, RoleBindings
// and RemoteMCPServers are read at each sweep, from the cache: a change to
// them is seen at the next sweep, as spec 17 §3 lists the triggers.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	touched := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		r.changed()
		return []reconcile.Request{{Name: Name}}
	})
	generation := builder.WithPredicates(predicate.GenerationChangedPredicate{})
	unstructuredOf := func(gvk schema.GroupVersionKind) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		return u
	}
	inTakeCare := predicate.NewPredicateFuncs(func(o client.Object) bool {
		return o.GetNamespace() == r.EngineNamespace || o.GetNamespace() == r.OperatorNamespace
	})
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.TakeCarePisteur{}, builder.WithPredicates(predicate.Or(predicate.GenerationChangedPredicate{}, predicate.AnnotationChangedPredicate{}))).
		Watches(&v1alpha1.TakeCareConnector{}, touched, generation).
		Watches(&v1alpha1.TakeCarePlatform{}, touched, generation).
		Watches(&v1alpha1.TakeCareRanger{}, touched, generation).
		Watches(unstructuredOf(AgentGVK), touched, generation).
		Watches(unstructuredOf(modelConfigGVK), touched, generation).
		Watches(unstructuredOf(routes.PolicyGVK), touched, generation).
		Watches(&networkingv1.NetworkPolicy{}, touched, generation).
		// A pod's labels decide which policies select it; its variables
		// do not change without a new pod.
		Watches(&corev1.Pod{}, touched, builder.WithPredicates(inTakeCare, predicate.LabelChangedPredicate{})).
		Named("pisteur").
		Complete(r)
}
