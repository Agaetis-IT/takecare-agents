// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// refusedModel is an engine whose agent is Ready and whose model
// configuration's write the operator's own admission policies refuse.
type refusedModel struct {
	engine.Agents
	engine.Models
}

func (refusedModel) Endpoint(string, string) engine.Endpoint                    { return engine.Endpoint{} }
func (refusedModel) RenderedHash(context.Context, engine.Agent) (string, error) { return "held", nil }
func (refusedModel) Hash(engine.Agent) string                                   { return "held" }
func (refusedModel) EnsureModel(context.Context, engine.Model) error            { return nil }
func (refusedModel) AgentReadiness(context.Context, string, string) (engine.Readiness, error) {
	return engine.Readiness{Ready: true}, nil
}
func (refusedModel) ModelReadiness(context.Context, string, string) (engine.Readiness, error) {
	return engine.Readiness{Reason: engine.ReasonObjectDrifted}, nil
}

// An Intendant whose agent is Ready, suspended or not, looks again when
// its model configuration's write was refused: nothing wakes it soon once
// the policy admits it, and its Ready does not read ModelResolved.
func TestModelRefusedLooksAgain(t *testing.T) {
	for name, suspended := range map[string]bool{"surveying": false, "suspended": true} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			p := &v1alpha1.TakeCarePlatform{Name: "unit"}
			p.Spec.Models = []v1alpha1.ModelSpec{{Name: "default", Model: "m"}}
			p.Spec.Gateway.GatewayRef = &v1alpha1.ObjectRef{Name: "agentgateway-proxy"}
			p.Status.GatewayURL = gwURL
			conn := &v1alpha1.TakeCareConnector{Name: connMap, Namespace: ns}
			conn.Spec.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorMap}
			for _, tool := range []string{mcp.MapEntryTool, mcp.MapListTool} {
				conn.Status.Tools = append(conn.Status.Tools, v1alpha1.ToolStatus{Name: tool, Class: v1alpha1.ToolRead, Source: "annotation"})
			}
			meta.SetStatusCondition(&conn.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Test"})
			in := newIntendant("refused", func(in *v1alpha1.TakeCareIntendant) {
				in.Spec.Suspend = suspended
				in.Spec.Connectors = v1alpha1.IntendantConnectors{Map: []string{connMap}}
			})
			c := fakeClient(t, interceptor.Funcs{}, p, conn, in)
			r := &Reconciler{
				Client: c, Recorder: events.NewFakeRecorder(20), OperatorNamespace: ns, EngineNamespace: engineNS,
				Agents: refusedModel{}, Models: refusedModel{}, Now: func() time.Time { return testStart },
			}
			res, err := r.Reconcile(ctx, reconcileRequest(in.Name))
			if err != nil {
				t.Fatal(err)
			}
			var got v1alpha1.TakeCareIntendant
			if err := c.Get(ctx, client.ObjectKeyFromObject(in), &got); err != nil {
				t.Fatal(err)
			}
			for kind, want := range map[string]metav1.ConditionStatus{v1alpha1.ConditionEngineReady: metav1.ConditionTrue, v1alpha1.ConditionModelResolved: metav1.ConditionFalse} {
				if found := cond(&got, kind); found == nil || found.Status != want {
					t.Errorf("%s: %+v, want %s", kind, found, want)
				}
			}
			if res.RequeueAfter <= 0 || res.RequeueAfter > 10*time.Second {
				t.Errorf("looks again after %s, want at most 10s", res.RequeueAfter)
			}
		})
	}
}
