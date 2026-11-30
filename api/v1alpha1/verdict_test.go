// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	actorAlice    = "alice@example.com"
	wantImmutable = "the spec of a verdict is immutable"
	wantValue     = "value"
	wantActor     = "actor"
)

func verdictFixture() *v1alpha1.TakeCareVerdict {
	return &v1alpha1.TakeCareVerdict{
		Name: uniqueName("verdict"), Namespace: testNamespace,
		Spec: v1alpha1.TakeCareVerdictSpec{
			TargetRef: v1alpha1.VerdictTargetRef{Kind: "TakeCareReview", Name: "review-1"},
			Value:     v1alpha1.VerdictPartly,
			Items:     []v1alpha1.VerdictItem{{ID: "review-1-1", Value: v1alpha1.VerdictRight}},
			Note:      "the second action is already done",
			Actor:     actorAlice,
		},
	}
}

func verdictItems(n int) []v1alpha1.VerdictItem {
	out := make([]v1alpha1.VerdictItem, n)
	for i := range out {
		out[i] = v1alpha1.VerdictItem{ID: fmt.Sprintf("step-%d", i), Value: v1alpha1.VerdictWrong}
	}
	return out
}

func TestVerdictValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCareVerdict)
		want   string
	}{
		{"verdict on a review", func(*v1alpha1.TakeCareVerdict) {}, ""},
		{"verdict on an investigation", func(v *v1alpha1.TakeCareVerdict) {
			v.Spec.TargetRef.Kind, v.Spec.Items = "TakeCareInvestigation", nil
		}, ""},
		{"verdict on a maintenance with 20 steps", func(v *v1alpha1.TakeCareVerdict) {
			v.Spec.TargetRef.Kind, v.Spec.Items = "TakeCareMaintenance", verdictItems(20)
		}, ""},
		{"items on an investigation", func(v *v1alpha1.TakeCareVerdict) { v.Spec.TargetRef.Kind = "TakeCareInvestigation" }, "a verdict on an investigation has no items"},
		{"21 items", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Items = verdictItems(21) }, "items"},
		{"duplicate item id", func(v *v1alpha1.TakeCareVerdict) {
			v.Spec.Items = append(v.Spec.Items, v1alpha1.VerdictItem{ID: "review-1-1", Value: v1alpha1.VerdictWrong})
		}, wantDuplicate},
		{"item id past 128", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Items[0].ID = strings.Repeat("i", 129) }, "id"},
		{"empty item id", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Items[0].ID = "" }, "id"},
		{"unknown item value", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Items[0].Value = "right" }, wantValue},
		{"unknown value", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Value = "Maybe" }, wantValue},
		{"unknown target kind", func(v *v1alpha1.TakeCareVerdict) { v.Spec.TargetRef.Kind = "TakeCareSurvey" }, wantKind},
		{"empty target name", func(v *v1alpha1.TakeCareVerdict) { v.Spec.TargetRef.Name = "" }, wantName},
		{"target name past 253", func(v *v1alpha1.TakeCareVerdict) { v.Spec.TargetRef.Name = strings.Repeat("t", 254) }, wantName},
		{"note at 1024", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Note = strings.Repeat("n", v1alpha1.MaxVerdictNote) }, ""},
		{"note past 1024", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Note = strings.Repeat("n", v1alpha1.MaxVerdictNote+1) }, "note"},
		{"no actor", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Actor = "" }, wantActor},
		{"actor past 256", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Actor = strings.Repeat("a", 257) }, wantActor},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := verdictFixture()
			tt.mutate(v)
			checkError(t, create(t, v), tt.want)
		})
	}
}

// TestVerdictSpecImmutable: every change of the spec is refused, a note
// set or removed included; the status stays the operator's to write.
func TestVerdictSpecImmutable(t *testing.T) {
	tests := []struct {
		name   string
		start  func(*v1alpha1.TakeCareVerdict)
		mutate func(*v1alpha1.TakeCareVerdict)
	}{
		{"value", nil, func(v *v1alpha1.TakeCareVerdict) { v.Spec.Value = v1alpha1.VerdictWrong }},
		{"actor", nil, func(v *v1alpha1.TakeCareVerdict) { v.Spec.Actor = "bob@example.com" }},
		{"target", nil, func(v *v1alpha1.TakeCareVerdict) { v.Spec.TargetRef.Name = "review-2" }},
		{"note changed", nil, func(v *v1alpha1.TakeCareVerdict) { v.Spec.Note = "changed my mind" }},
		{"note removed", nil, func(v *v1alpha1.TakeCareVerdict) { v.Spec.Note = "" }},
		{"note set", func(v *v1alpha1.TakeCareVerdict) { v.Spec.Note = "" }, func(v *v1alpha1.TakeCareVerdict) { v.Spec.Note = "added later" }},
		{"item added", nil, func(v *v1alpha1.TakeCareVerdict) {
			v.Spec.Items = append(v.Spec.Items, v1alpha1.VerdictItem{ID: "review-1-2", Value: v1alpha1.VerdictWrong})
		}},
		{"items removed", nil, func(v *v1alpha1.TakeCareVerdict) { v.Spec.Items = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := verdictFixture()
			if tt.start != nil {
				tt.start(v)
			}
			if err := create(t, v); err != nil {
				t.Fatal(err)
			}
			tt.mutate(v)
			checkError(t, k8sClient.Update(context.Background(), v), wantImmutable)
		})
	}

	t.Run("status and labels stay writable", func(t *testing.T) {
		v := verdictFixture()
		if err := create(t, v); err != nil {
			t.Fatal(err)
		}
		v.Labels = map[string]string{"team": "sre"}
		if err := k8sClient.Update(context.Background(), v); err != nil {
			t.Fatalf("metadata update: %v", err)
		}
		v.Status.TraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
		meta := metav1.Condition{Type: v1alpha1.ConditionRecorded, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonRecorded, LastTransitionTime: metav1.NewTime(time.Now())}
		v.Status.Conditions = []metav1.Condition{meta}
		if err := k8sClient.Status().Update(context.Background(), v); err != nil {
			t.Fatalf("status update: %v", err)
		}
		var got v1alpha1.TakeCareVerdict
		if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(v), &got); err != nil {
			t.Fatal(err)
		}
		if got.Status.TraceID == "" || got.Spec.Note != v.Spec.Note {
			t.Errorf("status = %+v, spec = %+v", got.Status, got.Spec)
		}
	})
}

// TestRolePauseStatus: the four role kinds store status.pause; the Ranger
// has none.
func TestRolePauseStatus(t *testing.T) {
	k := kineFixture()
	if err := create(t, k); err != nil {
		t.Fatal(err)
	}
	now := metav1.NewTime(time.Now().UTC().Truncate(time.Second))
	k.Status.Pause = &v1alpha1.PauseStatus{Until: metav1.NewTime(now.Add(time.Hour)), Since: now}
	if err := k8sClient.Status().Update(context.Background(), k); err != nil {
		t.Fatalf("status update: %v", err)
	}
	var got v1alpha1.TakeCareKine
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(k), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Pause == nil || !got.Status.Pause.Until.Equal(&k.Status.Pause.Until) {
		t.Errorf("status.pause = %+v, want %+v", got.Status.Pause, k.Status.Pause)
	}
}
