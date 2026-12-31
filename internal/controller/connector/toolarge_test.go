// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// refusing is an API that holds conn and refuses, with refusal while it is
// set, a status with a digest.
type refusing struct {
	client.Client
	refusal error
	updates int
}

func newRefusing(t *testing.T, conn *v1alpha1.TakeCareConnector) *refusing {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	f := &refusing{}
	f.Client = fake.NewClientBuilder().WithScheme(scheme).WithObjects(conn).WithStatusSubresource(conn).
		WithInterceptorFuncs(interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			f.updates++
			if f.refusal != nil && obj.(*v1alpha1.TakeCareConnector).Status.ToolsDigest != "" {
				return f.refusal
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		}}).Build()
	return f
}

// round reconciles conn once, its server listing one tool so described.
func (f *refusing) round(t *testing.T, r *Reconciler, conn *v1alpha1.TakeCareConnector, description string) (ctrl.Result, *v1alpha1.TakeCareConnector) {
	t.Helper()
	set := tools(description)
	r.MCP = &sessions{answers: [][]mcp.Tool{set, set}}
	key := client.ObjectKeyFromObject(conn)
	res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
	if err != nil {
		t.Fatal(err)
	}
	var got v1alpha1.TakeCareConnector
	if err := f.Get(t.Context(), key, &got); err != nil {
		t.Fatal(err)
	}
	return res, &got
}

// A status refused for its size, or as invalid, does not leave the last one
// in place: a short one says so, with no tool set accepted, and the
// connector is read again at the usual delay of one that is not Ready.
func TestAStatusRefusedKeepsNoToolSet(t *testing.T) {
	for name, refusal := range map[string]error{
		"its size": apierrors.NewInternalError(errors.New("etcdserver: request is too large")),
		"invalid":  apierrors.NewInvalid(v1alpha1.GroupVersion.WithKind("TakeCareConnector").GroupKind(), "report", nil),
	} {
		t.Run(name, func(t *testing.T) {
			conn := reportConnector("one")
			f := newRefusing(t, conn)
			rec := kevents.NewFakeRecorder(16)
			r := &Reconciler{Client: f, Recorder: rec, OperatorNamespace: operatorNS}
			if _, c := f.round(t, r, conn, "Posts a message."); c.Status.ToolsDigest == "" || !meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionReady) {
				t.Fatalf("the first round: %+v", c.Status)
			}
			<-rec.Events
			f.refusal, f.updates = refusal, 0
			res, c := f.round(t, r, conn, "Posts a message, twice.")
			st := c.Status
			if st.ToolsDigest != "" || len(st.Tools) != 0 || st.ToolCount != 0 {
				t.Errorf("the last tool set stands: digest %q, %d tools", st.ToolsDigest, len(st.Tools))
			}
			for _, kind := range []string{v1alpha1.ConditionReady, v1alpha1.ConditionToolsPinned, v1alpha1.ConditionToolsDiscovered} {
				if cond := meta.FindStatusCondition(st.Conditions, kind); cond == nil || cond.Status != "False" || cond.Reason != ReasonStatusRefused {
					t.Errorf("%s: %+v", kind, cond)
				}
			}
			if res.RequeueAfter != requeueNotReady || f.updates != 2 {
				t.Errorf("%d writes, read again after %v", f.updates, res.RequeueAfter)
			}
			select {
			case e := <-rec.Events:
				if e != "Warning StatusRefused "+statusRefused || !strings.Contains(e, "make the server list fewer tools, or shorten spec.tools") {
					t.Errorf("event %q", e)
				}
			default:
				t.Error("no event")
			}
		})
	}
}

// While a status is refused, round after round, its conditions keep the time
// they turned False, and a relaxed class is not said again; one of a changed
// spec is.
func TestAStatusRefusedForLongSaysItOnce(t *testing.T) {
	conn := &v1alpha1.TakeCareConnector{Name: "tickets", Namespace: operatorNS, UID: "one", Generation: 1, Spec: metricsSpec()}
	conn.Spec.Tools = []v1alpha1.ToolOverride{{Name: "tool_a", Class: v1alpha1.ToolRead}}
	f := newRefusing(t, conn)
	rec := kevents.NewFakeRecorder(32)
	r := &Reconciler{Client: f, Recorder: rec, OperatorNamespace: operatorNS}
	relaxed := func() (n int) {
		for len(rec.Events) > 0 {
			if strings.Contains(<-rec.Events, "ToolClassRelaxed") {
				n++
			}
		}
		return n
	}
	f.round(t, r, conn, "Lists tickets.")
	if n := relaxed(); n != 1 {
		t.Fatalf("said %d times at the first round", n)
	}
	f.refusal = errors.New("etcdserver: request is too large")
	_, c := f.round(t, r, conn, "Lists tickets.")
	turned := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
	for i := range c.Status.Conditions {
		c.Status.Conditions[i].LastTransitionTime = turned
	}
	if err := f.Status().Update(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	_, c = f.round(t, r, conn, "Lists tickets.")
	for _, kind := range []string{v1alpha1.ConditionReady, v1alpha1.ConditionToolsPinned, v1alpha1.ConditionToolsDiscovered} {
		if cond := meta.FindStatusCondition(c.Status.Conditions, kind); cond.Reason != ReasonStatusRefused || !cond.LastTransitionTime.Equal(&turned) {
			t.Errorf("%s, since %v: %+v", kind, turned, cond)
		}
	}
	if n := relaxed(); n != 0 {
		t.Errorf("said %d times more", n)
	}
	c.Generation++
	if err := f.Update(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	f.round(t, r, conn, "Lists tickets.")
	if n := relaxed(); n != 1 {
		t.Errorf("said %d times for a changed spec", n)
	}
}
