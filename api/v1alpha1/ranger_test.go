// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"context"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// wantURL is the field a refused URL is reported on.
const wantURL = "url"

// wantRate is a budget's refusal when it sets no rate.
const wantRate = "a budget sets tokensPerHour, requestsPerMinute or both"

func ranger(name string) *v1alpha1.TakeCareRanger {
	return &v1alpha1.TakeCareRanger{Name: name}
}

// Spec 09 §2: one Ranger named main, its Markers' material bounded.
func TestRangerValidation(t *testing.T) {
	pattern := func(name, regex string) []v1alpha1.NamedPattern {
		return []v1alpha1.NamedPattern{{Name: name, Regex: regex}}
	}
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCareRanger)
		want   string
	}{
		{"an empty Ranger", func(*v1alpha1.TakeCareRanger) {}, ""},
		{"another name", func(r *v1alpha1.TakeCareRanger) { r.Name = "second" }, "the Ranger is named main"},
		{"a customer's masking pattern", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Masking.Patterns = pattern("iban", `[A-Z]{2}\d{2}[A-Z0-9]{11,30}`)
		}, ""},
		{"an empty regex", func(r *v1alpha1.TakeCareRanger) { r.Spec.Filtering.Patterns = pattern("empty", "") }, "regex"},
		{"an unknown builtin", func(r *v1alpha1.TakeCareRanger) { r.Spec.Masking.Builtins = []v1alpha1.MaskingBuiltin{"Passport"} }, "builtins"},
		{"a budget without a rate", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Caps.Gateway = &v1alpha1.Budget{Burst: new(int32(5))}
		}, wantRate},
		{"a model cap", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Caps.Models = []v1alpha1.ModelCap{{Name: modelDefault, TokensPerHour: new(int64(100000))}}
		}, ""},
		{"a model cap without a rate", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Caps.Models = []v1alpha1.ModelCap{{Name: modelDefault, Burst: new(int32(5))}}
		}, wantRate},
		{"a duplicate model cap", func(r *v1alpha1.TakeCareRanger) {
			b := v1alpha1.Budget{RequestsPerMinute: new(int32(60))}
			r.Spec.Caps.Models = []v1alpha1.ModelCap{{Name: modelDefault, Budget: b}, {Name: modelDefault, Budget: b}}
		}, wantDuplicate},
		{"the models of each role kind", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Models = []v1alpha1.RoleModels{
				{Kind: v1alpha1.KindTakeCareDoc, Allowed: []string{modelDefault}},
				{Kind: v1alpha1.KindTakeCareIntendant, Allowed: []string{modelDefault}},
				{Kind: v1alpha1.KindTakeCareKine, Allowed: []string{modelDefault}},
				{Kind: v1alpha1.KindTakeCareMecano, Allowed: []string{modelDefault}},
			}
		}, ""},
		{"the models of a kind that is not a role", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Models = []v1alpha1.RoleModels{{Kind: "TakeCareDemo", Allowed: []string{modelDefault}}}
		}, wantUnsupported},
		{"extra Markers below Expert", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelPractitioner
			r.Spec.Extra = &v1alpha1.ExtraMarkers{SourceCIDRs: []string{"10.0.0.0/8"}}
		}, "extra Markers are the Expert's"},
		{"extra Markers at Expert", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelExpert
			r.Spec.Extra = &v1alpha1.ExtraMarkers{SourceCIDRs: []string{"10.0.0.0/8"}, Webhook: &v1alpha1.WebhookGuard{URL: "https://guard.example.internal:8443"}}
		}, ""},
		{"a budget per agent below Expert", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelPractitioner
			r.Spec.Caps.PerAgent = &v1alpha1.Budget{RequestsPerMinute: new(int32(6))}
		}, "caps.perAgent is the Expert's"},
		{"a budget per agent at Expert, below the gateway's", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelExpert
			r.Spec.Caps.Gateway = &v1alpha1.Budget{RequestsPerMinute: new(int32(60)), TokensPerHour: new(int64(1000))}
			r.Spec.Caps.PerAgent = &v1alpha1.Budget{RequestsPerMinute: new(int32(6)), TokensPerHour: new(int64(100))}
		}, ""},
		{"a budget per agent alone at Expert", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelExpert
			r.Spec.Caps.PerAgent = &v1alpha1.Budget{TokensPerHour: new(int64(100))}
		}, ""},
		{"a request limit per agent equal to the gateway's", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelExpert
			r.Spec.Caps.Gateway = &v1alpha1.Budget{RequestsPerMinute: new(int32(60))}
			r.Spec.Caps.PerAgent = &v1alpha1.Budget{RequestsPerMinute: new(int32(60))}
		}, "caps.perAgent.requestsPerMinute must be below caps.gateway.requestsPerMinute"},
		{"a token budget per agent above the gateway's", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelExpert
			r.Spec.Caps.Gateway = &v1alpha1.Budget{TokensPerHour: new(int64(1000))}
			r.Spec.Caps.PerAgent = &v1alpha1.Budget{TokensPerHour: new(int64(2000))}
		}, "caps.perAgent.tokensPerHour must be below caps.gateway.tokensPerHour"},
		{"a budget per agent without a rate", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelExpert
			r.Spec.Caps.PerAgent = &v1alpha1.Budget{Burst: new(int32(5))}
		}, wantRate},
		{"a source network that is not a CIDR", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelExpert
			r.Spec.Extra = &v1alpha1.ExtraMarkers{SourceCIDRs: []string{`10.0.0.0/8") || true || cidr("10.0.0.0/8`}}
		}, "sourceCIDRs are CIDRs"},
		{"a webhook with a path", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelExpert
			r.Spec.Extra = &v1alpha1.ExtraMarkers{Webhook: &v1alpha1.WebhookGuard{URL: "https://guard.example.internal/check"}}
		}, wantURL},
		{"a webhook over http", func(r *v1alpha1.TakeCareRanger) {
			r.Spec.Level = v1alpha1.LevelExpert
			r.Spec.Extra = &v1alpha1.ExtraMarkers{Webhook: &v1alpha1.WebhookGuard{URL: "http://guard.example.internal"}}
		}, wantURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := ranger("main")
			tt.mutate(r)
			checkError(t, create(t, r), tt.want)
		})
	}
}

// Spec 09 §2-3: the defaults, the shipped material on and the level
// Apprentice.
func TestRangerDefaults(t *testing.T) {
	r := ranger("main")
	checkError(t, create(t, r), "")
	var got v1alpha1.TakeCareRanger
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(r), &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Level != v1alpha1.LevelApprentice {
		t.Errorf("level %q, want Apprentice", got.Spec.Level)
	}
	if len(got.Spec.Masking.Builtins) != 4 {
		t.Errorf("masking.builtins %v, want the four", got.Spec.Masking.Builtins)
	}
	if got.Spec.Filtering.Shipped == nil || !*got.Spec.Filtering.Shipped {
		t.Errorf("filtering.shipped %v, want true", got.Spec.Filtering.Shipped)
	}
}
