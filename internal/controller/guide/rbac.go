// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

// The operator's rights on the Guide's kinds, in its own namespace (spec
// 16 §18, lot G3a). Its routes, policies and backends on both Gateways use
// the rights every role already holds (internal/routes), and the approved
// list and the Ranger are read with the rights their controllers hold.
//
// The Guide: read from the cache, its finalizer (its agent and model
// configuration live in the engine namespace, ADR 0001), its status.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareguides,verbs=get;list;watch;update,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareguides/finalizers,verbs=update,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareguides/status,verbs=update;patch,namespace=takecare-system
//
// The conversations: created by the Rope's endpoint, their status written
// by the endpoint, the queuer and the runner, deleted by the retention.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareconversations,verbs=get;list;watch;create;delete,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareconversations/status,verbs=update;patch,namespace=takecare-system
