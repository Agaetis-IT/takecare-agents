// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package coach runs the Coach (spec 19): its controller (conditions,
// scope overlap, connectors, the validity of its peaks, its routes on the
// gateway and its agent in the engine).
package coach

// The operator's rights on the Coach's kind, in its own namespace (spec 19
// §14), lot CO1b1: read from the cache, its finalizer (the agent and
// gateway objects it renders live in other namespaces, ADR 0001), its
// status, and update on its finalizers: its routes on the gateway already
// carry a controller reference to it with blockOwnerDeletion, which needs
// that right where OwnerReferencesPermissionEnforcement is on (its reviews
// will carry one too). The rights on its reviews come with lot CO1b2.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarecoaches,verbs=get;list;watch;update,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarecoaches/finalizers,verbs=update,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecarecoaches/status,verbs=patch,namespace=takecare-system
