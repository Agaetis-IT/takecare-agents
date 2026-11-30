// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package verdict

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// Retention of the verdicts (ADR 0023), as the reviews': a verdict older
// than the retention goes, whatever its target became.
const (
	DefaultRetention     = 365 * 24 * time.Hour
	defaultSweepInterval = time.Hour
)

// Sweeper deletes the verdicts past their retention, every hour, on the
// leader only.
type Sweeper struct {
	Client    client.Client
	Namespace string
	// Retention is how long a verdict is kept; DefaultRetention if 0.
	Retention time.Duration
	// Interval between two sweeps; one hour if 0.
	Interval time.Duration
	// Clock is runs.WallClock when nil.
	Clock runs.Clock
}

// NeedLeaderElection implements manager.LeaderElectionRunnable.
func (*Sweeper) NeedLeaderElection() bool { return true }

func (s *Sweeper) clock() runs.Clock {
	if s.Clock == nil {
		return runs.WallClock
	}
	return s.Clock
}

// Start implements manager.Runnable: a sweep at start, then one per
// interval, until ctx ends.
func (s *Sweeper) Start(ctx context.Context) error {
	interval := s.Interval
	if interval <= 0 {
		interval = defaultSweepInterval
	}
	for {
		if n, err := s.Sweep(ctx); err != nil {
			log.FromContext(ctx).Error(err, "sweep the verdicts")
		} else if n > 0 {
			log.FromContext(ctx).V(1).Info("deleted verdicts past the retention", "count", n)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.clock().After(interval):
		}
	}
}

// Sweep deletes, once, the verdicts created longer ago than the
// retention, and returns how many it deleted.
func (s *Sweeper) Sweep(ctx context.Context) (int, error) {
	retention := s.Retention
	if retention <= 0 {
		retention = DefaultRetention
	}
	var list v1alpha1.TakeCareVerdictList
	if err := s.Client.List(ctx, &list, client.InNamespace(s.Namespace)); err != nil {
		return 0, fmt.Errorf("list the verdicts: %w", err)
	}
	now := s.clock().Now()
	deleted := 0
	for i := range list.Items {
		v := &list.Items[i]
		if now.Sub(v.CreationTimestamp.Time) < retention {
			continue
		}
		err := s.Client.Delete(ctx, v, client.Preconditions{UID: &v.UID})
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			continue
		}
		if err != nil {
			return deleted, fmt.Errorf("delete the verdict %s: %w", v.Name, err)
		}
		deleted++
	}
	return deleted, nil
}
