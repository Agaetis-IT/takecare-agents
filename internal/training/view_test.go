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
		reached = append(reached, r.Method+" "+r.URL.RequestURI())
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	rt := fence(u.Host)(http.DefaultTransport)
	do := func(host, line string, change ...func(*http.Request)) error {
		method, path, _ := strings.Cut(line, " ")
		req, _ := http.NewRequestWithContext(t.Context(), method, "http://"+host+path, nil)
		req.Header.Set(contentType, "application/json")
		for _, c := range change {
			c(req)
		}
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
		// And so is it with another path sent than the one it shows, or in
		// someone else's name.
		for what, change := range map[string]func(*http.Request){
			"an opaque URL":     func(r *http.Request) { r.URL.Opaque = "//" + u.Host + "/api/v1/secrets" },
			"a user":            func(r *http.Request) { r.Header.Set("Impersonate-User", "admin") },
			"a group":           func(r *http.Request) { r.Header.Set("Impersonate-Group", "system:masters") },
			"a raw header name": func(r *http.Request) { r.Header["impersonate-extra-scopes"] = []string{"x"} },
		} {
			if err := do(u.Host, line, change); err == nil || !strings.Contains(err.Error(), refusal) {
				t.Errorf("%s with %s: %v, want a refusal", line, what, err)
			}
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
	allowed := []string{getAPI, getAPIs, getTakeCare,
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
	starts, reads := []string{"Start"}, []string{"Get", "List"}
	for typ, want := range map[reflect.Type][]string{
		reflect.TypeFor[*kubeStarter](): starts, reflect.TypeFor[Starter](): starts,
		reflect.TypeFor[kubeReader](): reads, reflect.TypeFor[Reader](): reads,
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
				"POST /api/v1/namespaces/" + Namespace + "/secrets", getAPIs,
			}
			fenceCase(t, startOnly(run), []string{"POST " + path}, refused, "only creates one of the "+string(run))
		})
	}
}

// What creates sends JSON and nothing else, and no client follows a
// redirect, wherever it leads: the request that got one is refused.
func TestFencesOnTypeAndRedirect(t *testing.T) {
	reached := 0
	var redirect string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		if redirect != "" {
			http.Redirect(w, r, redirect, http.StatusTemporaryRedirect)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	plant, err := plantOf(checkMCP03)
	if err != nil {
		t.Fatal(err)
	}
	survey := RunSurvey.path()
	for name, tc := range map[string]struct {
		fence func(string) func(http.RoundTripper) http.RoundTripper
		path  string
	}{
		"starter": {startOnly(RunSurvey), survey},
		"planter": {planterOnly(testAppNS, plant), appCore + "/services"},
	} {
		c := &http.Client{Transport: tc.fence(u.Host)(http.DefaultTransport)}
		post := func(kind string) error {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+tc.path, strings.NewReader("{}"))
			if kind != "" {
				req.Header.Set(contentType, kind)
			}
			resp, err := c.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
			return err
		}
		reached, redirect = 0, ""
		for _, kind := range []string{"", "application/yaml", "application/vnd.kubernetes.protobuf", "text/plain"} {
			if err := post(kind); err == nil || reached != 0 {
				t.Errorf("%s: a body of type %q reached the server: %v", name, kind, err)
			}
		}
		if err := post("application/json"); err != nil || reached != 1 {
			t.Errorf("%s: JSON: %v, reached %d", name, err, reached)
		}
		// Even to the path the fence lets through, on the same server.
		reached, redirect = 0, tc.path
		if err := post("application/json"); err == nil || !strings.Contains(err.Error(), "answered with a redirect, refused") || reached != 1 {
			t.Errorf("%s: a redirect: %v, reached %d", name, err, reached)
		}
	}
	reached, redirect = 0, survey+"/x"
	c := &http.Client{Transport: surveyOnly(u.Host)(http.DefaultTransport)}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+survey, nil)
	resp, err := c.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	if err == nil || reached != 1 {
		t.Errorf("a view followed a redirect: %v, reached %d", err, reached)
	}
}

// The survey's view reads the surveys and the ConfigMaps of proposals the
// operator writes for them, and no other ConfigMap or object.
func TestSurveyViewFence(t *testing.T) {
	ns := "/api/v1/namespaces/" + Namespace
	tc := "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + Namespace
	allowed := []string{getAPI, getAPIs, "GET /api/v1", getTakeCare,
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
