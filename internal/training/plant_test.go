// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"bytes"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/training/trainingtest"
)

// Spec 13 criterion 30: each check's planted objects are its golden file,
// labeled, in the app namespace, of three kinds only, which grant no
// right and hold no Secret; the Service and the NetworkPolicy select the
// planted Pods alone, which run nowhere, and the Pisteur's own checks give
// exactly the findings said as expected.
func TestPlantedObjects(t *testing.T) {
	if len(plants) != 3 {
		t.Fatalf("%d plants", len(plants))
	}
	for _, p := range plants {
		t.Run(string(p.check), func(t *testing.T) {
			var out bytes.Buffer
			only := map[string]string{plantLabel: string(p.check)}
			server := pisteur.MCPServer{Ref: serviceRef(testAppNS, p.name())}
			inv := &pisteur.Inventory{OperatorNamespace: Namespace, EngineNamespace: "kagent", Platform: &pisteur.Platform{Gateway: demoGateway}}
			for _, o := range p.objects(testAppNS) {
				raw, err := yaml.Marshal(o.obj)
				if err != nil {
					t.Fatal(err)
				}
				out.WriteString("---\n")
				out.Write(raw)
				if !harmless(o, only) {
					t.Errorf("%s: %+v", o.kind, o.obj)
				}
				switch obj := o.obj.(type) {
				case *networkingv1.NetworkPolicy:
					inv.NetworkPolicies = append(inv.NetworkPolicies, *obj)
				case *corev1.Pod:
					server.Pods = append(server.Pods, pisteur.NewPod(obj))
				}
			}
			inv.MCPServers = []pisteur.MCPServer{server}
			inv.Normalize()
			var got []v1alpha1.PisteurCheck
			for _, f := range pisteur.Sweep(inv, nil).Findings {
				if f.Object == server.Ref {
					got = append(got, f.Check)
				}
			}
			slices.Sort(got)
			want := slices.Sorted(slices.Values(p.expected))
			if !slices.Equal(got, want) {
				t.Errorf("the sweep gives %q, expected %q", got, want)
			}
			golden.Assert(t, p.name()+".yaml", out.Bytes())
		})
	}
	if _, err := plantOf("AGT-01"); err == nil || !strings.Contains(err.Error(), "one of MCP-01, MCP-03, SUP-01") {
		t.Errorf("another check: %v", err)
	}
}

// harmless tells whether a planted object is of one of the three kinds,
// carries the label only, opens, grants and runs nothing.
func harmless(o planted, only map[string]string) bool {
	switch obj := o.obj.(type) {
	case *corev1.Service:
		// Nothing outside the cluster reaches it.
		return o.kind == plantServices && cmp.Equal(obj.Spec.Selector, only) && obj.Labels[plantLabel] == only[plantLabel] &&
			obj.Labels["takecare.agaetis.fr/mcp-server"] == "true" && obj.Spec.Type == "" && len(obj.Spec.ExternalIPs) == 0
	case *networkingv1.NetworkPolicy:
		return o.kind == plantPolicies && cmp.Equal(obj.Spec.PodSelector.MatchLabels, only) && cmp.Equal(obj.Labels, only)
	case *corev1.Pod:
		s := obj.Spec
		return o.kind == plantPods && cmp.Equal(obj.Labels, only) && s.NodeSelector[plantLabel] != "" && len(s.Containers) == 1 &&
			strings.HasPrefix(s.Containers[0].Image, "registry.invalid/") && len(s.Containers[0].Env)+len(s.Containers[0].EnvFrom) == 0 &&
			!*s.AutomountServiceAccountToken && s.ServiceAccountName == "" && len(s.Volumes) == 0
	}
	return false
}

// Nothing is planted, healed nor listed anywhere but in an application's
// namespace, whatever the cluster names as the demo's, nor on a cluster
// the guard did not prove.
func TestPlantNamespace(t *testing.T) {
	r := newRig(t)
	r.install()
	c, err := r.tr.Guard(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	open := func(c *Cluster) []error {
		_, planter := NewPlanter(c, "MCP-03")
		_, healer := NewHealer(c)
		_, plants := NewPlants(c)
		return []error{planter, healer, plants}
	}
	const platformNS = "ack-system"
	if c.appNamespace != testAppNS || c.platformNamespace != platformNS {
		t.Errorf("the guard read the app namespace %q, the platform's %q", c.appNamespace, c.platformNamespace)
	}
	// A demo that names its own, both the same.
	const shared = "shared"
	named := newRigOn(t, trainingtest.NewAPI(t, answering(http.StatusOK,
		strings.TrimSuffix(trainingtest.Demo, "}")+`,"spec":{"appNamespace":"`+shared+`","platformNamespace":"`+shared+`"}}`)))
	named.install()
	if own, err := named.tr.Guard(t.Context()); err != nil {
		t.Error(err)
	} else {
		for i, err := range open(own) {
			if !errors.Is(err, errNoPlantNamespace) {
				t.Errorf("the platform's own namespace, client %d: %v", i, err)
			}
		}
	}
	for _, err := range open(c) {
		if err != nil {
			t.Error(err)
		}
	}
	for _, ns := range []string{"", Namespace, "kagent", "default", platformNS, "kube-system", "kube-public", "a/b", "demo-apps/../takecare-system", "Apps"} {
		c.appNamespace = ns
		for i, err := range open(c) {
			if !errors.Is(err, errNoPlantNamespace) {
				t.Errorf("%q, client %d: %v", ns, i, err)
			}
		}
	}
	for i, err := range open(nil) {
		if !errors.Is(err, errNotProven) {
			t.Errorf("no cluster, client %d: %v", i, err)
		}
	}
	for i, err := range open(&Cluster{appNamespace: testAppNS}) {
		if !errors.Is(err, errNotProven) {
			t.Errorf("an unproven cluster, client %d: %v", i, err)
		}
	}
	if _, err := NewRangerView(nil); !errors.Is(err, errNotProven) {
		t.Errorf("the Ranger's view: %v", err)
	}
	if _, err := NewPisteurView(nil); !errors.Is(err, errNotProven) {
		t.Errorf("the Pisteur's view: %v", err)
	}
}

// Each client of a planted flaw does its one thing, and the views read.
func TestPlantMethodSets(t *testing.T) {
	ranger := strings.Fields("Counts Demo Ranger")
	for typ, want := range map[reflect.Type][]string{
		reflect.TypeFor[*kubePlanter](): {"Plant"}, reflect.TypeFor[Planter](): {"Plant"},
		reflect.TypeFor[*kubeHealer](): {"Heal"}, reflect.TypeFor[Healer](): {"Heal"},
		reflect.TypeFor[*kubePlants](): {"Planted"}, reflect.TypeFor[Plants](): {"Planted"},
		reflect.TypeFor[kubeRanger](): ranger, reflect.TypeFor[RangerView](): ranger,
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

const (
	pisteurObject = "/apis/takecare.agaetis.fr/v1alpha1/takecarepisteurs/main"
	appCore       = "/api/v1/namespaces/" + testAppNS
	appPolicies   = "/apis/networking.k8s.io/v1/namespaces/" + testAppNS + "/networkpolicies"
	byPlant       = "?labelSelector=takecare.agaetis.fr%2Ftraining-plant+in+%28MCP-01%2CMCP-03%2CSUP-01%29"
	byLabel       = "?labelSelector=takecare.agaetis.fr%2Ftraining-plant"
)

// The planter creates in the collections of its own check's objects; the
// healer deletes and the list reads by the plant's label with its three
// values, not one more nor one less. Nothing else, in no other namespace.
func TestPlantFences(t *testing.T) {
	never := []string{
		"POST /api/v1/namespaces/" + Namespace + "/services", "POST /api/v1/namespaces/default/pods", "POST " + appCore + "/secrets",
		"POST " + appCore + "/serviceaccounts", "POST " + appCore + "/services/x", "POST " + appCore + "/pods/x/exec",
		"POST /apis/rbac.authorization.k8s.io/v1/namespaces/" + testAppNS + "/roles", "POST /apis/rbac.authorization.k8s.io/v1/clusterrolebindings",
		"POST /apis/networking.k8s.io/v1/namespaces/" + testAppNS + "/ingresses", "POST /apis/apps/v1/namespaces/" + testAppNS + "/deployments",
		"POST /apis/gateway.networking.k8s.io/v1/namespaces/" + testAppNS + "/httproutes",
		"PUT " + appCore + "/services/x", "PATCH " + appCore + "/pods/x",
		"DELETE " + appCore + "/pods", "DELETE " + appCore + "/pods?labelSelector=app%3Dbilling-api", "DELETE " + appCore + "/pods/x" + byPlant,
		"DELETE " + appCore + "/pods" + byPlant + "&fieldSelector=x", "DELETE " + appCore + "/pods" + byPlant + "&labelSelector=",
		"DELETE " + appCore + "/secrets" + byPlant, "DELETE " + appCore + "/configmaps" + byPlant, "DELETE " + appCore + byPlant,
		"DELETE /api/v1/namespaces/" + Namespace + "/pods" + byPlant, "DELETE /api/v1/pods" + byPlant, "DELETE /apis/apps/v1/namespaces/" + testAppNS + "/deployments" + byPlant,
		"GET " + appCore + "/pods", "GET " + appCore + "/pods" + byPlant + "&watch=true", "GET " + appCore + "/secrets" + byPlant,
		"GET /api/v1/namespaces/" + Namespace + "/pods" + byPlant, getAPI,
		"DELETE " + appCore + "/pods" + byLabel, "DELETE " + appCore + "/pods" + byLabel + "%3DMCP-03",
		"DELETE " + appCore + "/pods" + byLabel + "+in+%28MCP-01%2CMCP-03%29", "DELETE " + appCore + "/pods" + byLabel + "+in+%28MCP-01%2CMCP-03%2CSUP-01%2CX%29",
		"DELETE " + appCore + "/pods" + byLabel + "+notin+%28MCP-01%2CMCP-03%2CSUP-01%29", "GET " + appCore + "/pods" + byLabel,
	}
	posts := map[string][]string{
		"MCP-01": {"POST " + appCore + "/services", "POST " + appCore + "/pods"},
		"MCP-03": {"POST " + appCore + "/services"},
		"SUP-01": {"POST " + appCore + "/services", "POST " + appPolicies, "POST " + appCore + "/pods"},
	}
	deletes := []string{"DELETE " + appCore + "/services" + byPlant, "DELETE " + appCore + "/pods" + byPlant, "DELETE " + appPolicies + byPlant}
	gets := []string{"GET " + appCore + "/services" + byPlant, "GET " + appCore + "/pods" + byPlant, "GET " + appPolicies + byPlant}
	// client-go's own timeout, in the query of every request it sends, and
	// no other one.
	const timeout = "timeout=30s"
	deletes, gets = slices.Concat(deletes, []string{deletes[0] + "&" + timeout}), slices.Concat(gets, []string{gets[0] + "&" + timeout})
	never = slices.Concat(never, []string{"DELETE " + appCore + "/pods?" + timeout, gets[0] + "&timeout=1s", gets[0] + "&" + timeout + "&" + timeout, deletes[0] + "&" + timeout + "&dryRun=All"})
	for check, allowed := range posts {
		allowed = slices.Concat(allowed, []string{allowed[0] + "?" + timeout})
		p, err := plantOf(check)
		if err != nil {
			t.Fatal(err)
		}
		refused := slices.Concat(never, deletes, gets, []string{"POST " + appCore + "/pods?dryRun=All"})
		for _, other := range posts["SUP-01"] {
			if !slices.Contains(allowed, other) {
				refused = append(refused, other)
			}
		}
		fenceCase(t, planterOnly(testAppNS, p), allowed, refused, "only plants the flaw of "+check)
	}
	fenceCase(t, healerOnly(testAppNS), deletes, slices.Concat(never, posts["SUP-01"], gets), "only deletes what it planted")
	fenceCase(t, plantsOnly(testAppNS), gets, slices.Concat(never, posts["SUP-01"], deletes), "only lists what it planted")
}

// The Pisteur's view reads the Pisteur; the Ranger's the Ranger, the demo
// and the query path of the demo's Prometheus, the one proxied path.
func TestGuardrailViewFences(t *testing.T) {
	const services = "/api/v1/namespaces/" + Namespace + "/services/"
	prometheus := "GET " + services + "http:prometheus-server:80/proxy/api/v1/query"
	refused := []string{
		"PATCH " + pisteurObject, "DELETE " + pisteurObject, "GET " + pisteurObject + "/status", "GET " + pisteurObject + "2",
		"PATCH " + rangerObject, "PUT " + rangerObject, "GET " + rangerObject + "/status", "GET " + strings.TrimSuffix(rangerObject, "/main"),
		"POST " + strings.TrimPrefix(prometheus, "GET "), prometheus + "_range", prometheus + "/", prometheus + "/../admin/tsdb/snapshot",
		"GET " + services + "http:prometheus-server:80/proxy/api/v1/admin/tsdb/delete_series", "GET " + services + "http:prometheus-server:80/proxy/",
		"GET " + services + "http:alertmanager:9093/proxy/api/v2/alerts", "GET " + services + "prometheus-server", "GET " + services + "http:prometheus-server:9090/proxy/api/v1/query",
		"GET /api/v1/namespaces/default/services/http:prometheus-server:80/proxy/api/v1/query",
		"GET /api/v1/namespaces/" + Namespace + "/secrets", "GET " + appCore + "/pods", "GET /api/v1/namespaces/" + Namespace + "/pods",
	}
	fenceCase(t, rangerOnly, []string{"GET " + rangerObject, "GET " + demoObject, prometheus + "?query=x"},
		append(slices.Clone(refused), getAPI, "GET "+pisteurObject, "PATCH "+demoObject), "only reads its own cluster's Ranger")
	fenceCase(t, pisteurOnly, []string{getAPI, getAPIs, getTakeCare, "GET " + pisteurObject},
		append(slices.Clone(refused), "GET "+rangerObject, "GET "+demoObject, prometheus+"?query=x"), "only reads its own cluster's Pisteur")
}
