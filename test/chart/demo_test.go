// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

func byName(objs []*unstructured.Unstructured, kind, name string) *unstructured.Unstructured {
	for _, o := range ofKind(objs, kind) {
		if o.GetName() == name {
			return o
		}
	}
	return nil
}

// The demo-corpus add-on (spec 05): one server and one connector per source,
// the corpus mounted from the ConfigMap the TakeCareDemo controller writes,
// reached by the gateway and the operator only, with no egress.
func TestDemoCorpusAddon(t *testing.T) {
	demo := render(t, releaseName, profileArgs("demo")...)
	for _, src := range []struct {
		name string
		typ  v1alpha1.ConnectorType
	}{
		{"incidents", v1alpha1.ConnectorKnowledge}, {"runbooks", v1alpha1.ConnectorKnowledge},
		{"deployments", v1alpha1.ConnectorChanges}, {"vendor", v1alpha1.ConnectorKnowledge},
		{"support", v1alpha1.ConnectorTickets},
	} {
		t.Run(src.name, func(t *testing.T) {
			addon := "corpus-" + src.name
			conn := byName(demo, "TakeCareConnector", src.name)
			if conn == nil {
				t.Fatal("no connector")
			}
			types, _, _ := unstructured.NestedStringSlice(conn.Object, "spec", "types")
			got, _, _ := unstructured.NestedString(conn.Object, "spec", "mcp", "addon")
			if len(types) != 1 || types[0] != string(src.typ) || got != addon {
				t.Errorf("connector types %v addon %q, want [%s] %q", types, got, src.typ, addon)
			}
			dep := byName(demo, "Deployment", "takecare-addon-"+addon)
			if dep == nil {
				t.Fatal("no Deployment")
			}
			volumes, _, _ := unstructured.NestedSlice(dep.Object, "spec", "template", "spec", "volumes")
			cm, _, _ := unstructured.NestedMap(volumes[0].(map[string]any), "configMap")
			if cm["name"] != "takecare-demo-corpus-"+src.name || cm["optional"] != true {
				t.Errorf("corpus volume %v, want the optional ConfigMap takecare-demo-corpus-%s", cm, src.name)
			}
			containers, _, _ := unstructured.NestedSlice(dep.Object, "spec", "template", "spec", "containers")
			args, _, _ := unstructured.NestedStringSlice(containers[0].(map[string]any), "args")
			if !strings.Contains(strings.Join(args, " "), "--prefix="+src.name+" ") {
				t.Errorf("args %v do not prefix the tools with %s", args, src.name)
			}
			if byName(demo, "Service", "takecare-addon-"+addon) == nil {
				t.Error("no Service: the operator reaches an add-on at takecare-addon-<name>")
			}
			if byName(demo, "NetworkPolicy", "takecare-addon-"+addon+"-ingress") == nil {
				t.Error("no ingress NetworkPolicy")
			}
			egress := byName(demo, "NetworkPolicy", "takecare-addon-"+addon+"-egress")
			if egress == nil {
				t.Fatal("no egress NetworkPolicy")
			}
			if rules, found, _ := unstructured.NestedSlice(egress.Object, "spec", "egress"); !found || len(rules) != 0 {
				t.Errorf("egress %v, want none at all", rules)
			}
		})
	}
	for _, o := range render(t, releaseName, append(profileArgs("prod"), prodSets...)...) {
		if strings.Contains(o.GetName(), "corpus") {
			t.Errorf("prod renders %s %s", o.GetKind(), o.GetName())
		}
	}
}

func TestDemoCorpusIsDemoOnly(t *testing.T) {
	args := append(append(profileArgs("prod"), prodSets...), flagSet, "addons.demoCorpus.enabled=true")
	out, err := helmTemplate(t, releaseName, releaseNamespace, args...).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "addons.demoCorpus is DEMO ONLY") {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
}

// The demo Alertmanager delivers the scenery's alerts to the Doc's webhook
// with the token the operator checks, mounted where the receiver reads it.
// The demo cluster serves no Prometheus Operator API, so no
// AlertmanagerConfig doubles the delivery.
func TestDemoAlertmanagerDeliversToTheDoc(t *testing.T) {
	demo := render(t, releaseName, profileArgs("demo")...)
	if amc := ofKind(demo, amConfigKind); len(amc) != 0 {
		t.Errorf("the demo renders an AlertmanagerConfig: %s", amc[0].GetName())
	}
	cm := byName(demo, "ConfigMap", "alertmanager")
	if cm == nil {
		t.Fatal("no alertmanager ConfigMap")
	}
	raw, _, _ := unstructured.NestedString(cm.Object, "data", "alertmanager.yml")
	var config struct {
		Route struct {
			Routes []struct {
				Receiver string
				Matchers []string
			}
		}
		Receivers []struct {
			Name           string
			WebhookConfigs []struct {
				URL          string `json:"url"`
				SendResolved bool   `json:"send_resolved"`
				HTTPConfig   struct {
					Authorization struct {
						Type            string
						CredentialsFile string `json:"credentials_file"`
					}
				} `json:"http_config"`
			} `json:"webhook_configs"`
		}
	}
	if err := sigsyaml.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatal(err)
	}
	routed := false
	for _, r := range config.Route.Routes {
		routed = routed || (r.Receiver == "takecare" && len(r.Matchers) == 1 && r.Matchers[0] == `namespace="demo-apps"`)
	}
	if !routed {
		t.Errorf("no route of the demo-apps alerts to the takecare receiver: %+v", config.Route.Routes)
	}
	var credentials string
	for _, r := range config.Receivers {
		if r.Name != "takecare" || len(r.WebhookConfigs) != 1 {
			continue
		}
		w := r.WebhookConfigs[0]
		if w.URL != "http://takecare-alerts."+releaseNamespace+".svc:8080/v1/alerts" || !w.SendResolved || w.HTTPConfig.Authorization.Type != "Bearer" {
			t.Errorf("webhook %+v", w)
		}
		credentials = w.HTTPConfig.Authorization.CredentialsFile
	}
	if path.Base(credentials) != "token" {
		t.Fatalf("credentials_file %q, want the Secret's key token", credentials)
	}
	sts := byName(demo, "StatefulSet", "alertmanager")
	if sts == nil {
		t.Fatal("no alertmanager StatefulSet")
	}
	volumes, _, _ := unstructured.NestedSlice(sts.Object, "spec", "template", "spec", "volumes")
	containers, _, _ := unstructured.NestedSlice(sts.Object, "spec", "template", "spec", "containers")
	var mounts []any
	for _, c := range containers {
		if c := c.(map[string]any); c["name"] == "alertmanager" {
			mounts, _, _ = unstructured.NestedSlice(c, "volumeMounts")
		}
	}
	mounted := false
	for _, m := range mounts {
		m := m.(map[string]any)
		if m["mountPath"] != path.Dir(credentials) {
			continue
		}
		for _, v := range volumes {
			v := v.(map[string]any)
			secret, _, _ := unstructured.NestedString(v, "secret", "secretName")
			mounted = mounted || (v["name"] == m["name"] && secret == tokenSecret)
		}
	}
	if !mounted {
		t.Errorf("Secret %s is not mounted at %s in the alertmanager container", tokenSecret, path.Dir(credentials))
	}
}

// The operator's demo rights (spec 03) come from the chart under
// demo.enabled, by name, in the scenery's namespaces only: production
// renders none, and no operator Role there lies outside the release and
// engine namespaces.
func TestDemoOperatorRoles(t *testing.T) {
	demo := render(t, releaseName, profileArgs("demo")...)
	const write = " get,create,patch,delete"
	want := map[string]map[string][]string{ // namespace -> "resource verbs" -> names
		demoAppsNS: {
			"deployments" + write:              {"billing-api", ordersAPI, "notifications-worker", checkoutAPI},
			"services" + write:                 {"billing-api", ordersAPI, "orders-db", checkoutAPI},
			"configmaps" + write:               {"orders-config"},
			"horizontalpodautoscalers" + write: {checkoutAPI},
			"poddisruptionbudgets" + write:     {checkoutAPI, ordersAPI},
			"resourcequotas" + write:           {"demo-apps"},
		},
		"ack-system": {"dbproxies" + write: {"billing-db-proxy"}},
		releaseNamespace: {
			"configmaps" + write: {"takecare-demo-corpus-incidents", "takecare-demo-corpus-runbooks", "takecare-demo-corpus-deployments", "takecare-demo-corpus-vendor", "takecare-demo-corpus-support"},
			"configmaps get":     {"takecare-demo-rules"},
		},
	}
	got := map[string]map[string][]string{}
	for _, o := range ofKind(demo, kindRole) {
		if o.GetName() != "takecare-operator-demo" {
			continue
		}
		got[o.GetNamespace()] = map[string][]string{}
		for _, r := range rulesByRole(t, []*unstructured.Unstructured{o})[kindRole+"/takecare-operator-demo"] {
			if msg := forbidden(r); msg != "" {
				t.Errorf("%s: %s", o.GetNamespace(), msg)
			}
			for _, v := range r.Verbs {
				if !slices.Contains([]string{verbGet, "create", "patch", "delete"}, v) {
					t.Errorf("%s: verb %s on %v", o.GetNamespace(), v, r.Resources)
				}
			}
			if len(r.ResourceNames) == 0 {
				t.Errorf("%s: %v not limited by name", o.GetNamespace(), r.Resources)
			}
			for _, res := range r.Resources {
				got[o.GetNamespace()][res+" "+strings.Join(r.Verbs, ",")] = r.ResourceNames
			}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("demo Roles %v, want %v", got, want)
	}

	prod := render(t, releaseName, append(profileArgs("prod"), prodSets...)...)
	for _, o := range ofKind(prod, kindRole) {
		if o.GetName() == "takecare-operator-demo" {
			t.Errorf("prod renders the demo Role in %s", o.GetNamespace())
		}
		if strings.HasPrefix(o.GetName(), "takecare-operator") && o.GetNamespace() != releaseNamespace && o.GetNamespace() != engineNamespace {
			t.Errorf("prod renders the operator Role %s in %s", o.GetName(), o.GetNamespace())
		}
	}
	for _, o := range ofKind(prod, "Deployment") {
		if o.GetName() != "takecare-operator" {
			continue
		}
		containers, _, _ := unstructured.NestedSlice(o.Object, "spec", "template", "spec", "containers")
		args, _, _ := unstructured.NestedStringSlice(containers[0].(map[string]any), "args")
		if slices.Contains(args, "--demo") {
			t.Error("prod runs the demo controller")
		}
	}
}

// missing-secret-key's Secret (spec 14 §5) is the chart's, demo only, in
// the app namespace: its one key is SMTP_PASS, the key notifications-worker
// 2.0.0 does not read, with a placeholder value. The operator gets no right
// on Secrets for it (TestDemoOperatorRoles).
func TestDemoNotificationsSecret(t *testing.T) {
	demo := render(t, releaseName, profileArgs("demo")...)
	var found []string
	for _, o := range ofKind(demo, "Secret") {
		if o.GetName() != "notifications-smtp" {
			continue
		}
		found = append(found, o.GetNamespace())
		data, _, _ := unstructured.NestedStringMap(o.Object, "stringData")
		if !reflect.DeepEqual(data, map[string]string{"SMTP_PASS": "demo-placeholder"}) {
			t.Errorf("notifications-smtp holds %v, want only SMTP_PASS, a placeholder", data)
		}
	}
	if !slices.Equal(found, []string{demoAppsNS}) {
		t.Errorf("notifications-smtp rendered in %v, want demo-apps once", found)
	}
	prod := render(t, releaseName, append(profileArgs("prod"), prodSets...)...)
	for _, o := range ofKind(prod, "Secret") {
		if o.GetName() == "notifications-smtp" {
			t.Error("prod renders the demo's notifications-smtp Secret")
		}
	}
}

// The operator compares the rules Prometheus loaded with
// takecare-demo-rules: that ConfigMap must hold exactly what the chart
// gives Prometheus.
func TestDemoRulesConfigMapIsPrometheusRules(t *testing.T) {
	demo := render(t, releaseName, profileArgs("demo")...)
	ours, prom := byName(demo, "ConfigMap", "takecare-demo-rules"), byName(demo, "ConfigMap", "prometheus-server")
	if ours == nil || prom == nil {
		t.Fatalf("takecare-demo-rules %v, prometheus-server %v", ours != nil, prom != nil)
	}
	a, _, _ := unstructured.NestedString(ours.Object, "data", "alerting_rules.yml")
	b, _, _ := unstructured.NestedString(prom.Object, "data", "alerting_rules.yml")
	var x, y any
	if err := sigsyaml.Unmarshal([]byte(a), &x); err != nil {
		t.Fatal(err)
	}
	if err := sigsyaml.Unmarshal([]byte(b), &y); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(x, y) || x == nil {
		t.Errorf("takecare-demo-rules differs from Prometheus's alerting_rules.yml:\n%s\n---\n%s", a, b)
	}
	for _, o := range render(t, releaseName, append(profileArgs("prod"), prodSets...)...) {
		if o.GetName() == "takecare-demo-rules" {
			t.Error("prod renders the demo rules")
		}
	}
}

// The Mécano's demo (spec 12 §16): the fake forge runs the demo
// application's image in forge mode on 443, with the run-time Secrets;
// only the code, propose and releases servers reach it, the code and
// propose servers' egress going to its pods on 443 only, and it reaches
// nothing; the code server reads the demo repository from it, and the
// propose server lists GitHub's side there. The demo Mécano is at
// Apprentice with file_get, on the app namespace. Off in production.
func TestDemoMecano(t *testing.T) {
	demo := render(t, releaseName, profileArgs("demo")...)
	checkFakeForge(t, demo)
	checkForgeClients(t, demo)
	m := byName(demo, "TakeCareMecano", "mecano")
	if m == nil {
		t.Fatal("no demo Mécano")
	}
	spec, _, _ := unstructured.NestedMap(m.Object, "spec")
	raw, _ := sigsyaml.Marshal(spec)
	for _, want := range []string{"level: Apprentice", "- file_get", "- demo-apps", "schedule: none", "cluster:\n  - kubernetes", "code:\n  - code"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the demo Mécano's spec lacks %q:\n%s", want, raw)
		}
	}
	if strings.Contains(string(raw), "propose") || strings.Contains(string(raw), "copy") {
		t.Errorf("the demo Mécano binds a propose or copy connector:\n%s", raw)
	}
	prod := render(t, releaseName, append(profileArgs("prod"), prodSets...)...)
	if byName(prod, "Deployment", "takecare-fake-forge") != nil || byName(prod, "TakeCareMecano", "mecano") != nil {
		t.Error("prod renders the fake forge or the demo Mécano")
	}
}

// Workloads the peak-ceiling scenery writes policies on.
const checkoutAPI, ordersAPI = "checkout-api", "orders-api"

// fakeForgeURL is the fake forge's base URL in the demo; forgeMode its
// mode of the demo application (cmd/demo-app).
const (
	fakeForgeURL = "https://takecare-fake-forge.takecare-system.svc"
	forgeMode    = "forge"
)

// checkFakeForge: the fake forge's Deployment and NetworkPolicy.
func checkFakeForge(t *testing.T, demo []*unstructured.Unstructured) {
	t.Helper()
	dep := byName(demo, "Deployment", "takecare-fake-forge")
	if dep == nil {
		t.Fatal("no fake forge Deployment")
	}
	ctr, _, _ := unstructured.NestedSlice(dep.Object, "spec", "template", "spec", "containers")
	c := ctr[0].(map[string]any)
	env := map[string]string{}
	for _, e := range c["env"].([]any) {
		m := e.(map[string]any)
		env[m["name"].(string)], _ = m["value"].(string)
	}
	if env["MODE"] != forgeMode || env["PORT"] != "443" || env["FORGE_URL"] != fakeForgeURL || !strings.Contains(c["image"].(string), "/takecare-agents-demo-app:") {
		t.Errorf("fake forge container: image %v, env %v", c["image"], env)
	}
	volumes, _, _ := unstructured.NestedSlice(dep.Object, "spec", "template", "spec", "volumes")
	secrets := make([]string, 0, len(volumes))
	for _, v := range volumes {
		name, _, _ := unstructured.NestedString(v.(map[string]any), "secret", "secretName")
		secrets = append(secrets, name)
	}
	if !reflect.DeepEqual(secrets, []string{"takecare-fake-forge-tls", "takecare-fake-forge-tokens"}) {
		t.Errorf("fake forge Secrets %v", secrets)
	}
	np := byName(demo, "NetworkPolicy", "takecare-fake-forge")
	if np == nil {
		t.Fatal("no fake forge NetworkPolicy")
	}
	egress, found, _ := unstructured.NestedSlice(np.Object, "spec", "egress")
	from, _, _ := unstructured.NestedSlice(np.Object, "spec", "ingress")
	raw, _ := sigsyaml.Marshal(from)
	if !found || len(egress) != 0 || len(from) != 1 || strings.Count(string(raw), "takecare.agaetis.fr/addon:") != 3 || !strings.Contains(string(raw), "port: 443") {
		t.Errorf("fake forge policy: egress %v (found %v), ingress %s", egress, found, raw)
	}
	for _, addon := range []string{"code", "code-propose", "releases"} {
		if !strings.Contains(string(raw), "addon: "+addon+"\n") {
			t.Errorf("fake forge policy: no ingress from the %s server: %s", addon, raw)
		}
	}
}

// checkForgeClients: the code and propose servers reach the fake forge's
// pods only, and name it in their repositories.
func checkForgeClients(t *testing.T, demo []*unstructured.Unstructured) {
	t.Helper()
	for _, addon := range []string{"code", "code-propose"} {
		p := byName(demo, "NetworkPolicy", "takecare-addon-"+addon+"-egress")
		rules, _, _ := unstructured.NestedSlice(p.Object, "spec", "egress")
		raw, _ := sigsyaml.Marshal(rules[1:])
		if len(rules) != 2 || !strings.Contains(string(raw), "app.kubernetes.io/name: takecare-fake-forge") || !strings.Contains(string(raw), "port: 443") || strings.Contains(string(raw), "ipBlock") {
			t.Errorf("%s egress beyond DNS: %s", addon, raw)
		}
	}
	for cm, want := range map[string]string{
		"takecare-addon-code":         fakeForgeURL + "/git/takecare-demo/platform.git",
		"takecare-addon-code-propose": fakeForgeURL + "/api/v3",
	} {
		o := byName(demo, "ConfigMap", cm)
		data, _, _ := unstructured.NestedStringMap(o.Object, "data")
		if !strings.Contains(data["repositories.json"], want) {
			t.Errorf("%s: %v lacks %s", cm, data, want)
		}
	}
}
