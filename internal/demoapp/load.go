// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package demoapp

import (
	"context"
	"runtime"
	"time"
)

// loadSlice is how often the load is corrected: short beside the metrics'
// scrape interval, so that each scrape reads the target.
const loadSlice = 100 * time.Millisecond

// Load is the CPU the process uses in mode load, in cores: Quiet, and Peak
// between two instants. The instants are absolute, so that every pod plays
// the same peak whenever it started, one the autoscaler adds included.
type Load struct {
	Quiet, Peak      float64
	PeakFrom, PeakTo time.Time
}

// At is the target at an instant; without instants there is no peak.
func (l Load) At(t time.Time) float64 {
	if !t.Before(l.PeakFrom) && t.Before(l.PeakTo) {
		return l.Peak
	}
	return l.Quiet
}

// UseCPU holds the process's CPU use at the load's target until ctx ends.
// cpu is the CPU time the process has used: what it uses to serve its
// probes and its metrics counts, so the target is the pod's whole use.
func (a *App) UseCPU(ctx context.Context, cpu func() time.Duration) {
	tick := time.NewTicker(loadSlice)
	defer tick.Stop()
	b := burner{cpu: cpu, used: cpu()}
	for last := time.Now(); ; {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			now := time.Now()
			b.burn(a.cfg.Load.At(a.now()), now.Sub(last))
			last = now
		}
	}
}

// burner owes the CPU time the target asked for and the process has not
// used yet.
type burner struct {
	cpu        func() time.Duration
	used, owed time.Duration
}

// burn works until the process has used target cores over the time elapsed
// since the last call. What a busy machine did not give is owed for one
// slice at most: a late burst would read as a peak.
func (b *burner) burn(target float64, elapsed time.Duration) {
	used := b.cpu()
	b.owed += time.Duration(target*float64(elapsed)) - (used - b.used)
	b.owed = max(-loadSlice, min(loadSlice, b.owed))
	b.used = used
	for start := time.Now(); b.cpu() < used+b.owed && time.Since(start) < loadSlice; {
		work()
	}
}

// work is a few microseconds of arithmetic the compiler keeps.
func work() {
	x := uint64(1)
	for range 5000 {
		x = x*6364136223846793005 + 1442695040888963407
	}
	runtime.KeepAlive(x)
}
