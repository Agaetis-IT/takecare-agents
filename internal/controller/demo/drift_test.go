// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package demo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/internal/demo/corpus"
	"github.com/agaetis-it/takecare-agents/internal/demoapp"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// chartRules are the demo rules values-demo.yaml gives Prometheus.
func chartRules(t *testing.T) []Rule {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(testenv.RepoRoot(), "charts", "takecare", "values-demo.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		Prometheus struct {
			ServerFiles map[string]any `json:"serverFiles"`
		} `json:"prometheus"`
	}
	if err := sigsyaml.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	file, err := sigsyaml.Marshal(values.Prometheus.ServerFiles[rulesKey])
	if err != nil {
		t.Fatal(err)
	}
	rules, err := expectedRules(string(file))
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

// loadedByPrometheus is what Prometheus v3.15.0 (the chart's) returned from
// /api/v1/rules for those rules: expressions printed again in its layout.
func loadedByPrometheus() []Rule {
	return []Rule{
		{Name: "HighLatencyP99", Query: `http_request_duration_seconds{quantile="0.99"} > 2`, Duration: 5 * time.Minute},
		{Name: highErrorRate, Query: `sum by (service, namespace) (rate(http_requests_total{status="504"}[1m])) / sum by (service, namespace) (rate(http_requests_total[1m])) > 0.02`, Duration: 30 * time.Second},
		{Name: "PodNotReady", Query: `kube_pod_status_ready{condition="true",namespace="demo-apps"} == 0`, Duration: 5 * time.Minute},
		{Name: "PodCrashLooping", Query: `increase(kube_pod_container_status_restarts_total{namespace="demo-apps"}[15m]) > 3`, Duration: 5 * time.Minute},
	}
}

func TestRulesDrift(t *testing.T) {
	want := chartRules(t)
	if len(want) != 4 {
		t.Fatalf("%d demo rules in values-demo.yaml, want 4", len(want))
	}
	if drift := rulesDrift(want, loadedByPrometheus()); len(drift) != 0 {
		t.Errorf("the rules Prometheus loaded from the chart are reported as drift: %v", drift)
	}
	for _, tc := range []struct {
		name   string
		mutate func([]Rule) []Rule
		want   string
	}{
		{"a rule not loaded", func(l []Rule) []Rule { return l[1:] }, "rule HighLatencyP99 is not loaded"},
		{"another threshold", func(l []Rule) []Rule {
			l[1].Query = strings.Replace(l[1].Query, "0.02", "0.05", 1)
			return l
		}, "rule HighErrorRate loaded in Prometheus differs from the chart's expression"},
		{"another for", func(l []Rule) []Rule { l[1].Duration = time.Minute; return l }, "holds for 1m0s, the chart says 30s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drift := rulesDrift(want, tc.mutate(loadedByPrometheus()))
			if len(drift) != 1 || !strings.Contains(drift[0], tc.want) {
				t.Errorf("drift %v, want one naming %q", drift, tc.want)
			}
		})
	}
}

func TestPrometheusRules(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/rules" || r.URL.Query().Get("type") != "alert" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"groups":[{"name":"takecare-demo","rules":[{"name":"HighErrorRate","query":"up > 0.02","duration":30,"state":"inactive"}]}]}}`))
	}))
	defer srv.Close()
	got, err := PrometheusRules(srv.Client())(context.Background(), srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]Rule{{Name: highErrorRate, Query: "up > 0.02", Duration: 30 * time.Second}}, got); diff != "" {
		t.Errorf("rules (-want +got):\n%s", diff)
	}
}

func TestAppDrift(t *testing.T) {
	want := appDeployment(testDemo(), "demo-app:test", false)
	if drift := appDrift(appDeployment(testDemo(), "demo-app:test", false), want); len(drift) != 0 {
		t.Errorf("no drift reported as %v", drift)
	}
	got := appDeployment(testDemo(), "demo-app:old", true)
	got.Spec.Template.Spec.Containers[0].Env[3].Value = "180" // LEAK_CEILING_MB
	drift := strings.Join(appDrift(got, want), "; ")
	for _, w := range []string{`mode "` + demoapp.ModeLeaky + `"`, "image demo-app:old", "LEAK_CEILING_MB", envMode} {
		if !strings.Contains(drift, w) {
			t.Errorf("drift %q does not name %s", drift, w)
		}
	}
}

// The corpus is what its recorded time, in whole seconds, generates again:
// otherwise the next reconcile tells a drift nobody made.
func TestCorpusIsWhatItsRecordedTimeGives(t *testing.T) {
	written, err := corpusConfigMaps(testDemo(), corpus.ScenarioNone, time.Date(2026, 12, 30, 8, 44, 33, 999_999_999, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := time.Parse(time.RFC3339, written[0].Annotations[annotationTime])
	if err != nil {
		t.Fatal(err)
	}
	again, err := corpusConfigMaps(testDemo(), corpus.ScenarioNone, recorded)
	if err != nil {
		t.Fatal(err)
	}
	for i, cm := range written {
		if cm.Data[corpusKey] != again[i].Data[corpusKey] {
			t.Errorf("%s is not what %s generates", cm.Name, recorded)
		}
	}
}

// missing-secret-key's fault is the key a variable reads, not a value: a
// worker reading another key is drift.
func TestWorkerDriftNamesTheSecretKey(t *testing.T) {
	want := workerDeployment(testDemo(), "demo-app:test", false)
	if drift := appDrift(workerDeployment(testDemo(), "demo-app:test", false), want); len(drift) != 0 {
		t.Errorf("no drift reported as %v", drift)
	}
	got := workerDeployment(testDemo(), "demo-app:test", false)
	for i, e := range got.Spec.Template.Spec.Containers[0].Env {
		if e.ValueFrom != nil {
			got.Spec.Template.Spec.Containers[0].Env[i].ValueFrom.SecretKeyRef.Key = "SMTP_PASSWORD"
		}
	}
	drift := strings.Join(appDrift(got, want), "; ")
	if !strings.Contains(drift, `notifications-worker's SMTP_PASS reads key "notifications-smtp/SMTP_PASSWORD", the phase wants "notifications-smtp/SMTP_PASS"`) {
		t.Errorf("drift %q", drift)
	}
}

// A failed read of the rules, which the demo's status shows, names
// Prometheus by its scheme, host and path, and says what failed in fixed
// words.
func TestPrometheusRulesNamesTheAddressAlone(t *testing.T) {
	const kept = "hunter"
	serve := func(status int) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(kept))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	down, failing, other := "http://127.0.0.1:1", serve(http.StatusBadGateway), serve(http.StatusOK)
	secretive := func(address string) string {
		return strings.Replace(address, "://", "://someone:"+kept+"@", 1) + "/prom?key=" + kept
	}
	for name, tc := range map[string]struct{ address, want string }{
		"refused":        {secretive(down), "read the loaded rules at " + down + "/prom: the connection was refused"},
		"a status":       {secretive(failing), "read the loaded rules at " + failing + "/prom: HTTP 502"},
		"unread":         {secretive(other), "read the loaded rules at " + other + "/prom: the answer could not be read"},
		"no URL":         {"http://someone:" + kept + "@a b", "the platform's prometheusURL is not a URL"},
		"not told apart": {down + "/" + kept + "%40prometheus", "read the loaded rules: the connection was refused"},
	} {
		t.Run(name, func(t *testing.T) {
			rules, err := PrometheusRules(&http.Client{Timeout: 5 * time.Second})(t.Context(), tc.address)
			if rules != nil || err == nil || !strings.HasPrefix(err.Error(), tc.want) || strings.Contains(err.Error(), kept) {
				t.Errorf("%d rules, error %v, want %q", len(rules), err, tc.want)
			}
		})
	}
}
