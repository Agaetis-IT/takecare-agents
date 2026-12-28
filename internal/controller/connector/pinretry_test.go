// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"context"
	"errors"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// round is one discovery round: what its two sessions answer, how long
// after the previous round it runs, and what it must leave.
type round struct {
	after time.Duration
	// sessions is what each tools/list answers.
	sessions func() *sessions
	// respec changes the connector's spec before the round.
	respec     bool
	wantReason string
	wantNext   time.Duration
}

// reportConnector is a report connector at its first generation.
func reportConnector(uid types.UID) *v1alpha1.TakeCareConnector {
	return &v1alpha1.TakeCareConnector{Name: "report", Namespace: operatorNS, UID: uid, Generation: 1, Spec: reportSpec()}
}

// A connector deleted after a failed round leaves nothing behind: its entry
// goes at the round that finds it gone, and, when it was created again under
// its name before any round, the new object's delays start over.
func TestUnpinnedOfADeletedConnector(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(reportConnector(""))
	// setup leaves the first object after one failed round.
	setup := func(t *testing.T) (client.Client, *Reconciler, *time.Time, func() time.Duration) {
		t.Helper()
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(reportConnector("first")).WithStatusSubresource(reportConnector("")).Build()
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		r := &Reconciler{Client: c, Recorder: kevents.NewFakeRecorder(16), OperatorNamespace: operatorNS, Now: func() time.Time { return now }}
		reconcile := func() time.Duration {
			t.Helper()
			r.MCP = &sessions{answers: [][]mcp.Tool{tools("Posts a message."), nil}, errs: []error{nil, errors.New("eof")}}
			res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			if err != nil {
				t.Fatal(err)
			}
			return res.RequeueAfter
		}
		if next := reconcile(); next != requeueNotReady {
			t.Fatalf("first failed round: read again after %v, want %v", next, requeueNotReady)
		}
		if _, found := r.unpinned[key]; !found {
			t.Fatal("the failed round left no entry")
		}
		if err := c.Delete(ctx, reportConnector("first")); err != nil {
			t.Fatal(err)
		}
		return c, r, &now, reconcile
	}

	t.Run("the round that finds it gone removes its entry", func(t *testing.T) {
		_, r, _, reconcile := setup(t)
		reconcile()
		if u, found := r.unpinned[key]; found {
			t.Errorf("entry %+v left for a deleted connector", u)
		}
	})
	t.Run("created again with no round between: the delays start over", func(t *testing.T) {
		c, _, now, reconcile := setup(t)
		*now = now.Add(9 * time.Minute)
		if err := c.Create(ctx, reportConnector("second")); err != nil {
			t.Fatal(err)
		}
		if next := reconcile(); next != requeueNotReady {
			t.Errorf("the new object's first failed round: read again after %v, want %v", next, requeueNotReady)
		}
	})
}

// Spec 18 §3.2: a Ready connector whose tool set was not pinned is read
// again soon when a session failed, backing off to DiscoveryInterval, and
// once when the sessions differed. No round publishes a digest that two
// sessions did not give. The connector is a report one, which needs no
// gateway backend to be Ready; the pin is the same for every type.
func TestUnpinnedIsReadAgain(t *testing.T) {
	v1, v2 := tools("Posts a message."), tools("Posts a message, twice.")
	dup := append(tools("Posts a message."), tools("again")...)
	digest, err := equipment.ToolSetDigest(v1)
	if err != nil {
		t.Fatal(err)
	}
	eof := errors.New("eof")
	pinned := func() *sessions { return &sessions{answers: [][]mcp.Tool{v1, v1}} }
	failed := func() *sessions { return &sessions{answers: [][]mcp.Tool{v1, nil}, errs: []error{nil, eof}} }
	varied := func() *sessions { return &sessions{answers: [][]mcp.Tool{v1, v2}} }
	twice := func() *sessions { return &sessions{answers: [][]mcp.Tool{dup, dup}} }
	down := func() *sessions { return &sessions{answers: [][]mcp.Tool{nil}, errs: []error{eof}} }

	const (
		soon   = requeueNotReady
		normal = DiscoveryInterval
		yes    = v1alpha1.ReasonToolsPinned
		no     = ReasonUnreachable
		vary   = v1alpha1.ReasonToolsVary
		name2  = v1alpha1.ReasonDuplicateToolName
	)
	tests := []struct {
		name   string
		rounds []round
	}{
		{"the second session fails once: pinned 30 s later", []round{
			{0, failed, false, no, soon},
			{soon, pinned, false, yes, normal},
		}},
		{"a failure that lasts backs off to the normal interval", []round{
			{0, failed, false, no, soon},
			{soon, failed, false, no, soon},
			{soon, failed, false, no, time.Minute},
			{time.Minute, failed, false, no, 2 * time.Minute},
			{2 * time.Minute, failed, false, no, 4 * time.Minute},
			{4 * time.Minute, failed, false, no, 8 * time.Minute},
			{8 * time.Minute, failed, false, no, normal},
			{normal, failed, false, no, normal},
		}},
		{"rounds that watches trigger use up no retry", []round{
			{0, failed, false, no, soon},
			{time.Second, failed, false, no, soon},
			{time.Second, failed, false, no, soon},
			{time.Second, varied, false, vary, soon},
			{time.Second, varied, false, vary, soon},
		}},
		{"a pinned round starts the delays over", []round{
			{0, failed, false, no, soon},
			{5 * time.Minute, failed, false, no, 5 * time.Minute},
			{5 * time.Minute, pinned, false, yes, normal},
			{normal, failed, false, no, soon},
		}},
		{"a changed spec starts the delays over", []round{
			{0, failed, false, no, soon},
			{5 * time.Minute, failed, false, no, 5 * time.Minute},
			{time.Second, failed, true, no, soon},
		}},
		{"an outage is read every 30 s and starts the delays over", []round{
			{0, failed, false, no, soon},
			{5 * time.Minute, down, false, no, soon},
			{20 * time.Minute, down, false, no, soon},
			{soon, failed, false, no, soon},
		}},
		{"two tool sets: one retry, then the normal interval", []round{
			{0, varied, false, vary, soon},
			{soon, varied, false, vary, normal},
			{normal, varied, false, vary, normal},
		}},
		{"a server rolled out answers one tool set at the retry", []round{
			{0, varied, false, vary, soon},
			{soon, pinned, false, yes, normal},
		}},
		{"a server alternating between the two backs off too", []round{
			{0, failed, false, no, soon},
			{soon, varied, false, vary, soon},
			{soon, failed, false, no, time.Minute},
			{time.Minute, varied, false, vary, normal},
		}},
		{"a name twice waits for the normal round", []round{
			{0, twice, false, name2, normal},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			if err := v1alpha1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			conn := reportConnector("")
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(conn).WithStatusSubresource(conn).Build()
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			r := &Reconciler{Client: c, Recorder: kevents.NewFakeRecorder(16), OperatorNamespace: operatorNS, Now: func() time.Time { return now }}
			key := client.ObjectKeyFromObject(conn)
			for i, step := range tc.rounds {
				now = now.Add(step.after)
				if step.respec {
					var got v1alpha1.TakeCareConnector
					if err := c.Get(ctx, key, &got); err != nil {
						t.Fatal(err)
					}
					got.Generation++
					got.Spec.Description = "changed"
					if err := c.Update(ctx, &got); err != nil {
						t.Fatal(err)
					}
				}
				r.MCP = step.sessions()
				res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
				if err != nil {
					t.Fatalf("round %d: %v", i, err)
				}
				var got v1alpha1.TakeCareConnector
				if err := c.Get(ctx, key, &got); err != nil {
					t.Fatal(err)
				}
				cond := meta.FindStatusCondition(got.Status.Conditions, v1alpha1.ConditionToolsPinned)
				if cond == nil || cond.Reason != step.wantReason {
					t.Fatalf("round %d: ToolsPinned %+v, want reason %s", i, cond, step.wantReason)
				}
				want := ""
				if step.wantReason == yes {
					want = digest
				}
				if got.Status.ToolsDigest != want {
					t.Errorf("round %d: digest %q, want %q", i, got.Status.ToolsDigest, want)
				}
				if res.RequeueAfter != step.wantNext {
					t.Errorf("round %d: read again after %v, want %v", i, res.RequeueAfter, step.wantNext)
				}
			}
		})
	}
}
