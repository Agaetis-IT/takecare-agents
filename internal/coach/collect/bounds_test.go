// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// crowd is a cluster of many small objects: how many of each kind, in every
// namespace, each answer padded by its text, or its namespace's own. It
// counts the gets.
type crowd struct {
	kinds map[[2]string]int
	pad   string
	pads  map[string]string

	mu   sync.Mutex
	gets map[string]int
}

func (c *crowd) Call(_ context.Context, _ mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	kind := [2]string{args["apiVersion"].(string), args["kind"].(string)}
	ns := args["namespace"].(string)
	if tool == toolList {
		if c.kinds[kind] == 0 {
			return mcp.Result{Texts: 1}, nil
		}
		items := make([]map[string]string, 0, c.kinds[kind])
		for i := range c.kinds[kind] {
			items = append(items, map[string]string{"apiVersion": kind[0], "kind": kind[1], "Namespace": ns, "Name": fmt.Sprintf("o-%04d", i)})
		}
		raw, err := json.Marshal(map[string]any{"items": items})
		return mcp.Result{Structured: raw}, err
	}
	c.mu.Lock()
	c.gets[ns+"/"+kind[1]]++
	c.mu.Unlock()
	raw := fmt.Sprintf(`{"apiVersion":%q,"kind":%q,"metadata":{"namespace":%q,"name":%q},"spec":{"limits":[],"minAvailable":1}}`, kind[0], kind[1], ns, args["name"])
	pad, own := c.pads[ns]
	if !own {
		pad = c.pad
	}
	return mcp.Result{Text: pad, Structured: json.RawMessage(raw)}, nil
}

// crowded reviews the namespaces through the crowd.
func crowded(t *testing.T, c *crowd, namespaces ...string) Result {
	t.Helper()
	c.gets = map[string]int{}
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	in := Input{Now: now, Clusters: []Cluster{{Connector: "k", Namespaces: namespaces}}}
	for _, ns := range namespaces {
		in.Spec.Scope.Namespaces = append(in.Spec.Scope.Namespaces, v1alpha1.Namespace(ns))
	}
	in.Spec.Peaks = []v1alpha1.Peak{{Name: "p", Start: metav1.NewTime(now.Add(time.Hour)), End: metav1.NewTime(now.Add(2 * time.Hour)), LoadPercent: 200}}
	res, err := Collect(t.Context(), c, in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// cuts are the refs of a result's blind spots AnswerCut.
func cuts(res Result) []string {
	var out []string
	for _, b := range res.BlindSpots {
		if b.Reason == v1alpha1.PeakBlindAnswerCut {
			out = append(out, b.Ref)
		}
	}
	return out
}

// One review gets a bounded number of objects.
func TestGetsBound(t *testing.T) {
	c := &crowd{kinds: map[[2]string]int{kindLimitRange: 1500, kindPDB: 1500}}
	res := crowded(t, c, testNS)
	if diff := cmp.Diff(map[string]int{"shop/LimitRange": 1500}, c.gets); diff != "" {
		t.Errorf("gets (-want +got):\n%s", diff)
	}
	if got := cuts(res); !slices.Equal(got, []string{"k:shop/PodDisruptionBudget"}) {
		t.Errorf("cut = %v", got)
	}
}

// Namespaces share that bound: a crowded one leaves the others theirs, and
// takes what they do not use.
func TestBudgetShared(t *testing.T) {
	small, large, medium := &space{name: "small"}, &space{name: "large"}, &space{name: "medium"}
	names := func(n int) []string { return make([]string, n) }
	bs := []*batch{
		{space: large, names: names(60)}, {space: large, names: names(50)}, {space: large, names: names(5)},
		{space: medium, names: names(30)}, {space: medium, names: names(25)}, {space: small, names: names(3)},
	}
	budgetGets(bs, 100)
	got := make([]string, 0, len(bs))
	for _, b := range bs {
		got = append(got, fmt.Sprintf("%s %d %s", b.space.name, len(b.names), b.why))
	}
	if diff := cmp.Diff([]string{"large 60 ", "large 0 AnswerCut", "large 5 ", "medium 30 ", "medium 0 AnswerCut", "small 3 "}, got); diff != "" {
		t.Errorf("budgetGets (-want +got):\n%s", diff)
	}
}

// Past the byte budget nothing more is read nor kept, at the same object
// each time.
func TestBytesBound(t *testing.T) {
	c := &crowd{kinds: map[[2]string]int{kindLimitRange: 200}, pad: strings.Repeat("x", 1<<20)}
	res := crowded(t, c, testNS)
	if got := c.gets["shop/LimitRange"]; got != readWave {
		t.Errorf("%d gets, want those of one wave, %d", got, readWave)
	}
	// 64 MiB hold 63 answers of a little over 1 MiB.
	if got := cuts(res); len(got) != 137 || got[0] != "k:shop/LimitRange/o-0063" {
		t.Errorf("%d cut, the first %v", len(got), got[:1])
	}
	if diff := cmp.Diff(res, crowded(t, c, testNS)); diff != "" {
		t.Errorf("a second review (-first +second):\n%s", diff)
	}
}

// Namespaces share the byte budget as they do the objects: one of large
// answers leaves the others theirs, and takes what they do not use.
func TestBytesShared(t *testing.T) {
	const objects = 80
	large := strings.Repeat("x", 1<<20)
	for _, tc := range []struct {
		name       string
		namespaces []string
		small      map[string]string
		kept       map[string]int
	}{
		// 64 MiB hold 63 answers of a little over 1 MiB, less a few small.
		{"a large one first", []string{"a", "b", "c"}, map[string]string{"b": "", "c": ""}, map[string]int{"a": 63, "b": objects, "c": objects}},
		{"a large one last", []string{"a", "b", "c"}, map[string]string{"a": "", "b": ""}, map[string]int{"a": objects, "b": objects, "c": 63}},
		{"two large ones and a small", []string{"a", "b", "c"}, map[string]string{"b": ""}, map[string]int{"a": 32, "b": objects, "c": 31}},
		{"none that is done", []string{"a", "b", "c"}, nil, map[string]int{"a": 21, "b": 21, "c": 21}},
		// 31 fit in each half, and one more in what both leave.
		{"what no part holds goes in order", []string{"a", "b"}, nil, map[string]int{"a": 32, "b": 31}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := crowded(t, &crowd{kinds: map[[2]string]int{kindLimitRange: objects}, pad: large, pads: tc.small}, tc.namespaces...)
			got := map[string]int{}
			for _, ns := range tc.namespaces {
				got[ns] = objects
			}
			for _, ref := range cuts(res) {
				ns, _, _ := strings.Cut(strings.TrimPrefix(ref, "k:"), "/")
				got[ns]--
			}
			if diff := cmp.Diff(tc.kept, got); diff != "" {
				t.Errorf("answers kept (-want +got):\n%s", diff)
			}
		})
	}
}

// A connector whose name is not a DNS name is refused before any call.
func TestConnectorNames(t *testing.T) {
	const prom = "prom"
	for _, tc := range []struct {
		metrics, cluster string
		refused          bool
	}{
		{prom, "k8s.eu-1", false},
		{"", "k", false},
		{prom, "", true},
		{prom, "k:shop/x", true},
		{"prom\n", "k", true},
		{"Prom", "k", true},
	} {
		c := &crowd{kinds: map[[2]string]int{kindLimitRange: 1}, gets: map[string]int{}}
		in := Input{Now: time.Now(), Clusters: []Cluster{{Connector: "k", Namespaces: []string{testNS}}, {Connector: tc.cluster, Namespaces: []string{testNS}}}}
		in.Spec.Connectors.Metrics = tc.metrics
		in.Spec.Scope.Namespaces = []v1alpha1.Namespace{testNS}
		in.Spec.Peaks = []v1alpha1.Peak{{Name: "p", Start: metav1.NewTime(in.Now.Add(time.Hour)), End: metav1.NewTime(in.Now.Add(2 * time.Hour)), LoadPercent: 200}}
		if _, err := Collect(t.Context(), c, in); errors.Is(err, ErrConnectorName) != tc.refused || (len(c.gets) == 0) != tc.refused {
			t.Errorf("%q, %q: err = %v after %d gets, want it refused: %t", tc.metrics, tc.cluster, err, len(c.gets), tc.refused)
		}
	}
}

// endingAfter is a context that ends after its Err was read some times.
type endingAfter struct {
	context.Context
	left int
}

func (c *endingAfter) Err() error {
	if c.left--; c.left < 0 {
		return context.DeadlineExceeded
	}
	return nil
}

// Each check stops at the first workload past the review's deadline,
// however large the scope is.
func TestChecksEnd(t *testing.T) {
	const many, before = 1000, 3
	s := &space{connector: "k", name: testNS, partial: map[[2]string]bool{}}
	for i := range many {
		ref := v1alpha1.WorkloadRef{Namespace: testNS, Kind: v1alpha1.WorkloadDeployment, Name: fmt.Sprintf("api-%04d", i)}
		s.workloads = append(s.workloads, &workload{ref: ref, replicas: 2, labels: labels.Set{"app": "api"}, containers: []container{{name: "app"}}})
		s.hpas = append(s.hpas, &autoscaler{name: ref.Name, target: &ref, able: metav1.ConditionTrue, active: metav1.ConditionTrue,
			metrics: []metric{{resource: resources[0], targetType: targetUtilization}}})
		s.vpas = append(s.vpas, &vpa{name: ref.Name, target: &ref, mode: vpaRecreate, targets: map[string]amounts{}})
	}
	s.link()
	disruption := func(ctx context.Context, rv *review) error {
		s.selected = false
		return s.disruption(ctx, rv, "")
	}
	projections := func(ctx context.Context, rv *review) error { return s.projections(ctx, rv, "") }
	for name, tc := range map[string]struct {
		check func(context.Context, *review) error
		calls int
	}{
		"autoscaling": {s.autoscaling, before},
		"projections": {projections, before},
		"vertical":    {s.vertical, before},
		// It goes through the workloads twice: once to match the budgets.
		"disruption": {disruption, many + before},
	} {
		rv := &review{}
		if err := tc.check(&endingAfter{Context: t.Context(), left: tc.calls}, rv); !errors.Is(err, context.DeadlineExceeded) || len(rv.hits)+len(rv.notes) != before {
			t.Errorf("%s: %v, after %d workloads, want %d", name, err, len(rv.hits)+len(rv.notes), before)
		}
	}
	if err := disruption(&endingAfter{Context: t.Context(), left: before}, &review{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("matching the budgets: %v", err)
	}
}

// A short deadline is kept on workloads as large as the bounds admit.
func TestShortDeadline(t *testing.T) {
	limits := func(cpu string) (a amounts) {
		if err := json.Unmarshal(fmt.Appendf(nil, `{"cpu":%q,"memory":%q}`, cpu, cpu), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	s := &space{connector: "k", name: testNS, partial: map[[2]string]bool{}}
	w := &workload{replicas: 2}
	v := &vpa{name: "v", mode: vpaRecreate, targets: map[string]amounts{}}
	h := &autoscaler{name: "h", target: &w.ref}
	for i := range maxItems {
		name := fmt.Sprintf("c%d", i)
		w.containers = append(w.containers, container{name: name})
		v.policies = append(v.policies, vpaPolicy{ContainerName: name, MinAllowed: limits("2")})
		h.metrics = append(h.metrics, metric{resource: resources[1], container: "other", targetType: targetUtilization})
	}
	w.vpas = []*vpa{v}
	for i := range 600 {
		w.hpas = append(w.hpas, h)
		s.ranges = append(s.ranges, &limitRange{name: fmt.Sprintf("r%d", i), items: []limitItem{{Type: "Pod", Max: limits("1")}, {Type: "Container"}}})
		s.budgets = append(s.budgets, &budget{name: fmt.Sprintf("b%d", i), selector: labels.Everything(), field: fieldMaxUnavailable})
	}
	s.workloads = slices.Repeat([]*workload{w}, 200)
	for name, check := range map[string]func(context.Context, *review) error{
		"autoscaling": s.autoscaling, "vertical": s.vertical,
		"projections": func(ctx context.Context, rv *review) error { return s.projections(ctx, rv, "") },
		"disruption":  func(ctx context.Context, rv *review) error { return s.disruption(ctx, rv, "") },
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		done := make(chan error, 1)
		go func() {
			for {
				if err := check(ctx, &review{}); err != nil {
					done <- err
					return
				}
			}
		}()
		select {
		case err := <-done:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s = %v", name, err)
			}
		case <-time.After(20 * time.Second):
			t.Errorf("%s goes on past its deadline", name)
		}
		cancel()
	}
}

// The worst finding of each namespace stays within the API's bound.
func TestFindingsShared(t *testing.T) {
	in := func(ns string, i int, severity v1alpha1.PeakSeverity) v1alpha1.PeakFinding {
		f := none("p", fmt.Sprintf("api-%03d", i))
		f.ID, f.Severity = ns+f.ID, severity
		f.Object.Namespace = ns
		return f
	}
	all := make([]v1alpha1.PeakFinding, 0, 153)
	for i := range 150 {
		all = append(all, in("loud", i, v1alpha1.PeakTight))
	}
	all = append(all, in("quiet", 0, v1alpha1.PeakWatch), in("quiet", 1, v1alpha1.PeakWatch), in("still", 0, v1alpha1.PeakWatch))
	r := Result{Findings: slices.Clone(all)}
	r.count()
	r.bound(v1alpha1.MaxReviewResultBytes, nil)
	want := append(slices.Clone(all[:98]), all[150], all[152])
	if diff := cmp.Diff(want, r.Findings); diff != "" || r.Counts.FindingsOmitted != 53 {
		t.Errorf("%d omitted, findings (-want +got):\n%s", r.Counts.FindingsOmitted, diff)
	}
}
