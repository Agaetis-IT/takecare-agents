// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package apply

import (
	"errors"
	"fmt"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// A write is refused for its size in the words of the API server, of etcd,
// or of etcd's client, wrapped or not; another refusal is not one.
func TestTooLarge(t *testing.T) {
	etcd := apierrors.NewInternalError(errors.New("etcdserver: request is too large"))
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"none":          {nil, false},
		"the API's":     {apierrors.NewRequestEntityTooLargeError("limit is 3145728"), true},
		"etcd's":        {etcd, true},
		"etcd's, said":  {fmt.Errorf("update status: %w", etcd), true},
		"etcd client's": {errors.New("rpc error: code = ResourceExhausted desc = trying to send message larger than max (2100000 vs. 2097152)"), true},
		"another":       {apierrors.NewInternalError(errors.New("etcdserver: request timed out")), false},
	} {
		if got := TooLarge(tc.err); got != tc.want {
			t.Errorf("%s: %t, want %t", name, got, tc.want)
		}
	}
}
