// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package approvedlist reports the approved list as the operator reads it
// (spec 16 §8): whether it holds its rules, and how many issuers and
// callers it lists. The customer's GitOps writes the list; the operator
// only reads it and writes its status.
package approvedlist

import (
	"context"
	"fmt"
	"math"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
)

// The operator reads the list and writes its status, nothing else.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareapprovedlists,verbs=get;list;watch
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareapprovedlists/status,verbs=patch

// Reconciler writes the approved list's status.
type Reconciler struct {
	client.Client
}

// Reconcile reads the list again with its rules and reports it.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var list v1alpha1.TakeCareApprovedList
	if err := r.Get(ctx, req.NamespacedName, &list); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	before := list.DeepCopy()
	Report(&list)
	// SetStatusCondition keeps the transition time of a status that did
	// not change: an unchanged list compares equal.
	if equality.Semantic.DeepEqual(before.Status, list.Status) {
		return ctrl.Result{}, nil
	}
	if err := r.Status().Patch(ctx, &list, client.MergeFrom(before)); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("report approved list %s: %w", list.Name, err)
	}
	return ctrl.Result{}, nil
}

// Report sets the list's status from its spec: Ready, the counts and the
// generation read.
func Report(list *v1alpha1.TakeCareApprovedList) {
	cond := metav1.Condition{Type: v1alpha1.ConditionReady, ObservedGeneration: list.Generation}
	if err := bib.Validate(list); err != nil {
		cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, v1alpha1.ReasonListInvalid, err.Error()
	} else {
		cond.Status, cond.Reason = metav1.ConditionTrue, v1alpha1.ReasonListAccepted
		cond.Message = fmt.Sprintf("%d issuers and %d callers approved", len(list.Spec.Issuers), len(list.Spec.Callers))
	}
	meta.SetStatusCondition(&list.Status.Conditions, cond)
	list.Status.ObservedGeneration = list.Generation
	list.Status.Issuers = count(len(list.Spec.Issuers))
	list.Status.Callers = count(len(list.Spec.Callers))
}

// count is n as a status count: the API server bounds the lists far
// below int32.
func count(n int) int32 {
	return int32(min(n, math.MaxInt32)) //nolint:gosec // bounded by min
}

// SetupWithManager registers the controller: a change of the list's spec
// is read again, its own status writes are not.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("approvedlist").
		For(&v1alpha1.TakeCareApprovedList{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Complete(r)
}
