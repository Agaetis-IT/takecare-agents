// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Only the ConfigMap policy's refusal tells a ConfigMap that is not the
// operator's: an RBAC refusal or another policy's is an error to report.
func TestNotOurs(t *testing.T) {
	cms := schema.GroupResource{Resource: "configmaps"}
	refusal := func(by string) error {
		return apierrors.NewForbidden(cms, "doc-instructions", errors.New(by+" denied request: the operator writes only its own ConfigMaps"))
	}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"the ConfigMap policy", refusal("ValidatingAdmissionPolicy 'takecare-operator-configmaps' with binding 'takecare-operator-configmaps'"), true},
		{"another policy", refusal("ValidatingAdmissionPolicy 'takecare-operator-configmaps-x' with binding 'b'"), false},
		{"RBAC", apierrors.NewForbidden(cms, "doc-instructions", errors.New(`User "x" cannot delete resource "configmaps"`)), false},
		{"not found", apierrors.NewNotFound(cms, "doc-instructions"), false},
		{"a plain error naming the policy", errors.New("ValidatingAdmissionPolicy 'takecare-operator-configmaps'"), false},
		{"no error", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := notOurs(tc.err); got != tc.want {
				t.Errorf("notOurs(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
