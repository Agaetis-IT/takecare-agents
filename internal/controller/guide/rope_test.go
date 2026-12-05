// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// A Go client that leaves the Rope's optional fields out must send none of
// them: a zero it sends is kept by the API server, which then never applies
// the CRD's default and refuses the zero against the minimum.
func TestEmptyRopeSendsNoDefaultedField(t *testing.T) {
	raw, err := json.Marshal(&v1alpha1.TakeCareGuide{})
	if err != nil {
		t.Fatal(err)
	}
	var obj struct {
		Spec struct {
			Rope map[string]json.RawMessage `json:"rope"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"callers", "people", "timeoutSeconds", "waitSeconds", "concurrency", "queue", "callerLimit", "conversation",
	} {
		if v, ok := obj.Spec.Rope[key]; ok {
			t.Errorf("an empty Rope sends %s = %s", key, v)
		}
	}

	nested, err := json.Marshal(v1alpha1.GuideRope{
		CallerLimit:  v1alpha1.GuideCallerLimit{RequestsPerMinute: 1},
		Conversation: v1alpha1.GuideConversation{MaxTurns: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	var rope struct {
		CallerLimit  map[string]json.RawMessage `json:"callerLimit"`
		Conversation map[string]json.RawMessage `json:"conversation"`
	}
	if err := json.Unmarshal(nested, &rope); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		obj map[string]json.RawMessage
		key string
	}{{rope.CallerLimit, "burst"}, {rope.Conversation, "idleHours"}} {
		if v, ok := c.obj[c.key]; ok {
			t.Errorf("an unset %s is sent as %s", c.key, v)
		}
	}
	if _, ok := rope.CallerLimit["requestsPerMinute"]; !ok {
		t.Error("a set requestsPerMinute is not sent")
	}
}

// Queue and burst accept zero, so a nil one is the default and a zero is
// kept.
func TestRopeZeroOrDefault(t *testing.T) {
	var rope v1alpha1.GuideRope
	if got := rope.QueueOrDefault(); got != v1alpha1.DefaultGuideQueue {
		t.Errorf("nil queue = %d, want %d", got, v1alpha1.DefaultGuideQueue)
	}
	if got := rope.CallerLimit.BurstOrDefault(); got != v1alpha1.DefaultGuideBurst {
		t.Errorf("nil burst = %d, want %d", got, v1alpha1.DefaultGuideBurst)
	}
	rope.Queue, rope.CallerLimit.Burst = new(int32(0)), new(int32(0))
	if got := rope.QueueOrDefault(); got != 0 {
		t.Errorf("zero queue = %d, want 0", got)
	}
	if got := rope.CallerLimit.BurstOrDefault(); got != 0 {
		t.Errorf("zero burst = %d, want 0", got)
	}
}

// The operator may list HTTPRoutes but not get them (internal/routes),
// and the client does not cache unstructured objects: the Rope's verdict
// is read by listing, so a refused get never fails the reconcile.
func TestAcceptedReadsWithoutGet(t *testing.T) {
	g := guideFixture()
	route := &unstructured.Unstructured{}
	route.SetGroupVersionKind(routes.HTTPRouteGVK)
	route.SetNamespace(g.Namespace)
	route.SetName(RouteName(g))
	route.SetGeneration(1)
	policy := &unstructured.Unstructured{}
	policy.SetGroupVersionKind(bib.PolicyGVK)
	policy.SetNamespace(g.Namespace)
	policy.SetName(RouteName(g) + bib.PolicySuffix)
	policy.SetGeneration(1)
	verdict := func(ref, name string) []any {
		accepted := map[string]any{fieldType: "Accepted", fieldStatus: "True", fieldObserved: int64(1)}
		target := map[string]any{}
		_ = unstructured.SetNestedField(target, name, fieldName)
		return []any{map[string]any{ref: target, "conditions": []any{accepted}}}
	}
	_ = unstructured.SetNestedSlice(route.Object, verdict("parentRef", ropeGW), fieldStatus, "parents")
	_ = unstructured.SetNestedSlice(policy.Object, verdict("ancestorRef", RouteName(g)), fieldStatus, "ancestors")
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(route, policy).
		WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if obj.GetObjectKind().GroupVersionKind().Kind == routes.HTTPRouteGVK.Kind {
				return apierrors.NewForbidden(schema.GroupResource{Group: routes.HTTPRouteGVK.Group, Resource: "httproutes"}, key.Name, errors.New("no get"))
			}
			return c.Get(ctx, key, obj, opts...)
		}}).Build()
	r := &Reconciler{Client: c, OperatorNamespace: g.Namespace, Rope: Rope{Gateway: ropeGW}}
	why, refused, partial, backend, err := r.accepted(context.Background(), g)
	if err != nil || refused || why != "" || partial != "" || backend != "" {
		t.Fatalf("accepted = %q, %v, %q, %q, %v; want both accepted, read without a get", why, refused, partial, backend, err)
	}
	if err := c.Delete(context.Background(), route); err != nil {
		t.Fatal(err)
	}
	if why, _, _, _, err := r.accepted(context.Background(), g); err != nil || why == "" {
		t.Errorf("no route: %q, %v; want a reason and no error", why, err)
	}
}
