// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"context"
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// A status refused for its size does not leave the last one in place: a
// short one says so, with no tool set accepted, and the connector is read
// again at the usual delay of one that is not Ready.
func TestAStatusTooLargeKeepsNoToolSet(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	refuse, updates := false, 0
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(reportConnector("one")).WithStatusSubresource(reportConnector("")).
		WithInterceptorFuncs(interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			updates++
			if refuse && obj.(*v1alpha1.TakeCareConnector).Status.ToolsDigest != "" {
				return apierrors.NewInternalError(errors.New("etcdserver: request is too large"))
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		}}).Build()
	rec := kevents.NewFakeRecorder(16)
	r := &Reconciler{Client: c, Recorder: rec, OperatorNamespace: operatorNS}
	key := client.ObjectKeyFromObject(reportConnector(""))
	round := func(description string) (ctrl.Result, v1alpha1.TakeCareConnectorStatus) {
		t.Helper()
		set := tools(description)
		r.MCP = &sessions{answers: [][]mcp.Tool{set, set}}
		res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
		if err != nil {
			t.Fatal(err)
		}
		var got v1alpha1.TakeCareConnector
		if err := c.Get(t.Context(), key, &got); err != nil {
			t.Fatal(err)
		}
		return res, got.Status
	}
	if _, st := round("Posts a message."); st.ToolsDigest == "" || !meta.IsStatusConditionTrue(st.Conditions, v1alpha1.ConditionReady) {
		t.Fatalf("the first round: %+v", st)
	}
	<-rec.Events
	refuse, updates = true, 0
	res, st := round("Posts a message, twice.")
	if st.ToolsDigest != "" || len(st.Tools) != 0 || st.ToolCount != 0 {
		t.Errorf("the last tool set stands: digest %q, %d tools", st.ToolsDigest, len(st.Tools))
	}
	for _, kind := range []string{v1alpha1.ConditionReady, v1alpha1.ConditionToolsPinned, v1alpha1.ConditionToolsDiscovered} {
		if cond := meta.FindStatusCondition(st.Conditions, kind); cond == nil || cond.Status != "False" || cond.Reason != ReasonStatusTooLarge {
			t.Errorf("%s: %+v", kind, cond)
		}
	}
	if res.RequeueAfter != requeueNotReady || updates != 2 {
		t.Errorf("%d writes, read again after %v", updates, res.RequeueAfter)
	}
	select {
	case e := <-rec.Events:
		if e != "Warning StatusTooLarge the connector's status is too large to be recorded with its tools" {
			t.Errorf("event %q", e)
		}
	default:
		t.Error("no event")
	}
}
