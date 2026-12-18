// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleagent

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The labels that name the resource of a role's agent on its objects in
// the engine namespace, which carry no owner reference.
const (
	ownerLabel   = "takecare.agaetis.fr/owner"
	ownerNSLabel = "takecare.agaetis.fr/owner-ns"
)

// EnqueueOwner wakes the resource of kind a role agent's object names by
// its labels, in the operator's namespace only: every role's resource
// lives there, and the operator's cache serves no other namespace, so a
// request for another would fail at every retry. Labels name nobody: a
// role that reads them checks what they name.
func EnqueueOwner(kind, operatorNamespace string) handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
		l := o.GetLabels()
		if l[v1alpha1.LabelRole] != kind || l[ownerLabel] == "" || l[ownerNSLabel] != operatorNamespace {
			return nil
		}
		return []reconcile.Request{{NamespacedName: client.ObjectKey{Namespace: operatorNamespace, Name: l[ownerLabel]}}}
	})
}
