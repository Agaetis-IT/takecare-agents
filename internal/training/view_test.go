// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// follow and verdict read through a client whose methods are the view's
// only, none of which writes (TestViewFence fences its transport).
func TestViewMethodSet(t *testing.T) {
	var got, want []string //nolint:prealloc // filled by iterators
	for m := range reflect.TypeFor[*kubeView]().Methods() {
		got = append(got, m.Name)
	}
	for m := range reflect.TypeFor[View]().Methods() {
		want = append(want, m.Name)
	}
	slices.Sort(got)
	if d := cmp.Diff([]string{"Byline", "Demo", "Get", "Investigations", "List", "Posts"}, got); d != "" {
		t.Errorf("*kubeView's exported methods (-want +got):\n%s", d)
	}
	if !slices.Equal(want, got) {
		t.Errorf("View's methods %q, kubeView's %q", want, got)
	}
}

// fenceCase runs request lines through a fenced transport on a test
// server and checks which reach it.
func fenceCase(t *testing.T, fence func(string) func(http.RoundTripper) http.RoundTripper, allowed, refused []string, refusal string) {
	t.Helper()
	var reached []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.Method+" "+r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	rt := fence(u.Host)(http.DefaultTransport)
	do := func(host, line string) error {
		method, path, _ := strings.Cut(line, " ")
		req, _ := http.NewRequestWithContext(t.Context(), method, "http://"+host+path, nil)
		resp, err := rt.RoundTrip(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	for _, line := range allowed {
		if err := do(u.Host, line); err != nil {
			t.Errorf("%s refused: %v", line, err)
		}
		// The same request to another server is refused.
		if err := do("127.0.0.1:1", line); err == nil || !strings.Contains(err.Error(), refusal) {
			t.Errorf("%s to another server: %v", line, err)
		}
	}
	for _, line := range refused {
		if err := do(u.Host, line); err == nil || !strings.Contains(err.Error(), refusal) {
			t.Errorf("%s: %v, want a refusal", line, err)
		}
	}
	if d := cmp.Diff(allowed, reached); d != "" {
		t.Errorf("reached the server (-want +got):\n%s", d)
	}
}

// The view's transport lets reads of the demo's namespace only through:
// no write verb, no Secret, no ConfigMap, no other namespace or server.
func TestViewFence(t *testing.T) {
	ns := "/api/v1/namespaces/" + Namespace
	tc := "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + Namespace
	allowed := []string{"GET /api", "GET /apis", "GET /apis/takecare.agaetis.fr/v1alpha1",
		"GET " + tc + "/takecaredemos/demo", "GET " + tc + "/takecareinvestigations", "GET " + tc + "/takecaredocs/doc",
		"GET " + ns + "/pods", "GET " + ns + "/pods/takecare-addon-report-log-1/log"}
	refused := []string{
		"PATCH " + tc + "/takecaredemos/demo", "POST " + tc + "/takecareverdicts", "DELETE " + tc + "/takecareinvestigations/x",
		"PUT " + tc + "/takecaredemos/demo", "PATCH " + tc + "/takecaredocs/doc",
		"GET " + ns + "/secrets/takecare-model", "GET " + ns + "/configmaps/x", "GET /api/v1/secrets",
		"GET /api/v1/namespaces/demo-apps/pods", "GET /api/v1/namespaces/kube-system/pods/x/log",
		"POST " + ns + "/pods/x/exec", "GET " + ns + "/pods/x/exec", "GET " + ns + "/pods/x/portforward",
		"GET /apis/takecare.agaetis.fr/v1alpha1/namespaces/default/takecareinvestigations",
	}
	fenceCase(t, viewOnly, allowed, refused, "only reads its own cluster")
}

// A starter creates, and the survey's view reads: no other method.
func TestStarterAndSurveyViewMethodSets(t *testing.T) {
	for typ, want := range map[reflect.Type][]string{
		reflect.TypeFor[*kubeStarter](): {"Start"},
		reflect.TypeFor[Starter]():      {"Start"},
		reflect.TypeFor[kubeReader]():   {"Get", "List"},
		reflect.TypeFor[Reader]():       {"Get", "List"},
	} {
		got := []string{}
		for m := range typ.Methods() {
			got = append(got, m.Name)
		}
		slices.Sort(got)
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("%s's exported methods (-want +got):\n%s", typ, d)
		}
	}
}

// A starter's transport lets through the creation of its one kind of
// record in the demo's namespace, nothing else, the other kind included.
func TestStarterFence(t *testing.T) {
	tc := "/apis/takecare.agaetis.fr/v1alpha1/namespaces/"
	for run, other := range map[Run]Run{RunMaintenance: RunSurvey, RunSurvey: RunMaintenance} {
		t.Run(string(run), func(t *testing.T) {
			path := tc + Namespace + "/" + string(run)
			refused := []string{
				"POST " + tc + Namespace + "/" + string(other), "POST " + tc + "default/" + string(run), "POST " + tc + "demo-apps/" + string(run),
				"GET " + path, "PUT " + path + "/x", "PATCH " + path + "/x", "DELETE " + path, "DELETE " + path + "/x",
				"POST " + path + "/x", "POST " + path + "/", "PUT " + path + "/x/status", "POST " + tc + Namespace + "/takecareverdicts",
				"POST /api/v1/namespaces/" + Namespace + "/secrets", "GET /apis",
			}
			fenceCase(t, startOnly(run), []string{"POST " + path}, refused, "only creates one of the "+string(run))
		})
	}
}

// The survey's view reads the surveys and the ConfigMaps of proposals the
// operator writes for them, and no other ConfigMap or object.
func TestSurveyViewFence(t *testing.T) {
	ns := "/api/v1/namespaces/" + Namespace
	tc := "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + Namespace
	allowed := []string{"GET /api", "GET /apis", "GET /api/v1", "GET /apis/takecare.agaetis.fr/v1alpha1",
		"GET " + tc + "/takecaresurveys", "GET " + tc + "/takecaresurveys/intendant-x1",
		"GET " + ns + "/configmaps/survey-intendant-x1-proposals", "GET " + ns + "/configmaps/survey-demo-abc12-equipment"}
	refused := []string{
		"GET " + ns + "/configmaps", "GET " + ns + "/configmaps/takecare-map", "GET " + ns + "/configmaps/survey-x-state",
		"GET " + ns + "/configmaps/x-survey-a-proposals", "GET " + ns + "/configmaps/survey-a-proposals/x", "GET " + ns + "/configmaps/survey-a-proposals-x",
		"GET /api/v1/namespaces/default/configmaps/survey-a-proposals", "GET " + ns + "/secrets/survey-a-proposals", "GET " + ns + "/pods",
		"GET " + tc + "/takecaremaintenances", "GET " + tc + "/takecaredemos/demo", "GET " + tc + "/takecaresurveys/x/status",
		"GET /apis/takecare.agaetis.fr/v1alpha1/namespaces/default/takecaresurveys", "GET /apis/takecare.agaetis.fr/v1alpha1/takecaresurveys",
		"POST " + tc + "/takecaresurveys", "PATCH " + tc + "/takecaresurveys/x", "DELETE " + tc + "/takecaresurveys/x",
		"PUT " + ns + "/configmaps/survey-a-proposals", "DELETE " + ns + "/configmaps/survey-a-proposals",
	}
	fenceCase(t, surveyOnly, allowed, refused, "only reads its own cluster's surveys")
}

// The verdict writer's transport lets through the SelfSubjectReview and a
// verdict's creation in the demo's namespace, nothing else.
func TestVerdictWriterFence(t *testing.T) {
	tc := "/apis/takecare.agaetis.fr/v1alpha1/namespaces/"
	allowed := []string{"POST " + ssrPath, "POST " + tc + Namespace + "/takecareverdicts"}
	refused := []string{
		"POST " + tc + "default/takecareverdicts", "POST " + tc + "demo-apps/takecareverdicts",
		"GET " + tc + Namespace + "/takecareverdicts", "PATCH " + tc + Namespace + "/takecaredocs/doc",
		"PATCH " + tc + Namespace + "/takecaredemos/demo", "DELETE " + tc + Namespace + "/takecareverdicts/x",
		"POST " + tc + Namespace + "/takecareverdicts/x", "POST /api/v1/namespaces/" + Namespace + "/secrets",
	}
	fenceCase(t, verdictOnly, allowed, refused, "writes only your verdict")
}
