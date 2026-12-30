// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// Retention of the conversations (spec 16 §9, D7): 30 days after the last
// turn, and at most a count per Guide, the oldest first beyond it.
const (
	DefaultConversationRetention = 30 * 24 * time.Hour
	DefaultConversationMaxKept   = 5000
	defaultSweepInterval         = time.Hour
)

// Sweeper deletes the conversations past their retention, every hour, on
// the leader only. A turn that runs keeps its conversation.
type Sweeper struct {
	Client    client.Client
	Namespace string
	// Retention after the last turn; DefaultConversationRetention if 0.
	Retention time.Duration
	// MaxKept per Guide; DefaultConversationMaxKept if 0.
	MaxKept int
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
	interval := cmp.Or(s.Interval, defaultSweepInterval)
	for {
		if n, err := s.Sweep(ctx); err != nil {
			log.FromContext(ctx).Error(err, "sweep the conversations")
		} else if n > 0 {
			log.FromContext(ctx).V(1).Info("deleted conversations past the retention", "count", n)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.clock().After(interval):
		}
	}
}

// Sweep deletes, once, the conversations whose last turn is older than the
// retention, then, per Guide, the oldest beyond the count; it returns how
// many it deleted. A Queued or Running conversation is never deleted, and
// counts toward its Guide's cap; one written since it was listed, a turn
// added for one, is left to the next sweep.
func (s *Sweeper) Sweep(ctx context.Context) (int, error) {
	retention := cmp.Or(s.Retention, DefaultConversationRetention)
	maxKept := cmp.Or(s.MaxKept, DefaultConversationMaxKept)
	var list v1alpha1.TakeCareConversationList
	if err := s.Client.List(ctx, &list, client.InNamespace(s.Namespace)); err != nil {
		return 0, fmt.Errorf("list the conversations: %w", err)
	}
	byGuide := map[string][]*v1alpha1.TakeCareConversation{}
	for i := range list.Items {
		c := &list.Items[i]
		byGuide[c.Spec.Guide] = append(byGuide[c.Spec.Guide], c)
	}
	now := s.clock().Now()
	deleted := 0
	for _, convs := range byGuide {
		// Newest first: past maxKept, what is left is the oldest.
		slices.SortFunc(convs, func(a, b *v1alpha1.TakeCareConversation) int { return lastTurn(b).Compare(lastTurn(a)) })
		for i, c := range convs {
			if running(c) || (i < maxKept && now.Sub(lastTurn(c)) < retention) {
				continue
			}
			err := s.Client.Delete(ctx, c, client.Preconditions{UID: &c.UID, ResourceVersion: &c.ResourceVersion})
			if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
				continue
			}
			if err != nil {
				return deleted, fmt.Errorf("delete the conversation %s: %w", c.Name, err)
			}
			deleted++
		}
	}
	return deleted, nil
}

func running(c *v1alpha1.TakeCareConversation) bool {
	return c.Status.Phase == v1alpha1.RunQueued || c.Status.Phase == v1alpha1.RunRunning
}

// lastTurn is when the conversation's last turn ended: its record says so,
// else its last turn's time, else its end, else its creation.
func lastTurn(c *v1alpha1.TakeCareConversation) time.Time {
	switch {
	case c.Status.LastTurnTime != nil:
		return c.Status.LastTurnTime.Time
	case len(c.Status.Turns) > 0:
		return c.Status.Turns[len(c.Status.Turns)-1].Time.Time
	case c.Status.CompletedAt != nil:
		return c.Status.CompletedAt.Time
	}
	return c.CreationTimestamp.Time
}
