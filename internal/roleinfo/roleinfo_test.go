// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleinfo

import (
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const ns = "takecare-system"

func status(level v1alpha1.Level, ready metav1.ConditionStatus) v1alpha1.RoleStatus {
	st := v1alpha1.RoleStatus{Level: level}
	if ready != "" {
		meta.SetStatusCondition(&st.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: ready, Reason: "Test"})
	}
	return st
}

// One series per role of each kind, from its status: the effective level
// and Ready; a role gone is a series gone at the next scrape.
func TestCollect(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	d := &v1alpha1.TakeCareDoc{Name: "doc", Namespace: ns}
	d.Status.RoleStatus = status(v1alpha1.LevelPractitioner, metav1.ConditionTrue)
	k := &v1alpha1.TakeCareKine{Name: "kine", Namespace: ns}
	k.Status.RoleStatus = status(v1alpha1.LevelApprentice, metav1.ConditionFalse)
	m := &v1alpha1.TakeCareMecano{Name: "mecano", Namespace: ns}
	m.Status.RoleStatus = status(v1alpha1.LevelApprentice, metav1.ConditionUnknown)
	i := &v1alpha1.TakeCareIntendant{Name: "intendant", Namespace: ns}
	co := &v1alpha1.TakeCareCoach{Name: "coach", Namespace: ns}
	co.Status.RoleStatus = status(v1alpha1.LevelApprentice, metav1.ConditionTrue)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(d, k, m, i, co).Build()
	col := &Collector{Reader: c, Log: logr.Discard()}

	want := `
# HELP takecare_role_info ` + help + `
# TYPE takecare_role_info gauge
takecare_role_info{level="Apprentice",name="coach",ready="true",role="TakeCareCoach"} 1
takecare_role_info{level="Practitioner",name="doc",ready="true",role="TakeCareDoc"} 1
takecare_role_info{level="",name="intendant",ready="unknown",role="TakeCareIntendant"} 1
takecare_role_info{level="Apprentice",name="kine",ready="false",role="TakeCareKine"} 1
takecare_role_info{level="Apprentice",name="mecano",ready="unknown",role="TakeCareMecano"} 1
`
	if err := testutil.CollectAndCompare(col, strings.NewReader(want)); err != nil {
		t.Error(err)
	}

	if err := c.Delete(t.Context(), client.Object(k)); err != nil {
		t.Fatal(err)
	}
	if n := testutil.CollectAndCount(col); n != 4 {
		t.Errorf("%d series after the Kiné went, want 4", n)
	}
}

// A kind that cannot be read is left out of the scrape, the others stay:
// a scrape never fails on it.
func TestCollectSkipsAnUnreadableKind(t *testing.T) {
	scheme := runtime.NewScheme() // no TakeCare kinds: every list fails
	col := &Collector{Reader: fake.NewClientBuilder().WithScheme(scheme).Build(), Log: logr.Discard()}
	if n := testutil.CollectAndCount(col); n != 0 {
		t.Errorf("%d series from unreadable kinds", n)
	}
}

// A second registration in the same process keeps the first collector.
func TestRegisterTwice(t *testing.T) {
	reg := prometheus.NewRegistry()
	for range 2 {
		if err := Register(reg, &Collector{Reader: fake.NewClientBuilder().Build(), Log: logr.Discard()}); err != nil {
			t.Fatal(err)
		}
	}
}
