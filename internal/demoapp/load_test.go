// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package demoapp

import (
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var peakFrom = time.Date(2027, 1, 5, 8, 15, 0, 0, time.UTC)

func peakLoad() Load {
	return Load{Quiet: .044, Peak: .09, PeakFrom: peakFrom, PeakTo: peakFrom.Add(15 * time.Minute)}
}

func TestLoadAt(t *testing.T) {
	for _, tc := range []struct {
		name string
		load Load
		at   time.Time
		want float64
	}{
		{"before the peak", peakLoad(), peakFrom.Add(-time.Second), .044},
		{"at its start", peakLoad(), peakFrom, .09},
		{"in its last second", peakLoad(), peakFrom.Add(15*time.Minute - time.Second), .09},
		{"at its end", peakLoad(), peakFrom.Add(15 * time.Minute), .044},
		{"no peak", Load{Quiet: .044}, peakFrom, .044},
	} {
		if got := tc.load.At(tc.at); got != tc.want {
			t.Errorf("%s: %v cores, want %v", tc.name, got, tc.want)
		}
	}
}

// The process uses the target, what it uses besides the load included; a
// slice the machine gave no CPU for is not made up for later.
func TestBurn(t *testing.T) {
	var used time.Duration
	b := burner{cpu: func() time.Duration { used += 20 * time.Microsecond; return used }}
	play := func(target float64, slices int, besides time.Duration) float64 {
		before := used
		for range slices {
			used += besides
			b.burn(target, loadSlice)
		}
		return (used - before).Seconds() / (time.Duration(slices) * loadSlice).Seconds()
	}
	near := func(what string, got, want float64) {
		t.Helper()
		if got < want*.98 || got > want*1.02 {
			t.Errorf("%s: %.4f cores, want %.3f", what, got, want)
		}
	}
	near("quiet", play(.044, 600, 0), .044)
	near("quiet, 5 mCPU used besides", play(.044, 600, 500*time.Microsecond), .044)
	near("peak", play(.09, 600, 0), .09)
	b.burn(.09, time.Hour)
	if b.owed > loadSlice {
		t.Errorf("%s owed after an hour without CPU, want one slice at most", b.owed)
	}
}

// UseCPU follows the clock into the peak and out of it, and stops with its
// context.
func TestUseCPU(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := New(Config{Mode: ModeLoad, Load: peakLoad()}, io.Discard)
		start := time.Now()
		a.now = func() time.Time { return peakFrom.Add(-10*time.Second + time.Since(start)) }
		a.cfg.Load.PeakTo = peakFrom.Add(10 * time.Second)
		var used time.Duration
		done := make(chan struct{})
		go func() {
			a.UseCPU(t.Context(), func() time.Duration { used += 20 * time.Microsecond; return used })
			close(done)
		}()
		for _, want := range []float64{.044, .09, .044} {
			before := used
			time.Sleep(10 * time.Second)
			synctest.Wait()
			if got := (used - before).Seconds() / 10; got < want*.95 || got > want*1.05 {
				t.Errorf("%.4f cores, want %.3f", got, want)
			}
		}
		t.Cleanup(func() { <-done })
	})
}

// A loaded service serves as a healthy one: no error, no latency, and its
// banner says what it uses.
func TestLoadModeIsHealthy(t *testing.T) {
	a := New(Config{Mode: ModeLoad, Service: "checkout-api", Load: peakLoad(), ErrorBase: .001, ErrorPeak: .06}, io.Discard)
	if a.Progress() != 0 || a.cfg.ErrorRatio(1) != .001 {
		t.Errorf("progress %v, error ratio %v", a.Progress(), a.cfg.ErrorRatio(1))
	}
	if banner := strings.Join(a.Banner(), "\n"); !strings.Contains(banner, "mode=load") {
		t.Errorf("banner %q", banner)
	}
}
