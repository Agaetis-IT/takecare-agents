// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleagent

import (
	"context"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// store is a client that keeps the policies it is given: Get and Patch
// only, what Policies uses.
type store struct {
	client.Client
	objs    map[string]*unstructured.Unstructured
	patches int
}

func (s *store) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	u, ok := s.objs[key.Name]
	if !ok {
		return apierrors.NewNotFound(schema.GroupResource{Group: "agentgateway.dev", Resource: "agentgatewaypolicies"}, key.Name)
	}
	u.DeepCopyInto(obj.(*unstructured.Unstructured))
	return nil
}

func (s *store) Patch(_ context.Context, obj client.Object, _ client.Patch, _ ...client.PatchOption) error {
	s.patches++
	u := obj.(*unstructured.Unstructured).DeepCopy()
	if old, ok := s.objs[u.GetName()]; ok {
		u.Object["status"] = old.Object["status"]
		u.SetGeneration(old.GetGeneration())
	} else {
		u.SetGeneration(1)
	}
	s.objs[u.GetName()] = u
	return nil
}

// accept sets the gateway's verdict on every stored policy.
func (s *store) accept(status, reason string) {
	for _, u := range s.objs {
		u.Object["status"] = map[string]any{"ancestors": []any{map[string]any{
			"ancestorRef": map[string]any{"name": "agentgateway-proxy"},
			"conditions": []any{map[string]any{
				"type": "Accepted", "status": status, "reason": reason, "message": "m\nline", "observedGeneration": int64(1),
			}},
		}}}
	}
}

const testDoc = "doc"

var (
	testKeys = bib.Keys{Issuer: "https://kubernetes.default.svc.cluster.local", JWKS: `{"keys":[{"kty":"RSA","n":"a","e":"AQAB"}]}`}
	docRole  = routes.Role{
		Kind: testDoc, Name: testDoc, Namespace: "takecare-system",
		Owner: metav1.OwnerReference{APIVersion: "takecare.agaetis.fr/v1alpha1", Kind: "TakeCareDoc", Name: testDoc, UID: types.UID("u1")},
	}
	docRoutes = []string{"role-doc-doc-model-default", "role-doc-doc-mcp-kubernetes"}
	subject   = bib.Subject("kagent", "takecare-doc-doc")
)

// ADR 0030, decision 8: no policy before the agent is Ready with its
// sidecar; every route's policy once it is; kept and applied again with
// new keys while it is not Ready any more, never withdrawn; in force only
// once the gateway accepted every one whole.
func TestPoliciesAfterReadyNeverWithdrawn(t *testing.T) {
	ctx := context.Background()
	keys := testKeys
	b := &Bib{Keys: func() bib.Keys { return keys }}
	s := &store{objs: map[string]*unstructured.Unstructured{}}

	st, err := b.Policies(ctx, s, docRole, Routes(docRoutes, subject), false)
	if err != nil || st.InForce || st.Rejected || len(s.objs) != 0 || !strings.Contains(st.Message, "2 of the agent's 2 routes") {
		t.Fatalf("before Ready: %+v, %v, %d policies; want pending and none applied", st, err, len(s.objs))
	}

	st, err = b.Policies(ctx, s, docRole, Routes(docRoutes, subject), true)
	if err != nil || st.InForce || st.Rejected || len(s.objs) != 2 || !strings.Contains(st.Message, "not accepted") {
		t.Fatalf("Ready, not accepted yet: %+v, %v, %d policies", st, err, len(s.objs))
	}
	for _, r := range docRoutes {
		p := s.objs[r+bib.PolicySuffix]
		if p == nil || p.GetLabels()[routes.RoleLabel] != docRole.Key() || len(p.GetOwnerReferences()) != 1 {
			t.Fatalf("policy of %s = %v, want it labeled and owned like the route", r, p)
		}
	}

	s.accept("True", "Accepted")
	if st, _ = b.Policies(ctx, s, docRole, Routes(docRoutes, subject), true); !st.InForce {
		t.Fatalf("accepted: %+v, want in force", st)
	}

	// The agent rolls or crashes: the policies stay and follow the keys.
	keys.JWKS = `{"keys":[{"kty":"RSA","n":"rotated","e":"AQAB"}]}`
	before := s.patches
	st, err = b.Policies(ctx, s, docRole, Routes(docRoutes, subject), false)
	if err != nil || !st.InForce || len(s.objs) != 2 || s.patches != before+2 {
		t.Fatalf("not Ready after: %+v, %v, %d patches; want both kept and applied again", st, err, s.patches-before)
	}
	inline, _, _ := unstructured.NestedSlice(s.objs[docRoutes[0]+bib.PolicySuffix].Object, "spec", "traffic", "jwtAuthentication", "providers")
	if !strings.Contains(inline[0].(map[string]any)["jwks"].(map[string]any)["inline"].(string), "rotated") {
		t.Error("the rotated key was not rendered")
	}
}

func TestPoliciesRejected(t *testing.T) {
	ctx := context.Background()
	for name, tt := range map[string]struct{ status, reason string }{
		"refused":         {"False", "Invalid"},
		"partially valid": {"True", "PartiallyValid"},
	} {
		s := &store{objs: map[string]*unstructured.Unstructured{}}
		b := &Bib{Keys: func() bib.Keys { return testKeys }}
		if _, err := b.Policies(ctx, s, docRole, Routes(docRoutes, subject), true); err != nil {
			t.Fatal(err)
		}
		s.accept(tt.status, tt.reason)
		st, _ := b.Policies(ctx, s, docRole, Routes(docRoutes, subject), true)
		if !st.Rejected || st.InForce || strings.Contains(st.Message, "\n") {
			t.Errorf("%s: %+v, want rejected on one line", name, st)
		}
	}

	// No keys ever read: the policies render Require false and refuse
	// every call, which the role must not call in force.
	s := &store{objs: map[string]*unstructured.Unstructured{}}
	b := &Bib{Keys: func() bib.Keys { return bib.Keys{} }}
	_, _ = b.Policies(ctx, s, docRole, Routes(docRoutes, subject), true)
	s.accept("True", "Accepted")
	if st, _ := b.Policies(ctx, s, docRole, Routes(docRoutes, subject), true); !st.Rejected || !strings.Contains(st.Message, "BibReady") {
		t.Errorf("no keys: %+v, want rejected naming BibReady", st)
	}
}

func TestSetEngineReady(t *testing.T) {
	for _, tt := range []struct {
		state  BibState
		set    bool
		ok     bool
		reason string
	}{
		{BibState{InForce: true}, false, false, ""},
		{BibState{Message: "pending"}, true, true, v1alpha1.ReasonBibPending},
		{BibState{Rejected: true, Message: "no"}, true, false, v1alpha1.ReasonBibRejected},
	} {
		called := false
		tt.state.SetEngineReady(func(c string, ok bool, reason, _ string) {
			called = true
			if c != v1alpha1.ConditionEngineReady || ok != tt.ok || reason != tt.reason {
				t.Errorf("%+v: set %s %t %s", tt.state, c, ok, reason)
			}
		})
		if called != tt.set {
			t.Errorf("%+v: set called %t, want %t", tt.state, called, tt.set)
		}
	}
}

func TestRenderWithoutBib(t *testing.T) {
	var b *Bib
	s, base, err := b.Render("http://gw.takecare-system.svc")
	if err != nil || s != nil || base != "http://gw.takecare-system.svc" {
		t.Fatalf("nil Bib: %v %q %v", s, base, err)
	}
	b = &Bib{Sidecar: bib.Sidecar{Image: "x@sha256:0", ReadinessPort: 15021}}
	s, base, err = b.Render("http://gw.takecare-system.svc")
	if err != nil || s == nil || base != bib.LoopbackURL() || len(s.Volumes) != 1 {
		t.Fatalf("Bib: %v %q %v", s, base, err)
	}
	if _, _, err := b.Render("https://gw"); err == nil {
		t.Error("an https gateway URL was rendered")
	}
}
