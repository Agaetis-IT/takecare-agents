// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// counting is a usage source whose counters grow by one call, 100 input
// and 10 output tokens at each snapshot.
type counting struct {
	mu sync.Mutex
	n  float64
}

func (c *counting) Snapshot(context.Context) (usage.Counters, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return usage.Counters{ModelCalls: c.n, Input: 100 * c.n, Output: 10 * c.n}, nil
}

// The usage a maintenance records is counted once, on its Mécano's
// series; a resumed maintenance, whose start was not measured, counts
// nothing.
func TestRunnerCountsUsage(t *testing.T) {
	for _, tc := range []struct {
		name    string
		resumed bool
	}{{"measured", false}, {"resumed", true}} {
		t.Run(tc.name, func(t *testing.T) {
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
			if tc.resumed {
				start := metav1.NewTime(time.Now().Truncate(time.Second))
				mt = unitMaintenance(mtName, v1alpha1.RunRunning, nil)
				mt.Status.StartedAt = &start
				mt.Status.Engine = &v1alpha1.EngineRun{Kind: engineKind, Agent: agentMecano, TaskID: firstTask}
			}
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
			var p v1alpha1.TakeCarePlatform
			if err := f.c.Get(context.Background(), client.ObjectKey{Name: platformName}, &p); err != nil {
				t.Fatal(err)
			}
			p.Spec.Models = []v1alpha1.ModelSpec{{Name: "default", Model: "m", Pricing: &v1alpha1.Pricing{InputPerMTok: "1", OutputPerMTok: "2", Currency: "EUR"}}}
			if err := f.c.Update(context.Background(), &p); err != nil {
				t.Fatal(err)
			}
			counted, err := usage.NewMetrics(prometheus.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			f.w.Usage = func(*v1alpha1.TakeCarePlatform) usage.Source { return &counting{} }
			f.w.UsageMetrics = counted
			if tc.resumed {
				f.start(t) // the runner resumes what it finds Running
			} else {
				f.start(t, mt)
			}
			got := f.wait(t, mtName, "ended", isEnded)
			if tc.resumed {
				if got.Status.Usage != nil {
					t.Fatalf("a resumed maintenance measured %+v", got.Status.Usage)
				}
				if n := testutil.CollectAndCount(counted.Tokens) + testutil.CollectAndCount(counted.Cost); n != 0 {
					t.Errorf("%d usage series after a resume", n)
				}
				return
			}
			if u := got.Status.Usage; u == nil || u.InputTokens != 100 || u.OutputTokens != 10 {
				t.Fatalf("usage %+v", u)
			}
			// The runner counts right after the end write the test saw, so
			// the test waits for the count.
			eventually(t, "the usage counted", func() (bool, string) {
				in := testutil.ToFloat64(counted.Tokens.WithLabelValues(v1alpha1.KindTakeCareMecano, mecanoName, usage.TokensInput))
				out := testutil.ToFloat64(counted.Tokens.WithLabelValues(v1alpha1.KindTakeCareMecano, mecanoName, usage.TokensOutput))
				cost := testutil.ToFloat64(counted.Cost.WithLabelValues(v1alpha1.KindTakeCareMecano, mecanoName, "EUR"))
				return in == 100 && out == 10 && cost > 0, fmt.Sprintf("counted input %v, output %v, cost %v; want 100, 10 and the run's cost", in, out, cost)
			})
		})
	}
}
