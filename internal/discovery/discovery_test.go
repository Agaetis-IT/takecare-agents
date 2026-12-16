// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/mapserver"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

const (
	fixtures   = "testdata/kms-v0.0.67"
	demoApps   = "demo-apps"
	ackSystem  = "ack-system"
	connector  = "kubernetes"
	deployment = "Deployment"

	statefulSet                = "StatefulSet"
	keyOld                     = "compute/old"
	keyOldProxy                = "network/old"
	apiOfDemo                  = "demo-apps/Deployment/api"
	apiByKind                  = "service/api.demo-apps.deployment"
	wantUnrecognizedNamespaces = "unrecognized namespaces_list output"
	cronJob                    = "CronJob"

	wantUnrecognizedList = "unrecognized resources_list output"
	oldDate              = "2026-11-01"
	provDeclared         = "declared"
	statusValidated      = "validated"
	envDemoApps          = "environment/demo-apps"
)

var today = time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)

// answer is a captured tools/call result.
type answer struct {
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent any  `json:"structuredContent"`
	IsError           bool `json:"isError"`
}

func fixture(t *testing.T, name string) answer {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtures, name)) //nolint:gosec // a test's own testdata
	if err != nil {
		t.Fatal(err)
	}
	var a answer
	if err := json.Unmarshal(raw, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func (a answer) reply() (string, any, bool) {
	text := ""
	if len(a.Content) > 0 {
		text = a.Content[0].Text
	}
	return text, a.StructuredContent, a.IsError
}

// fakeGround serves the captured answers: demo-apps' objects, an empty list
// elsewhere, HTTPRoute not served; lists overrides an answer by
// "<namespace>/<Kind>", namespaces overrides namespaces_list's.
type fakeGround struct {
	lists      map[string]answer
	namespaces *answer
}

func (f fakeGround) start(t *testing.T) *mcptest.Server {
	t.Helper()
	ns := fixture(t, "namespaces_list.json")
	if f.namespaces != nil {
		ns = *f.namespaces
	}
	objects := map[string]answer{}
	for _, k := range []string{deployment, "Service", "ServiceAccount", "PersistentVolumeClaim"} {
		objects[demoApps+"/"+k] = fixture(t, "demo-apps-"+k+".json")
	}
	empty, notServed := fixture(t, "empty.json"), fixture(t, "not-served-HTTPRoute.json")
	return mcptest.Start(t,
		mcptest.ToolSpec{Name: toolNamespaces, ReadOnly: true, Handle: func(map[string]any) (string, any, bool) { return ns.reply() }},
		mcptest.ToolSpec{Name: toolList, ReadOnly: true, Handle: func(args map[string]any) (string, any, bool) {
			key := args["namespace"].(string) + "/" + args["kind"].(string)
			if a, ok := f.lists[key]; ok {
				return a.reply()
			}
			if a, ok := objects[key]; ok {
				return a.reply()
			}
			if args["kind"] == "HTTPRoute" {
				return notServed.reply()
			}
			return empty.reply()
		}},
	)
}

// item is one structured item of resources_list in demo-apps, its Labels
// column only when labels is given.
func item(apiVersion, kind, name string, labels ...string) map[string]any {
	it := map[string]any{"apiVersion": apiVersion, "kind": kind, "Name": name, "Namespace": demoApps}
	if len(labels) > 0 {
		it["Labels"] = labels[0]
	}
	return it
}

// listed is a resources_list answer with these structured items.
func listed(items ...map[string]any) answer {
	l := make([]any, len(items))
	for i, it := range items {
		l[i] = it
	}
	return answer{StructuredContent: map[string]any{"items": l}}
}

func endpoint(url string) mcp.Endpoint {
	return mcp.Endpoint{URL: url, Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, Addon: true,
		StateTools: map[string]bool{toolNamespaces: true, toolList: true}}
}

// notRecorded are the demo Map's entries for objects the recorded ground
// (testdata/kms-v0.0.67, captured before the demo ran orders-api) does not
// hold: left out of the index, they would read as objects removed.
var notRecorded = []string{"service/orders-api", "compute/orders-api", "datastore/orders-db"}

func demoIndex(t *testing.T, extra ...mapserver.Entry) *Index {
	t.Helper()
	m, err := mapserver.Load(os.DirFS("../mapserver/testdata/demo"))
	if err != nil {
		t.Fatal(err)
	}
	var entries []mapserver.Entry
	for key, e := range m.Entries {
		if !slices.Contains(notRecorded, key) {
			entries = append(entries, *e)
		}
	}
	return NewIndex(append(entries, extra...))
}

func survey(t *testing.T, srv *mcptest.Server, ix *Index, namespaces ...string) Result {
	t.Helper()
	return surveyGrounds(t, []Ground{{Connector: connector, Endpoint: endpoint(srv.URL), Namespaces: namespaces}}, ix)
}

func surveyGrounds(t *testing.T, grounds []Ground, ix *Index) Result {
	t.Helper()
	caller := &mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
	res, err := Import(context.Background(), caller, grounds, nil, ix, today)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func asJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, '\n')
}

// The demo's ground against the demo's Map: its entries matched, the
// objects the Map lacks proposed, HTTPRoute's API not served.
func TestImportDemo(t *testing.T) {
	srv := fakeGround{}.start(t)
	res := survey(t, srv, demoIndex(t))
	golden.Assert(t, "demo.json", asJSON(t, res))

	again := survey(t, srv, demoIndex(t))
	if diff := cmp.Diff(string(asJSON(t, res)), string(asJSON(t, again))); diff != "" {
		t.Errorf("a second survey of the same ground differs (-first +second):\n%s", diff)
	}
	if got := ProposalID(v1alpha1.ProposalAdd, "network/billing-api"); got != idOf(res, "network/billing-api") || len(got) != 16 {
		t.Errorf("id %q is not the first 16 hex characters of sha256(action+key)", got)
	}
}

func idOf(res Result, key string) string {
	for _, p := range res.Proposals {
		if p.Key == key {
			return p.ID
		}
	}
	return ""
}

// What a connector could not read is a notSeen line with its reason.
func TestNotSeen(t *testing.T) {
	badHeader := answer{Content: []struct {
		Text string `json:"text"`
	}{{Text: "NAME   STATUS\ndemo-apps   Active\n"}}}
	mixedLabels := listed(item("v1", "Service", "billing-api"), item("v1", "Service", "orders", "<none>"))
	noLabels := listed(item("apps/v1", deployment, "billing-api"), item("apps/v1", deployment, "orders"))
	otherKind := listed(item("v1", "Secret", "x", "<none>"))
	textOnly := answer{Content: []struct {
		Text string `json:"text"`
	}{{Text: "NAMESPACE   APIVERSION   KIND   NAME\n"}}}
	for _, tc := range []struct {
		name       string
		ground     fakeGround
		namespaces []string
		state      map[string]bool
		layer      string
		want       NotSeen
	}{
		{"forbidden namespace", fakeGround{lists: map[string]answer{ackSystem + "/" + deployment: fixture(t, "forbidden-ack-system-Deployment.json")}}, nil, nil,
			LayerCompute, NotSeen{Ref: ackSystem + "/" + deployment, Reason: reasonForbidden}},
		{"API not served, once per cluster", fakeGround{}, nil, nil, LayerNetwork, NotSeen{Ref: "HTTPRoute", Reason: reasonNotServed}},
		{"some items with labels, some without", fakeGround{lists: map[string]answer{demoApps + "/Service": mixedLabels}}, nil, nil,
			LayerNetwork, NotSeen{Ref: demoApps + "/Service", Reason: wantUnrecognizedList}},
		{"a compute listing without labels: read, and no service from it", fakeGround{lists: map[string]answer{demoApps + "/" + deployment: noLabels}}, nil, nil,
			LayerService, NotSeen{Ref: demoApps + "/" + deployment, Reason: fmt.Sprintf(reasonNoLabels, deployment, connector)}},
		{"an item of another kind", fakeGround{lists: map[string]answer{demoApps + "/Service": otherKind}}, nil, nil,
			LayerNetwork, NotSeen{Ref: demoApps + "/Service", Reason: wantUnrecognizedList}},
		{"a text table without structured content", fakeGround{lists: map[string]answer{demoApps + "/Service": textOnly}}, nil, nil,
			LayerNetwork, NotSeen{Ref: demoApps + "/Service", Reason: wantUnrecognizedList}},
		{"namespaces_list with another header", fakeGround{namespaces: &badHeader}, nil, nil,
			LayerEnvironment, NotSeen{Ref: connector, Reason: wantUnrecognizedNamespaces}},
		{"a namespace of the scope that does not exist", fakeGround{}, []string{demoApps, "ghost"}, nil,
			LayerEnvironment, NotSeen{Ref: "ghost", Reason: reasonNoNamespace}},
		{"a tool the operator may not call", fakeGround{}, nil, map[string]bool{toolList: true},
			LayerEnvironment, NotSeen{Ref: connector, Reason: reasonNotAllowed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := tc.ground.start(t)
			ep := endpoint(srv.URL)
			if tc.state != nil {
				ep.StateTools = tc.state
			}
			caller := &mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}
			res, err := Import(context.Background(), caller, []Ground{{Connector: connector, Endpoint: ep, Namespaces: tc.namespaces}}, nil, demoIndex(t), today)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range res.Layers {
				if l.Name == tc.layer {
					if slices.Contains(l.NotSeen, tc.want) {
						return
					}
					t.Fatalf("layer %s notSeen = %v, want %v", l.Name, l.NotSeen, tc.want)
				}
			}
			t.Fatalf("no layer %s", tc.layer)
		})
	}
}

// A server that does not answer is a notSeen line, not an error.
func TestCallFailedIsNotSeen(t *testing.T) {
	srv := fakeGround{}.start(t)
	srv.Close()
	res := survey(t, srv, demoIndex(t))
	if got := res.Layers[0].NotSeen; len(got) != 1 || got[0] != (NotSeen{Ref: connector, Reason: reasonCallFailed}) {
		t.Errorf("environment notSeen = %v", got)
	}
	if len(res.Proposals) != 0 {
		t.Errorf("proposals from a ground never read: %v", res.Proposals)
	}
}

// Remove: a validated entry whose sources were all surveyed and none seen,
// its lastSeen kept. An entry of a kind or namespace the survey could not
// list, or a proposed one, stays.
func TestRemove(t *testing.T) {
	entry := func(key, status, source string) mapserver.Entry {
		return mapserver.Entry{Key: key, Provenance: provDeclared, Status: status, Created: oldDate, LastSeen: oldDate,
			Sources: []map[string]string{{"kubernetes": source}}}
	}
	ix := demoIndex(t,
		entry("compute/old-worker", statusValidated, demoApps+"/Deployment/old-worker"),
		entry("compute/hidden", statusValidated, ackSystem+"/Deployment/hidden"),
		entry("compute/maybe", "proposed", demoApps+"/Deployment/maybe"),
		entry("environment/gone", statusValidated, "gone"),
	)
	srv := fakeGround{lists: map[string]answer{ackSystem + "/" + deployment: fixture(t, "forbidden-ack-system-Deployment.json")}}.start(t)
	res := survey(t, srv, ix)
	removed := map[string]Proposal{}
	for _, p := range res.Proposals {
		if p.Action == v1alpha1.ProposalRemove {
			removed[p.Key] = p
		}
	}
	for _, key := range []string{"compute/old-worker", "environment/gone"} {
		p, ok := removed[key]
		if !ok {
			t.Errorf("no removal of %s: %v", key, removed)
			continue
		}
		if !strings.Contains(p.Entry, "lastSeen: \"2026-11-01\"") || p.ID != ProposalID(v1alpha1.ProposalRemove, key) {
			t.Errorf("removal of %s: id %s, entry\n%s", key, p.ID, p.Entry)
		}
	}
	if res := survey(t, srv, ix, demoApps); hasRemoval(res, "environment/ack-system") {
		t.Error("a namespace out of scope but listed is proposed for removal")
	}
	for _, key := range []string{"compute/hidden", "compute/maybe", "network/billing-db-proxy", "environment/ack-system"} {
		if _, ok := removed[key]; ok {
			t.Errorf("%s is proposed for removal", key)
		}
	}
}

// A workload no service entry maps gives a service from
// app.kubernetes.io/part-of, else app.kubernetes.io/name, running as its
// compute entry.
func TestServiceFromLabels(t *testing.T) {
	srv := fakeGround{}.start(t)
	res := survey(t, srv, NewIndex(nil), demoApps)
	want := map[string]string{
		"service/takecare-demo": "runsAs:\n  - compute/billing-api\n",
		"service/notifications": "runsAs:\n  - compute/notifications-worker\n",
	}
	for _, p := range res.Proposals {
		if w, ok := want[p.Key]; ok {
			if p.Action != v1alpha1.ProposalAdd || !strings.Contains(p.Entry, w) {
				t.Errorf("%s: %s\n%s", p.Key, p.Action, p.Entry)
			}
			delete(want, p.Key)
		}
	}
	if len(want) != 0 {
		t.Errorf("no proposal for %v", want)
	}
}

// #426: a workload whose listing gave its labels and that has neither
// app.kubernetes.io label gives a service named after itself, running as
// its compute entry, the evidence saying why; qualified by its namespace
// when the name is a labeled service's too. A listing without labels
// still proposes no service.
func TestServiceWithoutLabels(t *testing.T) {
	deployments := listed(
		item("apps/v1", deployment, "billing-api", "app.kubernetes.io/part-of=takecare-demo"),
		item("apps/v1", deployment, "notifications-worker", "app.kubernetes.io/name=notifications"),
		// Labels the import does not read (the product owner's choice):
		// they group nothing, and give no service/other.
		item("apps/v1", deployment, "legacy-web", "app=other,app.kubernetes.io/instance=other,release=production"),
		item("apps/v1", deployment, "notifications", "<none>"),
	)
	res := survey(t, fakeGround{lists: map[string]answer{demoApps + "/" + deployment: deployments}}.start(t), NewIndex(nil), demoApps)
	want := map[string][]string{
		"service/takecare-demo":           {"runsAs:\n  - compute/billing-api\n"},
		"service/notifications":           {"runsAs:\n  - compute/notifications-worker\n", "kubernetes: demo-apps/Deployment/notifications-worker\n"},
		"service/legacy-web":              {"runsAs:\n  - compute/legacy-web\n", "kubernetes: demo-apps/Deployment/legacy-web\n"},
		"service/notifications.demo-apps": {"runsAs:\n  - compute/notifications\n", "kubernetes: demo-apps/Deployment/notifications\n"},
	}
	fallback := map[string]bool{"service/legacy-web": true, "service/notifications.demo-apps": true}
	services := 0
	for _, p := range res.Proposals {
		if p.Layer != LayerService {
			continue
		}
		services++
		w, ok := want[p.Key]
		if !ok {
			t.Errorf("unexpected service proposal %s:\n%s", p.Key, p.Entry)
			continue
		}
		for _, s := range w {
			if p.Action != v1alpha1.ProposalAdd || !strings.Contains(p.Entry, s) {
				t.Errorf("%s: %s, want %q in\n%s", p.Key, p.Action, s, p.Entry)
			}
		}
		if got := slices.Contains(p.Evidence, evidenceNoLabels); got != fallback[p.Key] {
			t.Errorf("%s: evidence %v, the fallback's phrase %v", p.Key, p.Evidence, fallback[p.Key])
		}
		delete(want, p.Key)
	}
	if len(want) != 0 {
		t.Errorf("no proposal for %v", slices.Sorted(maps.Keys(want)))
	}
	if p, ok := proposal(res, "service/other"); ok {
		t.Errorf("a service from a label the import does not read:\n%s", p.Entry)
	}
	if l := res.Layers[2]; l.Name != LayerService || l.Seen != 4 || l.Proposed != 4 || int(l.Proposed) != services {
		t.Errorf("service layer %+v, %d service proposals", l, services)
	}

	// The labels unknown: no service from the listing, as before.
	noLabels := listed(item("apps/v1", deployment, "legacy-web"), item("apps/v1", deployment, "notifications"))
	res = survey(t, fakeGround{lists: map[string]answer{demoApps + "/" + deployment: noLabels}}.start(t), NewIndex(nil), demoApps)
	for _, p := range res.Proposals {
		if p.Layer == LayerService {
			t.Errorf("a service from a listing without labels: %s", p.Key)
		}
	}
}

// #426: the same name without labels in two namespaces gives two
// services, each qualified by its namespace; a Map service of that name
// mapping another workload qualifies it too.
func TestServiceWithoutLabelsQualified(t *testing.T) {
	inNamespace := func(ns string) answer {
		it := item("apps/v1", deployment, "web", "<none>")
		it["Namespace"] = ns
		return listed(it)
	}
	ground := fakeGround{lists: map[string]answer{demoApps + "/" + deployment: inNamespace(demoApps), ackSystem + "/" + deployment: inNamespace(ackSystem)}}
	keys := func(res Result) []string {
		var out []string
		for _, p := range res.Proposals {
			if p.Layer == LayerService {
				out = append(out, p.Key)
			}
		}
		return out
	}
	srv := ground.start(t)
	if got, want := keys(survey(t, srv, NewIndex(nil), demoApps, ackSystem)), []string{"service/web.ack-system", "service/web.demo-apps"}; !slices.Equal(got, want) {
		t.Errorf("two namespaces: services %v, want %v", got, want)
	}
	taken := NewIndex([]mapserver.Entry{{Key: "service/web", Provenance: provDeclared, Status: statusValidated, Created: oldDate, LastSeen: oldDate,
		Sources: []map[string]string{{sourceKubernetes: "shop/Deployment/web"}}}})
	if got, want := keys(survey(t, srv, taken, demoApps)), []string{"service/web.demo-apps"}; !slices.Equal(got, want) {
		t.Errorf("a Map service of that name: services %v, want %v", got, want)
	}
}

// #426: the validated entries of a namespace the cluster no longer has are
// proposed for removal, the evidence saying so, its environment entry as
// before. A namespace that exists out of the scope, or a cluster whose
// namespaces were not listed, keeps its entries.
func TestRemoveDeletedNamespace(t *testing.T) {
	entry := func(key, source string) mapserver.Entry {
		return mapserver.Entry{Key: key, Provenance: provDeclared, Status: statusValidated, Created: oldDate, LastSeen: oldDate,
			Sources: []map[string]string{{sourceKubernetes: source}}}
	}
	ix := func() *Index {
		return demoIndex(t,
			entry("environment/retired", "retired"),
			entry("compute/old-worker", "retired/Deployment/old-worker"),
			entry("network/old-worker", "retired/Service/old-worker"),
			entry("identity/old-worker", "retired/ServiceAccount/old-worker"),
			entry("compute/kept", ackSystem+"/Deployment/kept"),
			entry("compute/east-worker", "east/retired/Deployment/east-worker"),
		)
	}
	res := survey(t, fakeGround{}.start(t), ix(), demoApps)
	removed := map[string]Proposal{}
	for _, p := range res.Proposals {
		if p.Action == v1alpha1.ProposalRemove {
			removed[p.Key] = p
		}
	}
	for key, layer := range map[string]string{"compute/old-worker": LayerCompute, "network/old-worker": LayerNetwork, "identity/old-worker": LayerIdentity} {
		p, ok := removed[key]
		if !ok {
			t.Errorf("no removal of %s: %v", key, slices.Sorted(maps.Keys(removed)))
			continue
		}
		if p.Layer != layer || !slices.Equal(p.Evidence, []string{toolNamespaces, evidenceNamespaceGone}) ||
			!strings.Contains(p.Entry, "lastSeen: \"2026-11-01\"") || p.ID != ProposalID(v1alpha1.ProposalRemove, key) {
			t.Errorf("removal of %s: layer %s, id %s, evidence %v, entry\n%s", key, p.Layer, p.ID, p.Evidence, p.Entry)
		}
	}
	if p, ok := removed["environment/retired"]; !ok || !slices.Equal(p.Evidence, []string{toolNamespaces}) {
		t.Errorf("the namespace's own entry: %+v", p)
	}
	for _, key := range []string{"compute/kept", "compute/east-worker"} {
		if _, ok := removed[key]; ok {
			t.Errorf("%s is proposed for removal", key)
		}
	}

	// namespaces_list failed: nothing says the namespace is gone.
	bad := answer{Content: []struct {
		Text string `json:"text"`
	}{{Text: "NAME   STATUS\n"}}}
	if res := survey(t, fakeGround{namespaces: &bad}.start(t), ix(), demoApps); hasRemoval(res, "compute/old-worker") {
		t.Error("an entry is proposed for removal although the cluster's namespaces were not listed")
	}
}

// workload is a compute item of any kind and namespace, its Labels column
// set.
func workload(apiVersion, kind, ns, name, labels string) map[string]any {
	it := item(apiVersion, kind, name, labels)
	it["Namespace"] = ns
	return it
}

// serviceSources are the kubernetes sources of each service a survey
// proposes to add.
func serviceSources(t *testing.T, res Result) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, p := range res.Proposals {
		if p.Layer != LayerService || p.Action != v1alpha1.ProposalAdd {
			continue
		}
		var e mapserver.Entry
		if err := yaml.UnmarshalStrict([]byte(p.Entry), &e); err != nil {
			t.Fatal(err)
		}
		for _, s := range e.Sources {
			out[p.Key] = append(out[p.Key], s[sourceKubernetes])
		}
	}
	return out
}

// #426: a StatefulSet, a DaemonSet and a CronJob without labels give their
// service as a Deployment does.
func TestServiceWithoutLabelsOtherKinds(t *testing.T) {
	srv := fakeGround{lists: map[string]answer{
		demoApps + "/" + deployment:  listed(),
		demoApps + "/" + statefulSet: listed(workload(apps, statefulSet, demoApps, "db-node", "<none>")),
		demoApps + "/DaemonSet":      listed(workload(apps, "DaemonSet", demoApps, "log-agent", "tier=node")),
		demoApps + "/" + cronJob:     listed(workload("batch/v1", cronJob, demoApps, "nightly-sync", "<none>")),
	}}.start(t)
	res := survey(t, srv, NewIndex(nil), demoApps)
	want := map[string][]string{
		"service/db-node":      {demoApps + "/StatefulSet/db-node"},
		"service/log-agent":    {demoApps + "/DaemonSet/log-agent"},
		"service/nightly-sync": {demoApps + "/CronJob/nightly-sync"},
	}
	if diff := cmp.Diff(want, serviceSources(t, res)); diff != "" {
		t.Errorf("services (-want +got):\n%s", diff)
	}
	for key := range want {
		p, _ := proposal(res, key)
		if compute := "runsAs:\n  - compute/" + strings.TrimPrefix(key, "service/") + "\n"; !strings.Contains(p.Entry, compute) {
			t.Errorf("%s: want %q in\n%s", key, compute, p.Entry)
		}
	}
}

// #426: on named clusters, one name on two of them is two services,
// qualified by cluster and namespace; one workload listed by two
// connectors of a cluster is one service with one source.
func TestServiceWithoutLabelsNamedCluster(t *testing.T) {
	srv := fakeGround{lists: map[string]answer{demoApps + "/" + deployment: listed(workload(apps, deployment, demoApps, "web", "<none>"))}}.start(t)
	ground := func(connector, cluster string) Ground {
		return Ground{Connector: connector, Cluster: cluster, Endpoint: endpoint(srv.URL), Namespaces: []string{demoApps}}
	}
	for _, tc := range []struct {
		name    string
		grounds []Ground
		want    map[string][]string
	}{
		{"two clusters", []Ground{ground("east-k8s", "east"), ground("west-k8s", "west")}, map[string][]string{
			"service/web.east.demo-apps": {"east/demo-apps/Deployment/web"},
			"service/web.west.demo-apps": {"west/demo-apps/Deployment/web"},
		}},
		{"two connectors of one cluster", []Ground{ground("east-a", "east"), ground("east-b", "east")}, map[string][]string{
			"service/web": {"east/demo-apps/Deployment/web"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, serviceSources(t, surveyGrounds(t, tc.grounds, NewIndex(nil)))); diff != "" {
				t.Errorf("services (-want +got):\n%s", diff)
			}
		})
	}
}

// #426: two unlabeled workloads never share a service, nor take another
// service's name: a name taken is qualified further, and a workload with no
// free name is a notSeen line.
func TestServiceWithoutLabelsNeverMerged(t *testing.T) {
	inMap := func(keys ...string) *Index {
		entries := make([]mapserver.Entry, 0, len(keys))
		for _, k := range keys {
			entries = append(entries, mapserver.Entry{Key: k, Provenance: provDeclared, Status: statusValidated, Created: oldDate,
				Sources: []map[string]string{{sourceKubernetes: "shop/Deployment/" + strings.TrimPrefix(k, "service/")}}})
		}
		return NewIndex(entries)
	}
	api := workload(apps, deployment, demoApps, "api", "<none>")
	otherAPI := workload(apps, deployment, ackSystem, "api", "<none>")
	for _, tc := range []struct {
		name    string
		lists   map[string]answer
		ix      *Index
		want    map[string][]string
		notSeen []NotSeen
	}{
		{"another workload has the qualified name", map[string]answer{
			demoApps + "/" + deployment:  listed(api),
			ackSystem + "/" + deployment: listed(otherAPI, workload(apps, deployment, ackSystem, "api.demo-apps", "<none>")),
		}, inMap(), map[string][]string{
			"service/api.ack-system": {"ack-system/Deployment/api"},
			"service/api.demo-apps":  {"ack-system/Deployment/api.demo-apps"},
			apiByKind:                {apiOfDemo},
		}, nil},
		{"a labeled service has the qualified name", map[string]answer{
			demoApps + "/" + deployment:  listed(api),
			ackSystem + "/" + deployment: listed(otherAPI, workload(apps, deployment, ackSystem, "gateway", "app.kubernetes.io/name=api.demo-apps")),
		}, inMap(), map[string][]string{
			"service/api.ack-system": {"ack-system/Deployment/api"},
			"service/api.demo-apps":  {"ack-system/Deployment/gateway"},
			apiByKind:                {apiOfDemo},
		}, nil},
		{"the Map has the name and the qualified name", map[string]answer{demoApps + "/" + deployment: listed(api)},
			inMap("service/api", "service/api.demo-apps"), map[string][]string{
				apiByKind: {apiOfDemo},
			}, nil},
		{"two kinds of one name in a namespace", map[string]answer{
			demoApps + "/" + deployment: listed(api),
			demoApps + "/" + cronJob:    listed(workload("batch/v1", cronJob, demoApps, "api", "<none>")),
		}, inMap(), map[string][]string{
			"service/api.demo-apps.cronjob": {"demo-apps/CronJob/api"},
			apiByKind:                       {apiOfDemo},
		}, nil},
		{"no free name", map[string]answer{demoApps + "/" + deployment: listed(api)},
			inMap("service/api", "service/api.demo-apps", apiByKind), map[string][]string{},
			[]NotSeen{{Ref: apiOfDemo, Reason: reasonNoServiceName}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := survey(t, fakeGround{lists: tc.lists}.start(t), tc.ix, demoApps, ackSystem)
			if diff := cmp.Diff(tc.want, serviceSources(t, res)); diff != "" {
				t.Errorf("services (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.notSeen, res.Layers[2].NotSeen); diff != "" {
				t.Errorf("service layer's notSeen (-want +got):\n%s", diff)
			}
		})
	}
}

// #426: a fallback name does not move from one survey to the next when a
// person validates one of two workloads of a name, or validates its
// compute entry and skips its service: the remaining proposal keeps its
// key, and so its proposal id in takecare review.
func TestServiceWithoutLabelsStableAfterValidation(t *testing.T) {
	validated := func(key, ref string) mapserver.Entry {
		return mapserver.Entry{Key: key, Provenance: "discovered", Status: statusValidated, Created: oldDate, LastSeen: oldDate,
			Sources: []map[string]string{{sourceKubernetes: ref}}}
	}
	webOf := func(ns string) string { return ns + "/Deployment/web" }
	const (
		cronAPI   = "demo-apps/CronJob/api"
		apiCron   = "service/api.demo-apps.cronjob"
		webOfDemo = "service/web.demo-apps"
		webOfACK  = "service/web.ack-system"
	)
	for _, tc := range []struct {
		name  string
		lists map[string]answer
		first map[string][]string
		ix    *Index
		then  map[string][]string
	}{
		{"one of two namespaces validated", map[string]answer{
			demoApps + "/" + deployment:  listed(workload(apps, deployment, demoApps, "web", "<none>")),
			ackSystem + "/" + deployment: listed(workload(apps, deployment, ackSystem, "web", "<none>")),
		}, map[string][]string{
			webOfDemo: {webOf(demoApps)},
			webOfACK:  {webOf(ackSystem)},
		}, NewIndex([]mapserver.Entry{validated(webOfDemo, webOf(demoApps))}), map[string][]string{
			webOfACK: {webOf(ackSystem)},
		}},
		{"one of two kinds validated", map[string]answer{
			demoApps + "/" + deployment: listed(workload(apps, deployment, demoApps, "api", "<none>")),
			demoApps + "/" + cronJob:    listed(workload("batch/v1", cronJob, demoApps, "api", "<none>")),
		}, map[string][]string{
			apiByKind: {apiOfDemo},
			apiCron:   {cronAPI},
		}, NewIndex([]mapserver.Entry{validated(apiByKind, apiOfDemo)}), map[string][]string{
			apiCron: {cronAPI},
		}},
		{"a compute entry validated, its service skipped", map[string]answer{
			demoApps + "/" + deployment:  listed(workload(apps, deployment, demoApps, "web", "<none>")),
			ackSystem + "/" + deployment: listed(workload(apps, deployment, ackSystem, "web", "<none>")),
		}, map[string][]string{
			webOfDemo: {webOf(demoApps)},
			webOfACK:  {webOf(ackSystem)},
		}, NewIndex([]mapserver.Entry{validated("compute/web.demo-apps", webOf(demoApps))}), map[string][]string{
			webOfDemo: {webOf(demoApps)},
			webOfACK:  {webOf(ackSystem)},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := fakeGround{lists: tc.lists}.start(t)
			if diff := cmp.Diff(tc.first, serviceSources(t, survey(t, srv, NewIndex(nil), demoApps, ackSystem))); diff != "" {
				t.Errorf("first survey (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.then, serviceSources(t, survey(t, srv, tc.ix, demoApps, ackSystem))); diff != "" {
				t.Errorf("second survey (-want +got):\n%s", diff)
			}
		})
	}
}

// removalOf keeps an entry without kubernetes sources with ("", nil),
// as on every other path that keeps an entry.
func TestRemovalOfWithoutKubernetesSources(t *testing.T) {
	for _, e := range []mapserver.Entry{
		{Key: "service/billing"},
		{Key: "environment/prod", Sources: []map[string]string{{"url": "https://billing.example.com"}}},
	} {
		if layer, evidence := (&run{}).removalOf(e); layer != "" || evidence != nil {
			t.Errorf("%s: removalOf = (%q, %v), want (\"\", nil)", e.Key, layer, evidence)
		}
	}
}

// #426: what a deleted namespace removes beyond the kinds the import
// lists, and what it keeps: an entry with another kind of source, one
// still proposed, one of a cluster not listed.
func TestRemoveDeletedNamespaceEntries(t *testing.T) {
	src := func(kind, ref string) map[string]string { return map[string]string{kind: ref} }
	k8s := func(ref string) map[string]string { return src(sourceKubernetes, ref) }
	const vm = "/subscriptions/11111111-1111-1111-1111-111111111111/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"
	namespaceGone := []string{toolNamespaces, evidenceNamespaceGone}
	for _, tc := range []struct {
		name, key, status string
		sources           []map[string]string
		cluster           string
		layer             string // "" keeps the entry
		evidence          []string
	}{
		{"a service", "service/old", statusValidated, []map[string]string{k8s("retired/Deployment/old")}, "", LayerCompute, namespaceGone},
		{"a DBProxy", keyOldProxy, statusValidated, []map[string]string{k8s("retired/DBProxy/old")}, "", LayerNetwork, namespaceGone},
		{"a database's Cluster, whose type has no layer", "datastore/old", statusValidated, []map[string]string{k8s("retired/Cluster/old")}, "", LayerEnvironment, namespaceGone},
		{"an object gone with its namespace, another from a listed one", keyOld, statusValidated,
			[]map[string]string{k8s("retired/Deployment/old"), k8s(demoApps + "/Deployment/old")}, "", LayerCompute, append(slices.Clone(namespaceGone), toolList)},
		{"on a named cluster", keyOld, statusValidated, []map[string]string{k8s("east/retired/Deployment/old")}, "east", LayerCompute, namespaceGone},
		{"on a cluster not listed", keyOld, statusValidated, []map[string]string{k8s("west/retired/Deployment/old")}, "east", "", nil},
		{"another object seen", "service/old", statusValidated, []map[string]string{k8s("retired/Deployment/old"), k8s(demoApps + "/Deployment/billing-api")}, "", "", nil},
		{"a proposed entry", keyOld, "proposed", []map[string]string{k8s("retired/Deployment/old")}, "", "", nil},
		{"an azure source too", keyOld, statusValidated, []map[string]string{k8s("retired/Deployment/old"), src("azure", vm)}, "", "", nil},
		{"an aws source first", keyOldProxy, statusValidated, []map[string]string{src("aws", "arn:aws:rds:eu-west-1:1:db:old"), k8s("retired/DBProxy/old")}, "", "", nil},
		{"an environment with a url source", "environment/retired", statusValidated, []map[string]string{k8s("retired"), src("url", "https://example.com/retired")}, "", "", nil},
		{"a url source, its object gone from a listed namespace: as before", keyOld, statusValidated,
			[]map[string]string{k8s(demoApps + "/Deployment/old"), src("url", "https://example.com/old")}, "", LayerCompute, []string{toolList}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ix := NewIndex([]mapserver.Entry{{Key: tc.key, Provenance: provDeclared, Status: tc.status, Created: oldDate, LastSeen: oldDate, Sources: tc.sources}})
			res := surveyGrounds(t, []Ground{{Connector: connector, Cluster: tc.cluster, Endpoint: endpoint(fakeGround{}.start(t).URL), Namespaces: []string{demoApps}}}, ix)
			if !hasRemoval(res, tc.key) {
				if tc.layer != "" {
					t.Errorf("%s is not proposed for removal", tc.key)
				}
				return
			}
			p, _ := proposal(res, tc.key)
			if p.Layer != tc.layer || !slices.Equal(p.Evidence, tc.evidence) {
				t.Errorf("removal of %s: layer %q, evidence %v, want %q, %v", tc.key, p.Layer, p.Evidence, tc.layer, tc.evidence)
			}
		})
	}
}

// #426: a namespaces_list answer with no row, or an error, says nothing of
// which namespaces exist: none is gone, and without a scope to survey
// nothing is proposed.
func TestNamespacesListingEmpty(t *testing.T) {
	failed := func(s string) answer { a := text(s); a.IsError = true; return a }
	for _, tc := range []struct {
		name, reason string
		namespaces   answer
	}{
		{"a table with no row", wantUnrecognizedNamespaces, text(strings.Join(namespacesHeader, "   ") + "\n")},
		{"an empty text", wantUnrecognizedNamespaces, text("")},
		{"an error", reasonToolError, failed("failed to list namespaces: connection refused")},
		{"forbidden", reasonForbidden, failed(`namespaces is forbidden: User "x" cannot list resource "namespaces" in API group "" at the cluster scope`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ix := demoIndex(t,
				mapserver.Entry{Key: "environment/retired", Provenance: provDeclared, Status: statusValidated, Created: oldDate,
					Sources: []map[string]string{{sourceKubernetes: "retired"}}},
				mapserver.Entry{Key: keyOldProxy, Provenance: provDeclared, Status: statusValidated, Created: oldDate,
					Sources: []map[string]string{{sourceKubernetes: "retired/DBProxy/old"}}})
			srv := fakeGround{namespaces: &tc.namespaces}.start(t)
			res := survey(t, srv, ix)
			if want := (NotSeen{Ref: connector, Reason: tc.reason}); !slices.Contains(res.Layers[0].NotSeen, want) {
				t.Errorf("environment notSeen %v, want %v", res.Layers[0].NotSeen, want)
			}
			if len(res.Proposals) != 0 {
				t.Errorf("proposals without a namespaces listing: %+v", res.Proposals)
			}
			for _, p := range survey(t, srv, ix, demoApps).Proposals {
				if p.Action == v1alpha1.ProposalRemove {
					t.Errorf("%s is proposed for removal although no namespace was listed", p.Key)
				}
			}
		})
	}
}

// A matched entry whose only difference is an old lastSeen is matched and
// proposed nothing; one missing its deployedIn gets an Update that also
// refreshes lastSeen.
func TestNoUpdateForLastSeenAlone(t *testing.T) {
	entry := func(key string, relations mapserver.Relations) mapserver.Entry {
		return mapserver.Entry{Key: key, Provenance: provDeclared, Status: "validated", Created: oldDate, LastSeen: oldDate,
			Sources: []map[string]string{{sourceKubernetes: demoApps + "/Deployment/" + strings.TrimPrefix(key, "compute/")}}, Relations: relations}
	}
	ix := NewIndex([]mapserver.Entry{
		{Key: envDemoApps, Provenance: provDeclared, Status: "validated", Created: oldDate, LastSeen: oldDate,
			Sources: []map[string]string{{sourceKubernetes: demoApps}}},
		entry("compute/billing-api", mapserver.Relations{DeployedIn: []string{envDemoApps}}),
		entry("compute/notifications-worker", mapserver.Relations{}),
	})
	res := survey(t, fakeGround{}.start(t), ix, demoApps)
	byKey := map[string]Proposal{}
	for _, p := range res.Proposals {
		byKey[p.Key] = p
	}
	for _, key := range []string{envDemoApps, "compute/billing-api"} {
		if p, ok := byKey[key]; ok {
			t.Errorf("%s, changed only by lastSeen, is proposed: %s", key, p.Action)
		}
	}
	p, ok := byKey["compute/notifications-worker"]
	if !ok || p.Action != v1alpha1.ProposalUpdate || !strings.Contains(p.Entry, "lastSeen: \"2026-11-11\"") || !strings.Contains(p.Entry, "deployedIn:\n  - environment/demo-apps") {
		t.Errorf("the entry missing its deployedIn: %+v", p)
	}
	if res.Layers[0].Matched != 1 || res.Layers[1].Matched != 2 {
		t.Errorf("matched: environment %d, compute %d", res.Layers[0].Matched, res.Layers[1].Matched)
	}
}

func hasRemoval(res Result, key string) bool {
	for _, p := range res.Proposals {
		if p.Key == key && p.Action == v1alpha1.ProposalRemove {
			return true
		}
	}
	return false
}

// mcp A2: an entry the import would propose is checked against the Map's
// schema, as the agent's are: one that does not pass is not proposed, and
// the layer says it, with the entry's key and no detail of the value.
func TestImportProposalsPassTheSchema(t *testing.T) {
	r := &run{layers: map[string]*Layer{LayerService: {Name: LayerService}}, proposedKeys: map[string]bool{}}
	l := r.layers[LayerService]
	bad := mapserver.Entry{Key: "service/Not A Key"}
	r.propose(l, v1alpha1.ProposalAdd, bad, nil)
	if len(r.proposals) != 0 || l.Proposed != 0 {
		t.Fatalf("an entry that does not pass the schema is proposed: %+v", r.proposals)
	}
	if want := (NotSeen{Ref: bad.Key, Reason: reasonInvalidEntry}); !slices.Contains(l.NotSeen, want) {
		t.Errorf("notSeen %v, want %v", l.NotSeen, want)
	}
}
