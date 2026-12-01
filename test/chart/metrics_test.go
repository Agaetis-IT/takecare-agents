// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const (
	metricsService = "takecare-operator-metrics"
	metricsReader  = "takecare-operator-metrics-reader"
	kindSM         = "ServiceMonitor"
	kindCRB        = "ClusterRoleBinding"
	portMetrics    = "metrics"
	pathMetrics    = "/metrics"
	saTokenFile    = "/var/run/secrets/kubernetes.io/serviceaccount/token" //nolint:gosec // a mounted file's path, no credential
	apiVersions    = "--api-versions"
	// smAPI is Prometheus Operator's API, which the ServiceMonitor needs.
	smAPI = "monitoring.coreos.com/v1"
)

// The operator's /metrics is reachable through its Service in both
// profiles, on the metrics port of the operator's pods; the ServiceMonitor
// and the reader role are rendered only when asked for.
func TestOperatorMetricsService(t *testing.T) {
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			args := profileArgs(profile)
			if profile == profileProd {
				args = prodArgs()
			}
			objs := render(t, releaseName, args...)
			svc := byName(objs, "Service", metricsService)
			if svc == nil {
				t.Fatalf("no Service %s", metricsService)
			}
			var spec corev1.ServiceSpec
			raw, _, _ := unstructured.NestedMap(svc.Object, "spec")
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &spec); err != nil {
				t.Fatal(err)
			}
			want := []corev1.ServicePort{{Name: portMetrics, Port: 8443, TargetPort: intstr.FromString(portMetrics)}}
			if diff := cmp.Diff(want, spec.Ports); diff != "" {
				t.Errorf("ports (-want +got):\n%s", diff)
			}
			sel, _, _ := unstructured.NestedStringMap(svc.Object, "spec", "selector")
			deploy := byName(objs, "Deployment", operatorName)
			if deploy == nil {
				t.Fatal("no operator Deployment")
			}
			podLabels, _, _ := unstructured.NestedStringMap(deploy.Object, "spec", "template", "metadata", "labels")
			for k, v := range sel {
				if podLabels[k] != v {
					t.Errorf("the Service selects %s=%s, the operator's pods carry %q", k, v, podLabels[k])
				}
			}
			if len(sel) == 0 {
				t.Error("the Service selects nothing")
			}
			// Off by default; the demo's Prometheus already holds get on
			// /metrics, so no reader role there either.
			for _, kind := range []string{kindSM, kindClusterRole, kindCRB} {
				if byName(objs, kind, metricsService) != nil || byName(objs, kind, metricsReader) != nil {
					t.Errorf("a %s for the operator's metrics is rendered by default", kind)
				}
			}
		})
	}
}

// The ServiceMonitor scrapes the Service's metrics port over HTTPS with
// the scraping Prometheus' token, or over HTTP when metrics are not
// secure.
func TestOperatorServiceMonitor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		secure bool
		want   map[string]any
	}{
		{"secure", true, map[string]any{
			"port": portMetrics, "path": pathMetrics, "scheme": "https",
			"bearerTokenFile": saTokenFile,
			"tlsConfig":       map[string]any{"insecureSkipVerify": true},
		}},
		{"not secure", false, map[string]any{"port": portMetrics, "path": pathMetrics, "scheme": "http"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objs := render(t, releaseName, append(prodArgs(), apiVersions, smAPI, flagSet, "operator.metrics.serviceMonitor.enabled=true", flagSet, "operator.metrics.secure="+strconv.FormatBool(tc.secure))...)
			sm := byName(objs, kindSM, metricsService)
			if sm == nil {
				t.Fatal("no ServiceMonitor")
			}
			if sm.GetAPIVersion() != "monitoring.coreos.com/v1" || sm.GetNamespace() != releaseNamespace {
				t.Errorf("ServiceMonitor %s in %q", sm.GetAPIVersion(), sm.GetNamespace())
			}
			endpoints, _, _ := unstructured.NestedSlice(sm.Object, "spec", "endpoints")
			if diff := cmp.Diff([]any{tc.want}, endpoints); diff != "" {
				t.Errorf("endpoints (-want +got):\n%s", diff)
			}
			sel, _, _ := unstructured.NestedStringMap(sm.Object, "spec", "selector", "matchLabels")
			labels := byName(objs, "Service", metricsService).GetLabels()
			for k, v := range sel {
				if labels[k] != v {
					t.Errorf("the ServiceMonitor selects %s=%s, the Service carries %q", k, v, labels[k])
				}
			}
			if sel["app.kubernetes.io/component"] != "operator-metrics" {
				t.Errorf("the ServiceMonitor selector %v would match other Services of the release", sel)
			}
		})
	}
}

// The ServiceMonitor, asked for, is rendered only where the cluster
// serves Prometheus Operator's API: without it nothing is rendered, the
// rest of the release unchanged; with it, the ServiceMonitor is the only
// object added.
func TestOperatorServiceMonitorNeedsTheAPI(t *testing.T) {
	on := append(prodArgs(), flagSet, "operator.metrics.serviceMonitor.enabled=true")
	without := render(t, releaseName, on...)
	with := render(t, releaseName, append(on, apiVersions, smAPI)...)
	if n := len(ofKind(without, kindSM)); n != 0 {
		t.Errorf("%d ServiceMonitors rendered without %s, want 0", n, smAPI)
	}
	if n := len(ofKind(with, kindSM)); n != 1 || byName(with, kindSM, metricsService) == nil {
		t.Fatalf("%d ServiceMonitors rendered with %s, want %s alone", n, smAPI, metricsService)
	}
	// Without the API, the release is the one rendered with the option off.
	off := render(t, releaseName, prodArgs()...)
	if diff := cmp.Diff(objectKeys(off), objectKeys(without)); diff != "" {
		t.Errorf("objects without the API (-option off +option on):\n%s", diff)
	}
	// With the API, the same objects plus the ServiceMonitor.
	rest := make([]*unstructured.Unstructured, 0, len(with))
	for _, o := range with {
		if o.GetKind() != kindSM {
			rest = append(rest, o)
		}
	}
	if diff := cmp.Diff(objectKeys(without), objectKeys(rest)); diff != "" {
		t.Errorf("objects with the API, the ServiceMonitor aside (-without +with):\n%s", diff)
	}
}

// objectKeys indexes rendered objects by kind, namespace and name, with
// their content, for a diff; a Secret's data is left out, the chart
// generates a new token at each render.
func objectKeys(objs []*unstructured.Unstructured) map[string]map[string]any {
	out := make(map[string]map[string]any, len(objs))
	for _, o := range objs {
		obj := o.DeepCopy().Object
		if o.GetKind() == "Secret" {
			delete(obj, "data")
		}
		out[o.GetKind()+"/"+o.GetNamespace()+"/"+o.GetName()] = obj
	}
	return out
}

// The reader role holds exactly get on /metrics, nothing else, bound to
// the listed ServiceAccounts only; an entry without a name or namespace
// is refused.
func TestOperatorMetricsReaders(t *testing.T) {
	objs := render(t, releaseName, append(prodArgs(),
		flagSet, "operator.metrics.readers[0].namespace=monitoring", flagSet, "operator.metrics.readers[0].name=prometheus",
		flagSet, "operator.metrics.readers[1].namespace=grafana", flagSet, "operator.metrics.readers[1].name=agent")...)
	role := byName(objs, kindClusterRole, metricsReader)
	if role == nil {
		t.Fatal("no reader ClusterRole")
	}
	raw, _, _ := unstructured.NestedSlice(role.Object, "rules")
	rules := make([]rbacv1.PolicyRule, 0, len(raw))
	for _, r := range raw {
		var rule rbacv1.PolicyRule
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(r.(map[string]any), &rule); err != nil {
			t.Fatal(err)
		}
		rules = append(rules, rule)
	}
	if diff := cmp.Diff([]rbacv1.PolicyRule{{NonResourceURLs: []string{pathMetrics}, Verbs: []string{verbGet}}}, rules); diff != "" {
		t.Errorf("reader rules (-want +got):\n%s", diff)
	}
	binding := byName(objs, kindCRB, metricsReader)
	if binding == nil {
		t.Fatal("no reader ClusterRoleBinding")
	}
	var crb rbacv1.ClusterRoleBinding
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(binding.Object, &crb); err != nil {
		t.Fatal(err)
	}
	if crb.RoleRef.Kind != kindClusterRole || crb.RoleRef.Name != metricsReader {
		t.Errorf("roleRef %+v", crb.RoleRef)
	}
	want := []rbacv1.Subject{
		{Kind: kindSA, Name: "prometheus", Namespace: "monitoring"},
		{Kind: kindSA, Name: "agent", Namespace: "grafana"},
	}
	if diff := cmp.Diff(want, crb.Subjects); diff != "" {
		t.Errorf("subjects (-want +got):\n%s", diff)
	}

	for _, missing := range []string{"operator.metrics.readers[0].namespace=monitoring", "operator.metrics.readers[0].name=prometheus"} {
		out, err := helmTemplate(t, releaseName, releaseNamespace, append(prodArgs(), flagSet, missing)...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "is required") {
			t.Errorf("a reader with only %s rendered (%v): %s", missing, err, out)
		}
	}
}

// The demo's Prometheus scrapes the operator through its Service, once,
// with the job the profile adds.
func TestDemoScrapesTheOperator(t *testing.T) {
	objs := render(t, releaseName, profileArgs("demo")...)
	cm := byName(objs, "ConfigMap", "prometheus-server")
	if cm == nil {
		t.Fatal("no prometheus-server ConfigMap")
	}
	cfg, _, _ := unstructured.NestedString(cm.Object, "data", "prometheus.yml")
	if n := strings.Count(cfg, "job_name: takecare-operator\n"); n != 1 {
		t.Fatalf("%d takecare-operator jobs in prometheus.yml:\n%s", n, cfg)
	}
	job := cfg[strings.Index(cfg, "job_name: takecare-operator\n"):]
	if end := strings.Index(job, "\n- job_name:"); end > 0 {
		job = job[:end]
	}
	for _, want := range []string{
		"scheme: https", "bearer_token_file: " + saTokenFile,
		"role: endpointslice", "names: [" + releaseNamespace + "]", "regex: " + metricsService + ";" + portMetrics, "action: keep",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("the takecare-operator job lacks %q:\n%s", want, job)
		}
	}
}
