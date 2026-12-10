// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	kevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// platformName is the platform's name, the one the operator reads.
const platformName = "main"

// lagGate is the engine's view of the agent's rendering: lagging for the
// first lag reads, then current; early counts the runs started while it
// still lagged.
type lagGate struct {
	mu     sync.Mutex
	lag    int
	reads  int
	engine *fakeRuns
	early  int
}

func (g *lagGate) AgentCurrent(context.Context, string, string) (engine.Readiness, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reads++
	if g.reads <= g.lag {
		g.engine.mu.Lock()
		g.early += g.engine.starts
		g.engine.mu.Unlock()
		return engine.Readiness{Reason: "AgentGenerationPending"}, nil
	}
	return engine.Readiness{Ready: true, Reason: "AgentReady"}, nil
}

// A new run is sent only once the engine runs the agent's current
// rendering: right after a level change or an equipping, kagent reports
// the old rendering Ready while the old pod is still on its way out. A
// gate that catches up lets the run complete; one that never does ends the
// record StartFailed, sent nowhere, its usage that of a run that never
// reached the engine.
func TestRunWaitsForTheAgentsRendering(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		lag    int
		phase  v1alpha1.RunPhase
		starts int
	}{
		{name: "catches up", lag: 3, phase: v1alpha1.PhaseCompleted, starts: 1},
		{name: "never current", lag: 1 << 20, phase: v1alpha1.PhaseFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &v1alpha1.TakeCareDoc{Name: docName, Namespace: ns}
			d.Spec.Investigation.MaxConcurrent = 1
			for _, ct := range []string{v1alpha1.ConditionReady, v1alpha1.ConditionEngineReady} {
				meta.SetStatusCondition(&d.Status.Conditions, metav1.Condition{Type: ct, Status: metav1.ConditionTrue, Reason: testReason})
			}
			inv := &v1alpha1.TakeCareInvestigation{Name: "doc-gated", Namespace: ns}
			inv.Spec.RoleRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareDoc, Name: docName}
			inv.Spec.Alert = v1alpha1.AlertRecord{Name: alertName}
			inv.Status.Phase = v1alpha1.PhaseQueued
			p := &v1alpha1.TakeCarePlatform{Name: platformName}
			p.Status.GatewayURL = "http://gw"
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(d, inv, p).
				WithStatusSubresource(&v1alpha1.TakeCareInvestigation{}, &v1alpha1.TakeCareDoc{}).Build()
			engineFake := &fakeRuns{scripts: map[string][]poll{task1: {completed}}, traces: map[string]string{}}
			gate := &lagGate{lag: tc.lag, engine: engineFake}
			w := &Worker{
				Client: c, Recorder: kevents.NewFakeRecorder(10), Queue: runs.NewQueue(0),
				Executor:   &runs.Executor{Engine: engineFake, Role: docName, Interval: time.Millisecond},
				Tracer:     sdktrace.NewTracerProvider().Tracer("test"),
				EngineKind: engineKind, EngineNamespace: engineKind, GateRetry: time.Millisecond,
				Agents: gate, AgentWait: 100 * time.Millisecond,
			}
			w.running, w.inFlightRecords, w.freed = map[types.NamespacedName]int{}, map[types.NamespacedName]bool{}, make(chan struct{}, 1)
			ctx := context.Background()
			key := client.ObjectKeyFromObject(inv)
			w.admit(ctx, key)
			w.wg.Wait()
			var got v1alpha1.TakeCareInvestigation
			if err := c.Get(ctx, key, &got); err != nil {
				t.Fatal(err)
			}
			if got.Status.Phase != tc.phase || engineFake.starts != tc.starts || gate.early != 0 {
				t.Fatalf("phase %s (%q), %d starts (%d while the agent lagged), want %s and %d",
					got.Status.Phase, got.Status.Reason, engineFake.starts, gate.early, tc.phase, tc.starts)
			}
			if gate.reads <= min(tc.lag, 2) {
				t.Errorf("the gate was read %d times", gate.reads)
			}
			if tc.phase != v1alpha1.PhaseFailed {
				return
			}
			if !strings.HasPrefix(got.Status.Reason, ReasonStartFailed+": the engine does not run the agent's current rendering") {
				t.Errorf("reason %q", got.Status.Reason)
			}
			if cond := meta.FindStatusCondition(got.Status.Conditions, ConditionUsageAttributed); cond == nil || cond.Message != usageNeverReachedEngine {
				t.Errorf("UsageAttributed %+v, want %q", cond, usageNeverReachedEngine)
			}
		})
	}
}
