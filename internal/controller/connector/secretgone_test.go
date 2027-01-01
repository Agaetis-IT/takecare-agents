// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"context"
	"errors"
	"maps"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/httpclient/certtest"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// A connector's backend goes with its Secret, or the key it needs, and comes
// back with it. A read that failed says nothing of the Secret: the backend
// and the status stay, and the round is tried again. So does the backend
// whose TLS material is there and unusable, while it holds the spec's
// address.
func TestABackendGoesWithItsSecret(t *testing.T) {
	m := certtest.MutualTLS(t)
	tickets := urlConnector(connTickets, ticketsKey)
	east := &v1alpha1.TakeCareConnector{Name: eastName, Namespace: credNS, Spec: v1alpha1.TakeCareConnectorSpec{
		Types:      []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster},
		MCP:        v1alpha1.MCPSpec{URL: "https://127.0.0.1:1/mcp"},
		Kubernetes: &v1alpha1.KubernetesSpec{Namespaces: []v1alpha1.Namespace{appNS}},
		Cluster: &v1alpha1.ClusterSpec{Name: eastName, TLS: v1alpha1.ClusterTLS{
			CASecretRef: v1alpha1.SecretRef{Name: eastCA}, ClientCertSecretRef: v1alpha1.SecretRef{Name: eastClient}}},
	}}
	ca := &corev1.Secret{Name: eastCA, Namespace: credNS, Data: map[string][]byte{keyCA: m.CAPEM}}
	cert := &corev1.Secret{Name: eastClient, Namespace: credNS, Data: map[string][]byte{keyCert: m.ClientPEM, keyKey: m.ClientKey}}
	for name, tc := range map[string]struct {
		conn   *v1alpha1.TakeCareConnector
		secret *corev1.Secret
		key    string
		reason string
	}{
		"a header's Secret":           {tickets, secret(ticketsKey, connTickets, "value"), tokenKey, ReasonSecretMissing},
		"a cluster's CA":              {east, ca, keyCA, ReasonTLSMaterialMissing},
		"a cluster's client key pair": {east, cert, keyKey, ReasonTLSMaterialMissing},
	} {
		t.Run(name, func(t *testing.T) {
			conn := tc.conn.DeepCopy()
			conn.UID, conn.Generation = "first", 1
			objs := []client.Object{conn, tc.secret.DeepCopy()}
			for _, s := range []*corev1.Secret{ca, cert} {
				if s.Name != tc.secret.Name {
					objs = append(objs, s.DeepCopy())
				}
			}
			var failure error
			f := &refusing{}
			f.Client = fake.NewClientBuilder().WithScheme(fakeReader(t).Scheme()).WithObjects(objs...).WithStatusSubresource(conn).
				WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.Secret); ok && failure != nil && key.Name == tc.secret.Name {
						return failure
					}
					return c.Get(ctx, key, obj, opts...)
				}}).Build()
			set := tools("Lists tickets.")
			r := &Reconciler{Client: f, Recorder: kevents.NewFakeRecorder(64), OperatorNamespace: credNS}
			round := func() (*v1alpha1.TakeCareConnector, error) {
				r.MCP = &sessions{answers: [][]mcp.Tool{set, set}}
				_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(conn)})
				var c v1alpha1.TakeCareConnector
				if gerr := f.Get(t.Context(), client.ObjectKeyFromObject(conn), &c); gerr != nil {
					t.Fatal(gerr)
				}
				return &c, err
			}
			works := func(when string) {
				t.Helper()
				if c, err := round(); err != nil || f.backendOf(t, conn.Name) == nil || c.Status.ToolsDigest == "" {
					t.Fatalf("%s: backend %v, %v, %+v", when, f.backendOf(t, conn.Name), err, c.Status)
				}
			}
			gone := func(when string) {
				t.Helper()
				c, err := round()
				if err != nil || f.backendOf(t, conn.Name) != nil || c.Status.ToolsDigest != "" {
					t.Errorf("%s: backend %v, digest %q, %v", when, f.backendOf(t, conn.Name), c.Status.ToolsDigest, err)
				}
				for _, kind := range []string{v1alpha1.ConditionReachable, ConditionBackendAccepted} {
					if cond := meta.FindStatusCondition(c.Status.Conditions, kind); cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != tc.reason {
						t.Errorf("%s: %s %+v", when, kind, cond)
					}
				}
			}
			put := func(data map[string][]byte) {
				t.Helper()
				s := tc.secret.DeepCopy()
				s.Data = data
				if err := f.Update(t.Context(), s); err != nil {
					t.Fatal(err)
				}
			}
			works("at first")

			for why, err := range map[string]error{
				"a timeout":      apierrors.NewTimeoutError("slow", 1),
				"no API server":  apierrors.NewServiceUnavailable("starting"),
				"no right":       apierrors.NewForbidden(corev1.Resource("secrets"), tc.secret.Name, errors.New("no role")),
				"an untyped one": errors.New("connection refused"),
			} {
				failure = err
				c, got := round()
				if !errors.Is(got, err) || f.backendOf(t, conn.Name) == nil || c.Status.ToolsDigest == "" {
					t.Errorf("a read that failed, %s: %v, backend %v, digest %q", why, got, f.backendOf(t, conn.Name), c.Status.ToolsDigest)
				}
			}
			failure = nil

			short := maps.Clone(tc.secret.Data)
			delete(short, tc.key)
			put(short)
			gone("without its key")
			put(tc.secret.Data)
			works("the key back")

			if tc.conn.Spec.Cluster != nil {
				bad := maps.Clone(tc.secret.Data)
				bad[tc.key] = []byte("not PEM")
				put(bad)
				if c, err := round(); err != nil || f.backendOf(t, conn.Name) == nil || meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionReachable) {
					t.Errorf("unusable material: %v, backend %v, %+v", err, f.backendOf(t, conn.Name), c.Status.Conditions)
				}
				// The address changed while the material is unusable: the
				// backend would still lead to the one before.
				for _, moved := range []string{"https://127.0.0.2:1/mcp", "https://127.0.0.1:2/mcp", "https://127.0.0.1:1/other"} {
					f.move(t, conn, moved)
					gone("unusable material, moved to " + moved)
					f.move(t, conn, tc.conn.Spec.MCP.URL)
					put(tc.secret.Data)
					works("the address back")
					put(bad)
				}
				put(tc.secret.Data)
				works("the material back")
			}

			if err := f.Delete(t.Context(), tc.secret.DeepCopy()); err != nil {
				t.Fatal(err)
			}
			gone("deleted")
			if err := f.Create(t.Context(), tc.secret.DeepCopy()); err != nil {
				t.Fatal(err)
			}
			works("created again")
		})
	}
}

// move gives the connector another url.
func (f *refusing) move(t *testing.T, conn *v1alpha1.TakeCareConnector, url string) {
	t.Helper()
	var c v1alpha1.TakeCareConnector
	if err := f.Get(t.Context(), client.ObjectKeyFromObject(conn), &c); err != nil {
		t.Fatal(err)
	}
	c.Spec.MCP.URL = url
	if err := f.Update(t.Context(), &c); err != nil {
		t.Fatal(err)
	}
}

// A connector moved to an add-on that is not deployed keeps no backend to the
// server it has left; one whose add-on is gone for a while keeps its own.
func TestAFormerServersBackend(t *testing.T) {
	conn := urlConnector(connTickets, "")
	conn.Namespace, conn.UID, conn.Generation = operatorNS, "moved", 1
	conn.Spec.MCP.HeadersFrom = nil
	f := newRefusing(t, conn)
	r := &Reconciler{Client: f, OperatorNamespace: operatorNS}
	if err := r.applyBackend(t.Context(), conn, &status{}); err != nil || f.backendOf(t, conn.Name) == nil {
		t.Fatalf("no backend: %v", err)
	}
	conn.Spec.MCP = v1alpha1.MCPSpec{Addon: connTickets}
	missing := func() *status {
		st := &status{}
		st.set(v1alpha1.ConditionReachable, false, ReasonAddonMissing, "not deployed")
		return st
	}
	st := missing()
	if err := r.withoutFormerBackend(t.Context(), conn, st); err != nil || f.backendOf(t, conn.Name) != nil {
		t.Errorf("the former server's backend is kept: %v", err)
	}
	if cond, ok := st.get(ConditionBackendAccepted); !ok || cond.Status != metav1.ConditionFalse || cond.Reason != ReasonAddonMissing {
		t.Errorf("BackendAccepted: %+v", cond)
	}
	if err := r.applyBackend(t.Context(), conn, &status{}); err != nil {
		t.Fatal(err)
	}
	if err := r.withoutFormerBackend(t.Context(), conn, missing()); err != nil || f.backendOf(t, conn.Name) == nil {
		t.Errorf("the add-on's own backend is gone: %v", err)
	}
}
