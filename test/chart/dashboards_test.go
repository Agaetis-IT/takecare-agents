// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/agaetis-it/takecare-agents/internal/alerts"
	"github.com/agaetis-it/takecare-agents/internal/controller/intendant"
	"github.com/agaetis-it/takecare-agents/internal/controller/investigation"
	"github.com/agaetis-it/takecare-agents/internal/controller/kine"
	"github.com/agaetis-it/takecare-agents/internal/controller/mecano"
	"github.com/agaetis-it/takecare-agents/internal/controller/ranger"
	"github.com/agaetis-it/takecare-agents/internal/roleinfo"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

const (
	kindConfigMap      = "ConfigMap"
	dashboardsDir      = "files/dashboards"
	dashboardComponent = "dashboards"
	folderAnnotation   = "grafana_folder"
	datasourceVar      = "datasource"
	promType           = "prometheus"
	gwInstance         = "instance"
	gwReason           = "reason"
	rangerSource       = "internal/controller/ranger/alerts.go"
)

// The six views of the dashboards (fleet health, investigations, Kiné,
// Mécano, cost and tokens, guardrails), one file each.
var dashboardNames = []string{"cost", "fleet", "guardrails", "investigations", "kine", "mecano"}

// dashboard is the part of a dashboard's JSON the tests read.
type dashboard struct {
	UID        string `json:"uid"`
	Title      string `json:"title"`
	Editable   bool   `json:"editable"`
	Templating struct {
		List []struct {
			Name    string         `json:"name"`
			Type    string         `json:"type"`
			Query   string         `json:"query"`
			Current map[string]any `json:"current"`
		} `json:"list"`
	} `json:"templating"`
	Panels []panel `json:"panels"`
}

type panel struct {
	ID         int    `json:"id"`
	Type       string `json:"type"`
	Title      string `json:"title"`
	Datasource *struct {
		Type string `json:"type"`
		UID  string `json:"uid"`
	} `json:"datasource"`
	Targets []struct {
		Expr         string `json:"expr"`
		LegendFormat string `json:"legendFormat"`
		Datasource   *struct {
			UID string `json:"uid"`
		} `json:"datasource"`
	} `json:"targets"`
	Transformations []transformation `json:"transformations"`
}

// transformation is a panel's transformation, with the column names an
// organize transformation holds.
type transformation struct {
	ID      string `json:"id"`
	Options struct {
		ExcludeByName map[string]bool   `json:"excludeByName"`
		IndexByName   map[string]int    `json:"indexByName"`
		RenameByName  map[string]string `json:"renameByName"`
	} `json:"options"`
}

func readDashboards(t *testing.T) map[string]dashboard {
	t.Helper()
	dir := filepath.Join(repoRoot, "charts", releaseName, dashboardsDir)
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]dashboard{}
	for _, f := range files {
		raw, err := os.ReadFile(f) //nolint:gosec // the repository's own chart
		if err != nil {
			t.Fatal(err)
		}
		var d dashboard
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out[strings.TrimSuffix(filepath.Base(f), ".json")] = d
	}
	names := slices.Sorted(maps.Keys(out))
	if diff := cmp.Diff(dashboardNames, names); diff != "" {
		t.Fatalf("dashboards in %s (-want +got):\n%s", dashboardsDir, diff)
	}
	return out
}

// Each dashboard is read-only, has a stable uid of its own, and every
// panel queries the data source of its `datasource` variable.
func TestDashboardsShape(t *testing.T) {
	uids := map[string]string{}
	for name, d := range readDashboards(t) {
		t.Run(name, func(t *testing.T) {
			if d.UID != "takecare-"+name {
				t.Errorf("uid %q, want takecare-%s", d.UID, name)
			}
			if other, dup := uids[d.UID]; dup {
				t.Errorf("uid %q also used by %s", d.UID, other)
			}
			uids[d.UID] = name
			if d.Editable {
				t.Error("editable: Grafana stays read-only")
			}
			if !strings.HasPrefix(d.Title, "TakeCare / ") {
				t.Errorf("title %q is not under TakeCare /", d.Title)
			}
			var vars []string
			for _, v := range d.Templating.List {
				vars = append(vars, v.Name)
				if v.Name == datasourceVar && (v.Type != datasourceVar || v.Query != promType || len(v.Current) != 0) {
					t.Errorf("variable datasource: type %q query %q current %v, want a Prometheus data source variable with no current value", v.Type, v.Query, v.Current)
				}
			}
			if !slices.Equal(vars, []string{datasourceVar}) {
				t.Errorf("variables %v, want only datasource", vars)
			}
			ids := map[int]bool{}
			queries := 0
			for _, p := range d.Panels {
				if ids[p.ID] {
					t.Errorf("panel id %d used twice", p.ID)
				}
				ids[p.ID] = true
				if p.Type == "row" {
					continue
				}
				if p.Datasource == nil || p.Datasource.UID != "${datasource}" || p.Datasource.Type != promType {
					t.Errorf("panel %q: datasource %+v, want prometheus ${datasource}", p.Title, p.Datasource)
				}
				for _, tg := range p.Targets {
					if tg.Datasource == nil || tg.Datasource.UID != "${datasource}" {
						t.Errorf("panel %q: a target's datasource is not ${datasource}", p.Title)
					}
					if strings.TrimSpace(tg.Expr) == "" {
						t.Errorf("panel %q: a target has no expression", p.Title)
					}
					queries++
				}
			}
			if queries == 0 {
				t.Error("no query: the check of the metric names would bite on nothing")
			}
		})
	}
}

// series is a known metric: its labels.
type series map[string][]string

// recorder is a Registerer that keeps the name and labels of each metric
// registered, from its descriptions.
type recorder struct{ known series }

var descRE = regexp.MustCompile(`^Desc\{fqName: "([^"]+)", .*variableLabels: \{([^}]*)\}\}$`)

func (r *recorder) Register(c prometheus.Collector) error {
	ch := make(chan *prometheus.Desc, 16)
	go func() { c.Describe(ch); close(ch) }()
	for d := range ch {
		m := descRE.FindStringSubmatch(d.String())
		if m == nil {
			return fmt.Errorf("cannot read the description %s", d)
		}
		var labels []string
		if m[2] != "" {
			labels = strings.Split(m[2], ",")
		}
		r.known[m[1]] = labels
	}
	return nil
}

func (r *recorder) MustRegister(cs ...prometheus.Collector) {
	for _, c := range cs {
		if err := r.Register(c); err != nil {
			panic(err)
		}
	}
}

func (r *recorder) Unregister(prometheus.Collector) bool { return false }

// operatorMetrics registers every metric the operator exposes for the
// dashboards, through their own constructors, and returns their names and
// labels as registered.
func operatorMetrics(t *testing.T) series {
	t.Helper()
	r := &recorder{known: series{}}
	for _, register := range []func(prometheus.Registerer) error{
		func(reg prometheus.Registerer) error { _, err := runs.NewMetrics(reg); return err },
		func(reg prometheus.Registerer) error { _, err := alerts.NewMetrics(reg); return err },
		func(reg prometheus.Registerer) error { _, err := investigation.NewPhaseMetric(reg); return err },
		func(reg prometheus.Registerer) error { _, err := investigation.NewConfidenceMetric(reg); return err },
		func(reg prometheus.Registerer) error { _, err := investigation.NewDurationMetric(reg); return err },
		func(reg prometheus.Registerer) error { _, err := kine.NewReviewMetrics(reg); return err },
		func(reg prometheus.Registerer) error { _, err := mecano.NewMaintenanceMetrics(reg); return err },
		func(reg prometheus.Registerer) error { _, err := intendant.NewSurveyMetrics(reg); return err },
		func(reg prometheus.Registerer) error { _, err := ranger.NewAlertsMetric(reg); return err },
		func(reg prometheus.Registerer) error { _, err := usage.NewMetrics(reg); return err },
		func(reg prometheus.Registerer) error { return roleinfo.Register(reg, &roleinfo.Collector{}) },
	} {
		if err := register(r); err != nil {
			t.Fatal(err)
		}
	}
	// The names semconv holds are among them (#332's included).
	for _, name := range []string{semconv.MetricMaintenances, semconv.MetricFleetFindings, semconv.MetricProposals,
		semconv.MetricRoleInfo, semconv.MetricUsageTokens, semconv.MetricUsageCost} {
		if _, ok := r.known[name]; !ok {
			t.Errorf("semconv's %s is not registered by the constructors this test calls", name)
		}
	}
	return r.known
}

// gatewayMetrics are agentgateway's metrics the operator already reads,
// with the labels it reads them by (internal/usage, the Ranger's alerts),
// at the version pinned in hack/versions.env.
var gatewayMetrics = map[string]struct {
	labels []string
	source string
}{
	"agentgateway_gen_ai_client_token_usage": {append(gatewayRoute(), "gen_ai_operation_name", "gen_ai_system",
		"gen_ai_request_model", "gen_ai_response_model", "gen_ai_token_type"), "internal/usage/usage.go"},
	"agentgateway_requests_total":         {append(gatewayRoute(), "backend", "protocol", "method", "status", gwReason), rangerSource},
	"agentgateway_guardrail_checks_total": {[]string{gwInstance, "phase", "action"}, rangerSource},
}

// gatewayRoute is the labels that name a request's route on the gateway.
func gatewayRoute() []string {
	return []string{gwInstance, "gateway", "listener", "bind", "route", "route_rule"}
}

var (
	matcherRE  = regexp.MustCompile(`([A-Za-z_:][A-Za-z0-9_:]*)\s*\{([^}]*)\}`)
	labelRE    = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*(=~|!~|!=|=)\s*"[^"]*"\s*$`)
	groupingRE = regexp.MustCompile(`\b(by|without)\s*\(([^)]*)\)`)
	rangeRE    = regexp.MustCompile(`\[[^\]]*\]`)
	identRE    = regexp.MustCompile(`[A-Za-z_:][A-Za-z0-9_:]*\s*\(?`)
	legendRE   = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)
)

var (
	promqlKeywords  = []string{"by", "without", "and", "or", "unless", "on", "ignoring", "bool", "offset", "group_left", "group_right"}
	promqlFunctions = []string{"sum", "count", "max", "rate", "increase", "histogram_quantile", "vector"}
)

// selector is one metric named by an expression, with its matchers' labels.
type selector struct {
	name   string
	labels []string
}

// parseExpr reads the metrics, matcher labels and grouping labels of a
// PromQL expression of the dashboards. It knows only the forms they use;
// anything else (an unknown function, a bare matcher) is an error, so that
// a new form is read, not skipped.
func parseExpr(expr string) (sels []selector, grouping []string, err error) {
	e := rangeRE.ReplaceAllString(expr, "")
	byName := map[string]int{}
	for _, m := range matcherRE.FindAllStringSubmatch(e, -1) {
		var labels []string
		for part := range strings.SplitSeq(m[2], ",") {
			if strings.TrimSpace(part) == "" {
				continue
			}
			lm := labelRE.FindStringSubmatch(part)
			if lm == nil {
				return nil, nil, fmt.Errorf("cannot read the matcher %q", part)
			}
			labels = append(labels, lm[1])
		}
		byName[m[1]] = len(sels)
		sels = append(sels, selector{name: m[1], labels: labels})
	}
	e = matcherRE.ReplaceAllString(e, "$1")
	if strings.ContainsAny(e, "{}\"") {
		return nil, nil, fmt.Errorf("a matcher or a string outside a selector in %q", expr)
	}
	for _, g := range groupingRE.FindAllStringSubmatch(e, -1) {
		if g[1] == "without" {
			return nil, nil, fmt.Errorf("without in %q: name the labels kept", expr)
		}
		for l := range strings.SplitSeq(g[2], ",") {
			grouping = append(grouping, strings.TrimSpace(l))
		}
	}
	e = groupingRE.ReplaceAllString(e, "")
	for _, tok := range identRE.FindAllString(e, -1) {
		if fn, ok := strings.CutSuffix(tok, "("); ok {
			if fn = strings.TrimSpace(fn); !slices.Contains(promqlFunctions, fn) {
				return nil, nil, fmt.Errorf("function %s in %q: not one the check knows", fn, expr)
			}
			continue
		}
		tok = strings.TrimSpace(tok)
		if slices.Contains(promqlKeywords, tok) {
			continue
		}
		if _, seen := byName[tok]; !seen {
			byName[tok] = len(sels)
			sels = append(sels, selector{name: tok})
		}
	}
	return sels, grouping, nil
}

// lookup returns the labels of a known metric, a histogram's series
// included (_bucket with le, _sum, _count).
func lookup(known series, name string) ([]string, bool) {
	if l, ok := known[name]; ok {
		return l, true
	}
	for _, sfx := range []string{"_bucket", "_sum", "_count"} {
		if base, ok := strings.CutSuffix(name, sfx); ok {
			if l, ok := known[base]; ok {
				if sfx == "_bucket" {
					return append(slices.Clone(l), "le"), true
				}
				return l, true
			}
		}
	}
	return nil, false
}

// Every PromQL expression of the dashboards names only metrics the
// operator registers (read from its own constructors, semconv's names
// among them) or the gateway's metrics the operator already reads, and
// only their labels, in its matchers, groupings and legends.
func TestDashboardsNameKnownMetrics(t *testing.T) {
	known := operatorMetrics(t)
	for name, g := range gatewayMetrics {
		src, err := os.ReadFile(filepath.Join(repoRoot, g.source)) //nolint:gosec // the repository's own source
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), name) {
			t.Errorf("%s is not read in %s any more: the gateway list is stale", name, g.source)
		}
		known[name] = g.labels
	}
	used := map[string]bool{}
	for board, d := range readDashboards(t) {
		for _, p := range d.Panels {
			var kept []string
			for _, tg := range p.Targets {
				where := fmt.Sprintf("%s, panel %q: %s", board, p.Title, tg.Expr)
				sels, grouping, err := parseExpr(tg.Expr)
				if err != nil {
					t.Errorf("%s: %v", where, err)
					continue
				}
				if len(sels) == 0 {
					t.Errorf("%s: no metric found", where)
				}
				var all []string
				for _, s := range sels {
					labels, ok := lookup(known, s.name)
					if !ok {
						t.Errorf("%s: unknown metric %s", where, s.name)
						continue
					}
					used[s.name] = true
					all = append(all, labels...)
					for _, l := range s.labels {
						if !slices.Contains(labels, l) {
							t.Errorf("%s: %s has no label %s (labels %v)", where, s.name, l, labels)
						}
					}
				}
				for _, l := range grouping {
					if !slices.Contains(all, l) {
						t.Errorf("%s: grouping by %s, a label none of its metrics has", where, l)
					}
				}
				kept = append(kept, grouping...)
				for _, m := range legendRE.FindAllStringSubmatch(tg.LegendFormat, -1) {
					if !slices.Contains(grouping, m[1]) {
						t.Errorf("%s: legend {{%s}} is not a label the query keeps (%v)", where, m[1], grouping)
					}
				}
			}
			for _, c := range columnsNotKept(p, kept) {
				t.Errorf("%s, panel %q: the table names the column %s, a label none of its queries keeps (%v)", board, p.Title, c, kept)
			}
		}
	}
	// The check bites: names that exist nowhere are refused, the role
	// kind's old label name on takecare_role_info included.
	for _, bad := range []string{`sum(rate(takecare_runs_totl[5m]))`, `sum by (nope) (takecare_role_info)`, `takecare_role_info{kine="x"}`,
		`max by (kind, name) (takecare_role_info)`, `sum by (kind) (takecare_usage_tokens_total)`} {
		sels, grouping, err := parseExpr(bad)
		if err != nil {
			continue
		}
		refused := false
		for _, s := range sels {
			labels, ok := lookup(known, s.name)
			if !ok {
				refused = true
				continue
			}
			for _, l := range append(s.labels, grouping...) {
				if !slices.Contains(labels, l) {
					refused = true
				}
			}
		}
		if !refused {
			t.Errorf("the check accepts %q", bad)
		}
	}
	if len(used) < 15 {
		t.Errorf("only %d metrics used across the six dashboards: the parse reads too little", len(used))
	}
}

// columnsNotKept returns the columns a panel's organize transformations
// name that are neither one of Grafana's own fields (Time, Value, Value #A)
// nor a label its queries keep, sorted.
func columnsNotKept(p panel, kept []string) []string {
	var out []string
	for _, tr := range p.Transformations {
		if tr.ID != "organize" {
			continue
		}
		names := slices.Collect(maps.Keys(tr.Options.ExcludeByName))
		names = slices.AppendSeq(names, maps.Keys(tr.Options.IndexByName))
		names = slices.AppendSeq(names, maps.Keys(tr.Options.RenameByName))
		for _, n := range names {
			if n == "Time" || n == "Value" || strings.HasPrefix(n, "Value #") || slices.Contains(kept, n) || slices.Contains(out, n) {
				continue
			}
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// The column check bites: a table ordered by the role kind's old label
// name is refused.
func TestDashboardsColumnsNotKept(t *testing.T) {
	const role, name, kind = "role", "name", "kind"
	p := panel{Transformations: []transformation{{ID: "organize"}}}
	p.Transformations[0].Options.ExcludeByName = map[string]bool{"Time": true, "Value": true}
	p.Transformations[0].Options.IndexByName = map[string]int{kind: 0, name: 1, "Value #A": 2}
	kept := []string{role, name}
	if diff := cmp.Diff([]string{kind}, columnsNotKept(p, kept)); diff != "" {
		t.Errorf("columns not kept (-want +got):\n%s", diff)
	}
	p.Transformations[0].Options.IndexByName = map[string]int{role: 0, name: 1}
	if got := columnsNotKept(p, kept); len(got) != 0 {
		t.Errorf("columns not kept %v, want none", got)
	}
}

func TestDashboardsParseExpr(t *testing.T) {
	for _, tc := range []struct {
		expr     string
		sels     []selector
		grouping []string
		bad      bool
	}{
		{expr: `histogram_quantile(0.9, sum by (le, role) (rate(takecare_investigation_duration_seconds_bucket[$__rate_interval])))`,
			sels: []selector{{name: "takecare_investigation_duration_seconds_bucket"}}, grouping: []string{"le", "role"}},
		{expr: `sum by (route, reason) (rate(agentgateway_requests_total{reason=~"Guardrail|RateLimit"}[5m]))`,
			sels: []selector{{name: "agentgateway_requests_total", labels: []string{gwReason}}}, grouping: []string{"route", gwReason}},
		{expr: `count(takecare_role_info{ready!="true"}) or vector(0)`,
			sels: []selector{{name: "takecare_role_info", labels: []string{"ready"}}}},
		{expr: `a / b`, sels: []selector{{name: "a"}, {name: "b"}}},
		{expr: `topk(3, takecare_role_info)`, bad: true},
		{expr: `sum without (name) (takecare_role_info)`, bad: true},
		{expr: `{__name__="x"}`, bad: true},
	} {
		sels, grouping, err := parseExpr(tc.expr)
		if tc.bad {
			if err == nil {
				t.Errorf("%s: accepted, want an error", tc.expr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.expr, err)
			continue
		}
		if diff := cmp.Diff(tc.sels, sels, cmp.AllowUnexported(selector{})); diff != "" {
			t.Errorf("%s: selectors (-want +got):\n%s", tc.expr, diff)
		}
		if diff := cmp.Diff(tc.grouping, grouping); diff != "" {
			t.Errorf("%s: grouping (-want +got):\n%s", tc.expr, diff)
		}
	}
}

func dashboardConfigMaps(objs []*unstructured.Unstructured) map[string]*unstructured.Unstructured {
	out := map[string]*unstructured.Unstructured{}
	for _, o := range ofKind(objs, kindConfigMap) {
		if o.GetLabels()["app.kubernetes.io/component"] == dashboardComponent {
			out[o.GetName()] = o
		}
	}
	return out
}

// Off by default (the prod profile leaves the default): nothing is
// rendered.
func TestDashboardsOffByDefault(t *testing.T) {
	if cms := dashboardConfigMaps(render(t, releaseName, prodArgs()...)); len(cms) != 0 {
		t.Errorf("%d dashboard ConfigMaps rendered, want none", len(cms))
	}
}

// One ConfigMap per dashboard, in the release namespace, with the labels
// and folder asked for, holding the file's dashboard; a data source set is
// the current value of the datasource variable.
func TestDashboardsRendered(t *testing.T) {
	files := readDashboards(t)
	for _, tc := range []struct {
		name                      string
		sets                      []string
		labels                    map[string]string
		folder, source, namespace string
	}{
		{name: "defaults", sets: []string{flagSet, "dashboards.enabled=true"}, labels: map[string]string{"grafana_dashboard": "1"}},
		{name: "set", sets: []string{flagSet, "dashboards.enabled=true", flagSet, "dashboards.labels.grafana_dashboard=null",
			flagSet, "dashboards.labels.team=sre", flagSet, "dashboards.folder=Staff", flagSet, "dashboards.datasource=prom-main",
			flagSet, "dashboards.namespace=monitoring"},
			labels: map[string]string{"team": "sre"}, folder: "Staff", source: "prom-main", namespace: "monitoring"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cms := dashboardConfigMaps(render(t, releaseName, append(prodArgs(), tc.sets...)...))
			if len(cms) != len(dashboardNames) {
				t.Fatalf("%d dashboard ConfigMaps, want %d", len(cms), len(dashboardNames))
			}
			for _, name := range dashboardNames {
				cm := cms["takecare-dashboard-"+name]
				if cm == nil {
					t.Errorf("no ConfigMap takecare-dashboard-%s", name)
					continue
				}
				ns := tc.namespace
				if ns == "" {
					ns = releaseNamespace
				}
				if cm.GetNamespace() != ns {
					t.Errorf("%s: namespace %q, want %q", cm.GetName(), cm.GetNamespace(), ns)
				}
				for k, v := range tc.labels {
					if cm.GetLabels()[k] != v {
						t.Errorf("%s: label %s=%q, want %q", cm.GetName(), k, cm.GetLabels()[k], v)
					}
				}
				if _, left := cm.GetLabels()["grafana_dashboard"]; left && tc.labels["grafana_dashboard"] == "" {
					t.Errorf("%s: the default label stays after it was unset", cm.GetName())
				}
				if got := cm.GetAnnotations()[folderAnnotation]; got != tc.folder {
					t.Errorf("%s: folder %q, want %q", cm.GetName(), got, tc.folder)
				}
				data, _, _ := unstructured.NestedStringMap(cm.Object, "data")
				if len(data) != 1 {
					t.Errorf("%s: %d keys, want one dashboard", cm.GetName(), len(data))
				}
				var got dashboard
				if err := json.Unmarshal([]byte(data[name+".json"]), &got); err != nil {
					t.Errorf("%s: %s.json: %v", cm.GetName(), name, err)
					continue
				}
				want := files[name]
				if got.UID != want.UID || len(got.Panels) != len(want.Panels) {
					t.Errorf("%s: uid %q with %d panels, want the file's %q with %d", cm.GetName(), got.UID, len(got.Panels), want.UID, len(want.Panels))
				}
				for _, v := range got.Templating.List {
					if v.Name != datasourceVar {
						continue
					}
					if tc.source == "" && len(v.Current) != 0 {
						t.Errorf("%s: datasource preselected (%v) with none set", cm.GetName(), v.Current)
					}
					if tc.source != "" && (v.Current["value"] != tc.source || v.Current["text"] != tc.source) {
						t.Errorf("%s: datasource current %v, want %q", cm.GetName(), v.Current, tc.source)
					}
				}
			}
		})
	}
}
