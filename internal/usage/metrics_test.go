// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// A run's usage adds its tokens by type, the three adding up to the run's
// tokens, and its cost in its currency; nothing for a usage not measured.
func TestMetricsCount(t *testing.T) {
	m, err := NewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	const kind, name = v1alpha1.KindTakeCareDoc, "doc"
	m.Count(kind, name, &v1alpha1.Usage{InputTokens: 1000, CachedInputTokens: 400, OutputTokens: 50, EstimatedCost: "0.0125 EUR"})
	m.Count(kind, name, &v1alpha1.Usage{InputTokens: 10, OutputTokens: 5, EstimatedCost: "0.0010 EUR"})
	m.Count(kind, name, nil)
	for typ, want := range map[string]float64{TokensInput: 610, TokensCachedInput: 400, TokensOutput: 55} {
		if got := testutil.ToFloat64(m.Tokens.WithLabelValues(kind, name, typ)); got != want {
			t.Errorf("tokens %s = %v, want %v", typ, got, want)
		}
	}
	if got := testutil.ToFloat64(m.Cost.WithLabelValues(kind, name, "EUR")); got < 0.01349 || got > 0.01351 {
		t.Errorf("cost = %v, want 0.0135", got)
	}
	if n := testutil.CollectAndCount(m.Cost); n != 1 {
		t.Errorf("%d cost series, want 1", n)
	}

	// A nil Metrics counts nothing and does not panic.
	var none *Metrics
	none.Count(kind, name, &v1alpha1.Usage{InputTokens: 1})
}

func TestMetricsRegisterTwice(t *testing.T) {
	reg := prometheus.NewRegistry()
	a, err := NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	if a.Tokens != b.Tokens || a.Cost != b.Cost {
		t.Error("a second registration made new counters")
	}
}

// Only a cost as Record writes it is added: no pricing, garbage, a
// negative or non-finite amount add nothing.
func TestCostParse(t *testing.T) {
	for _, tc := range []struct {
		in       string
		amount   float64
		currency string
		ok       bool
	}{
		{"0.0093 USD", 0.0093, "USD", true},
		{"0.0093 ", 0.0093, "", true},
		{"", 0, "", false},
		{"x USD", 0, "", false},
		{"-1 USD", 0, "", false},
		{"NaN USD", 0, "", false},
		{"Inf USD", 0, "", false},
		{"1 USD extra", 0, "", false},
	} {
		amount, currency, ok := cost(tc.in)
		if amount != tc.amount || currency != tc.currency || ok != tc.ok {
			t.Errorf("cost(%q) = %v %q %v, want %v %q %v", tc.in, amount, currency, ok, tc.amount, tc.currency, tc.ok)
		}
	}
}
