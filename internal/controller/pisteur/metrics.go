// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"errors"
	"fmt"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// labelCheck is the metrics' label holding a check's id.
const labelCheck = "check"

// Metrics are the Pisteur's (spec 17 §12): gauges of the last completed
// sweep, counters of resolved findings and sweeps, and the sweeps'
// duration.
type Metrics struct {
	Findings   *prometheus.GaugeVec
	Resolved   *prometheus.CounterVec
	BlindSpots *prometheus.GaugeVec
	Sweeps     *prometheus.CounterVec
	Duration   prometheus.Histogram
}

// NewMetrics registers the Pisteur's metrics, or returns the ones already
// registered.
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	m := &Metrics{
		Findings: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: semconv.MetricPisteurFindings,
			Help: "Open findings of the Pisteur's last completed sweep, by family, severity and check."}, []string{"family", "severity", labelCheck}),
		Resolved: prometheus.NewCounterVec(prometheus.CounterOpts{Name: semconv.MetricPisteurResolved,
			Help: "Findings of the Pisteur no longer seen at a sweep, by family and check."}, []string{"family", labelCheck}),
		BlindSpots: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: semconv.MetricPisteurBlindSpots,
			Help: "1 per check and blind spot reason of the Pisteur's last completed sweep: what it could not read."}, []string{labelCheck, "reason"}),
		Sweeps: prometheus.NewCounterVec(prometheus.CounterOpts{Name: semconv.MetricPisteurSweeps,
			Help: "Sweeps of the Pisteur, by outcome: completed, failed."}, []string{"outcome"}),
		Duration: prometheus.NewHistogram(prometheus.HistogramOpts{Name: semconv.MetricPisteurSweepDuration,
			Help: "How long a sweep of the Pisteur takes.", Buckets: []float64{.01, .05, .1, .5, 1, 5, 30}}),
	}
	var err error
	if m.Findings, err = register(reg, m.Findings); err != nil {
		return nil, err
	}
	if m.Resolved, err = register(reg, m.Resolved); err != nil {
		return nil, err
	}
	if m.BlindSpots, err = register(reg, m.BlindSpots); err != nil {
		return nil, err
	}
	if m.Sweeps, err = register(reg, m.Sweeps); err != nil {
		return nil, err
	}
	if m.Duration, err = register(reg, m.Duration); err != nil {
		return nil, err
	}
	return m, nil
}

// register registers c, or returns the collector of its name already
// registered.
func register[T prometheus.Collector](reg prometheus.Registerer, c T) (T, error) {
	err := reg.Register(c)
	if err == nil {
		return c, nil
	}
	if already, ok := errors.AsType[prometheus.AlreadyRegisteredError](err); ok {
		if existing, ok := already.ExistingCollector.(T); ok {
			return existing, nil
		}
	}
	return c, fmt.Errorf("register the Pisteur's metrics: %w", err)
}

// record sets the gauges from a completed sweep.
func (m *Metrics) record(findings []v1alpha1.PisteurFinding, checks []v1alpha1.PisteurCheckStatus) {
	if m == nil {
		return
	}
	m.Findings.Reset()
	for _, f := range findings {
		m.Findings.WithLabelValues(string(f.Family), string(f.Severity), string(f.Check)).Inc()
	}
	m.BlindSpots.Reset()
	for _, c := range checks {
		for _, r := range c.Reasons {
			m.BlindSpots.WithLabelValues(string(c.Check), string(r)).Set(1)
		}
	}
}

func (m *Metrics) resolved(f v1alpha1.PisteurFinding) {
	if m != nil {
		m.Resolved.WithLabelValues(string(f.Family), string(f.Check)).Inc()
	}
}

func (m *Metrics) sweep(outcome v1alpha1.SweepOutcome, seconds float64) {
	if m == nil {
		return
	}
	o := "completed"
	if outcome == v1alpha1.SweepFailed {
		o = "failed"
	}
	m.Sweeps.WithLabelValues(o).Inc()
	m.Duration.Observe(seconds)
}

// forget removes the gauges when the Pisteur goes.
func (m *Metrics) forget() {
	if m != nil {
		m.Findings.Reset()
		m.BlindSpots.Reset()
	}
}
