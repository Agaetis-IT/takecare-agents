// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kubeact

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	ns       = "takecare-system"
	docPath  = "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + ns + "/takecaredocs/doc"
	vdctPath = "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + ns + "/takecareverdicts"
	merge    = "application/merge-patch+json"
)

// Spec 13 §14: the write client exposes the person's actions and nothing
// else: a verdict (with the SelfSubjectReview inside it), and setting or
// removing the pause annotation.
func TestWriterMethodSet(t *testing.T) {
	var got []string //nolint:prealloc // filled by an iterator
	for m := range reflect.TypeFor[*Writer]().Methods() {
		got = append(got, m.Name)
	}
	slices.Sort(got)
	if diff := cmp.Diff([]string{"CreateVerdict", "RemovePause", "SetPause"}, got); diff != "" {
		t.Errorf("*Writer's exported methods (-want +got):\n%s", diff)
	}
	// Its only field holds a requester: Post and Patch, no Get, Put or
	// Delete, and the transport below bounds what a request may be.
	if n := reflect.TypeFor[Writer]().NumField(); n != 1 {
		t.Errorf("Writer has %d fields, want 1", n)
	}
	field, ok := reflect.TypeFor[Writer]().FieldByName("rc")
	if !ok || field.Type != reflect.TypeFor[requester]() {
		t.Fatalf("Writer.rc is %v, want a requester", field.Type)
	}
	var methods []string //nolint:prealloc // filled by an iterator
	for m := range field.Type.Methods() {
		methods = append(methods, m.Name)
	}
	if diff := cmp.Diff([]string{"Patch", "Post"}, methods); diff != "" {
		t.Errorf("requester's methods (-want +got):\n%s", diff)
	}
}

// The transport lets through the three requests of the writer, and
// refuses every other before it leaves the process.
func TestActionsOnly(t *testing.T) {
	var reached []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.Method+" "+r.URL.RequestURI())
	}))
	t.Cleanup(srv.Close)
	rt := actionsOnly(http.DefaultTransport)
	for _, tc := range []struct {
		name, method, path, contentType string
		allowed                         bool
	}{
		{"self subject review", http.MethodPost, ssrPath, "", true},
		{"self subject review with timeout", http.MethodPost, ssrPath + "?timeout=30s", "", true},
		{"verdict", http.MethodPost, vdctPath, "", true},
		{"pause a doc", http.MethodPatch, docPath, merge, true},
		{"pause a mecano", http.MethodPatch, "/apis/takecare.agaetis.fr/v1alpha1/namespaces/x/takecaremecanos/m", merge, true},
		{"pause a coach", http.MethodPatch, "/apis/takecare.agaetis.fr/v1alpha1/namespaces/x/takecarecoaches/c", merge, true},
		{"patch a peak review", http.MethodPatch, "/apis/takecare.agaetis.fr/v1alpha1/namespaces/x/takecarepeakreviews/r", merge, false},
		{"pause a ranger", http.MethodPatch, "/apis/takecare.agaetis.fr/v1alpha1/takecarerangers/main", merge, false},
		{"pause a namespaced ranger path", http.MethodPatch, "/apis/takecare.agaetis.fr/v1alpha1/namespaces/x/takecarerangers/main", merge, false},
		{"pause a pisteur", http.MethodPatch, "/apis/takecare.agaetis.fr/v1alpha1/takecarepisteurs/main", merge, false},
		{"status subresource", http.MethodPatch, docPath + "/status", merge, false},
		{"json patch", http.MethodPatch, docPath, "application/json-patch+json", false},
		{"apply patch", http.MethodPatch, docPath, "application/apply-patch+yaml", false},
		{"dry run", http.MethodPost, vdctPath + "?dryRun=All", "", false},
		{"field manager", http.MethodPatch, docPath + "?fieldManager=x", merge, false},
		{"get", http.MethodGet, docPath, "", false},
		{"put", http.MethodPut, docPath, "", false},
		{"delete a verdict", http.MethodDelete, vdctPath + "/v", "", false},
		{"create a survey", http.MethodPost, "/apis/takecare.agaetis.fr/v1alpha1/namespaces/x/takecaresurveys", "", false},
		{"create a configmap", http.MethodPost, "/api/v1/namespaces/x/configmaps", "", false},
		{"other group", http.MethodPost, "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reached = nil
			req, err := http.NewRequestWithContext(t.Context(), tc.method, srv.URL+tc.path, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			resp, err := rt.RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if tc.allowed != (err == nil) {
				t.Errorf("err = %v, want allowed %t", err, tc.allowed)
			}
			if tc.allowed != (len(reached) == 1) {
				t.Errorf("the server saw %v, want allowed %t", reached, tc.allowed)
			}
		})
	}
}

// What the writer sends: the SelfSubjectReview then the verdict with the
// answer as its actor; a merge patch of the one annotation, set in its
// one form or removed.
func TestWriterRequests(t *testing.T) {
	type call struct{ method, path, contentType, body string }
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, call{r.Method, r.URL.Path, r.Header.Get("Content-Type"), string(b)})
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case ssrPath:
			_, _ = io.WriteString(w, `{"apiVersion":"authentication.k8s.io/v1","kind":"SelfSubjectReview","status":{"userInfo":{"username":"alice@example.com"}}}`)
		case vdctPath:
			_, _ = w.Write(b)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(srv.Close)
	w, err := New(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.CreateVerdict(t.Context(), Verdict{
		Namespace: ns, Target: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnReview, Name: "kine-1"},
		Value: v1alpha1.VerdictPartly, Items: []v1alpha1.VerdictItem{{ID: "a1", Value: v1alpha1.VerdictWrong}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Spec.Actor != "alice@example.com" || got.GenerateName != "verdict-kine-1-" {
		t.Errorf("verdict = %+v", got)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 500, time.FixedZone("CET", 3600))
	role := Role{Kind: v1alpha1.KindTakeCareDoc, Namespace: ns, Name: "doc"}
	if err := w.SetPause(t.Context(), role, now.Add(2*time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if err := w.RemovePause(t.Context(), role); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 4 {
		t.Fatalf("calls = %+v, want 4", calls)
	}
	if calls[0].path != ssrPath || calls[1].path != vdctPath || !strings.Contains(calls[1].body, `"actor":"alice@example.com"`) {
		t.Errorf("verdict calls = %+v", calls[:2])
	}
	want := []call{
		{http.MethodPatch, docPath, merge, `{"metadata":{"annotations":{"takecare.agaetis.fr/paused-until":"2026-12-01T11:00:00Z"}}}`},
		{http.MethodPatch, docPath, merge, `{"metadata":{"annotations":{"takecare.agaetis.fr/paused-until":null}}}`},
	}
	if diff := cmp.Diff(want, calls[2:], cmp.AllowUnexported(call{})); diff != "" {
		t.Errorf("pause calls (-want +got):\n%s", diff)
	}
}

// A pause outside (now, now+24h], or on a kind that is not pausable,
// the Ranger's included, is refused before any request.
func TestSetPauseRefusals(t *testing.T) {
	w := &Writer{rc: nil} // a request would panic
	now := time.Now()
	for _, tc := range []struct {
		name  string
		role  Role
		until time.Time
		want  error
	}{
		{"past", Role{Kind: v1alpha1.KindTakeCareDoc, Name: "d"}, now.Add(-time.Minute), nil},
		{"now", Role{Kind: v1alpha1.KindTakeCareDoc, Name: "d"}, now, nil},
		{"over 24h", Role{Kind: v1alpha1.KindTakeCareDoc, Name: "d"}, now.Add(MaxPause + time.Second), nil},
		{"ranger", Role{Kind: "TakeCareRanger", Name: "main"}, now.Add(time.Hour), ErrNotPausable},
		{"pisteur", Role{Kind: v1alpha1.KindTakeCarePisteur, Name: "p"}, now.Add(time.Hour), ErrNotPausable},
		{"survey", Role{Kind: "TakeCareSurvey", Name: "s"}, now.Add(time.Hour), ErrNotPausable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := w.SetPause(t.Context(), tc.role, tc.until, now)
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want a refusal %v", err, tc.want)
			}
		})
	}
	if err := w.RemovePause(t.Context(), Role{Kind: "TakeCareRanger", Name: "main"}); !errors.Is(err, ErrNotPausable) {
		t.Errorf("resume a Ranger: err = %v, want ErrNotPausable", err)
	}
}

// An RBAC refusal names the ClusterRole to bind; a policy's refusal keeps
// its own words and says so; anything else is unchanged.
func TestExplain(t *testing.T) {
	gr := schema.GroupResource{Group: "takecare.agaetis.fr", Resource: "takecareverdicts"}
	rbac := apierrors.NewForbidden(gr, "", errors.New(`User "bob" cannot create resource "takecareverdicts"`))
	policy := apierrors.NewForbidden(gr, "", errors.New(`ValidatingAdmissionPolicy 'takecare-verdict-actor' with binding 'takecare-verdict-actor' denied request: a ServiceAccount never creates a verdict`))
	other := apierrors.NewNotFound(gr, "x")

	var refused *RefusedError
	if err := Explain(rbac, RoleVerdict); !errors.As(err, &refused) || !strings.Contains(err.Error(), "ClusterRole takecare-verdict (or takecare-actions)") || !apierrors.IsForbidden(err) {
		t.Errorf("rbac: %v", err)
	}
	if err := Explain(policy, RolePause); !errors.As(err, &refused) || !strings.Contains(err.Error(), "a ServiceAccount never creates a verdict") ||
		!strings.Contains(err.Error(), "admission policy") || strings.Contains(err.Error(), "ClusterRole") {
		t.Errorf("policy: %v", err)
	}
	if err := Explain(other, RoleVerdict); err != other { //nolint:errorlint // the same error, unwrapped
		t.Errorf("other: %v", err)
	}
}

func TestFormatUntil(t *testing.T) {
	got := FormatUntil(time.Date(2026, 12, 1, 19, 0, 0, 999_999_999, time.FixedZone("CET", 3600)))
	if got != "2026-12-01T18:00:00Z" {
		t.Errorf("FormatUntil = %q", got)
	}
}
