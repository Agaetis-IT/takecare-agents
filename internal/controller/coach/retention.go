// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

const defaultSweepInterval = time.Hour

// Sweeper deletes the peak reviews past their retention, every hour, on
// the leader only (spec 19 §16). However old they are, each Coach keeps
// its newest ended review and, for each peak still in its spec, the newest
// ended review of that peak and the one its floor comes from. Where that
// newest one failed, was dropped or is silent, the newest completed,
// non-silent one is kept beside it. A Queued or Running review is never
// deleted.
type Sweeper struct {
	Client    client.Client
	Namespace string
	// Retention is how long an ended review is kept;
	// DefaultReviewRetention if 0.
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
			log.FromContext(ctx).Error(err, "sweep the ended peak reviews")
		} else if n > 0 {
			log.FromContext(ctx).V(1).Info("deleted ended peak reviews past the retention", "count", n)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.clock().After(interval):
		}
	}
}

// Sweep deletes, once, the ended reviews past the retention but those
// their Coach keeps, and returns how many it deleted.
func (s *Sweeper) Sweep(ctx context.Context) (int, error) {
	retention := s.Retention
	if retention <= 0 {
		retention = DefaultReviewRetention
	}
	// The reviews first: the Coach of a review created between the two
	// reads is then always among the Coaches.
	var list v1alpha1.TakeCarePeakReviewList
	var coaches v1alpha1.TakeCareCoachList
	if err := s.Client.List(ctx, &list, client.InNamespace(s.Namespace)); err != nil {
		return 0, fmt.Errorf("list the peak reviews: %w", err)
	}
	if err := s.Client.List(ctx, &coaches, client.InNamespace(s.Namespace)); err != nil {
		return 0, fmt.Errorf("list the Coaches: %w", err)
	}
	keep := map[types.UID]bool{}
	for i := range coaches.Items {
		for _, rv := range kept(&coaches.Items[i], recordsOf(list.Items, &coaches.Items[i])) {
			keep[rv.UID] = true
		}
	}
	now := s.clock().Now()
	deleted := 0
	for i := range list.Items {
		rv := &list.Items[i]
		if !ended(rv.Status.Phase) || keep[rv.UID] || now.Sub(endedAt(rv)) < retention {
			continue
		}
		err := s.Client.Delete(ctx, rv, client.Preconditions{UID: &rv.UID})
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			continue
		}
		if err != nil {
			return deleted, fmt.Errorf("delete the peak review %s: %w", rv.Name, err)
		}
		deleted++
	}
	return deleted, nil
}

// kept are the reviews a Coach keeps however old.
func kept(c *v1alpha1.TakeCareCoach, h records) records {
	var out records
	add := func(rv *v1alpha1.TakeCarePeakReview) {
		if rv != nil {
			out = append(out, rv)
		}
	}
	newest := func(match func(*v1alpha1.TakeCarePeakReview) bool) *v1alpha1.TakeCarePeakReview {
		for _, rv := range h {
			if ended(rv.Status.Phase) && match(rv) {
				return rv
			}
		}
		return nil
	}
	// The newest, and the newest that says something.
	both := func(match func(*v1alpha1.TakeCarePeakReview) bool) {
		add(newest(match))
		add(newest(func(rv *v1alpha1.TakeCarePeakReview) bool {
			return rv.Status.Phase == v1alpha1.RunCompleted && !rv.Spec.Silent && match(rv)
		}))
	}
	both(func(*v1alpha1.TakeCarePeakReview) bool { return true })
	for _, p := range c.Spec.Peaks {
		both(func(rv *v1alpha1.TakeCarePeakReview) bool { return about(rv, p.Name) })
		covering, _ := h.covering(p)
		add(covering)
	}
	return out
}
