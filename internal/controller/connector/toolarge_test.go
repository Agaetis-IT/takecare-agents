// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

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

// failingPatch is an API whose applies fail with err, and whose deletes fail
// with deleteErr when it is set.
type failingPatch struct {
	client.Client
	err       error
	deleteErr error
}

func (f failingPatch) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	return f.Client.Delete(ctx, obj, opts...)
}

func (f failingPatch) Patch(context.Context, client.Object, client.Patch, ...client.PatchOption) error {
	return f.err
}

// A gateway backend the API server refuses for what it holds, on a connector
// that was Ready on another address, leaves no tool set accepted and no
// backend; an error that may pass, that of the delete included, leaves the
// last status and backend, to be retried.
func TestABackendRefusedKeepsNoToolSet(t *testing.T) {
	kind := backendGVK.GroupKind()
	for name, tc := range map[string]struct {
		err  error
		good bool // refused for good
	}{
		"invalid":     {apierrors.NewInvalid(kind, "mcp-tickets", nil), true},
		"malformed":   {apierrors.NewBadRequest("unknown field"), true},
		"too large":   {apierrors.NewRequestEntityTooLargeError("limit is 3145728"), true},
		"unavailable": {apierrors.NewServiceUnavailable("starting"), false},
		"forbidden":   {apierrors.NewForbidden(schema.GroupResource{Group: kind.Group}, "mcp-tickets", errors.New("no role")), false},
		"no type":     {errors.New("connection refused"), false},
	} {
		t.Run(name, func(t *testing.T) {
			conn := &v1alpha1.TakeCareConnector{Name: "tickets", Namespace: operatorNS, UID: "one", Generation: 1, Spec: metricsSpec()}
			f := newRefusing(t, conn)
			r := &Reconciler{Client: f, Recorder: kevents.NewFakeRecorder(16), OperatorNamespace: operatorNS}
			_, c := f.round(t, r, conn, "Lists tickets.")
			digest := c.Status.ToolsDigest
			if digest == "" {
				t.Fatalf("the first round: %+v", c.Status)
			}
			if f.backendOf(t, conn.Name) == nil {
				t.Fatal("no backend after the first round")
			}
			c.Spec.MCP = v1alpha1.MCPSpec{URL: "https://other.example.com/mcp"}
			if err := f.Update(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			if tc.good {
				busy := apierrors.NewServiceUnavailable("busy")
				r.Client = failingPatch{f, tc.err, busy}
				_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(conn)})
				if gerr := f.Get(t.Context(), client.ObjectKeyFromObject(conn), c); gerr != nil {
					t.Fatal(gerr)
				}
				if !errors.Is(err, busy) || c.Status.ToolsDigest != digest {
					t.Errorf("a delete that failed: %v, digest %q", err, c.Status.ToolsDigest)
				}
			}
			r.Client = failingPatch{f, tc.err, nil}
			res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(conn)})
			if gerr := f.Get(t.Context(), client.ObjectKeyFromObject(conn), c); gerr != nil {
				t.Fatal(gerr)
			}
			if !tc.good {
				if !errors.Is(err, tc.err) || c.Status.ToolsDigest != digest || f.backendOf(t, conn.Name) == nil {
					t.Errorf("digest %q, %v", c.Status.ToolsDigest, err)
				}
				return
			}
			if f.backendOf(t, conn.Name) != nil {
				t.Error("the backend of the address before is kept")
			}
			if err != nil || c.Status.ToolsDigest != "" || res.RequeueAfter != requeueNotReady {
				t.Errorf("digest %q, read again after %v, %v", c.Status.ToolsDigest, res.RequeueAfter, err)
			}
			for _, kind := range []string{v1alpha1.ConditionReachable, ConditionBackendAccepted} {
				if cond := meta.FindStatusCondition(c.Status.Conditions, kind); cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != ReasonBackendRefused {
					t.Errorf("%s: %+v", kind, cond)
				}
			}
			if cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionReady); cond.Status != metav1.ConditionFalse || !strings.Contains(cond.Message, "refused the gateway backend") {
				t.Errorf("Ready: %+v", cond)
			}
		})
	}
}

// credentialURLs hold a credential in a host the operator takes and the
// gateway backend's CRD refuses, for its underscore, and the refusal quotes.
var credentialURLs = map[string]string{
	"in-the-host": "https://pasted_value.example.com/mcp",
}

// inHost is the credential in credentialURLs.
const inHost = "pasted_value"

const sniField = "spec.mcp.targets[0].static.policies.tls.sni"

// A refused backend is said by its fields, never by their values, in the
// status, the event and the log.
func TestABackendRefusedQuotesNoValue(t *testing.T) {
	kind := backendGVK.GroupKind()
	for name, address := range credentialURLs {
		at, _ := parseAddress(address)
		host := at.host
		if !strings.Contains(host, inHost) {
			t.Fatalf("%s: the host %q holds no credential", name, host)
		}
		for refusal, tc := range map[string]struct {
			err  error
			want string
		}{
			"with a field": {apierrors.NewInvalid(kind, "mcp-tickets", field.ErrorList{field.Invalid(field.NewPath(sniField), host, "should match")}), sniField + " (FieldValueInvalid)"},
			"with none":    {apierrors.NewBadRequest("cannot read " + host), "it named no field"},
			"of no status": {fmt.Errorf("%s: trying to send message larger than max", host), "it named no field"},
		} {
			t.Run(name+", "+refusal, func(t *testing.T) {
				conn := reportConnector("one")
				f := newRefusing(t, conn)
				rec := kevents.NewFakeRecorder(16)
				r := &Reconciler{Client: f, Recorder: rec, OperatorNamespace: operatorNS}
				_, c := f.round(t, r, conn, "Posts a message.")
				if !meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionReady) {
					t.Fatalf("not Ready, the refusal would give no event: %+v", c.Status)
				}
				<-rec.Events
				c.Spec = v1alpha1.TakeCareConnectorSpec{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorTickets}, MCP: v1alpha1.MCPSpec{URL: address}}
				if err := f.Update(t.Context(), c); err != nil {
					t.Fatal(err)
				}
				r.Client = failingPatch{f, fmt.Errorf("apply: %w", tc.err), nil}
				var logged strings.Builder
				logger := funcr.New(func(_, args string) { logged.WriteString(args + "\n") }, funcr.Options{Verbosity: 1})
				if _, err := r.Reconcile(ctrllog.IntoContext(t.Context(), logger), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(conn)}); err != nil {
					t.Fatal(err)
				}
				if err := f.Get(t.Context(), client.ObjectKeyFromObject(conn), c); err != nil {
					t.Fatal(err)
				}
				event := ""
				select {
				case event = <-rec.Events:
				default:
				}
				for where, said := range map[string]string{"the status": fmt.Sprintf("%+v", c.Status), "the event": event, "the log": logged.String()} {
					if !strings.Contains(said, "refused the gateway backend: "+tc.want) || strings.Contains(said, inHost) {
						t.Errorf("%s: %s", where, said)
					}
				}
			})
		}
	}
}
