// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mapserver"
)

const (
	// itemKind is a listed item's kind key.
	itemKind = "kind"
	// namespaceGone is the evidence of an entry whose namespace is gone.
	namespaceGone = "its namespace no longer exists"
	keyDBProxy    = "network/billing-db-proxy"
)

// recordedProposals reads a completed survey's full set of proposals from
// its ConfigMap, by key.
func (f *fixture) recordedProposals(t *testing.T, s *v1alpha1.TakeCareSurvey) map[string]v1alpha1.Proposal {
	t.Helper()
	var cm corev1.ConfigMap
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: s.Status.ProposalsConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	out := map[string]v1alpha1.Proposal{}
	for _, v := range cm.Data {
		var p v1alpha1.Proposal
		if err := yaml.UnmarshalStrict([]byte(v), &p); err != nil {
			t.Fatal(err)
		}
		out[string(p.Key)] = p
	}
	return out
}

// #426: a survey of a ground whose workload carries no app.kubernetes.io
// label proposes a service for it, named after the workload and running as
// its compute entry; the labeled workloads' services are as before.
func TestSurveyServiceWithoutLabels(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.grounded(t)
	item := func(name, labels string) map[string]any {
		// resources_list's structured item, as kubernetes-mcp-server v0.0.67 gives it.
		it := map[string]any{"apiVersion": "apps/v1", "Name": name, "Namespace": demoApps, "Labels": labels}
		it[itemKind] = "Deployment"
		return it
	}
	deployments := map[string]any{"items": []any{
		item("billing-api", "app.kubernetes.io/part-of=takecare-demo"),
		item("legacy-web", "app=legacy-web,release=production"),
	}}
	const name = "unlabeled"
	f.routes.Store(name+"/"+connMap, mapServer(t, nil))
	f.routes.Store(name+"/"+connCluster, clusterServerServing(t, nil, map[string]any{demoApps + "-Deployment": deployments}))
	f.intendant(t, name, func(in *v1alpha1.TakeCareIntendant) {
		in.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{demoApps}}
		in.Spec.Connectors = v1alpha1.IntendantConnectors{Map: []string{connMap}, Cluster: []string{connCluster}}
	})
	s := f.waitPhase(t, name, 1, v1alpha1.RunCompleted)[0]
	got := f.recordedProposals(t, &s)
	p, ok := got["service/legacy-web"]
	if !ok {
		t.Fatalf("no service for the workload without labels; proposals %v", keysOf(got))
	}
	if p.Action != v1alpha1.ProposalAdd || p.Source != v1alpha1.ProposalFromImport ||
		!strings.Contains(p.Entry, "kubernetes: demo-apps/Deployment/legacy-web\n") || !strings.Contains(p.Entry, "runsAs:\n  - compute/legacy-web\n") ||
		len(p.Evidence) != 2 || !strings.Contains(p.Evidence[1], "named after its workload") {
		t.Errorf("service/legacy-web: %+v\n%s", p, p.Entry)
	}
	// Once a person has validated them, an alert on the workload reaches the
	// service.
	if key := resolvedOnceValidated(t, "legacy-web", "LegacyWebDown", p, got["compute/legacy-web"]); key != "service/legacy-web" {
		t.Errorf("an alert on legacy-web resolves to %q, want service/legacy-web", key)
	}
	// billing-api is the Map's service/billing-api: matched, not proposed again.
	if _, ok := got["service/takecare-demo"]; ok {
		t.Errorf("a labeled workload the Map's service maps is proposed a service: %v", keysOf(got))
	}
}

// resolvedOnceValidated accepts proposals into a copy of the demo Map, as a
// person does in review, alert being added to the service's alertedBy, and
// asks the Map's /resolve for the workload's alert.
func resolvedOnceValidated(t *testing.T, workload, alert string, accepted ...v1alpha1.Proposal) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(demoMap)); err != nil {
		t.Fatal(err)
	}
	for _, p := range accepted {
		var e mapserver.Entry
		if err := yaml.UnmarshalStrict([]byte(p.Entry), &e); err != nil {
			t.Fatal(err)
		}
		e.Status = "validated"
		if e.Type() == "service" {
			e.Relations.AlertedBy = []mapserver.Alert{{Name: alert}}
		}
		raw, err := yaml.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "map", e.Key+".yaml"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := mapserver.New(mapserver.Config{Dir: dir, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return testStart }})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/resolve?namespace="+demoApps+"&workload="+workload+"&alert="+alert, nil))
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("/resolve: status %d, body %s, %v", rec.Code, rec.Body.String(), err)
	}
	return got["key"]
}

// #426: the validated entries of a namespace the cluster no longer has are
// proposed for removal with the reason, its environment entry too; nothing
// is removed from the Map, which the survey never writes.
func TestSurveyRemovesEntriesOfDeletedNamespace(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(demoMap)); err != nil {
		t.Fatal(err)
	}
	for file, entry := range map[string]string{
		"environment/retired.yaml": "key: environment/retired\nprovenance: declared\nstatus: validated\ncreated: 2026-11-05\nlastSeen: 2026-11-05\nsources:\n  - kubernetes: retired\n",
		"compute/old-worker.yaml":  "key: compute/old-worker\nprovenance: declared\nstatus: validated\ncreated: 2026-11-05\nlastSeen: 2026-11-05\nsources:\n  - kubernetes: retired/Deployment/old-worker\n",
		"network/old-worker.yaml":  "key: network/old-worker\nprovenance: declared\nstatus: validated\ncreated: 2026-11-05\nlastSeen: 2026-11-05\nsources:\n  - kubernetes: retired/Service/old-worker\n",
		"network/old-proxy.yaml":   "key: network/old-proxy\nprovenance: declared\nstatus: validated\ncreated: 2026-11-05\nlastSeen: 2026-11-05\nsources:\n  - kubernetes: retired/DBProxy/old-proxy\n",
		"compute/old-draft.yaml":   "key: compute/old-draft\nprovenance: discovered\nstatus: proposed\ncreated: 2026-11-05\nlastSeen: 2026-11-05\nsources:\n  - kubernetes: retired/Deployment/old-draft\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, "map", file), []byte(entry), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := startRunner(t)
	f.grounded(t)
	f.surveyed(t, "retired", mapServerAt(t, dir, nil), nil)
	s := f.waitPhase(t, "retired", 1, v1alpha1.RunCompleted)[0]
	got := f.recordedProposals(t, &s)
	for key, evidence := range map[string][]string{
		"environment/retired": {toolNamespaces},
		"compute/old-worker":  {toolNamespaces, namespaceGone},
		"network/old-worker":  {toolNamespaces, namespaceGone},
		"network/old-proxy":   {toolNamespaces, namespaceGone},
	} {
		p, ok := got[key]
		if !ok {
			t.Errorf("no proposal for %s; proposals %v", key, keysOf(got))
			continue
		}
		if p.Action != v1alpha1.ProposalRemove || !slices.Equal(p.Evidence, evidence) || !strings.Contains(p.Entry, "lastSeen: \"2026-11-05\"") {
			t.Errorf("%s: %s, evidence %v, want Remove with %v\n%s", key, p.Action, p.Evidence, evidence, p.Entry)
		}
	}
	// ack-system exists, out of the scope, and old-draft is not validated.
	for _, key := range []string{keyDBProxy, "compute/old-draft"} {
		if p, ok := got[key]; ok && p.Action == v1alpha1.ProposalRemove {
			t.Errorf("%s is proposed for removal", key)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "map", "compute", "old-worker.yaml")); err != nil {
		t.Errorf("the Map's file changed: %v", err)
	}
}

func keysOf(m map[string]v1alpha1.Proposal) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
