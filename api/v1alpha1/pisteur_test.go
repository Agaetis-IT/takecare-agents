// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"context"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

func pisteur() *v1alpha1.TakeCarePisteur {
	return &v1alpha1.TakeCarePisteur{Name: "main", Spec: v1alpha1.TakeCarePisteurSpec{
		RoleCommonSpec: v1alpha1.RoleCommonSpec{Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{nsDemoApps}}},
	}}
}

// Spec 17 §4: one Pisteur named main, reading no payload, on a UTC
// schedule, its checks and floor from the catalog.
func TestPisteurValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCarePisteur)
		want   string
	}{
		{"an empty Pisteur", func(*v1alpha1.TakeCarePisteur) {}, ""},
		{"a name other than main", func(p *v1alpha1.TakeCarePisteur) { p.Name = "pisteur" }, "the Pisteur is named main"},
		{"content tools", func(p *v1alpha1.TakeCarePisteur) { p.Spec.ContentTools = []string{"pods_log"} }, "contentTools must be empty"},
		{"an empty content tools list", func(p *v1alpha1.TakeCarePisteur) { p.Spec.ContentTools = []string{} }, ""},
		{"a schedule", func(p *v1alpha1.TakeCarePisteur) { p.Spec.Schedule = "30 2 * * *" }, ""},
		{"a schedule naming TZ=", func(p *v1alpha1.TakeCarePisteur) { p.Spec.Schedule = "TZ=UTC 0 */6 * * *" }, v1alpha1.MessageScheduleUTC},
		{"a schedule naming CRON_TZ=", func(p *v1alpha1.TakeCarePisteur) { p.Spec.Schedule = "CRON_TZ=Europe/Paris 0 */6 * * *" }, v1alpha1.MessageScheduleUTC},
		{"a disabled check", func(p *v1alpha1.TakeCarePisteur) {
			p.Spec.Checks.Disabled = []v1alpha1.PisteurCheck{v1alpha1.CheckGW02}
		}, ""},
		{"an unknown check", func(p *v1alpha1.TakeCarePisteur) { p.Spec.Checks.Disabled = []v1alpha1.PisteurCheck{"GW-99"} }, wantUnsupported},
		{"an unknown floor", func(p *v1alpha1.TakeCarePisteur) { p.Spec.Checks.SeverityFloor = "Severe" }, wantUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := pisteur()
			tt.mutate(p)
			checkError(t, create(t, p), tt.want)
		})
	}
}

// Spec 17 §4: the defaults, every six hours with the floor at Low.
func TestPisteurDefaults(t *testing.T) {
	p := pisteur()
	checkError(t, create(t, p), "")
	var got v1alpha1.TakeCarePisteur
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(p), &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Schedule != "0 */6 * * *" || got.Spec.Checks.SeverityFloor != v1alpha1.SeverityLow {
		t.Errorf("schedule %q, floor %q, want every six hours and Low", got.Spec.Schedule, got.Spec.Checks.SeverityFloor)
	}
}
