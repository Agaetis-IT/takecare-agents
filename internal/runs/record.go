// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// Only reads the record of one UID: another of its name, made since, is
// not found. What was decided on a record is written on no other.
type Only struct {
	client.Reader
	UID types.UID
}

// Get implements client.Reader.
func (o Only) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := o.Reader.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	if obj.GetUID() != o.UID {
		return apierrors.NewNotFound(schema.GroupResource{Resource: "records"}, key.Name)
	}
	return nil
}

// ListToResume lists a role's records at a leader's start, from the API
// server: the cache may still show Queued one that ran, which nothing
// would take up later. The cache's list is better than none when that one
// fails. ns is the operator's namespace, the only one its Role lets it
// list.
func ListToResume[L any, P interface {
	*L
	client.ObjectList
}](ctx context.Context, api, cache client.Reader, ns string) (*L, error) {
	list := new(L)
	err := api.List(ctx, P(list), client.InNamespace(ns))
	if err == nil {
		return list, nil
	}
	log.FromContext(ctx).Error(err, "list the records to resume, the cache's instead")
	list = new(L)
	if err := cache.List(ctx, P(list), client.InNamespace(ns)); err != nil {
		return nil, err
	}
	return list, nil
}
