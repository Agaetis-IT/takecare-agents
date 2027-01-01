// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/cel-go/cel"
	gocmp "github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/callrule"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const (
	labelNode  = "node"
	labelRange = "pod_cidr"
)

var catalog = []collect.QueryID{
	collect.QueryCPU, collect.QueryCPUByContainer, collect.QueryMemory, collect.QueryReplicas, collect.QueryThrottled, collect.QueryOOMKilled,
	collect.QueryRequests, collect.QueryLimits, collect.QueryAtMaximum, collect.QueryQuotas, collect.QueryPending, collect.QuerySamples,
	collect.QueryNodeAllocatable, collect.QueryNodeRequested, collect.QueryNodePods, collect.QueryNodeTaints, collect.QueryNodeRanges, collect.QueryNodeAutoscaler,
}

func clusterWide(id collect.QueryID) bool {
	return slices.Contains([]collect.QueryID{collect.QueryNodeAllocatable, collect.QueryNodeRequested, collect.QueryNodePods, collect.QueryNodeTaints, collect.QueryNodeRanges, collect.QueryNodeAutoscaler}, id)
}

var instant = time.Date(2026, 12, 31, 22, 0, 0, 0, time.UTC)

func queryArgs(t *testing.T, id collect.QueryID, ns string, window time.Duration) map[string]any {
	t.Helper()
	if clusterWide(id) {
		ns = ""
	}
	args, err := collect.QueryArgs(id, ns, window, instant)
	if err != nil {
		t.Fatal(err)
	}
	return args
}

func scopeRule(t *testing.T, namespaces ...string) *callrule.Rule {
	t.Helper()
	r, err := collect.CallRule(namespaces)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The exact text of every query, on a window of 15 hours.
func TestQueriesGolden(t *testing.T) {
	var out strings.Builder
	for _, id := range catalog {
		fmt.Fprintf(&out, "# %s\n%s\n", id, queryArgs(t, id, shop, 15*time.Hour)["query"])
	}
	golden.Assert(t, "queries.promql", []byte(out.String()))
}

var autoscalerNames = regexp.MustCompile(`^max by \([a-z_, ]+\) \(\{__name__=~"cluster_autoscaler_\([a-z_]+(\|[a-z_]+)*\)"\}\)$`)

// A cluster-wide query answers by node, or by the cluster autoscaler's own
// labels: no namespace, workload or pod outside the scope is in a row.
func TestClusterWideQueriesNameNoObject(t *testing.T) {
	outer := regexp.MustCompile(`^(?:max|sum|count) by \(([a-z_, ]+)\) \(`)
	for _, id := range catalog {
		if !clusterWide(id) {
			continue
		}
		q := queryArgs(t, id, "", time.Hour)["query"].(string)
		by := outer.FindStringSubmatch(q)
		if by == nil {
			t.Errorf("%s does not say what it answers by: %s", id, q)
			continue
		}
		for l := range strings.SplitSeq(by[1], ", ") {
			if !slices.Contains([]string{labelNode, "resource", "host_network", labelRange, "__name__", "direction", "state", "node_group"}, l) {
				t.Errorf("%s answers by %s", id, l)
			}
		}
	}
}

// Every series a scoped query reads has a selector: a bare name would read
// every namespace, which the rule cannot see.
func TestQueriesAreScoped(t *testing.T) {
	name := regexp.MustCompile(`\b(kube|container)_[a-z_]+(.)`)
	for _, id := range catalog {
		q := queryArgs(t, id, shop, time.Hour)["query"].(string)
		found := name.FindAllStringSubmatch(q, -1)
		if id == collect.QueryNodeAutoscaler {
			// Its one selector is on the names themselves, each written out.
			if len(found) != 0 || !autoscalerNames.MatchString(q) {
				t.Errorf("%s reads other series than the autoscaler's, by name: %s", id, q)
			}
			continue
		}
		if len(found) == 0 {
			t.Errorf("%s reads no series", id)
		}
		for _, m := range found {
			if m[2] != "{" {
				t.Errorf("%s reads %s with no selector", id, m[0])
			}
		}
	}
}

func TestQueryArgs(t *testing.T) {
	args := queryArgs(t, collect.QuerySamples, shop, 48*time.Hour)
	want := map[string]any{"time": "2026-12-31T22:00:00Z", "limit": "500", "timeout": "30s",
		"query": `sum by (namespace) (count_over_time(kube_pod_container_resource_requests{namespace="shop"}[2880m]))`}
	if diff := gocmp.Diff(want, args); diff != "" {
		t.Errorf("arguments (-want +got):\n%s", diff)
	}
	for window, steps := range map[time.Duration]string{time.Minute: "[1m:1m]", 48 * time.Hour: "[2880m:1m]", 48*time.Hour + time.Minute: "[2881m:5m]", 7 * 24 * time.Hour: "[10080m:5m]"} {
		if q := queryArgs(t, collect.QueryCPU, shop, window)["query"].(string); !strings.HasSuffix(q, steps+")") {
			t.Errorf("a window of %s: %s", window, q)
		}
	}
	for name, tc := range map[string]struct {
		id     collect.QueryID
		ns     string
		window time.Duration
	}{
		"an unknown query":              {"Q-NONE", shop, time.Hour},
		"no namespace":                  {collect.QueryCPU, "", time.Hour},
		"a namespace that is not one":   {collect.QueryCPU, `shop"} or up{x="`, time.Hour},
		"a namespace on every node":     {collect.QueryNodeRequested, shop, time.Hour},
		"no window":                     {collect.QueryCPU, shop, 0},
		"a window past seven days":      {collect.QueryCPU, shop, 7*24*time.Hour + time.Minute},
		"a window with a part of a one": {collect.QueryCPU, shop, 90 * time.Second},
	} {
		if args, err := collect.QueryArgs(tc.id, tc.ns, tc.window, instant); err == nil {
			t.Errorf("%s: %v", name, args)
		}
	}
}

// queryCase is one row of internal/mcp/testdata/query-args.json, the table
// of the Coach's metrics route for the scope shop and payments. Args is
// the JSON text as a caller writes it: a repeated key or an escape would
// not survive decoding.
type queryCase struct {
	Name string `json:"name"`
	Args string `json:"args"`
	Want bool   `json:"want"`
}

const (
	payments    = "payments"
	elsewhere   = "elsewhere"
	rangeTool   = "execute_range_query"
	anotherTool = "another tool"
	toolsCall   = "tools/call"
	methodName  = "methodName"
	// cancelledNote is spelled as the protocol does.
	cancelledNote = "notifications/cancelled" //nolint:misspell // as above
)

var tableScope = []string{shop, payments}

var tablePath = filepath.Join("..", "..", "mcp", "testdata", "query-args.json")

// buildTable writes the table: every query of the catalog, then one
// admitted call changed in one place each time.
func buildTable(t *testing.T) []byte {
	t.Helper()
	var cases []queryCase
	text := func(args map[string]any) string {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(args); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(b.String())
	}
	raw := func(want bool, name, args string) { cases = append(cases, queryCase{name, args, want}) }
	for _, id := range catalog {
		for _, ns := range tableScope {
			if clusterWide(id) && ns != shop {
				continue
			}
			raw(true, string(id)+" on "+ns, text(queryArgs(t, id, ns, 15*time.Hour)))
		}
		if !clusterWide(id) {
			raw(false, string(id)+" on another namespace", text(queryArgs(t, id, "billing", 15*time.Hour)))
		}
	}

	base := queryArgs(t, collect.QuerySamples, shop, 15*time.Hour)
	q, _ := base["query"].(string)
	with := func(want bool, name, key string, value any) {
		args := map[string]any{key: value}
		for k, v := range base {
			if k != key {
				args[k] = v
			}
		}
		raw(want, name, text(args))
	}
	query := func(want bool, name, from, to string) {
		changed := strings.ReplaceAll(q, from, to)
		if changed == q {
			t.Fatalf("%s changes nothing", name)
		}
		with(want, name, "query", changed)
	}
	canaries, err := scopeRule(t, tableScope...).Canaries(base, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw(false, "the canary on the query", text(canaries[0]))
	raw(false, "the canary on the arguments", text(canaries[1]))

	for _, k := range []string{"prometheus_url", "org_id", "unlimited", "stats", "lookback_delta", "start", "end", "step"} {
		with(false, "the key "+k, k, "1")
	}
	for _, k := range []string{"query", "time", "limit", "timeout"} {
		args := map[string]any{}
		for key, v := range base {
			if key != k {
				args[key] = v
			}
		}
		raw(false, "no "+k, text(args))
		with(false, "a null "+k, k, nil)
		with(false, "an empty "+k, k, "")
		with(false, "a list for "+k, k, []any{base[k]})
		with(false, "an object for "+k, k, map[string]any{k: base[k]})
	}
	for v, want := range map[string]bool{"1": true, "2000": true, "0": false, "2001": false, "0500": false, "-1": false, "1e3": false, " 500": false, "500\n": false} {
		with(want, fmt.Sprintf("limit %q", v), "limit", v)
	}
	with(false, "a limit that is a number", "limit", 500)
	for v, want := range map[string]bool{"1s": true, "30s": true, "0s": false, "31s": false, "30": false, "1m": false, "30s1h": false, "30s\n": false} {
		with(want, fmt.Sprintf("timeout %q", v), "timeout", v)
	}
	for v, want := range map[string]bool{"1798754400": true, "2026-12-31T22:00:00Z": true, "now": false, "2026-12-31": false, "2026-12-31T22:00:00Z\n": false, "17987544001": false, "2026-12-31T22:00:00+01:00": false} {
		with(want, fmt.Sprintf("time %q", v), "time", v)
	}
	with(false, "a time that is a number", "time", 1798754400)

	query(true, "the longest window", "900m", "10080m")
	query(false, "a window past seven days", "900m", "10081m")
	query(false, "a window in hours", "900m", "15h")
	query(false, "no window", "[900m]", "")
	with(false, "a free query on the scope", "query", `kube_secret_info{namespace="shop"}`)
	query(false, "another series", "kube_pod_container_resource_requests", "kube_secret_info")
	query(false, "every namespace by a pattern", `namespace="shop"`, `namespace=~"shop"`)
	query(false, "every namespace but one", `namespace="shop"`, `namespace!="shop"`)
	query(false, "no namespace", `namespace="shop"`, ``)
	query(false, "a namespace that starts as one of the scope", "shop", "shop-x")
	query(false, "a namespace that ends as one of the scope", "shop", "x-shop")
	query(false, "both namespaces in one", "shop", "shop|payments")
	query(false, "a namespace in capitals", `"shop"`, `"SHOP"`)
	query(false, "a value that ends its quotes", "shop", `shop"} or up{namespace="shop`)
	query(false, "a value with an escaped quote", "shop", `shop\"`)
	query(false, "a second matcher", `namespace="shop"`, `namespace="shop",pod=~".+"`)
	query(false, "another namespace beside", `namespace="shop"`, `namespace="shop",namespace="billing"`)
	with(false, "a query after an admitted one", "query", q+" or up")
	with(false, "a query before an admitted one", "query", "up or "+q)
	with(false, "a line after an admitted one", "query", q+"\nor up")
	with(false, "a line break at the end", "query", q+"\n")
	with(false, "a comment at the end", "query", q+" # x")
	with(false, "a space at the end", "query", q+" ")
	with(false, "an admitted query twice", "query", q+q)
	with(false, "two admitted queries", "query", q+" or "+q)
	with(false, "a cluster-wide query with more", "query", queryArgs(t, collect.QueryNodeAllocatable, "", time.Hour)["query"].(string)+" or up")
	with(false, "a cluster-wide query in the scope's words", "query", `sum by (node, resource) (kube_node_status_allocatable{namespace="shop"})`)
	// Each cluster-wide shape, changed to say more than it does.
	wider := func(name string, id collect.QueryID, from, to string) {
		q := queryArgs(t, id, "", time.Hour)["query"].(string)
		if strings.Count(q, from) == 0 {
			t.Fatalf("%s changes nothing", name)
		}
		with(false, name, "query", strings.Replace(q, from, to, 1))
	}
	wider("the pods of a node by name", collect.QueryNodePods, "by (node, host_network)", "by (node, host_network, namespace, pod)")
	wider("the pods of a node, one series each", collect.QueryNodePods, "count by (node, host_network)", "max by (namespace, pod, node)")
	wider("the pods in every phase", collect.QueryNodePods, "Running|Pending", ".*")
	wider("the pods of a node that does not exist", collect.QueryNodePods, ` and on (node) kube_node_info{node!=""}`, "")
	wider("the requests of a node that does not exist", collect.QueryNodeRequested, ` and on (node) kube_node_info{node!=""}`, "")
	wider("the requests of a node by pod", collect.QueryNodeRequested, "sum by (node, resource)", "sum by (namespace, pod, node, resource)")
	wider("the requests of every init container", collect.QueryNodeRequested, `restart_policy="Always"`, `restart_policy=~".*"`)
	wider("the init containers' information", collect.QueryNodeRequested, "kube_pod_init_container_resource_requests", "kube_pod_init_container_info")
	wider("the taints by their key and value", collect.QueryNodeTaints, "max by (node)", "max by (node, key, value)")
	wider("the taints of every effect", collect.QueryNodeTaints, "NoSchedule|NoExecute", ".*")
	wider("the taints whole", collect.QueryNodeTaints, "max by (node) ", "")
	wider("the nodes' addresses", collect.QueryNodeRanges, "by (node, pod_cidr)", "by (node, internal_ip)")
	wider("the nodes' information whole", collect.QueryNodeRanges, "max by (node, pod_cidr) ", "")
	wider("every series of the autoscaler", collect.QueryNodeAutoscaler, "cluster_autoscaler_(", "cluster_autoscaler_.*|(")
	wider("every series by its name", collect.QueryNodeAutoscaler, "cluster_autoscaler_(", ".*(")
	wider("another series beside the autoscaler's", collect.QueryNodeAutoscaler, "node_group_target_count", "node_group_target_count|unschedulable_pods_count")
	wider("the autoscaler's series with the scrape's labels", collect.QueryNodeAutoscaler, "max by (__name__, direction, state, node_group) ", "")
	wider("the autoscaler's series by pod", collect.QueryNodeAutoscaler, "node_group)", "node_group, pod)")
	with(false, "one selector of two outside the scope", "query", strings.Replace(queryArgs(t, collect.QueryQuotas, shop, time.Hour)["query"].(string), `"shop", type="hard"`, `"billing", type="hard"`, 1))
	with(false, "a very long query", "query", strings.Repeat("a", 100_000))

	// What only the JSON text shows. The gateway parses it once and sends
	// on what it judged, where the last of a repeated key counts.
	admitted := text(base)
	open := strings.TrimSuffix(admitted, "}")
	raw(false, "a key repeated, the last one refused", open+`,"query":"up"}`)
	raw(true, "a key repeated, the last one admitted", `{"query":"up",`+admitted[1:])
	raw(false, "a refused key written with an escape", open+`,"prometheus\u005furl":"http://x"}`)
	raw(true, "an admitted key written with an escape", strings.Replace(admitted, `"limit"`, `"li\u006dit"`, 1))
	raw(true, "a namespace written with an escape", strings.Replace(admitted, "shop", `\u0073hop`, 1))
	raw(false, "another namespace written with an escape", strings.Replace(admitted, "shop", `\u0062illing`, 1))
	raw(false, "a namespace with a look-alike letter", strings.Replace(admitted, "shop", `sh\u043ep`, 1))
	raw(false, "a namespace with a null character", strings.Replace(admitted, "shop", `shop\u0000`, 1))
	raw(false, "a key with a null character", open+`,"query\u0000":"up"}`)
	raw(false, "a key in capitals", strings.Replace(admitted, `"limit"`, `"Limit"`, 1))
	raw(false, "arguments nested in one", `{"query":`+admitted+`}`)
	raw(false, "a deep value", open+`,"stats":`+strings.Repeat("[", 60)+strings.Repeat("]", 60)+`}`)
	raw(false, "no argument", "{}")

	slices.SortStableFunc(cases, func(a, b queryCase) int { return strings.Compare(a.Name, b.Name) })
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cases); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func readTable(t *testing.T) []queryCase {
	t.Helper()
	b, err := os.ReadFile(tablePath) //nolint:gosec // the test's own table
	if err != nil {
		t.Fatal(err)
	}
	var cases []queryCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	yes := 0
	for _, c := range cases {
		if c.Want {
			yes++
		}
	}
	if yes < 26 || len(cases)-yes < 80 {
		t.Fatalf("the table holds %d admitted cases of %d", yes, len(cases))
	}
	return cases
}

// The table on disk, which the chart smoke reads, is what the catalog
// gives (-update writes it).
func TestQueryTable(t *testing.T) {
	golden.Assert(t, filepath.Join("..", tablePath), buildTable(t))
}

// gate evaluates the route's whole expression, as rendered, with cel-go;
// an error is a refusal, as the gateway answers one.
func gate(t *testing.T, r *callrule.Rule) func(method string, request map[string]any) bool {
	t.Helper()
	return compiled(t, routes.CallsExpression(r.CEL()))
}

func evaluate(t *testing.T, expression, method string, request map[string]any) bool {
	t.Helper()
	return compiled(t, expression)(method, request)
}

func compiled(t *testing.T, expression string) func(method string, request map[string]any) bool {
	t.Helper()
	env, err := cel.NewEnv(cel.Variable("mcp", cel.DynType), cel.Variable("request", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(expression)
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	return func(method string, request map[string]any) bool {
		out, _, err := prg.Eval(map[string]any{"mcp": request, "request": map[string]any{"method": method}})
		return err == nil && out.Value() == true
	}
}

func toolCall(tool string, args any) map[string]any {
	return map[string]any{methodName: toolsCall, "tool": map[string]any{"name": tool, "arguments": args}}
}

func metricsEndpoint(r *callrule.Rule) mcp.Endpoint {
	return mcp.Endpoint{
		Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics}, Coach: true, CoachQueries: r,
		StateTools: map[string]bool{collect.QueryTool: true, rangeTool: true, mcp.RulesTool: true},
	}
}

// The operator's client and the gateway's rule give the table's answer.
func TestQueryTableClientAndRule(t *testing.T) {
	r := scopeRule(t, tableScope...)
	ep, admits := metricsEndpoint(r), gate(t, r)
	for _, tc := range readTable(t) {
		var args map[string]any
		if err := json.Unmarshal([]byte(tc.Args), &args); err != nil {
			t.Fatalf("%s: %v", tc.Name, err)
		}
		if got := ep.Allowed(collect.QueryTool, args); got != tc.Want {
			t.Errorf("%s: the client admits it: %t", tc.Name, got)
		}
		if got := admits("POST", toolCall(collect.QueryTool, args)); got != tc.Want {
			t.Errorf("%s: the rule admits it: %t", tc.Name, got)
		}
	}
}

// Each clause of the rule refuses something the others admit: without it,
// a case that must be refused passes.
func TestEveryClauseBites(t *testing.T) {
	r := scopeRule(t, tableScope...)
	whole := routes.CallsExpression(r.CEL())
	good := queryArgs(t, collect.QueryCPU, shop, time.Hour)
	requests := map[string]map[string]any{
		anotherTool:          toolCall(rangeTool, good),
		"an unread call":     {methodName: toolsCall},
		"an unknown method":  {methodName: "resources/read"},
		"an unreadable body": {},
	}
	for _, tc := range readTable(t) {
		var args map[string]any
		if err := json.Unmarshal([]byte(tc.Args), &args); err != nil {
			t.Fatal(err)
		}
		if !tc.Want {
			requests[tc.Name] = toolCall(collect.QueryTool, args)
		}
	}
	for name, req := range requests {
		if evaluate(t, whole, "POST", req) {
			t.Fatalf("%s passes the whole rule", name)
		}
	}
	const args = "mcp.tool.arguments"
	for clause, passes := range map[string]string{
		`(request.method in ["GET", "DELETE"] || has(mcp.methodName))`:                                                 "an unreadable body",
		`mcp.tool.name == "execute_query"`:                                                                             anotherTool,
		args + `.all(k, k in ["query", "limit", "time", "timeout"])`:                                                   "the canary on the arguments",
		`mcp.methodName in ["initialize", "notifications/initialized", "` + cancelledNote + `", "ping", "tools/list"]`: "an unread call",
		matcher(t, whole, "limit", 0):                                                                                  `limit "2001"`,
		matcher(t, whole, "time", 0):                                                                                   `time "now"`,
		matcher(t, whole, "timeout", 0):                                                                                `timeout "31s"`,
		matcher(t, whole, "query", 0):                                                                                  "the canary on the query",
		matcher(t, whole, "query", 1):                                                                                  "Q-CPU on another namespace",
		matcher(t, whole, "query", 2):                                                                                  "a free query on the scope",
	} {
		if strings.Count(whole, clause) != 1 {
			t.Fatalf("the rule holds %.80q %d times", clause, strings.Count(whole, clause))
		}
		req, ok := requests[passes]
		if !ok {
			t.Fatalf("no case %q", passes)
		}
		without := strings.Replace(whole, clause, "true", 1)
		if !evaluate(t, without, "POST", req) {
			t.Errorf("without %.80q, %q is still refused: no case shows the clause", clause, passes)
		}
	}
}

// matcher is the nth clause on an argument's pattern, as rendered.
func matcher(t *testing.T, rule, key string, n int) string {
	t.Helper()
	found := regexp.MustCompile(`mcp\.tool\.arguments\.`+key+`\.matches\(r'[^']*'\)`).FindAllString(rule, -1)
	if n >= len(found) {
		t.Fatalf("%d clauses on %s", len(found), key)
	}
	return found[n]
}

// Around the arguments: another tool, another method, another endpoint.
func TestQueryRouteOnly(t *testing.T) {
	r := scopeRule(t, tableScope...)
	good := queryArgs(t, collect.QueryCPU, shop, time.Hour)
	admits := gate(t, r)
	for _, tool := range []string{rangeTool, mcp.RulesTool, "EXECUTE_QUERY", "execute_query ", ""} {
		if admits("POST", toolCall(tool, good)) || metricsEndpoint(r).Allowed(tool, good) {
			t.Errorf("the tool %q is admitted", tool)
		}
	}
	for method, want := range map[string]bool{"initialize": true, "notifications/initialized": true, cancelledNote: true, "ping": true, "tools/list": true,
		toolsCall: false, "resources/list": false, "resources/read": false, "prompts/get": false, "completion/complete": false, "logging/setLevel": false, "": false} {
		if got := admits("POST", map[string]any{methodName: method}); got != want {
			t.Errorf("the method %q with no tool: %t", method, got)
		}
	}
	// A session's stream and its end; a body the gateway could not read.
	if !admits("GET", map[string]any{}) || !admits("DELETE", map[string]any{}) || admits("POST", map[string]any{}) {
		t.Error("the requests without a message")
	}

	other := metricsEndpoint(nil)
	other.Coach = false
	cluster := metricsEndpoint(r)
	cluster.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}
	unclassed := metricsEndpoint(r)
	unclassed.StateTools = nil
	unmarked := metricsEndpoint(r)
	unmarked.Coach = false
	narrow := metricsEndpoint(scopeRule(t, payments))
	noRule := metricsEndpoint(nil)
	for name, ep := range map[string]mcp.Endpoint{"another role's": other, "a cluster connector's": cluster, "a tool not classed state": unclassed,
		"not the Coach's": unmarked, "another scope": narrow, "no rule": noRule, "the collector's": {Collector: true, Types: other.Types, StateTools: other.StateTools}} {
		if ep.Allowed(collect.QueryTool, good) {
			t.Errorf("admitted on an endpoint that is %s", name)
		}
	}
	if !metricsEndpoint(r).Allowed(collect.QueryTool, good) {
		t.Error("refused on the Coach's metrics route")
	}
	if metricsEndpoint(r).Allowed("resources_list", map[string]any{"apiVersion": "v1", "kind": "LimitRange", "namespace": shop}) {
		t.Error("the metrics endpoint lists objects")
	}
}

// Writing the scope once admits exactly what writing it in every place
// would: the literal rule is kept here as the reference.
func TestScopeWrittenOnce(t *testing.T) {
	r := scopeRule(t, tableScope...)
	literal := make([]string, 0, len(catalog))
	for _, id := range catalog {
		q := queryArgs(t, id, shop, 15*time.Hour)["query"].(string)
		p := strings.ReplaceAll(regexp.QuoteMeta(q), "shop", "(shop|payments)")
		p = strings.ReplaceAll(p, "900m", "([1-9][0-9]{0,3}|100[0-7][0-9]|10080)m")
		literal = append(literal, strings.ReplaceAll(p, ":1m", ":(1m|5m)"))
	}
	reference := regexp.MustCompile("^(" + strings.Join(literal, "|") + ")$")
	n, yes := 0, 0
	for _, id := range catalog {
		q := queryArgs(t, id, shop, 15*time.Hour)["query"].(string)
		parts := strings.Split(q, `"shop"`)
		// Each place in turn, and all of them, with each value.
		for _, ns := range []string{shop, payments, "billing", "shop-x", "", "s", `shop"`, "shop|payments", "{", `a{namespace="shop`} {
			for at := -1; at < len(parts)-1; at++ {
				var b strings.Builder
				for i, p := range parts {
					b.WriteString(p)
					if i == len(parts)-1 {
						break
					}
					if value := shop; at >= 0 && at != i {
						b.WriteString(`"` + value + `"`)
					} else {
						b.WriteString(`"` + ns + `"`)
					}
				}
				args := queryArgs(t, id, shop, time.Hour)
				args["query"] = b.String()
				want := reference.MatchString(b.String())
				if got := r.Admits(collect.QueryTool, args); got != want {
					t.Errorf("%s, %q at %d: %t, the literal rule %t", id, ns, at, got, want)
				}
				n++
				if want {
					yes++
				}
			}
		}
	}
	if yes < 50 || n-yes < 200 {
		t.Errorf("%d of %d admitted: the comparison proves little", yes, n)
	}
}

func largestScope() []string {
	scope := make([]string, callrule.MaxNamespaces)
	for i := range scope {
		scope[i] = fmt.Sprintf("%s-%02d", strings.Repeat("n", 60), i)
	}
	return scope
}

// The rule for the largest scope the API admits fits the gateway's bound.
func TestRuleSize(t *testing.T) {
	if callrule.MaxNamespaces != v1alpha1.MaxCoachNamespaces {
		t.Errorf("the rule takes %d namespaces, a Coach %d", callrule.MaxNamespaces, v1alpha1.MaxCoachNamespaces)
	}
	scope := largestScope()
	r := scopeRule(t, scope...)
	size := len(routes.CallsExpression(r.CEL()))
	t.Logf("%d characters of %d for %d namespaces of 63; %d for one of 4", size, routes.MaxExpressionLength, len(scope), len(routes.CallsExpression(scopeRule(t, shop).CEL())))
	if size > routes.MaxExpressionLength {
		t.Error("past the bound")
	}
	args := queryArgs(t, collect.QueryOOMKilled, scope[63], time.Hour)
	if !gate(t, r)("POST", toolCall(collect.QueryTool, args)) {
		t.Error("the last namespace of the largest scope is refused")
	}
	if _, err := collect.CallRule(append(scope, shop)); err == nil {
		t.Error("65 namespaces are taken")
	}
}
