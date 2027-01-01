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
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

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
	// Namespaces are those of the Coach's scope this connector declares.
	Namespaces []string
	// NotReady: the connector is bound but not Ready. It is not called:
	// what it would have given is a blind spot ConnectorNotReady.
	NotReady bool
}

// Covered are the scope's namespaces that a cluster connector declares, in
// the scope's order, whether the connector is Ready or not: the record of a
// past peak is written once, and a connector down for a minute must not cost
// it a namespace. The past peaks are read for these, and the metrics route
// admits no other (spec 19 §5.1, §11).
func Covered(scope []v1alpha1.Namespace, clusters []Cluster) []v1alpha1.Namespace {
	return slices.DeleteFunc(slices.Clone(scope), func(ns v1alpha1.Namespace) bool {
		return !slices.ContainsFunc(clusters, func(c Cluster) bool { return slices.Contains(c.Namespaces, string(ns)) })
	})
}

// Input is what one review reads.
type Input struct {
	// Spec is the Coach's: its scope, peaks and connectors.
	Spec v1alpha1.TakeCareCoachSpec
	// Peaks are the review's, by name; empty for every future peak.
	Peaks []v1alpha1.PeakName
	// Clusters are the bound cluster connectors, in the spec's order.
	Clusters []Cluster
	// Metrics is the bound metrics connector; nil when this review has not
	// proven its route, and nothing is then asked of it.
	Metrics *Metrics
	// Record asks for what the record of the review's past peak holds beside
	// its results.
	Record bool
	// ObjectsWithin bounds the reading of the record's objects, which comes
	// last; zero leaves it what ctx has left.
	ObjectsWithin time.Duration
	// Now is the review's start, by which everything is decided. A peak is
	// past when its end is not after Now.
	Now time.Time
	// Clock dates the reading of the record's objects, and nothing else;
	// without one it is dated Now.
	Clock func() time.Time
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
	Changes []v1alpha1.PeakChange `json:"changes,omitempty"`
	// Floor is the capacity each workload needs at each future peak, and
	// FloorIncomplete what has none, and why: a workload of the scope is in
	// one or the other, or under a peak's scope-wide entry.
	Floor           []v1alpha1.FloorLine       `json:"floor,omitempty"`
	FloorIncomplete []v1alpha1.FloorIncomplete `json:"floorIncomplete,omitempty"`
	BlindSpots      []v1alpha1.PeakBlindSpot   `json:"blindSpots,omitempty"`
	Notes           []v1alpha1.PeakNote        `json:"notes,omitempty"`
	Counts          v1alpha1.PeakReviewCounts  `json:"counts"`
	// Past is what the record of the review's past peak holds beside the
	// lists above; nil unless Input.Record asked for it.
	Past *Past `json:"-"`
	// Queries are the catalog's queries asked, by id: for the trace, not
	// the record.
	Queries []Asked `json:"-"`
}

// Asked counts what became of one query of the catalog, over the
// namespaces and windows it was asked on.
type Asked struct {
	ID              QueryID
	Asked, Answered int
}

// LayerOf is the layer of a check, empty for one this version does not
// run.
func LayerOf(c v1alpha1.PeakCheck) v1alpha1.PeakLayer { return rules[c].layer }

// ErrUnknownPeak is returned when Input.Peaks names a peak the spec does
// not declare.
var ErrUnknownPeak = errors.New("the Coach declares no such peak")

// ErrConnectorName is returned when a connector's name is not a DNS name, as
// every TakeCareConnector's is: a result writes it as it is.
var ErrConnectorName = errors.New("a connector's name is not a DNS name")

// connectorNames checks the names a result may hold. A Coach stored before
// the metrics connector was required has none.
func (in Input) connectorNames() error {
	valid := func(name string) bool { return len(validation.IsDNS1123Subdomain(name)) == 0 }
	if name := in.Spec.Connectors.Metrics; name != "" && !valid(name) {
		return ErrConnectorName
	}
	for _, c := range in.Clusters {
		if !valid(c.Connector) {
			return ErrConnectorName
		}
	}
	return nil
}

// Collect reads the objects and the series and returns the review's facts.
// It returns an error only when ctx ends, for ErrUnknownPeak or for
// ErrConnectorName, and then no Result; what it could not read is a blind
// spot of the Result. The end of the time while the record's objects are read
// is one too: the series, which do not last, are read by then.
func Collect(ctx context.Context, caller Caller, in Input) (Result, error) {
	if err := in.connectorNames(); err != nil {
		return Result{}, err
	}
	rv := &review{metrics: in.Spec.Connectors.Metrics, headroom: defaultHeadroom, warmup: defaultWarmup}
	if own := in.Spec.Readiness.HeadroomPercent; own != nil {
		rv.headroom = int(*own)
	}
	if own := in.Spec.Readiness.Warmup; own != nil {
		rv.warmup = own.Duration
	}
	if err := rv.readPeaks(in); err != nil {
		return Result{}, err
	}
	rv.alwaysBlind(in.Metrics)
	var m *meters
	if in.Metrics != nil && !in.Metrics.NotReady {
		m = &meters{caller: caller, endpoint: in.Metrics.Endpoint}
	}
	k := rv.keeper(in)
	// The objects say how things stand now: nothing on a past peak.
	if len(rv.future) > 0 {
		spaces, err := read(ctx, caller, in, mcp.CoachKinds, rv)
		if err != nil {
			return Result{}, fmt.Errorf("collect the scope's objects: %w", err)
		}
		peaks := []v1alpha1.PeakName{""}
		if m != nil {
			peaks = rv.future
			if err := m.future(ctx, rv, spaces, in.Now); err != nil {
				return Result{}, fmt.Errorf("read the peaks' baselines: %w", err)
			}
			if err := m.nodes(ctx, rv, in, spaces); err != nil {
				return Result{}, fmt.Errorf("read the nodes: %w", err)
			}
			rv.close(spaces)
		}
		for _, s := range spaces {
			checks := []func(context.Context, *review) error{s.autoscaling, s.vertical}
			for _, p := range peaks {
				checks = append(checks, func(ctx context.Context, rv *review) error { return s.projections(ctx, rv, p) },
					func(ctx context.Context, rv *review) error { return s.ranged(ctx, rv, p) },
					func(ctx context.Context, rv *review) error { return s.disruption(ctx, rv, p) })
			}
			for _, check := range checks {
				if err := check(ctx, rv); err != nil {
					return Result{}, fmt.Errorf("check the scope's objects: %w", err)
				}
			}
		}
	}
	if m != nil {
		if err := m.past(ctx, rv, k, in); err != nil {
			return Result{}, fmt.Errorf("read the past peaks: %w", err)
		}
	}
	if k != nil {
		if err := k.objects(ctx, caller, in); err != nil {
			return Result{}, fmt.Errorf("collect the record's objects: %w", err)
		}
	}
	out := rv.result()
	if k != nil {
		out.Past = k.past(rv)
	}
	if m != nil {
		out.Queries = m.tally
	}
	return out, nil
}
