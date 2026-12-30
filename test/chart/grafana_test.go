// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"
)

const (
	grafanaName      = "grafana"
	grafanaNamespace = "takecare-grafana"
)

// grafanaMemory: each container of the demo's Grafana, its memory request
// and limit. Grafana below its documented 512 MB minimum is killed out of
// memory at start, and the demo never comes up; the sum of the limits is
// the bound hack/demo.sh and README.md state. The dashboards sidecar is
// Python: loading its modules alone peaks at about 106 MiB, so at 96Mi it
// was killed at every start.
var grafanaMemory = map[string][2]string{
	"grafana":              {"256Mi", "512Mi"},
	"grafana-sc-dashboard": {"96Mi", "192Mi"},
}

// The demo runs Grafana at the pinned image, read-only: anonymous Viewer,
// a sidecar that picks up the dashboards' ConfigMaps by their label, from
// the release namespace only, under a provider that refuses UI edits, and
// a data source on the platform's Prometheus.
func TestDemoGrafana(t *testing.T) {
	objs := render(t, releaseName, profileArgs("demo")...)
	if n := len(dashboardConfigMaps(objs)); n != len(dashboardNames) {
		t.Errorf("the demo renders %d dashboard ConfigMaps, want %d", n, len(dashboardNames))
	}
	pins := versionsEnv(t)
	deploy := byName(objs, "Deployment", grafanaName)
	if deploy == nil {
		t.Fatal("no Deployment grafana in the demo")
	}
	// Each image is rendered at its pinned tag, which hack/versions.env pins
	// by a digest for hack/preload-images.sh; no other image runs.
	pinned := map[string]string{
		"docker.io/grafana/grafana:" + pins["GRAFANA_IMAGE_TAG"]:        "GRAFANA_IMAGE",
		"quay.io/kiwigrid/k8s-sidecar:" + pins["K8S_SIDECAR_IMAGE_TAG"]: "K8S_SIDECAR_IMAGE",
	}
	imgs := images(deploy)
	for ref, key := range pinned {
		if !slices.Contains(imgs, ref) {
			t.Errorf("Grafana's images %v, want %s", imgs, ref)
		}
		if !strings.HasPrefix(pins[key], ref+"@sha256:") || len(pins[key]) != len(ref)+len("@sha256:")+64 {
			t.Errorf("%s %q is not %s pinned by a digest", key, pins[key], ref)
		}
	}
	for _, img := range imgs {
		if _, ok := pinned[img]; !ok {
			t.Errorf("Grafana's image %s is not pinned in hack/versions.env", img)
		}
	}
	env := map[string]string{}
	containers, _, _ := unstructured.NestedSlice(deploy.Object, "spec", "template", "spec", "containers")
	if len(containers) != len(grafanaMemory) {
		t.Errorf("Grafana's pod has %d containers, want %d", len(containers), len(grafanaMemory))
	}
	for _, c := range containers {
		cm := c.(map[string]any)
		name, _ := cm["name"].(string)
		want, known := grafanaMemory[name]
		if !known {
			t.Errorf("container %s has no memory sizing in the demo's 6 GiB budget", name)
		}
		request, _, _ := unstructured.NestedString(cm, "resources", "requests", "memory")
		limit, _, _ := unstructured.NestedString(cm, "resources", "limits", "memory")
		if known && (request != want[0] || limit != want[1]) {
			t.Errorf("container %s requests %q and is limited to %q of memory, want %q and %q (hack/demo.sh, README.md)",
				name, request, limit, want[0], want[1])
		}
		list, _, _ := unstructured.NestedSlice(cm, "env")
		for _, e := range list {
			em := e.(map[string]any)
			if v, ok := em["value"].(string); ok {
				env[em["name"].(string)] = v
			}
		}
	}
	for k, want := range map[string]string{"LABEL": "grafana_dashboard", "LABEL_VALUE": "1", "RESOURCE": "configmap", "FOLDER_ANNOTATION": folderAnnotation, "FOLDER_ANNOTATION_RESTRICT": valueTrue} {
		if env[k] != want {
			t.Errorf("sidecar %s=%q, want %q", k, env[k], want)
		}
	}
	if _, set := env["NAMESPACE"]; set {
		t.Errorf("the sidecar searches namespaces %q: the release namespace only", env["NAMESPACE"])
	}

	checkGrafanaCredentials(t, deploy)
	checkGrafanaConfig(t, objs)
	checkGrafanaNamespace(t, objs)
	checkGrafanaRBAC(t, objs)
}

// checkGrafanaCredentials: Grafana's administrator credentials reach the
// Grafana container alone. The sidecar follows addresses a watched
// ConfigMap names (GHSA-w924-56xw-8jfv): it must hold nothing to send. No
// other container, init containers included, reads a Secret by its
// environment or a volume, or has a credential's variable.
func checkGrafanaCredentials(t *testing.T, deploy *unstructured.Unstructured) {
	t.Helper()
	var pod corev1.PodSpec
	spec, _, _ := unstructured.NestedMap(deploy.Object, "spec", "template", "spec")
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(spec, &pod); err != nil {
		t.Fatal(err)
	}
	secretVolumes := map[string]bool{}
	for _, v := range pod.Volumes {
		if v.Secret != nil {
			secretVolumes[v.Name] = true
		}
		if v.Projected != nil {
			for _, s := range v.Projected.Sources {
				secretVolumes[v.Name] = secretVolumes[v.Name] || s.Secret != nil
			}
		}
	}
	grafanaHasThem, others := false, 0
	for _, c := range slices.Concat(pod.InitContainers, pod.Containers) {
		if c.Name == grafanaName {
			for _, e := range c.Env {
				if e.Name == "GF_SECURITY_ADMIN_PASSWORD" && e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
					grafanaHasThem = true
				}
			}
			continue
		}
		others++
		for _, e := range c.Env {
			fromSecret := e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil
			if fromSecret || strings.Contains(e.Name, "USERNAME") || strings.Contains(e.Name, "PASSWORD") || strings.HasPrefix(e.Name, "GF_SECURITY_") {
				t.Errorf("container %s is given %s: only Grafana holds its administrator credentials", c.Name, e.Name)
			}
		}
		for _, e := range c.EnvFrom {
			if e.SecretRef != nil {
				t.Errorf("container %s is given the Secret %s", c.Name, e.SecretRef.Name)
			}
		}
		for _, m := range c.VolumeMounts {
			if secretVolumes[m.Name] {
				t.Errorf("container %s mounts the Secret volume %s", c.Name, m.Name)
			}
		}
	}
	// Without these, the check above would have looked at nothing.
	if !grafanaHasThem || others == 0 {
		t.Errorf("Grafana reads its password from a Secret: %t; other containers: %d", grafanaHasThem, others)
	}
}

// checkGrafanaConfig: anonymous Viewer, the platform's Prometheus as the
// only data source, and a provider that refuses UI edits.
func checkGrafanaConfig(t *testing.T, objs []*unstructured.Unstructured) {
	t.Helper()
	cfg := byName(objs, kindConfigMap, grafanaName)
	if cfg == nil {
		t.Fatal("no ConfigMap grafana")
	}
	data, _, _ := unstructured.NestedStringMap(cfg.Object, "data")
	ini := data["grafana.ini"]
	// No plugin downloaded at start, and no bundled datasource but
	// Prometheus loaded (values-demo.yaml, grafana.ini [plugins]).
	for _, want := range []string{"[auth.anonymous]\nenabled = true\norg_role = Viewer\n", "allow_sign_up = false", "preinstall_disabled = true"} {
		if !strings.Contains(ini, want) {
			t.Errorf("grafana.ini lacks %q:\n%s", want, ini)
		}
	}
	disabled := ""
	for line := range strings.SplitSeq(ini, "\n") {
		if v, ok := strings.CutPrefix(line, "disable_plugins = "); ok {
			disabled = v
		}
	}
	if !strings.Contains(","+disabled+",", ",loki,") || strings.Contains(","+disabled+",", ","+promType+",") {
		t.Errorf("disable_plugins = %q, want the unused bundled datasources (loki among them), never %s", disabled, promType)
	}
	var sources struct {
		Datasources []struct {
			Type, URL string
			IsDefault bool `json:"isDefault"`
			Editable  bool
		}
	}
	if err := yaml.Unmarshal([]byte(data["datasources.yaml"]), &sources); err != nil {
		t.Fatal(err)
	}
	platform := byName(objs, "TakeCarePlatform", "main")
	if platform == nil {
		t.Fatal("no TakeCarePlatform main")
	}
	promURL, _, _ := unstructured.NestedString(platform.Object, "spec", "observability", "metrics", "prometheusURL")
	if len(sources.Datasources) != 1 || sources.Datasources[0].Type != promType || sources.Datasources[0].URL != promURL ||
		!sources.Datasources[0].IsDefault || sources.Datasources[0].Editable {
		t.Errorf("data sources %+v, want one default, non-editable Prometheus at the platform's %s", sources.Datasources, promURL)
	}

	provider := byName(objs, kindConfigMap, "grafana-config-dashboards")
	if provider == nil {
		t.Fatal("no dashboards provider")
	}
	pdata, _, _ := unstructured.NestedStringMap(provider.Object, "data")
	for _, want := range []string{"allowUiUpdates: false", "foldersFromFilesStructure: true"} {
		if !strings.Contains(pdata["provider.yaml"], want) {
			t.Errorf("provider lacks %q:\n%s", want, pdata["provider.yaml"])
		}
	}
}

// checkGrafanaRBAC: the sidecar's rights are the chart's Role in the
// release namespace, read verbs only, never a ClusterRole.
func checkGrafanaRBAC(t *testing.T, objs []*unstructured.Unstructured) {
	t.Helper()
	for _, o := range ofKind(objs, kindClusterRole) {
		if strings.HasPrefix(o.GetName(), grafanaName) {
			t.Errorf("ClusterRole %s rendered: Grafana reads its own namespace only", o.GetName())
		}
	}
	role := byName(objs, kindRole, grafanaName)
	if role == nil || role.GetNamespace() != grafanaNamespace {
		t.Fatalf("no Role grafana in %s", grafanaNamespace)
	}
	rules, _, _ := unstructured.NestedSlice(role.Object, "rules")
	if len(rules) == 0 {
		t.Error("Role grafana has no rule: the sidecar could not read the dashboards")
	}
	for _, r := range rules {
		resources, _, _ := unstructured.NestedStringSlice(r.(map[string]any), "resources")
		if !slices.Equal(resources, []string{resConfigMaps}) {
			t.Errorf("Role grafana reads %v, want the dashboards' configmaps only", resources)
		}
		verbs, _, _ := unstructured.NestedStringSlice(r.(map[string]any), "verbs")
		for _, v := range verbs {
			if v != verbGet && v != verbList && v != verbWatch {
				t.Errorf("Role grafana may %s", v)
			}
		}
	}
}

// checkGrafanaNamespace: the demo's Grafana and the dashboards live in a
// namespace of their own, which the chart creates; nothing of them lands in
// the release namespace, where the sidecar's Role would reach its Secrets.
func checkGrafanaNamespace(t *testing.T, objs []*unstructured.Unstructured) {
	t.Helper()
	if byName(objs, "Namespace", grafanaNamespace) == nil {
		t.Errorf("no Namespace %s rendered", grafanaNamespace)
	}
	n := 0
	for _, o := range objs {
		fromGrafana := strings.HasPrefix(o.GetLabels()["helm.sh/chart"], "grafana-")
		dashboards := o.GetKind() == kindConfigMap && o.GetLabels()["app.kubernetes.io/component"] == dashboardComponent
		if !fromGrafana && !dashboards {
			continue
		}
		n++
		if o.GetNamespace() != grafanaNamespace {
			t.Errorf("%s %s is in %q, want %s", o.GetKind(), o.GetName(), o.GetNamespace(), grafanaNamespace)
		}
	}
	if n < len(dashboardNames)+5 {
		t.Errorf("only %d objects of the demo's Grafana and dashboards found: the check reads too little", n)
	}
	for _, o := range ofKind(objs, "RoleBinding") {
		if o.GetName() == grafanaName && o.GetNamespace() != grafanaNamespace {
			t.Errorf("RoleBinding grafana in %q", o.GetNamespace())
		}
	}
}
