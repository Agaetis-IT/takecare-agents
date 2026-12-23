// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

// Only a refusal by one of the operator's own admission policies is a
// drift (ownRefusal); an RBAC refusal, another policy's or a plain error
// naming one stays an error the reconcile returns.
func TestOwnRefusal(t *testing.T) {
	const resource = "agents"
	agents := schema.GroupResource{Group: kagentGroup, Resource: resource}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"one of the operator's policies", ownForbidden(resource, "takecare-doc", "takecare-operator-declarative-agents"), true},
		{"RBAC", apierrors.NewForbidden(agents, "takecare-doc", errors.New(`User "system:serviceaccount:takecare-system:takecare-operator" cannot patch resource "`+resource+`"`)), false},
		{"another policy", ownForbidden(resource, "takecare-doc", "kyverno-agents"), false},
		{"a plain error naming the policy", errors.New("ValidatingAdmissionPolicy 'takecare-operator-declarative-agents' denied request"), false},
		{"an invalid object", apierrors.NewInvalid(agentGVK.GroupKind(), "takecare-doc", nil), false},
		{"no error", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ownRefusal(tc.err); got != tc.want {
				t.Errorf("ownRefusal(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// A drift's fingerprint holds the Agent and the tool servers it names,
// whatever the order a list gives them in; a server only carrying the
// agent's label is none of them. A change of a named server is seen.
func TestFingerprint(t *testing.T) {
	a := sampleAgent()
	labels := agentLabels(a)
	s0, s1 := remoteMCPServer(a, a.Tools[0], labels), remoteMCPServer(a, a.Tools[1], labels)
	live := renderAgent(a, labels, "0123456789abcdef", []string{s0.GetName(), s1.GetName()})
	foreign := remoteMCPServer(a, a.Tools[0], labels)
	foreign.SetName(a.Name + "-someone-else")
	want := fingerprint(live, []unstructured.Unstructured{*s0, *s1})
	if got := fingerprint(live, []unstructured.Unstructured{*s1, *s0}); got != want {
		t.Error("the list's order changes the fingerprint")
	}
	if got := fingerprint(live, []unstructured.Unstructured{*s1, *foreign, *s0}); got != want {
		t.Error("a labeled server the Agent does not name changes the fingerprint")
	}
	changed := s1.DeepCopy()
	changed.Object["spec"].(map[string]any)["timeout"] = "5s"
	if got := fingerprint(live, []unstructured.Unstructured{*s0, *changed}); got == want {
		t.Error("a named server's change is not seen")
	}
}
