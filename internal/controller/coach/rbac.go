// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package coach runs the Coach (spec 19): its controller (conditions,
// scope overlap, connectors, the validity of its peaks, its routes on the
// gateway and its agent in the engine).
package coach

import "time"

// The operator's rights on the Coach's kind, in its own namespace (spec 19
// §14), lot CO1b1: read from the cache, its finalizer (the agent and
// gateway objects it renders live in other namespaces, ADR 0001), its
// status, and update on its finalizers: its routes on the gateway already
// carry a controller reference to it with blockOwnerDeletion, which needs
// that right where OwnerReferencesPermissionEnforcement is on, and its
// reviews carry one too.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarecoaches,verbs=get;list;watch;update,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarecoaches/finalizers,verbs=update,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarecoaches/status,verbs=patch,namespace=takecare-system
//
// The Coach's reviews, lot CO1b2: created by the triggers, read from the
// cache and live before a create, patched once to take an on-demand
// review's controller reference, deleted by the retention; their status is
// the run's.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarepeakreviews,verbs=create;delete;get;list;patch;watch,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarepeakreviews/status,verbs=patch,namespace=takecare-system

// DefaultReviewRetention is how long an ended peak review is kept (spec 19
// §16): 365 days, the chart's peakReviews.retention.
const DefaultReviewRetention = 365 * 24 * time.Hour
