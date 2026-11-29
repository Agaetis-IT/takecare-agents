// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"errors"
	"fmt"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	mecanoagent "github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// The results of takecare_maintenances_total (spec 12 §15): a closed set.
const (
	resultCompleted = "completed"
	// resultUnreadable: Completed, but the answer could not be read.
	resultUnreadable = "unreadable"
	resultFailed     = "failed"
	resultAbandoned  = "abandoned"
)

// The results of takecare_proposals_total (spec 12 §15), what the
// operator sees of a pull request: the agent calls propose_change through
// the gateway, so whether the server opened, reused or refused one is
// not the operator's to see.
const (
	// proposalOpened: kept in the plan, opened or reused by the server.
	proposalOpened = "opened"
	// proposalDropped: reported by the answer and dropped by the operator.
	proposalDropped = "dropped"
)

// labelMecano is every metric's Mécano label: its name, never an id.
const labelMecano = "mecano"

// fleetKinds maps a finding's kind to its label on takecare_fleet_findings
// (spec 12 §15): a closed set, every value set on each record so that a
// kind gone to zero reads zero.
var fleetKinds = map[v1alpha1.FindingKind]string{
	v1alpha1.FindingBehind:       "behind",
	v1alpha1.FindingEndOfSupport: "eos",
	v1alpha1.FindingRemovedAPI:   "removedApi",
	v1alpha1.FindingCertificate:  "cert",
	v1alpha1.FindingDrift:        "drift",
}

// MaintenanceMetrics are the Mécano's metrics (spec 12 §15): the
// maintenances ended, per Mécano, trigger and result, counted once by the
// writer whose patch ended them; and the fleet's state now, a gauge from
// each Mécano's last completed maintenance. Every label is a name or a
// closed set: a few series per Mécano, removed when it goes.
type MaintenanceMetrics struct {
	Ended     *prometheus.CounterVec
	Findings  *prometheus.GaugeVec
	Proposals *prometheus.CounterVec
}

// NewMaintenanceMetrics registers the Mécano's metrics, or returns the
// ones already registered.
func NewMaintenanceMetrics(reg prometheus.Registerer) (*MaintenanceMetrics, error) {
	ended, err := register(reg, prometheus.NewCounterVec(prometheus.CounterOpts{Name: semconv.MetricMaintenances,
		Help: "Maintenances ended, counted once, per Mécano, by trigger and result: completed, unreadable (completed, the answer not read), failed, abandoned (ended by the operator at its bound)."},
		[]string{labelMecano, "trigger", "result"}), semconv.MetricMaintenances)
	if err != nil {
		return nil, err
	}
	findings, err := register(reg, prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: semconv.MetricFleetFindings,
		Help: "Findings of each Mécano's last completed, non-silent maintenance, by kind: behind, eos (end of support), removedApi, cert, drift. The fleet's state now."},
		[]string{labelMecano, "kind"}), semconv.MetricFleetFindings)
	if err != nil {
		return nil, err
	}
	proposals, err := register(reg, prometheus.NewCounterVec(prometheus.CounterOpts{Name: semconv.MetricProposals,
		Help: "Pull requests of the Mécano's answers, per Mécano, by result: opened (kept in the plan, opened or reused by the propose server), dropped (off the maintenance's repositories, branch or forge, or in a silent maintenance)."},
		[]string{labelMecano, "result"}), semconv.MetricProposals)
	if err != nil {
		return nil, err
	}
	return &MaintenanceMetrics{Ended: ended, Findings: findings, Proposals: proposals}, nil
}

// register registers c, or returns the collector of the same kind
// already registered under its name.
func register[T prometheus.Collector](reg prometheus.Registerer, c T, name string) (T, error) {
	err := reg.Register(c)
	if err == nil {
		return c, nil
	}
	if already, ok := errors.AsType[prometheus.AlreadyRegisteredError](err); ok {
		if existing, ok := already.ExistingCollector.(T); ok {
			return existing, nil
		}
	}
	return c, fmt.Errorf("register %s: %w", name, err)
}

// End counts a maintenance that ended. Each end writer calls it only when
// its own patch ended the maintenance, so a maintenance counts once.
func (m *MaintenanceMetrics) End(mt *v1alpha1.TakeCareMaintenance, result string) {
	if m == nil {
		return
	}
	trigger := mt.Spec.Trigger
	if trigger == "" {
		trigger = v1alpha1.MaintenanceTriggerOnDemand
	}
	m.Ended.WithLabelValues(mt.Spec.MecanoRef.Name, string(trigger), result).Inc()
}

// Propose counts a maintenance's pull requests, once, with its end:
// the ones its plan kept, and dropped, the ones its answer reported that
// the operator dropped.
func (m *MaintenanceMetrics) Propose(mt *v1alpha1.TakeCareMaintenance, st *v1alpha1.TakeCareMaintenanceStatus, dropped int) {
	if m == nil {
		return
	}
	if st.Plan != nil && len(st.Plan.PullRequests) > 0 {
		m.Proposals.WithLabelValues(mt.Spec.MecanoRef.Name, proposalOpened).Add(float64(len(st.Plan.PullRequests)))
	}
	if dropped > 0 {
		m.Proposals.WithLabelValues(mt.Spec.MecanoRef.Name, proposalDropped).Add(float64(dropped))
	}
}

// resultOf is the result of an outcome the runner wrote.
func resultOf(st *v1alpha1.TakeCareMaintenanceStatus) string {
	switch {
	case st.Phase != v1alpha1.RunCompleted:
		return resultFailed
	case st.Reason == mecanoagent.ErrUnreadable.Error():
		return resultUnreadable
	}
	return resultCompleted
}

// Record sets a Mécano's gauge from its last completed maintenance: one
// read, not silent (a bench's runs are not the fleet).
func (m *MaintenanceMetrics) Record(mt *v1alpha1.TakeCareMaintenance) {
	if m == nil || !counts(mt) {
		return
	}
	n := make(map[string]int, len(fleetKinds))
	for _, kind := range fleetKinds {
		n[kind] = 0
	}
	for _, f := range mt.Status.Findings {
		if kind, ok := fleetKinds[f.Kind]; ok {
			n[kind]++
		}
	}
	for kind, v := range n {
		m.Findings.WithLabelValues(mt.Spec.MecanoRef.Name, kind).Set(float64(v))
	}
}

// counts says whether a maintenance sets its Mécano's gauge.
func counts(mt *v1alpha1.TakeCareMaintenance) bool {
	return mt.Status.Phase == v1alpha1.RunCompleted && resultOf(&mt.Status) == resultCompleted && !mt.Spec.Silent
}

// Seed sets each Mécano's gauge from its last completed maintenance, at a
// leader's start.
func (m *MaintenanceMetrics) Seed(maintenances []v1alpha1.TakeCareMaintenance) {
	if m == nil {
		return
	}
	last := map[string]*v1alpha1.TakeCareMaintenance{}
	for i := range maintenances {
		mt := &maintenances[i]
		if !counts(mt) || mt.Status.CompletedAt == nil {
			continue
		}
		if l := last[mt.Spec.MecanoRef.Name]; l == nil || l.Status.CompletedAt.Before(mt.Status.CompletedAt) {
			last[mt.Spec.MecanoRef.Name] = mt
		}
	}
	for _, mt := range last {
		m.Record(mt)
	}
}

// Forget removes a Mécano's series, when it goes.
func (m *MaintenanceMetrics) Forget(mecano string) {
	if m == nil {
		return
	}
	m.Ended.DeletePartialMatch(prometheus.Labels{labelMecano: mecano})
	m.Findings.DeletePartialMatch(prometheus.Labels{labelMecano: mecano})
	m.Proposals.DeletePartialMatch(prometheus.Labels{labelMecano: mecano})
}
