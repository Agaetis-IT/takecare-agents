// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// lackingNodes is a case of the collector's whose peak lacks cores on the
// nodes, with one NodePool that has room for a part of them.
const lackingNodes = "../../coach/collect/acceptance/testdata/cases/nodes-pool-exceeded"

const (
	checkNodes = "N-CAP"
	// everyPool is the list call on NodePools, in what poolCalls keeps.
	everyPool = "every pool"
)

// ofCase reads a file of lackingNodes.
func ofCase(t *testing.T, file string, into any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(lackingNodes, file)) //nolint:gosec // the test's own case folder
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.UnmarshalStrict(raw, into); err != nil {
		t.Fatal(err)
	}
}

// poolCalls answers the collector from a case, and keeps its calls on
// NodePools.
type poolCalls struct {
	replay *collecttest.Replay
	asked  []string
}

func (p *poolCalls) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	if args["kind"] == mcp.CoachNodePool[1] {
		name, ok := args["name"].(string)
		if !ok {
			name = everyPool
		}
		p.asked = append(p.asked, name)
	}
	ep.URL = collecttest.Endpoint(path.Base(ep.URL), nil).URL
	return p.replay.Call(ctx, ep, tool, args)
}

// The connector's field alone opens the NodePools (spec 19 §4.1): without
// it none is asked for, and the review says that node autoscaling is not
// known (§5.5, rule 1). The metrics are the test's; nodesOnceProven reads
// them through the runner.
func TestNodePoolsOnTheConnectorsField(t *testing.T) {
	t.Parallel()
	const unknown = "NodeAutoscalingUnknown nodes"
	for _, tc := range []struct {
		name, field string
		asked       []string
		room        string
		blind       []string
	}{
		{"says true", `{"readNodePools": true}`, []string{everyPool, "general"}, "0.25", nil},
		{"says false", `{"readNodePools": false}`, nil, "", []string{unknown}},
		{"absent", `{}`, nil, "", []string{unknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := fakeStage(t)
			var conn v1alpha1.TakeCareConnector
			if err := s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: connK8s}, &conn); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.field), conn.Spec.Kubernetes); err != nil {
				t.Fatal(err)
			}
			if err := s.c.Update(ctx, &conn); err != nil {
				t.Fatal(err)
			}

			var from collecttest.Case
			ofCase(t, "case.yaml", &from)
			c := &v1alpha1.TakeCareCoach{Name: coachName, Namespace: ns, Spec: from.Coach}
			clusters, err := (&Runner{Client: s.op}).clusters(ctx, c, gwURL)
			if err != nil {
				t.Fatal(err)
			}
			if len(clusters) != 1 || clusters[0].NotReady {
				t.Fatalf("clusters %+v", clusters)
			}
			in := collect.Input{Spec: c.Spec, Now: from.Now, Clusters: clusters}
			ep, err := collecttest.MetricsEndpoint([]string{string(shop)})
			if err != nil {
				t.Fatal(err)
			}
			in.Metrics = &collect.Metrics{Endpoint: ep}

			res, asked := collectCase(t, in)
			if d := cmp.Diff(tc.asked, asked); d != "" {
				t.Errorf("calls on NodePools:\n%s", d)
			}
			i := slices.IndexFunc(res.Findings, func(f v1alpha1.PeakFinding) bool { return f.Check == checkNodes })
			if i < 0 {
				t.Fatalf("no N-CAP in %+v", res.Findings)
			}
			room := ""
			for _, f := range res.Findings[i].Facts {
				if f.Name == "cpuRoom" {
					room = f.Value
				}
			}
			if room != tc.room {
				t.Errorf("room %q, want %q", room, tc.room)
			}
			var blind []string
			for _, b := range res.BlindSpots {
				if strings.HasPrefix(string(b.Reason), "NodeAutoscaling") {
					blind = append(blind, fmt.Sprintf("%s %s", b.Reason, b.Ref))
				}
			}
			if d := cmp.Diff(tc.blind, blind); d != "" {
				t.Errorf("blind spots on node autoscaling:\n%s", d)
			}
		})
	}
}

// collectCase collects on the objects and the series of lackingNodes, and
// says which calls asked for NodePools.
func collectCase(t *testing.T, in collect.Input) (collect.Result, []string) {
	t.Helper()
	caller := lacking(t)
	res, err := collect.Collect(t.Context(), caller, in)
	if err != nil {
		t.Fatal(err)
	}
	return res, caller.asked
}

// lacking answers from the objects and the series of lackingNodes.
func lacking(t *testing.T) *poolCalls {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(lackingNodes, "objects.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	objects, err := collecttest.Objects(raw)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := collecttest.NewReplay(objects, nil)
	if err != nil {
		t.Fatal(err)
	}
	var series []collecttest.Series
	ofCase(t, "series.yaml", &series)
	if replay, err = replay.With(series); err != nil {
		t.Fatal(err)
	}
	return &poolCalls{replay: replay}
}

// nodesOnceProven is the node layer through the runner: a review that
// proves no route compares no node and asks for no NodePool, whatever the
// connector's field says; the next one proves it, and reads both.
func nodesOnceProven(p *proofStage) {
	ctx, key := context.Background(), client.ObjectKey{Namespace: ns, Name: connK8s}
	field := func(on bool) {
		var conn v1alpha1.TakeCareConnector
		if err := p.c.Get(ctx, key, &conn); err != nil {
			p.t.Fatal(err)
		}
		conn.Spec.Kubernetes.ReadNodePools = on
		if err := p.c.Update(ctx, &conn); err != nil {
			p.t.Fatal(err)
		}
	}
	field(true)
	defer field(false)
	p.update(p.t, p.name, func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks[0].LoadPercent = 300 }) // the case's
	cluster := lacking(p.t)
	p.gw.next, p.gw.silent = cluster, true
	p.start()
	p.admits(string(shop))
	nodes := func(rv *v1alpha1.TakeCarePeakReview) (room string, found bool) {
		for _, f := range rv.Status.Findings {
			for _, fact := range f.Facts {
				if f.Check == checkNodes && fact.Name == "cpuRoom" {
					room = fact.Value
				}
			}
			found = found || f.Check == checkNodes
		}
		return room, found
	}

	rv := p.reviewed("r")
	p.found(rv, v1alpha1.MetricsRouteNotChecked, false)
	if _, found := nodes(rv); found || len(cluster.asked) != 0 {
		p.t.Errorf("without a proof: N-CAP %t, NodePools asked %v", found, cluster.asked)
	}
	if !slices.ContainsFunc(rv.Status.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool {
		return b.Reason == v1alpha1.PeakBlindMetricsRouteUnproven && slices.Contains(b.Checks, checkNodes)
	}) {
		p.t.Errorf("N-CAP is not among the blind spots: %+v", rv.Status.BlindSpots)
	}

	p.gw.set(func(g *gateway) { g.silent = false })
	rv = p.reviewed("r2")
	p.found(rv, v1alpha1.MetricsRouteProven, true)
	if room, found := nodes(rv); !found || room != "0.25" {
		p.t.Errorf("proven: N-CAP %t with the room %q, findings %+v, blind spots %+v", found, room, rv.Status.Findings, rv.Status.BlindSpots)
	}
	if want := []string{everyPool, "general"}; !slices.Equal(cluster.asked, want) {
		p.t.Errorf("NodePools asked %v, want %v", cluster.asked, want)
	}
}
