// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// The token types of takecare_usage_tokens_total: a closed set whose three
// values add up to a run's tokens.
const (
	TokensInput       = "input"
	TokensCachedInput = "cached_input"
	TokensOutput      = "output"
)

// Metrics count what the finished runs cost, from their status.usage: the
// tokens per role and type, and the estimated cost per role and currency.
// Every label is a kind, a name or a closed set: a few series per role.
type Metrics struct {
	Tokens *prometheus.CounterVec
	Cost   *prometheus.CounterVec
}

// NewMetrics registers the usage metrics, or returns the ones already
// registered.
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	tokens, err := register(reg, prometheus.NewCounterVec(prometheus.CounterOpts{Name: semconv.MetricUsageTokens,
		Help: "Tokens of the finished runs, added once per run from its recorded usage, per role kind, role name and type: input (without the cache reads), cached_input, output; the three add up to the run's tokens."},
		[]string{"role", "name", "type"}), semconv.MetricUsageTokens)
	if err != nil {
		return nil, err
	}
	cost, err := register(reg, prometheus.NewCounterVec(prometheus.CounterOpts{Name: semconv.MetricUsageCost,
		Help: "Estimated cost of the finished runs, added once per run from its recorded usage, per role kind, role name and currency; a run whose model has no pricing adds nothing."},
		[]string{"role", "name", "currency"}), semconv.MetricUsageCost)
	if err != nil {
		return nil, err
	}
	return &Metrics{Tokens: tokens, Cost: cost}, nil
}

func register(reg prometheus.Registerer, c *prometheus.CounterVec, name string) (*prometheus.CounterVec, error) {
	err := reg.Register(c)
	if err == nil {
		return c, nil
	}
	if already, ok := errors.AsType[prometheus.AlreadyRegisteredError](err); ok {
		if existing, ok := already.ExistingCollector.(*prometheus.CounterVec); ok {
			return existing, nil
		}
	}
	return c, fmt.Errorf("register %s: %w", name, err)
}

// Count adds a finished run's usage to its role's counters. The caller
// calls it once per run: where its own write recorded the usage, never on
// a write that found the usage already there. A nil usage (not measured)
// adds nothing.
func (m *Metrics) Count(kind, name string, u *v1alpha1.Usage) {
	if m == nil || u == nil {
		return
	}
	cached := min(max(u.CachedInputTokens, 0), max(u.InputTokens, 0))
	for typ, v := range map[string]int64{
		TokensInput: max(u.InputTokens, 0) - cached, TokensCachedInput: cached, TokensOutput: max(u.OutputTokens, 0),
	} {
		m.Tokens.WithLabelValues(kind, name, typ).Add(float64(v))
	}
	if amount, currency, ok := cost(u.EstimatedCost); ok {
		m.Cost.WithLabelValues(kind, name, currency).Add(amount)
	}
}

// cost reads an estimated cost, "<decimal> <currency>" as Record writes
// it; a missing currency reads empty.
func cost(s string) (float64, string, bool) {
	fields := strings.Fields(s)
	if len(fields) == 0 || len(fields) > 2 {
		return 0, "", false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || !(v >= 0) || math.IsInf(v, 0) {
		return 0, "", false
	}
	if len(fields) == 1 {
		return v, "", true
	}
	return v, fields[1], true
}
