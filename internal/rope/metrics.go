// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"errors"
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
)

// Refusal reasons, the values of takecare_guide_refused_total's reason
// (spec 16 §12).
const (
	RefusedContextUnknown = "context-unknown"
	RefusedTurnRunning    = "turn-running"
	RefusedEnded          = "conversation-ended"
	RefusedQueueFull      = "queue-full"
	RefusedTooLong        = "too-long"
	RefusedEmpty          = "empty"
	RefusedSecretShape    = "secret-shape"
	RefusedContextGiven   = "context-given"
	RefusedCallerCheck    = "caller-check"
	RefusedUnmaskable     = "unmaskable"
	labelGuide            = "guide"
	labelReason           = "reason"
	labelMode, labelChan  = "mode", "channel"
	labelOutcome          = "outcome"
)

// Metrics are the Guide's metrics (spec 16 §12). The caller is never a
// label: the gateway's request counters carry the route, the record names
// the caller. A guide label is set only for a Guide that exists, so that a
// caller cannot mint label values with the path.
type Metrics struct {
	Turns   *prometheus.CounterVec
	Refused *prometheus.CounterVec
	Dropped *prometheus.CounterVec
	Queue   *prometheus.GaugeVec
}

// NewMetrics creates and registers the Guide's metrics; registering twice
// returns the existing ones.
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	m := &Metrics{
		Turns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "takecare_guide_turns_total", Help: "Turns of the Guide by mode, channel and outcome (Answered, Asked, Refused, Failed).",
		}, []string{labelGuide, labelMode, labelChan, labelOutcome}),
		Refused: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "takecare_guide_refused_total", Help: "Calls the Rope's endpoint refused, by reason.",
		}, []string{labelGuide, labelReason}),
		Dropped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "takecare_guide_sources_dropped_total", Help: "Sources an answer cited that no tool call of its run read, or that the Ranger's masking changes.",
		}, []string{labelGuide}),
		Queue: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "takecare_guide_queue_depth", Help: "Turns of the Guide waiting for a run.",
		}, []string{labelGuide}),
	}
	var err error
	if m.Turns, err = registerCounter(reg, m.Turns); err != nil {
		return nil, err
	}
	if m.Refused, err = registerCounter(reg, m.Refused); err != nil {
		return nil, err
	}
	if m.Dropped, err = registerCounter(reg, m.Dropped); err != nil {
		return nil, err
	}
	if err := reg.Register(m.Queue); err != nil {
		already, ok := errors.AsType[prometheus.AlreadyRegisteredError](err)
		if !ok {
			return nil, fmt.Errorf("register the Guide's metrics: %w", err)
		}
		g, ok := already.ExistingCollector.(*prometheus.GaugeVec)
		if !ok {
			return nil, fmt.Errorf("register the Guide's metrics: %w", err)
		}
		m.Queue = g
	}
	return m, nil
}

func registerCounter(reg prometheus.Registerer, c *prometheus.CounterVec) (*prometheus.CounterVec, error) {
	if err := reg.Register(c); err != nil {
		if already, ok := errors.AsType[prometheus.AlreadyRegisteredError](err); ok {
			if existing, ok := already.ExistingCollector.(*prometheus.CounterVec); ok {
				return existing, nil
			}
		}
		return nil, fmt.Errorf("register the Guide's metrics: %w", err)
	}
	return c, nil
}

// Refuse counts a refusal; a nil Metrics counts nothing.
func (m *Metrics) Refuse(guide, reason string) {
	if m != nil {
		m.Refused.WithLabelValues(guide, reason).Inc()
	}
}

// Turn counts a turn's end.
func (m *Metrics) Turn(guide, mode, channel, outcome string) {
	if m != nil {
		m.Turns.WithLabelValues(guide, mode, channel, outcome).Inc()
	}
}

// Drop counts the sources a run did not read or the masking changed.
func (m *Metrics) Drop(guide string, n int) {
	if m != nil && n > 0 {
		m.Dropped.WithLabelValues(guide).Add(float64(n))
	}
}

// Depth sets a Guide's queue depth.
func (m *Metrics) Depth(guide string, n int) {
	if m != nil {
		m.Queue.WithLabelValues(guide).Set(float64(n))
	}
}
