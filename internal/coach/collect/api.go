// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package collect is the Coach's collector (spec 19 §4 to §6): operator
// code, no model. It reads the scope's objects through the cluster
// connectors, checks each layer for each peak, and returns the review's
// facts in the API's own types.
//
// It lists each kind for its names, then gets each object, since the
// pinned server's list answers hold no spec field. A workload's answer
// carries its literal environment values: they are dropped as the answer
// is decoded, and no answer, nor a server's error text, is ever put in an
// error, a log or a result.
package collect

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// Caller calls a tool on an endpoint: *mcp.Client in the operator, a
// replay of recorded answers in the tests.
type Caller interface {
	Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error)
}

// Cluster is one cluster connector bound to the Coach.
type Cluster struct {
	// Connector is the TakeCareConnector's name, in blind spots.
	Connector string
	Endpoint  mcp.Endpoint
	// Namespaces are those of the Coach's scope this connector reads.
	Namespaces []string
	// NotReady: the connector is bound but not Ready. It is not called:
	// what it would have given is a blind spot ConnectorNotReady.
	NotReady bool
}

// Input is what one review reads.
type Input struct {
	// Spec is the Coach's: its scope, peaks and connectors.
	Spec v1alpha1.TakeCareCoachSpec
	// Peaks are the review's, by name; empty for every future peak.
	Peaks []v1alpha1.PeakName
	// Clusters are the bound cluster connectors, in the spec's order.
	Clusters []Cluster
	// Now is the review's start, the only clock the collector reads. A
	// peak is past when its end is not after Now.
	Now time.Time
}

// Result is what one review found: sorted, bounded and ready for the
// status, the same for the same answers. Every type is the API's.
type Result struct {
	// Peaks are the peaks as read, their baseline resolved, the nearest
	// first.
	Peaks []v1alpha1.ReviewedPeak `json:"peaks,omitempty"`
	// Findings by severity, peak, then workload.
	Findings []v1alpha1.PeakFinding `json:"findings,omitempty"`
	// Verdicts, one per future peak.
	Verdicts []v1alpha1.PeakVerdictLine `json:"verdicts,omitempty"`
	// Changes that would close findings.
	Changes    []v1alpha1.PeakChange     `json:"changes,omitempty"`
	BlindSpots []v1alpha1.PeakBlindSpot  `json:"blindSpots,omitempty"`
	Notes      []v1alpha1.PeakNote       `json:"notes,omitempty"`
	Counts     v1alpha1.PeakReviewCounts `json:"counts"`
}

// ErrUnknownPeak is returned when Input.Peaks names a peak the spec does
// not declare.
var ErrUnknownPeak = errors.New("the Coach declares no such peak")

// Collect reads the objects and returns the review's facts. It returns an
// error only when ctx ends or for ErrUnknownPeak, and then no Result; what
// it could not read is a blind spot of the Result.
func Collect(ctx context.Context, caller Caller, in Input) (Result, error) {
	rv := &review{}
	if err := rv.readPeaks(in); err != nil {
		return Result{}, err
	}
	rv.alwaysBlind(in.Spec.Connectors.Metrics)
	// The objects say how things stand now: nothing on a past peak.
	if len(rv.future) > 0 {
		spaces, err := read(ctx, caller, in, rv)
		if err != nil {
			return Result{}, fmt.Errorf("collect the scope's objects: %w", err)
		}
		for _, s := range spaces {
			for _, check := range []func(context.Context, *review) error{s.autoscaling, s.projections, s.vertical, s.disruption} {
				if err := check(ctx, rv); err != nil {
					return Result{}, fmt.Errorf("check the scope's objects: %w", err)
				}
			}
		}
	}
	return rv.result(), nil
}
