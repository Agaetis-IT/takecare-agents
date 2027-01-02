// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package chart checks what helm lint and kubeconform cannot: the rendered
// profiles against the CRDs on an API server, and the installation
// requirements of ADR 0007 in what the charts produce.
package chart

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	releaseNamespace = "takecare-system"
	engineNamespace  = "kagent"
	releaseName      = "takecare"
	kindSA           = "ServiceAccount"
	kindClusterRole  = "ClusterRole"
	kindRole         = "Role"
	flagSet          = "--set"
	verbGet          = "get"
	verbList         = "list"
	verbWatch        = "watch"
	tokenSecret      = "takecare-alerting"
	operatorName     = "takecare-operator"
	demoAppsNS       = "demo-apps"
)

var repoRoot = filepath.Join("..", "..")

// helmBinary is the pinned Helm (HELM, set by the Makefile); the suite fails
// rather than skips without it, like the envtest suites.
func helmBinary(t *testing.T) string {
	t.Helper()
	h := os.Getenv("HELM")
	if h == "" {
		t.Fatal("HELM is not set: run `make test`, which downloads the pinned Helm")
	}
	return h
}

// helmTemplate builds a `helm template` command for a chart of the repository.
func helmTemplate(t *testing.T, chart, namespace string, args ...string) *exec.Cmd {
	t.Helper()
	return exec.Command(helmBinary(t), append([]string{"template", releaseName, filepath.Join(repoRoot, "charts", chart), "-n", namespace}, args...)...) //nolint:gosec // the test's own binary and arguments
}

// render runs helm template and returns the documents, as unstructured objects.
func render(t *testing.T, chart string, args ...string) []*unstructured.Unstructured {
	t.Helper()
	cmd := helmTemplate(t, chart, releaseNamespace, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm template %s %v: %v\n%s", chart, args, err, stderr.String())
	}
	var objs []*unstructured.Unstructured
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(out), 4096)
	for {
		var u unstructured.Unstructured
		err := dec.Decode(&u)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decode rendered %s: %v", chart, err)
		}
		if u.Object == nil || u.GetKind() == "" {
			continue
		}
		objs = append(objs, &u)
	}
	return objs
}

func ofKind(objs []*unstructured.Unstructured, kind string) []*unstructured.Unstructured {
	var out []*unstructured.Unstructured
	for _, o := range objs {
		if o.GetKind() == kind {
			out = append(out, o)
		}
	}
	return out
}

func profileArgs(profile string) []string {
	return []string{"-f", filepath.Join(repoRoot, "charts", releaseName, "values-"+profile+".yaml")}
}

var profiles = []string{"prod", "demo"}

// dbSet gives kagent's database as a file: an inline URL is refused.
const dbSet = "kagent.database.postgres.urlFile=/etc/kagent-db/url"

// prodProfile names the prod profile in a test's cases.
const prodProfile = "the prod profile"

// prodSets fills the REQUIRED values of the prod profile for a render.
var prodSets = []string{
	flagSet, "platform.models[0].baseURL=https://x/v1", flagSet, "platform.models[0].model=m",
	flagSet, dbSet,
	flagSet, "addons.kubernetes.namespaces={apps}", flagSet, "addons.prometheus.url=http://prometheus.monitoring.svc",
	flagSet, "addons.prometheus.egress.namespace=monitoring", flagSet, "addons.prometheus.egress.podSelector.app=prometheus",
	flagSet, "addons.reportSlack.destinations[0].name=on-call", flagSet, "addons.reportSlack.destinations[0].target=C0123456789",
	flagSet, mapURL,
}

const (
	mapURL    = "addons.map.git.url=https://git.example.com/ops/map.git"
	mapSSHKey = "addons.map.git.sshKeySecret.name=map-key"
)

// The TakeCarePlatform each profile renders must pass the CRD's validation,
// CEL rules included: values-prod.yaml with its REQUIRED values left empty
// is expected to fail, which is the point of marking them.
func TestRenderedPlatformAgainstTheCRD(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Fatal("KUBEBUILDER_ASSETS is not set: run `make test`")
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join(repoRoot, "config", "crd")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("start envtest: %v", err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, apiextensionsv1.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	tests := []struct {
		name    string
		args    []string
		wantErr string
		// connectors are rendered TakeCareConnectors checked as well.
		connectors []string
	}{
		{"demo profile is complete", profileArgs("demo"), "", nil},
		{"prod profile with its REQUIRED values set", append(append(profileArgs("prod"), prodSets...),
			flagSet, "platform.observability.metrics.prometheusURL=http://prometheus.monitoring.svc"), "", nil},
		{"prod profile with the code and propose add-ons", append(append(codeValues(t, ""), proposeValues(t, "")[len(prodArgs()):]...),
			flagSet, "platform.observability.metrics.prometheusURL=http://prometheus.monitoring.svc"), "", []string{codeConnector, proposeConnector}},
		{"prod profile with the releases add-on", append(releasesValues(t, ""),
			flagSet, "platform.observability.metrics.prometheusURL=http://prometheus.monitoring.svc"), "", []string{releasesConnector}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs := render(t, releaseName, tt.args...)
			for _, kind := range []string{"TakeCarePlatform", "TakeCareRanger"} {
				found := ofKind(objs, kind)
				if len(found) != 1 || found[0].GetName() != "main" {
					t.Fatalf("want exactly one %s named main, got %d", kind, len(found))
				}
				p := found[0]
				err := c.Create(ctx, p)
				if err == nil {
					t.Cleanup(func() { _ = c.Delete(ctx, p) })
				}
				switch {
				case tt.wantErr == "" && err != nil:
					t.Fatalf("the rendered %s is rejected by its CRD: %v", kind, err)
				case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
					t.Fatalf("want a rejection mentioning %q, got %v", tt.wantErr, err)
				}
			}
			for _, name := range tt.connectors {
				ns := &corev1.Namespace{Name: releaseNamespace}
				if err := c.Create(ctx, ns); err != nil && !apierrors.IsAlreadyExists(err) {
					t.Fatal(err)
				}
				i := slices.IndexFunc(ofKind(objs, kindConnector), func(o *unstructured.Unstructured) bool { return o.GetName() == name })
				if i < 0 {
					t.Fatalf("no TakeCareConnector %s rendered", name)
				}
				conn := ofKind(objs, kindConnector)[i]
				if err := c.Create(ctx, conn); err != nil {
					t.Fatalf("the rendered TakeCareConnector %s is rejected by its CRD: %v", name, err)
				}
				t.Cleanup(func() { _ = c.Delete(ctx, conn) })
			}
		})
	}
}

// The Ranger (spec 09): Apprentice by default, Practitioner in the demo, the
// customer's material passed through, the extra Markers refused below Expert;
// the gateway's listener no longer takes AgentgatewayModel routes (spec 01).
func TestRanger(t *testing.T) {
	level := func(args ...string) string {
		rangers := ofKind(render(t, releaseName, args...), "TakeCareRanger")
		if len(rangers) != 1 {
			return fmt.Sprintf("%d Rangers", len(rangers))
		}
		l, _, _ := unstructured.NestedString(rangers[0].Object, "spec", "level")
		return l
	}
	if got := level(append(profileArgs("prod"), prodSets...)...); got != "Apprentice" {
		t.Errorf("prod Ranger level = %s, want Apprentice", got)
	}
	if got := level(profileArgs("demo")...); got != "Practitioner" {
		t.Errorf("demo Ranger level = %s, want Practitioner", got)
	}
	if got := level(append(profileArgs("demo"), flagSet, "ranger.create=false")...); got != "0 Rangers" {
		t.Errorf("ranger.create=false renders %s", got)
	}

	objs := render(t, releaseName, append(profileArgs("demo"),
		flagSet, "ranger.caps.gateway.requestsPerMinute=60", flagSet, "ranger.filtering.patterns[0].name=itk",
		flagSet, "ranger.filtering.patterns[0].regex=itk_[a-z]+")...)
	rg := ofKind(objs, "TakeCareRanger")[0]
	if rpm, _, _ := unstructured.NestedInt64(rg.Object, "spec", "caps", "gateway", "requestsPerMinute"); rpm != 60 {
		t.Errorf("caps.gateway.requestsPerMinute = %d", rpm)
	}
	if p, _, _ := unstructured.NestedSlice(rg.Object, "spec", "filtering", "patterns"); len(p) != 1 {
		t.Errorf("filtering.patterns = %v", p)
	}
	for _, gw := range ofKind(objs, "Gateway") {
		kinds, _, _ := unstructured.NestedSlice(gw.Object, "spec", "listeners")
		if s := fmt.Sprint(kinds); strings.Contains(s, "AgentgatewayModel") {
			t.Errorf("the Gateway's listener still takes AgentgatewayModel: %s", s)
		}
	}

	out, err := helmTemplate(t, releaseName, releaseNamespace, append(profileArgs("demo"), flagSet, "ranger.extra.sourceCIDRs={10.0.0.0/8}")...).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "ranger.extra is the Expert's") {
		t.Errorf("ranger.extra below Expert must be refused, got %v:\n%s", err, out)
	}
	if _, err := helmTemplate(t, releaseName, releaseNamespace, append(profileArgs("demo"), flagSet, "ranger.level=Expert", flagSet, "ranger.extra.sourceCIDRs={10.0.0.0/8}")...).CombinedOutput(); err != nil {
		t.Errorf("ranger.extra at Expert is refused: %v", err)
	}
	out, err = helmTemplate(t, releaseName, releaseNamespace, append(profileArgs("demo"), flagSet, "ranger.caps.perAgent.requestsPerMinute=6")...).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "ranger.caps.perAgent is the Expert's") {
		t.Errorf("ranger.caps.perAgent below Expert must be refused, got %v:\n%s", err, out)
	}
	if _, err := helmTemplate(t, releaseName, releaseNamespace, append(profileArgs("demo"), flagSet, "ranger.level=Expert", flagSet, "ranger.caps.perAgent.requestsPerMinute=6")...).CombinedOutput(); err != nil {
		t.Errorf("ranger.caps.perAgent at Expert is refused: %v", err)
	}
}

// values-prod.yaml as shipped refuses to render and names what is missing: a
// customer never installs a half-configured platform. The kagent subchart's
// own guard on its database fires first (subcharts render first); with the
// database set, the chart's REQUIRED guard on the model fires.
func TestProdProfileRefusesToRenderAsShipped(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"as shipped", nil, "database.postgres.url"},
		{"database set, model not", []string{flagSet, dbSet}, "platform.models[0].baseURL is REQUIRED"},
		{"model set, add-ons not", []string{flagSet, dbSet, flagSet, "platform.models[0].baseURL=https://x/v1", flagSet, "platform.models[0].model=m"}, "addons.kubernetes.namespaces is REQUIRED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := helmTemplate(t, releaseName, releaseNamespace, append(profileArgs("prod"), tt.args...)...).CombinedOutput()
			if err == nil {
				t.Fatal("values-prod.yaml rendered with a REQUIRED value empty")
			}
			if !strings.Contains(string(out), tt.want) {
				t.Errorf("the failure does not say %q:\n%s", tt.want, out)
			}
		})
	}
}

// The demo profile's platform points at Services the same render creates:
// a renamed subchart Service would leave the platform pointing at nothing.
func TestDemoPlatformURLsNameRenderedServices(t *testing.T) {
	objs := render(t, releaseName, profileArgs("demo")...)
	services := map[string]bool{}
	for _, o := range ofKind(objs, "Service") {
		services[o.GetName()+"."+o.GetNamespace()] = true
	}
	p := ofKind(objs, "TakeCarePlatform")[0]
	prom, _, _ := unstructured.NestedString(p.Object, "spec", "observability", "metrics", "prometheusURL")
	otlp, _, _ := unstructured.NestedString(p.Object, "spec", "observability", "otlp", "endpoint")
	for _, raw := range []string{prom, otlp} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		host := strings.TrimSuffix(strings.TrimSuffix(u.Hostname(), ".cluster.local"), ".svc")
		if !services[host] {
			t.Errorf("%s names Service %q, which the demo profile does not render (got %v)", raw, host, services)
		}
	}
}

// The operator's own rights (spec 02 section 3, spec 04): generated from the
// controllers' markers and copied into the chart, they are Roles in the two
// namespaces the operator works in plus one ClusterRole for the
// cluster-scoped platform. Nothing cluster-wide on Secrets, pods/exec or
// wildcards; in its namespace, Secrets are read with get alone, in the
// engine namespace by one name only; Deployments are written by name.
func TestOperatorRBAC(t *testing.T) {
	objs := render(t, releaseName, profileArgs("demo")...)
	const sa = "takecare-operator"
	roles := map[string][]rbacv1.PolicyRule{} // "kind/namespace/name"
	for _, kind := range []string{kindClusterRole, kindRole} {
		for _, o := range ofKind(objs, kind) {
			var rules []rbacv1.PolicyRule
			raw, _, _ := unstructured.NestedSlice(o.Object, "rules")
			for _, r := range raw {
				var rule rbacv1.PolicyRule
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(r.(map[string]any), &rule); err != nil {
					t.Fatal(err)
				}
				rules = append(rules, rule)
			}
			roles[kind+"/"+o.GetNamespace()+"/"+o.GetName()] = rules
		}
	}
	bound := map[string]bool{}
	for _, kind := range []string{"ClusterRoleBinding", "RoleBinding"} {
		for _, o := range ofKind(objs, kind) {
			var subjects []any
			subjects, _, _ = unstructured.NestedSlice(o.Object, "subjects")
			for _, s := range subjects {
				sub := s.(map[string]any)
				if sub["kind"] == kindSA && sub["name"] == sa && sub["namespace"] == releaseNamespace {
					refKind, _, _ := unstructured.NestedString(o.Object, "roleRef", "kind")
					refName, _, _ := unstructured.NestedString(o.Object, "roleRef", "name")
					ns := ""
					if refKind == kindRole {
						ns = o.GetNamespace()
					}
					bound[refKind+"/"+ns+"/"+refName] = true
				}
			}
		}
	}
	if len(bound) == 0 {
		t.Fatal("no binding found for the operator's ServiceAccount")
	}
	for key := range bound {
		rules, ok := roles[key]
		if !ok {
			t.Errorf("%s is bound to the operator but not rendered", key)
			continue
		}
		for _, r := range rules {
			checkDeploymentWrites(t, key, r)
			if strings.HasPrefix(key, "ClusterRole/") {
				if msg := forbidden(r); msg != "" {
					t.Errorf("ClusterRole %s %s: the operator holds no such right cluster-wide", key, msg)
				}
				continue
			}
			if !slices.Contains(r.Resources, "secrets") {
				if msg := forbidden(r); msg != "" {
					t.Errorf("%s %s", key, msg)
				}
				continue
			}
			switch key {
			case "Role/" + releaseNamespace + "/" + sa:
				// Read by name, never cached: no list, no watch, so the
				// operator cannot enumerate the namespace's Secrets.
				if !slices.Equal(r.Verbs, []string{verbGet}) {
					t.Errorf("%s on Secrets of its namespace must be get only (read by name, not cached), got %v", key, r.Verbs)
				}
			case "Role/" + engineNamespace + "/" + sa:
				if len(r.ResourceNames) == 0 || !slices.Equal(r.Verbs, []string{"get"}) {
					t.Errorf("%s on Secrets of the engine namespace must be get by name only, got verbs %v names %v", key, r.Verbs, r.ResourceNames)
				}
			default:
				t.Errorf("%s grants Secrets outside the operator's two namespaces", key)
			}
		}
	}
}

// The add-ons' ServiceAccounts hold get, list and watch only, in the
// declared namespaces, never Secrets, pod exec/attach/portforward, a write
// verb or a wildcard (read-only guard, spec 04): the chart renders this
// RBAC, so the render is where the proof lives.
// rulesByRole collects the rules of every Role and ClusterRole of a render,
// keyed "Kind/name".
// checkDeploymentWrites reports a write on Deployments that names none:
// the one Deployment the operator changes is the kubernetes add-on's,
// which it restarts, by name (spec 02 §3).
func checkDeploymentWrites(t *testing.T, key string, r rbacv1.PolicyRule) {
	t.Helper()
	if !slices.Contains(r.Resources, "deployments") || len(r.ResourceNames) > 0 {
		return
	}
	for _, v := range r.Verbs {
		if v != verbGet && v != verbList && v != verbWatch {
			t.Errorf("%s may %s every Deployment: a write on Deployments names them", key, v)
		}
	}
}

func rulesByRole(t *testing.T, objs []*unstructured.Unstructured) map[string][]rbacv1.PolicyRule {
	t.Helper()
	rules := map[string][]rbacv1.PolicyRule{}
	for _, kind := range []string{kindRole, kindClusterRole} {
		for _, o := range ofKind(objs, kind) {
			var rs []rbacv1.PolicyRule
			raw, _, _ := unstructured.NestedSlice(o.Object, "rules")
			for _, r := range raw {
				var rule rbacv1.PolicyRule
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(r.(map[string]any), &rule); err != nil {
					t.Fatal(err)
				}
				rs = append(rs, rule)
			}
			rules[kind+"/"+o.GetName()] = rs
		}
	}
	return rules
}

// checkAddonRule reports anything in a rule bound to an add-on that the
// read-only guard forbids.
func checkAddonRule(t *testing.T, refKind, refName, sa string, r rbacv1.PolicyRule) {
	t.Helper()
	if msg := forbidden(r); msg != "" {
		t.Errorf("%s %s bound to %s %s", refKind, refName, sa, msg)
	}
	for _, v := range r.Verbs {
		if v != verbGet && v != verbList && v != verbWatch {
			t.Errorf("%s %s bound to %s allows %s", refKind, refName, sa, v)
		}
	}
	if refKind == kindClusterRole {
		if refName == nodesClusterRole && sa == "takecare-addon-kubernetes" && cmp.Equal(r, nodesRule) {
			return
		}
		if refName == rbacClusterRole && sa == addonKubernetes && cmp.Equal(r, clusterRBACRule) {
			return
		}
		if refName == nodePoolsClusterRole && sa == addonKubernetes && cmp.Equal(r, nodePoolsRule) {
			return
		}
		for _, res := range r.Resources {
			if res != "namespaces" {
				t.Errorf("ClusterRole %s bound to %s grants %s cluster-wide; only the namespace list is, and each opt-in's one rule", refName, sa, res)
			}
		}
	}
}

// nodesClusterRole and nodesRule are the kubernetes add-on's readNodes
// opt-in (spec 12 §4): get, list and watch on nodes, no subresource.
const nodesClusterRole = "takecare-addon-kubernetes-nodes"

var nodesRule = rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"nodes"}, Verbs: []string{verbGet, verbList, verbWatch}}

// nodePoolsClusterRole and nodePoolsRule are the kubernetes add-on's
// readNodePools opt-in (spec 19 §4.1): get, list and watch on Karpenter's
// NodePools, no other kind and no subresource.
const nodePoolsClusterRole = "takecare-addon-kubernetes-nodepools"

var nodePoolsRule = rbacv1.PolicyRule{APIGroups: []string{"karpenter.sh"}, Resources: []string{"nodepools"}, Verbs: []string{verbGet, verbList, verbWatch}}

// rbacClusterRole, clusterRBACRule and namespaceRBACRule are the kubernetes
// add-on's readRBAC opt-in (spec 17 §8): get and list, never watch, on
// ClusterRoles and ClusterRoleBindings cluster-wide, and on Roles and
// RoleBindings in each namespace the add-on reads.
const (
	rbacClusterRole = "takecare-addon-kubernetes-rbac"
	addonKubernetes = "takecare-addon-kubernetes"
)

var (
	clusterRBACRule   = rbacv1.PolicyRule{APIGroups: []string{rbacv1.GroupName}, Resources: []string{"clusterroles", "clusterrolebindings"}, Verbs: []string{verbGet, verbList}}
	namespaceRBACRule = rbacv1.PolicyRule{APIGroups: []string{rbacv1.GroupName}, Resources: []string{"roles", "rolebindings"}, Verbs: []string{verbGet, verbList}}
)

// The RBAC opt-in (spec 17 §8): off by default and in both profiles; when
// on, the rule on Roles and RoleBindings in each namespace's Role, exactly,
// and one ClusterRole with exactly its one rule, bound to the kubernetes
// add-on's ServiceAccount alone, under the read-only guard.
func TestAddonReadRBAC(t *testing.T) {
	opted := func(objs []*unstructured.Unstructured) (cluster []*unstructured.Unstructured, namespaced int) {
		for _, o := range objs {
			switch {
			case o.GetName() == rbacClusterRole:
				cluster = append(cluster, o)
			case o.GetKind() == kindRole && o.GetName() == addonKubernetes:
				for _, r := range rulesByRole(t, []*unstructured.Unstructured{o})[kindRole+"/"+o.GetName()] {
					if slices.Contains(r.APIGroups, rbacv1.GroupName) {
						namespaced++
					}
				}
			}
		}
		return cluster, namespaced
	}
	for name, args := range map[string][]string{
		prodProfile:        append(profileArgs("prod"), prodSets...),
		"the demo profile": profileArgs("demo"),
	} {
		if cluster, namespaced := opted(render(t, releaseName, args...)); len(cluster)+namespaced > 0 {
			t.Errorf("%s renders the RBAC opt-in: %v, %d namespaced rules", name, objectNames(cluster), namespaced)
		}
	}
	objs := render(t, releaseName, append(profileArgs("demo"), flagSet, "addons.kubernetes.readRBAC=true")...)
	checkAddonRBAC(t, objs)
	cluster, _ := opted(objs)
	if len(cluster) != 2 {
		t.Fatalf("the opt-in renders %v, want the ClusterRole and its binding", objectNames(cluster))
	}
	if diff := cmp.Diff([]rbacv1.PolicyRule{clusterRBACRule}, rulesByRole(t, cluster)[kindClusterRole+"/"+rbacClusterRole]); diff != "" {
		t.Errorf("the opt-in's ClusterRole (-want +got):\n%s", diff)
	}
	for _, b := range ofKind(cluster, kindClusterBinding) {
		subjects, _, _ := unstructured.NestedSlice(b.Object, "subjects")
		if ref, _, _ := unstructured.NestedString(b.Object, "roleRef", "name"); ref != rbacClusterRole ||
			jsonOf(subjects) != `[{"kind":"ServiceAccount","name":"`+addonKubernetes+`","namespace":"`+releaseNamespace+`"}]` {
			t.Errorf("the binding: roleRef %s, subjects %s", ref, jsonOf(subjects))
		}
	}
	roles := 0
	for _, o := range ofKind(objs, kindRole) {
		if o.GetName() != addonKubernetes {
			continue
		}
		roles++
		rules := rulesByRole(t, []*unstructured.Unstructured{o})[kindRole+"/"+o.GetName()]
		if !slices.ContainsFunc(rules, func(r rbacv1.PolicyRule) bool { return cmp.Equal(r, namespaceRBACRule) }) {
			t.Errorf("the Role in %s lacks the opt-in's rule: %v", o.GetNamespace(), rules)
		}
	}
	if roles == 0 {
		t.Error("no Role of the add-on: the check would pass on nothing")
	}
}

// The nodes opt-in (spec 12 §4): on in the demo profile, off by default
// and in the prod profile; when on, one ClusterRole with exactly the one
// rule, bound to the kubernetes add-on's ServiceAccount alone, and the
// server's nodes_* tools still disabled.
func TestAddonReadNodes(t *testing.T) {
	nodes := func(objs []*unstructured.Unstructured) (roles, bindings []*unstructured.Unstructured) {
		for _, o := range objs {
			if o.GetName() != nodesClusterRole {
				continue
			}
			switch o.GetKind() {
			case kindClusterRole:
				roles = append(roles, o)
			case kindClusterBinding:
				bindings = append(bindings, o)
			default:
				t.Errorf("%s %s renders under the nodes opt-in's name", o.GetKind(), o.GetName())
			}
		}
		return roles, bindings
	}
	for name, args := range map[string][]string{
		// The prod profile leaves readNodes to the chart's default.
		prodProfile:                         append(profileArgs("prod"), prodSets...),
		"the demo profile, readNodes false": append(profileArgs("demo"), flagSet, "addons.kubernetes.readNodes=false"),
	} {
		if roles, bindings := nodes(render(t, releaseName, args...)); len(roles)+len(bindings) > 0 {
			t.Errorf("%s render the nodes opt-in: %v", name, objectNames(append(roles, bindings...)))
		}
	}
	demo := render(t, releaseName, profileArgs("demo")...)
	roles, bindings := nodes(demo)
	if len(roles) != 1 || len(bindings) != 1 {
		t.Fatalf("the demo profile renders %v, want the ClusterRole and its binding", objectNames(append(roles, bindings...)))
	}
	if diff := cmp.Diff([]rbacv1.PolicyRule{nodesRule}, rulesByRole(t, roles)[kindClusterRole+"/"+nodesClusterRole]); diff != "" {
		t.Errorf("the nodes opt-in's rules (-want +got):\n%s", diff)
	}
	subjects, _, _ := unstructured.NestedSlice(bindings[0].Object, "subjects")
	if ref, _, _ := unstructured.NestedString(bindings[0].Object, "roleRef", "name"); ref != nodesClusterRole ||
		jsonOf(subjects) != `[{"kind":"ServiceAccount","name":"`+addonKubernetes+`","namespace":"`+releaseNamespace+`"}]` {
		t.Errorf("the binding: roleRef %s, subjects %s", ref, jsonOf(subjects))
	}
	checkHardening(t, demo, addonKubernetes)
}

// The node pools opt-in (spec 19 §4.1): off by default and in both
// profiles; when on, one ClusterRole and its binding.
func TestAddonReadNodePools(t *testing.T) {
	for name, args := range map[string][]string{
		prodProfile:        append(profileArgs("prod"), prodSets...),
		"the demo profile": profileArgs("demo"),
	} {
		checkReadNodePools(t, releaseName, name, args, "addons.kubernetes.readNodePools", nodePoolsClusterRole, addonKubernetes)
	}
	checkAddonRBAC(t, render(t, releaseName, append(profileArgs("demo"), flagSet, "addons.kubernetes.readNodePools=true")...))
}

// checkReadNodePools renders a chart with the opt-in left alone, off, absent
// and on. The first three are the same, and hold nothing of Karpenter's: not
// a restart either, so nothing in the pod says the value exists. On, it adds
// the ClusterRole, with exactly the one rule, and its binding to the
// add-on's ServiceAccount alone, and changes no other object but the pod's
// checksum and the connector, which may say the opt-in and nothing else.
func checkReadNodePools(t *testing.T, chart, name string, args []string, value, role, sa string) {
	t.Helper()
	// Drawn at each render: the alerting token, Grafana's password and the
	// checksum of its Secret.
	drawn := regexp.MustCompile(`"(token|admin-password|checksum/secret)":"[^"]+"`)
	checksum := regexp.MustCompile(`"checksum/config":"[0-9a-f]+"`)
	texts := func(set ...string) (map[string]string, []*unstructured.Unstructured) {
		objs := render(t, chart, append(slices.Clip(args), set...)...)
		out := map[string]string{}
		for _, o := range objs {
			out[o.GetKind()+"/"+o.GetNamespace()+"/"+o.GetName()] = drawn.ReplaceAllString(jsonOf(o.Object), `"$1":""`)
		}
		return out, objs
	}
	off, _ := texts()
	for key, text := range off {
		if strings.Contains(text, "karpenter") || strings.Contains(strings.ToLower(text), "nodepool") {
			t.Errorf("%s: %s names the node pools with the opt-in off", name, key)
		}
	}
	for _, set := range []string{value + "=false", value + "=null"} {
		if same, _ := texts(flagSet, set); !cmp.Equal(off, same) {
			t.Errorf("%s: %s changes the render:\n%s", name, set, cmp.Diff(off, same))
		}
	}
	on, objs := texts(flagSet, value+"=true")
	var added []*unstructured.Unstructured
	for _, o := range objs {
		key := o.GetKind() + "/" + o.GetNamespace() + "/" + o.GetName()
		before, known := off[key]
		if !known {
			added = append(added, o)
			continue
		}
		after := on[key]
		if o.GetKind() == kindConnector {
			after = strings.Replace(after, `,"readNodePools":true`, "", 1)
		}
		if checksum.ReplaceAllString(before, "") != checksum.ReplaceAllString(after, "") {
			t.Errorf("%s: the opt-in changes %s", name, key)
		}
	}
	if len(on) != len(off)+2 || len(added) != 2 || len(ofKind(added, kindClusterRole)) != 1 || len(ofKind(added, kindClusterBinding)) != 1 {
		t.Fatalf("%s: the opt-in adds %v, want the ClusterRole and its binding", name, objectNames(added))
	}
	if diff := cmp.Diff(map[string][]rbacv1.PolicyRule{kindClusterRole + "/" + role: {nodePoolsRule}}, rulesByRole(t, added)); diff != "" {
		t.Errorf("%s: the opt-in's rules (-want +got):\n%s", name, diff)
	}
	binding := ofKind(added, kindClusterBinding)[0]
	ref, _, _ := unstructured.NestedMap(binding.Object, "roleRef")
	subjects, _, _ := unstructured.NestedSlice(binding.Object, "subjects")
	if ref["kind"] != kindClusterRole || ref["name"] != role ||
		jsonOf(subjects) != `[{"kind":"ServiceAccount","name":"`+sa+`","namespace":"`+releaseNamespace+`"}]` {
		t.Errorf("%s: the binding: roleRef %v, subjects %s", name, ref, jsonOf(subjects))
	}
}

func TestAddonRBACIsReadOnly(t *testing.T) {
	demo := render(t, releaseName, profileArgs("demo")...)
	checkAddonRBAC(t, demo)
	if rule := kagentAgentsRule(t, demo); rule != nil {
		t.Errorf("the demo profile reads kagent Agents (%v): the rule is the e2e's opt-in only", rule)
	}
	// The end-to-end test's render, as hack/e2e.sh installs it: the same
	// guard, and the opt-in read rule on kagent Agents (spec 10 §8),
	// exactly get, list and watch.
	e2e := render(t, releaseName, append(profileArgs("demo"), "-f", filepath.Join(repoRoot, "test", "e2e", "values-e2e.yaml"))...)
	checkAddonRBAC(t, e2e)
	want := &rbacv1.PolicyRule{APIGroups: []string{kagentGroup}, Resources: []string{"agents"}, Verbs: []string{verbGet, verbList, verbWatch}}
	if diff := cmp.Diff(want, kagentAgentsRule(t, e2e)); diff != "" {
		t.Errorf("the e2e's rule on kagent Agents (-want +got):\n%s", diff)
	}
}

// The separate opt-in on kagent SandboxAgents (spec 10 §8) renders its
// own rule, exactly get, list and watch, under the same guard, and
// nothing on kagent Agents.
func TestAddonSandboxAgentsOptIn(t *testing.T) {
	values := filepath.Join(t.TempDir(), "sandboxagents.yaml")
	// A list replaces the profile's: its own entries are kept, as the
	// e2e's values do.
	optIn := "addons:\n  kubernetes:\n    extraResources:\n" +
		"      - group: rds.services.k8s.aws\n        resource: dbproxies\n" +
		"      - resource: configmaps\n" +
		"      - group: kagent.dev\n        resource: sandboxagents\n"
	if err := os.WriteFile(values, []byte(optIn), 0o600); err != nil {
		t.Fatal(err)
	}
	objs := render(t, releaseName, append(profileArgs("demo"), "-f", values)...)
	checkAddonRBAC(t, objs)
	want := &rbacv1.PolicyRule{APIGroups: []string{kagentGroup}, Resources: []string{"sandboxagents"}, Verbs: []string{verbGet, verbList, verbWatch}}
	if diff := cmp.Diff(want, kagentAgentsRule(t, objs)); diff != "" {
		t.Errorf("the opt-in's rule on kagent SandboxAgents (-want +got):\n%s", diff)
	}
}

// kagentAgentsRule is the kubernetes add-on's rule on kagent.dev in its
// Role in demo-apps, nil when it has none.
func kagentAgentsRule(t *testing.T, objs []*unstructured.Unstructured) *rbacv1.PolicyRule {
	t.Helper()
	for _, o := range ofKind(objs, kindRole) {
		if o.GetName() != addonKubernetes || o.GetNamespace() != demoAppsNS {
			continue
		}
		for _, r := range rulesByRole(t, []*unstructured.Unstructured{o})[kindRole+"/"+o.GetName()] {
			if slices.Contains(r.APIGroups, kagentGroup) {
				return &r
			}
		}
	}
	return nil
}

// checkAddonRBAC is the read-only guard on a render's add-on RBAC.
func checkAddonRBAC(t *testing.T, objs []*unstructured.Unstructured) {
	t.Helper()
	addonSAs := map[string]bool{}
	for _, o := range ofKind(objs, kindSA) {
		if strings.HasPrefix(o.GetName(), "takecare-addon-") {
			addonSAs[o.GetName()] = true
		}
	}
	if len(addonSAs) < 2 {
		t.Fatalf("add-on ServiceAccounts = %v, want kubernetes and prometheus", addonSAs)
	}
	rules := rulesByRole(t, objs)
	bound := 0
	for _, kind := range []string{"RoleBinding", "ClusterRoleBinding"} {
		for _, o := range ofKind(objs, kind) {
			subjects, _, _ := unstructured.NestedSlice(o.Object, "subjects")
			for _, s := range subjects {
				sub := s.(map[string]any)
				name, _ := sub["name"].(string)
				if sub["kind"] != kindSA || !addonSAs[name] {
					continue
				}
				bound++
				refKind, _, _ := unstructured.NestedString(o.Object, "roleRef", "kind")
				refName, _, _ := unstructured.NestedString(o.Object, "roleRef", "name")
				for _, r := range rules[refKind+"/"+refName] {
					checkAddonRule(t, refKind, refName, name, r)
				}
			}
		}
	}
	if bound == 0 {
		t.Error("no binding found for the add-on ServiceAccounts")
	}
	checkConfigMapsAreExplicit(t, objs)
}

// The demo declares ConfigMaps explicitly; the shipped defaults do not.
func checkConfigMapsAreExplicit(t *testing.T, objs []*unstructured.Unstructured) {
	t.Helper()
	for _, o := range ofKind(objs, "TakeCareConnector") {
		if o.GetName() == "kubernetes" {
			extras, _, _ := unstructured.NestedSlice(o.Object, "spec", "kubernetes", "extraResources")
			found := false
			for _, e := range extras {
				if e.(map[string]any)["resource"] == "configmaps" {
					found = true
				}
			}
			if !found {
				t.Error("the demo profile must declare configmaps as an explicit extra resource")
			}
		}
	}
	defaults := render(t, releaseName, flagSet, "platform.models[0].baseURL=https://x/v1", flagSet, "platform.models[0].model=m",
		flagSet, dbSet, flagSet, "addons.kubernetes.enabled=true", flagSet, "addons.kubernetes.namespaces={apps}")
	for _, o := range ofKind(defaults, kindRole) {
		if strings.HasPrefix(o.GetName(), addonKubernetes) {
			raw, _, _ := unstructured.NestedSlice(o.Object, "rules")
			for _, r := range raw {
				for _, res := range r.(map[string]any)["resources"].([]any) {
					if res == "configmaps" {
						t.Error("configmaps are readable by default; they must be an explicit choice")
					}
				}
			}
		}
	}
}

// The webhook: a token Secret kept on uninstall and across upgrades, and a
// Service on the operator's alerts port.
func TestAlertIntakeIsExposed(t *testing.T) {
	objs := render(t, releaseName, profileArgs("demo")...)
	var secret, service bool
	for _, o := range ofKind(objs, "Secret") {
		if o.GetName() == tokenSecret {
			secret = o.GetAnnotations()["helm.sh/resource-policy"] == "keep"
			token, _, _ := unstructured.NestedString(o.Object, "data", "token")
			if len(token) < 40 {
				t.Errorf("token too short: %d", len(token))
			}
		}
	}
	for _, o := range ofKind(objs, "Service") {
		if o.GetName() == "takecare-alerts" {
			service = true
		}
	}
	if !secret || !service {
		t.Errorf("token Secret kept: %t, Service: %t", secret, service)
	}
	// GitOps: the customer's Secret, none generated, the operator told.
	gitops := render(t, releaseName, append(profileArgs("demo"), flagSet, "alerting.existingSecret=my-token")...)
	for _, o := range ofKind(gitops, "Secret") {
		if o.GetName() == tokenSecret {
			t.Error("a token Secret is generated although alerting.existingSecret is set")
		}
	}
	for _, o := range ofKind(gitops, "Deployment") {
		if o.GetName() == "takecare-operator" {
			raw, _ := json.Marshal(o.Object["spec"])
			if !strings.Contains(string(raw), "--alerts-token-secret=my-token") {
				t.Error("the operator is not told the existing Secret")
			}
		}
	}
}

// The records' retention (spec 02, spec 11 §5): the operator is told the
// values as shipped, and the user's overrides.
func TestOperatorRecordRetention(t *testing.T) {
	for name, tc := range map[string]struct {
		sets []string
		want []string
	}{
		"defaults": {want: []string{
			"--investigation-retention=2160h", "--investigation-max-kept=2000", "--review-retention=8760h",
			"--maintenance-retention=8760h", "--peak-review-retention=8760h", "--verdict-retention=8760h",
		}},
		"overridden": {
			sets: []string{
				flagSet, "investigations.retention=720h",
				flagSet, "investigations.maxKept=500",
				flagSet, "reviews.retention=4380h",
				flagSet, "maintenances.retention=2190h",
				flagSet, "peakReviews.retention=1460h",
				flagSet, "verdicts.retention=720h",
			},
			want: []string{
				"--investigation-retention=720h", "--investigation-max-kept=500", "--review-retention=4380h",
				"--maintenance-retention=2190h", "--peak-review-retention=1460h", "--verdict-retention=720h",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			objs := render(t, releaseName, append(profileArgs("demo"), tc.sets...)...)
			var found bool
			for _, o := range ofKind(objs, "Deployment") {
				if o.GetName() != operatorName {
					continue
				}
				found = true
				raw, _ := json.Marshal(o.Object["spec"])
				for _, arg := range tc.want {
					if !strings.Contains(string(raw), `"`+arg+`"`) {
						t.Errorf("the operator is not given %s", arg)
					}
				}
			}
			if !found {
				t.Fatal("no takecare-operator Deployment rendered")
			}
		})
	}
}

// The report server: one add-on at most, the operator alone may reach it,
// its connector declares the adapter and the destinations the server got.
// The kubernetes add-on ships its log tools as content (ADR 0014 §5): one
// spec.tools entry per name, the user's entry of the same name merged in
// (its fields win), the user's other entries after.
func TestAddonContentTools(t *testing.T) {
	for name, tc := range map[string]struct {
		sets []string
		want string
	}{
		"as shipped": {want: `[{"content":true,"name":"pods_log"}]`},
		"merged with the user's overrides": {
			sets: []string{
				flagSet, "addons.kubernetes.tools[0].name=events_list", flagSet, "addons.kubernetes.tools[0].class=act",
				flagSet, "addons.kubernetes.tools[1].name=pods_log", flagSet, "addons.kubernetes.tools[1].content=false",
				flagSet, "addons.kubernetes.tools[2].name=pods_list", flagSet, "addons.kubernetes.tools[2].class=read",
			},
			want: `[{"content":false,"name":"pods_log"},{"class":"act","name":"events_list"},{"class":"read","name":"pods_list"}]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			objs := render(t, releaseName, append(profileArgs("demo"), tc.sets...)...)
			got := map[string]string{}
			for _, o := range ofKind(objs, "TakeCareConnector") {
				tools, _, _ := unstructured.NestedSlice(o.Object, "spec", "tools")
				raw, _ := json.Marshal(tools)
				got[o.GetName()] = string(raw)
			}
			if got["kubernetes"] != tc.want {
				t.Errorf("kubernetes tools = %s, want %s", got["kubernetes"], tc.want)
			}
			if got["prometheus"] != "null" {
				t.Errorf("prometheus ships no content tool, got %s", got["prometheus"])
			}
		})
	}
}

// The map add-on (spec 08 §5): the demo's Map from a ConfigMap and no
// egress; a Git source with its credential and the ports it needs.
func TestMapAddon(t *testing.T) {
	deployment := func(objs []*unstructured.Unstructured) (args string, egress string, cm *unstructured.Unstructured) {
		for _, o := range objs {
			switch {
			case o.GetKind() == "Deployment" && o.GetName() == "takecare-addon-map":
				c, _, _ := unstructured.NestedSlice(o.Object, "spec", "template", "spec", "containers")
				raw, _ := json.Marshal(c[0].(map[string]any)["args"])
				args = string(raw)
			case o.GetKind() == "NetworkPolicy" && o.GetName() == "takecare-addon-map-egress":
				raw, _ := json.Marshal(o.Object["spec"].(map[string]any)["egress"])
				egress = string(raw)
			case o.GetKind() == "ConfigMap" && o.GetName() == "takecare-demo-map":
				cm = o
			}
		}
		return args, egress, cm
	}
	t.Run("the demo's Map", func(t *testing.T) {
		args, egress, cm := deployment(render(t, releaseName, profileArgs("demo")...))
		data, _, _ := unstructured.NestedStringMap(cm.Object, "data")
		if len(data) != 14 || data["map__service__billing-api.yaml"] == "" || !strings.Contains(args, "--dir=/map") || egress != "[]" {
			t.Errorf("%d files, args %s, egress %s", len(data), args, egress)
		}
	})
	for name, tc := range map[string]struct {
		sets       []string
		arg, ports string
	}{
		"an HTTPS token": {[]string{flagSet, "addons.map.git.credentialSecret.name=map-token"}, "--credential-file=/etc/takecare/map/token", `"ports":[{"port":443,"protocol":"TCP"}]`},
		"an SSH deploy key": {[]string{flagSet, "addons.map.git.url=ssh://git@git.example.com/ops/map.git", flagSet, mapSSHKey, flagSet, "addons.map.git.knownHostsConfigMap.name=git-hosts"},
			"--known-hosts-file=/etc/takecare/map-known-hosts/known_hosts", `"ports":[{"port":443,"protocol":"TCP"},{"port":22,"protocol":"TCP"}]`},
	} {
		t.Run(name, func(t *testing.T) {
			args, egress, cm := deployment(render(t, releaseName, append(append(profileArgs("prod"), prodSets...), tc.sets...)...))
			if cm != nil || !strings.Contains(args, tc.arg) || !strings.Contains(egress, tc.ports) {
				t.Errorf("args %s, egress %s, demo ConfigMap %v", args, egress, cm != nil)
			}
		})
	}
	for name, tc := range map[string]struct {
		sets []string
		want string
	}{
		"an SSH key without known hosts": {[]string{flagSet, mapSSHKey}, "knownHostsConfigMap is REQUIRED"},
		"two credentials":                {[]string{flagSet, mapSSHKey, flagSet, "addons.map.git.knownHostsConfigMap.name=h", flagSet, "addons.map.git.credentialSecret.name=t"}, "are exclusive"},
		"no URL":                         {[]string{flagSet, "addons.map.git.url="}, "addons.map.git.url is REQUIRED"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append(append(profileArgs("prod"), prodSets...), tc.sets...)
			out, err := helmTemplate(t, releaseName, releaseNamespace, args...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Errorf("err %v, output does not say %q:\n%s", err, tc.want, out)
			}
		})
	}
}

func TestReportAddon(t *testing.T) {
	demo := render(t, releaseName, profileArgs("demo")...)
	var report *unstructured.Unstructured
	for _, o := range ofKind(demo, "TakeCareConnector") {
		if o.GetName() == "report" {
			report = o
		}
	}
	if report == nil {
		t.Fatal("the demo renders no report connector")
	}
	if adapter, _, _ := unstructured.NestedString(report.Object, "spec", "report", "adapter"); adapter != "log" {
		t.Errorf("demo adapter = %q, want log", adapter)
	}
	for _, o := range ofKind(demo, "NetworkPolicy") {
		if o.GetName() != "takecare-addon-report-log-ingress" {
			continue
		}
		raw, _ := json.Marshal(o.Object["spec"])
		if strings.Contains(string(raw), "gateway-name") {
			t.Error("the report server's ingress admits the gateway")
		}
		if !strings.Contains(string(raw), `"app.kubernetes.io/component":"operator"`) {
			t.Error("the report server's ingress does not name the operator")
		}
	}
	for _, o := range ofKind(demo, "Deployment") {
		if o.GetName() == "takecare-addon-report-log" {
			for _, img := range images(o) {
				if !strings.Contains(img, "takecare-agents-mcp-report-slack") {
					t.Errorf("report image = %s", img)
				}
			}
		}
	}
	both := helmTemplate(t, releaseName, releaseNamespace, append(profileArgs("demo"), flagSet, "addons.reportSlack.enabled=true",
		flagSet, "addons.reportSlack.destinations[0].name=on-call", flagSet, "addons.reportSlack.destinations[0].target=C0123")...)
	if out, err := both.CombinedOutput(); err == nil || !strings.Contains(string(out), "exclusive") {
		t.Errorf("both report add-ons must be refused: %v %s", err, out)
	}
	slack := render(t, releaseName, append(profileArgs("prod"), prodSets...)...)
	found := false
	for _, o := range ofKind(slack, "NetworkPolicy") {
		if o.GetName() == "takecare-addon-report-slack-egress" {
			found = true
			raw, _ := json.Marshal(o.Object["spec"])
			if !strings.Contains(string(raw), "0.0.0.0/0") || !strings.Contains(string(raw), "10.0.0.0/8") {
				t.Errorf("slack egress is not DNS plus 443 to the outside with private ranges excluded: %s", raw)
			}
		}
	}
	if !found {
		t.Error("the slack add-on renders no egress policy")
	}
}

// Every MCP server admits the gateway and the operator only; the gateway
// admits the operator, the engine namespace and the declared scrapers.
func TestNetworkPoliciesCloseTheServersAndTheGateway(t *testing.T) {
	objs := render(t, releaseName, profileArgs("demo")...)
	names := map[string]bool{}
	for _, o := range ofKind(objs, "NetworkPolicy") {
		names[o.GetNamespace()+"/"+o.GetName()] = true
	}
	for _, want := range []string{
		releaseNamespace + "/takecare-addon-kubernetes-ingress",
		releaseNamespace + "/takecare-addon-prometheus-ingress",
		releaseNamespace + "/takecare-addon-prometheus-egress",
		releaseNamespace + "/takecare-addon-history-ingress",
		releaseNamespace + "/takecare-addon-history-egress",
		releaseNamespace + "/takecare-gateway-ingress",
	} {
		if !names[want] {
			t.Errorf("NetworkPolicy %s missing (got %v)", want, names)
		}
	}
}

// The chart refuses any namespace but takecare-system: the kagent values and
// the gateway URL they carry name it, and subchart values cannot follow the
// release namespace.
func TestChartRefusesAnotherNamespace(t *testing.T) {
	out, err := helmTemplate(t, releaseName, "elsewhere", profileArgs("demo")...).CombinedOutput()
	if err == nil {
		t.Fatal("the chart rendered in namespace elsewhere")
	}
	if !strings.Contains(string(out), "must be installed in the namespace takecare-system") {
		t.Errorf("the failure does not say why:\n%s", out)
	}
}

// A Deployment whose selector does not match its template is refused by the
// API server, which neither helm lint nor kubeconform sees.
func TestDeploymentSelectorsMatchTheirTemplates(t *testing.T) {
	for _, profile := range profiles {
		objs := render(t, releaseName, append(profileArgs(profile), prodSets...)...)
		for _, o := range ofKind(objs, "Deployment") {
			selector, _, _ := unstructured.NestedStringMap(o.Object, "spec", "selector", "matchLabels")
			labels, _, _ := unstructured.NestedStringMap(o.Object, "spec", "template", "metadata", "labels")
			for k, v := range selector {
				if labels[k] != v {
					t.Errorf("%s: Deployment %s selects %s=%s, its template carries %q", profile, o.GetName(), k, v, labels[k])
				}
			}
		}
	}
}

// Every image is pinned: a tag or a digest, never latest or nothing.
func TestEveryImageIsPinned(t *testing.T) {
	for _, profile := range profiles {
		for _, o := range render(t, releaseName, append(profileArgs(profile), prodSets...)...) {
			for _, img := range images(o) {
				if !strings.Contains(img, "@sha256:") && (!strings.Contains(img, ":") || strings.HasSuffix(img, ":latest")) {
					t.Errorf("%s: %s %s/%s uses an unpinned image %q", profile, o.GetKind(), o.GetNamespace(), o.GetName(), img)
				}
			}
		}
	}
}

func images(o *unstructured.Unstructured) []string {
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if img, ok := x["image"].(string); ok && x["name"] != nil {
				out = append(out, img)
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(o.Object)
	return out
}

// ADR 0007 installation requirements, as rendered: the engine's namespace is
// closed by NetworkPolicies, the engine's ServiceAccounts hold no
// cluster-wide right on Secrets, pods/exec or wildcards, the UI runs zero
// replicas, and nothing in kagent targets a provider directly.
func TestEngineInstallationRequirements(t *testing.T) {
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			objs := render(t, releaseName, append(profileArgs(profile), prodSets...)...)

			policies := ofKind(objs, "NetworkPolicy")
			var names []string
			for _, p := range policies {
				if p.GetNamespace() == engineNamespace {
					names = append(names, p.GetName())
				}
			}
			for _, want := range []string{"takecare-engine-default-deny", "takecare-engine-controller-ingress", "takecare-engine-agents-ingress"} {
				if !slices.Contains(names, want) {
					t.Errorf("NetworkPolicy %s missing in the engine namespace (got %v)", want, names)
				}
			}

			roles := map[string][]rbacv1.PolicyRule{}
			for _, o := range ofKind(objs, kindClusterRole) {
				var cr rbacv1.ClusterRole
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &cr); err != nil {
					t.Fatal(err)
				}
				roles[cr.Name] = cr.Rules
			}
			for _, o := range ofKind(objs, "ClusterRoleBinding") {
				var crb rbacv1.ClusterRoleBinding
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &crb); err != nil {
					t.Fatal(err)
				}
				for _, s := range crb.Subjects {
					if s.Kind != kindSA || s.Namespace != engineNamespace {
						continue
					}
					for _, r := range roles[crb.RoleRef.Name] {
						if msg := forbidden(r); msg != "" {
							t.Errorf("ClusterRole %s, bound cluster-wide to %s/%s, %s (rbac.namespaces must hold)", crb.RoleRef.Name, s.Namespace, s.Name, msg)
						}
					}
				}
			}

			// The engine's ServiceAccounts hold no right in the release
			// namespace, where the provider key Secret lives (ADR 0004): the
			// controller authorizes nothing, so any right there is a path
			// from whoever reaches it to the key.
			for _, o := range ofKind(objs, "RoleBinding") {
				var rb rbacv1.RoleBinding
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &rb); err != nil {
					t.Fatal(err)
				}
				for _, s := range rb.Subjects {
					if s.Kind == kindSA && s.Namespace == engineNamespace && rb.Namespace != engineNamespace {
						t.Errorf("RoleBinding %s/%s grants %s/%s a right outside the engine namespace", rb.Namespace, rb.Name, s.Namespace, s.Name)
					}
				}
			}

			for _, o := range ofKind(objs, "Deployment") {
				if o.GetName() == "kagent-ui" {
					if r, _, _ := unstructured.NestedInt64(o.Object, "spec", "replicas"); r != 0 {
						t.Errorf("kagent-ui runs %d replicas, want 0", r)
					}
				}
			}

			for _, o := range ofKind(objs, "ModelConfig") {
				base, _, _ := unstructured.NestedString(o.Object, "spec", "openAI", "baseUrl")
				if !strings.Contains(base, "agentgateway-proxy") {
					t.Errorf("ModelConfig %s targets %q, want the gateway (ADR 0004)", o.GetName(), base)
				}
			}
			for _, o := range ofKind(objs, "Secret") {
				data, _, _ := unstructured.NestedMap(o.Object, "stringData")
				for k, v := range data {
					if strings.Contains(strings.ToLower(k), "api_key") && v != "dummy" {
						t.Errorf("Secret %s/%s carries a real-looking %s: only the gateway holds a provider key (ADR 0004)", o.GetNamespace(), o.GetName(), k)
					}
				}
			}
		})
	}
}

func forbidden(r rbacv1.PolicyRule) string {
	if slices.Contains(r.Verbs, "*") || slices.Contains(r.Resources, "*") || slices.Contains(r.APIGroups, "*") {
		return "uses a wildcard"
	}
	for _, res := range r.Resources {
		if res == "secrets" || res == "pods/exec" || res == "pods/attach" || res == "pods/portforward" || res == "serviceaccounts/token" {
			return fmt.Sprintf("grants %s", res)
		}
	}
	return ""
}

// The CRD chart: TakeCare's CRDs are kept on uninstall, the hook installs
// the Gateway API CRDs unless told never to, the demo CRD only in the demo.
func TestCRDChart(t *testing.T) {
	objs := render(t, "takecare-crds")
	crds := ofKind(objs, "CustomResourceDefinition")
	var takecare, other []string
	for _, c := range crds {
		if strings.HasSuffix(c.GetName(), ".takecare.agaetis.fr") {
			takecare = append(takecare, c.GetName())
			if c.GetAnnotations()["helm.sh/resource-policy"] != "keep" {
				t.Errorf("%s lacks helm.sh/resource-policy: keep", c.GetName())
			}
		} else {
			other = append(other, c.GetName())
		}
	}
	wantCRDs := []string{
		"takecareapprovedlists", "takecarecoaches", "takecareconnectors", "takecareconversations", "takecarecostreviews", "takecaredemos", "takecaredocs", "takecareequipmentlists", "takecareguides", "takecareintendants",
		"takecareinvestigations", "takecarekines", "takecaremaintenances", "takecaremecanos", "takecarenutris",
		"takecarepeakreviews", "takecarepisteurs", "takecareplatforms", "takecarerangers", "takecarereviews", "takecaresurveys",
		"takecareverdicts",
	}
	for i, n := range wantCRDs {
		wantCRDs[i] = n + ".takecare.agaetis.fr"
	}
	slices.Sort(takecare)
	if !slices.Equal(takecare, wantCRDs) {
		t.Errorf("TakeCare CRDs: got %v, want %v", takecare, wantCRDs)
	}
	if slices.Contains(other, "dbproxies.rds.services.k8s.aws") {
		t.Error("the demo CRD is rendered without demo.enabled")
	}
	if len(ofKind(objs, "Job")) != 1 {
		t.Errorf("want one hook Job, got %d", len(ofKind(objs, "Job")))
	}
	for _, o := range ofKind(objs, kindClusterRole) {
		if strings.HasSuffix(o.GetName(), "gateway-api-crds") {
			var cr rbacv1.ClusterRole
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &cr); err != nil {
				t.Fatal(err)
			}
			for _, r := range cr.Rules {
				if slices.Contains(r.Verbs, "patch") && len(r.ResourceNames) == 0 {
					t.Error("the hook may patch CRDs without a resourceNames restriction")
				}
			}
		}
	}

	demo := render(t, "takecare-crds", flagSet, "demo.enabled=true", flagSet, "gatewayAPI.install=never")
	demoCRDs := ofKind(demo, "CustomResourceDefinition")
	names := make([]string, 0, len(demoCRDs))
	for _, c := range demoCRDs {
		names = append(names, c.GetName())
	}
	if !slices.Contains(names, "dbproxies.rds.services.k8s.aws") {
		t.Error("demo.enabled does not render the DBProxy CRD")
	}
	if n := len(ofKind(demo, "Job")) + len(ofKind(demo, "ClusterRoleBinding")); n != 0 {
		t.Errorf("gatewayAPI.install=never still renders %d hook objects", n)
	}
}

// The demo caps each role's route to its model (values-demo.yaml): the
// Ranger's per-model budget names the platform's model, the production
// profile sets none.
func TestDemoModelCap(t *testing.T) {
	objs := render(t, releaseName, profileArgs("demo")...)
	caps, _, _ := unstructured.NestedSlice(ofKind(objs, "TakeCareRanger")[0].Object, "spec", "caps", "models")
	models, _, _ := unstructured.NestedSlice(ofKind(objs, "TakeCarePlatform")[0].Object, "spec", "models")
	if len(caps) != 1 || len(models) != 1 {
		t.Fatalf("demo caps.models %v for the models %v, want one cap on the one model", caps, models)
	}
	c, m := caps[0].(map[string]any), models[0].(map[string]any)
	if c["name"] != m["name"] || fmt.Sprint(c["tokensPerHour"]) != "2000000" || len(c) != 2 {
		t.Errorf("demo model cap %v, want {name: %v, tokensPerHour: 2000000}", c, m["name"])
	}
	prod := ofKind(render(t, releaseName, append(profileArgs("prod"), prodSets...)...), "TakeCareRanger")[0]
	if got, found, _ := unstructured.NestedFieldNoCopy(prod.Object, "spec", "caps"); found && fmt.Sprint(got) != "map[]" {
		t.Errorf("prod Ranger caps = %v, want none", got)
	}
}
