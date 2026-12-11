// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package alerts

import (
	"math"
	"sync"
	"time"
)

// Limits of the intake (spec 02 §1). Constants for now: a chart value
// would be a separate change.
//
// The limit is per operator replica: the intake runs on every replica
// (it needs no leader) and each one holds its own Limiter, the Service
// spreading deliveries across them. With the production chart's two
// replicas, one cluster may start 10 investigations at once and earn 2
// a minute; the Retry-After a 429 carries is the answering replica's.
const (
	// DefaultBurst is the investigations one cluster may start at once on
	// one replica: with two replicas, 10, half of the run queue
	// (runs.DefaultCapacity is 20).
	DefaultBurst = 5
	// DefaultRefill is how often one cluster earns one more investigation
	// on one replica: 60 an hour per replica at most, far above a real
	// cluster's distinct incidents once cooldown and grouping have folded
	// its alerts.
	DefaultRefill = time.Minute
	// DefaultMaxBuckets bounds the clusters the limiter remembers. A
	// bucket is keyed only by an authenticated cluster, so the keys are
	// already bounded by the connectors; this is a second bound.
	DefaultMaxBuckets = 1024
	// MaxAlertsPerWebhook is the firing alerts one delivery may have
	// handled; past it they are counted over_cap. Resolved alerts past it
	// are still handled: they only stamp an existing investigation, and
	// Alertmanager sorts a group's alerts, so dropping them would drop
	// the same resolutions on every notification. Alertmanager's
	// max_alerts is the sender's own bound.
	MaxAlertsPerWebhook = 200
	// RequestTimeout bounds the work of one delivery, below the intake
	// server's write timeout, so that a slow API server answers 503,
	// which Alertmanager retries, rather than a cut connection.
	RequestTimeout = 45 * time.Second
)

// Limiter is a token bucket per cluster: a cluster spends one token for
// each investigation it starts, and earns one back every Refill, up to
// Burst. One cluster's alerts never spend another's tokens. Memory is
// bounded by MaxBuckets: past it, idle (full) buckets are dropped first,
// and a cluster that still finds no room shares one overflow bucket.
type Limiter struct {
	Burst      int
	Refill     time.Duration
	MaxBuckets int

	mu       sync.Mutex
	buckets  map[string]*bucket
	overflow bucket
}

type bucket struct {
	tokens float64
	at     time.Time
	used   bool
}

// NewLimiter returns a limiter with the intake's defaults.
func NewLimiter() *Limiter {
	return &Limiter{Burst: DefaultBurst, Refill: DefaultRefill, MaxBuckets: DefaultMaxBuckets}
}

// Take spends one of the cluster's tokens. When none is left it returns
// false and how long until the next one.
func (l *Limiter) Take(cluster string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.bucket(cluster, now)
	l.fill(b, now)
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) * float64(l.Refill))
	return false, wait
}

// Give returns a token taken for an investigation that was not created.
func (l *Limiter) Give(cluster string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.bucket(cluster, now)
	l.fill(b, now)
	b.tokens = math.Min(b.tokens+1, float64(l.Burst))
}

// Len is the number of buckets held, the overflow one aside.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// fill adds the tokens earned since the bucket was last seen.
func (l *Limiter) fill(b *bucket, now time.Time) {
	if !b.used {
		b.tokens, b.at, b.used = float64(l.Burst), now, true
		return
	}
	if now.After(b.at) {
		b.tokens = math.Min(float64(l.Burst), b.tokens+float64(now.Sub(b.at))/float64(l.Refill))
		b.at = now
	}
}

// bucket finds or makes the cluster's bucket; l.mu is held.
func (l *Limiter) bucket(cluster string, now time.Time) *bucket {
	if b, ok := l.buckets[cluster]; ok {
		return b
	}
	if l.buckets == nil {
		l.buckets = map[string]*bucket{}
	}
	if len(l.buckets) >= l.MaxBuckets {
		for k, b := range l.buckets {
			l.fill(b, now)
			if b.tokens >= float64(l.Burst) {
				// A full bucket is the same as a new one: dropping it
				// changes nothing for its cluster.
				delete(l.buckets, k)
				break
			}
		}
	}
	if len(l.buckets) >= l.MaxBuckets {
		return &l.overflow
	}
	b := &bucket{}
	l.buckets[cluster] = b
	return b
}
