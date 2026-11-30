// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package verdict

import (
	"context"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time                       { return c.now }
func (c fixedClock) After(time.Duration) <-chan time.Time { return make(chan time.Time) }

// A verdict older than the retention goes, whatever its target became;
// another namespace's verdicts are not the operator's.
func TestSweep(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	v := func(name, namespace string, age time.Duration) client.Object {
		return &v1alpha1.TakeCareVerdict{Name: name, Namespace: namespace, CreationTimestamp: metav1.NewTime(now.Add(-age))}
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		v("old", ns, DefaultRetention+time.Hour),
		v("at-the-bound", ns, DefaultRetention),
		v("recent", ns, time.Hour),
		v("elsewhere", "other", 2*DefaultRetention),
	).Build()
	s := &Sweeper{Client: c, Namespace: ns, Clock: fixedClock{now}}
	n, err := s.Sweep(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("Sweep = %d, %v; want 2", n, err)
	}
	var list v1alpha1.TakeCareVerdictList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	kept := make([]string, 0, len(list.Items))
	for _, i := range list.Items {
		kept = append(kept, i.Name)
	}
	slices.Sort(kept)
	if !slices.Equal(kept, []string{"elsewhere", "recent"}) {
		t.Errorf("kept %v", kept)
	}

	short := &Sweeper{Client: c, Namespace: ns, Clock: fixedClock{now}, Retention: 30 * time.Minute}
	if n, err := short.Sweep(context.Background()); err != nil || n != 1 {
		t.Errorf("a shorter retention: %d, %v", n, err)
	}
}
