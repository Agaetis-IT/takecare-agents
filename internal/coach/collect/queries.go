// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/internal/callrule"
)

// QueryTool is the metrics add-on's instant query tool, the one tool the
// Coach's metrics route admits (spec 19 §4.2).
const QueryTool = "execute_query"

// QueryID names a query of the catalog.
type QueryID string

// The catalog's queries, in its order.
const (
	QueryCPU              QueryID = "Q-CPU"
	QueryCPUByContainer   QueryID = "Q-CPUC"
	QueryMemory           QueryID = "Q-MEM"
	QueryReplicas         QueryID = "Q-REP"
	QueryThrottled        QueryID = "Q-THR"
	QueryOOMKilled        QueryID = "Q-OOM"
	QueryRequests         QueryID = "Q-REQ"
	QueryLimits           QueryID = "Q-LIM"
	QueryAtMaximum        QueryID = "Q-HPA"
	QueryQuotas           QueryID = "Q-QUO"
	QueryPending          QueryID = "Q-PEND"
	QuerySamples          QueryID = "Q-DATA"
	QueryNodeAllocatable  QueryID = "Q-NALLOC"
	QueryNodeRequested    QueryID = "Q-NREQ"
	QueryNodePods         QueryID = "Q-NPODS"
	QueryNodeTaints       QueryID = "Q-NTAINT"
	QueryNodeRanges       QueryID = "Q-NCIDR"
	QueryNodeAutoscaler   QueryID = "Q-CAS"
	holeWindow, holeSteps         = "<w>", "<r>"
	maxWindow, fineWindow         = 7 * 24 * time.Hour, 48 * time.Hour
	fineStep, coarseStep          = time.Minute, 5 * time.Minute
	maxRows                       = 500
	queryTimeout                  = "30s"
)

// resolution is a window's: how far apart the instants are at which its
// queries are evaluated, each a multiple of it.
func resolution(window time.Duration) time.Duration {
	if window > fineWindow {
		return coarseStep
	}
	return fineStep
}

// query is one entry of the catalog, its fragments written out and its
// white space folded.
type query struct {
	ID          QueryID `json:"id"`
	ClusterWide bool    `json:"clusterWide,omitempty"`
	Text        string  `json:"query"`
}

//go:embed queries.yaml
var queriesYAML []byte

var queries = sync.OnceValues(func() ([]query, error) { return parseQueries(queriesYAML) })

func parseQueries(raw []byte) ([]query, error) {
	var file struct {
		Fragments map[string]string `json:"fragments"`
		Queries   []query           `json:"queries"`
	}
	if err := yaml.UnmarshalStrict(raw, &file); err != nil {
		return nil, fmt.Errorf("read the query catalog: %w", err)
	}
	for i, q := range file.Queries {
		for name, text := range file.Fragments {
			q.Text = strings.ReplaceAll(q.Text, name, strings.TrimSpace(text))
		}
		file.Queries[i].Text = strings.Join(strings.Fields(q.Text), " ")
	}
	return file.Queries, nil
}

// CallRule is the rule on the Coach's metrics route for its scope: the
// catalog's queries on its namespaces, evaluated at one instant, with
// bounded answers (spec 19 §11). The gateway enforces it, and the
// operator's client checks the same.
func CallRule(namespaces []string) (*callrule.Rule, error) {
	all, err := queries()
	if err != nil {
		return nil, err
	}
	c := callrule.Catalog{
		Tool: QueryTool, Query: "query",
		Values: map[string]string{
			"time":    `[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z|[0-9]{1,10}`,
			"limit":   `[1-9][0-9]{0,2}|1[0-9]{3}|2000`,
			"timeout": `([1-9]|[12][0-9]|30)s`,
		},
		Holes: map[string]string{holeWindow: `([1-9][0-9]{0,3}|100[0-7][0-9]|10080)m`, holeSteps: `[15]m`},
	}
	for _, q := range all {
		if q.ClusterWide {
			c.ClusterWide = append(c.ClusterWide, q.Text)
		} else {
			c.Scoped = append(c.Scoped, q.Text)
		}
	}
	return c.Rule(namespaces)
}

// QueryArgs are the arguments of one query of the catalog: on a
// namespace over the window that ends at the instant. A cluster-wide query
// takes no namespace, and one that reads an instant ignores the window.
func QueryArgs(id QueryID, namespace string, window time.Duration, at time.Time) (map[string]any, error) {
	all, err := queries()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(all, func(q query) bool { return q.ID == id })
	switch {
	case i < 0:
		return nil, fmt.Errorf("no query %q in the catalog", id)
	case all[i].ClusterWide != (namespace == ""), namespace != "" && len(validation.IsDNS1123Label(namespace)) > 0:
		return nil, fmt.Errorf("query %s: not on namespace %q", id, namespace)
	case window < time.Minute || window > maxWindow || window%time.Minute != 0:
		return nil, fmt.Errorf("query %s: a window of %s: want whole minutes, 1 to %d", id, window, maxWindow/time.Minute)
	}
	minutes := func(d time.Duration) string { return strconv.Itoa(int(d/time.Minute)) + "m" }
	text := strings.NewReplacer(callrule.Namespace, namespace, holeWindow, minutes(window), holeSteps, minutes(resolution(window))).Replace(all[i].Text)
	return map[string]any{"query": text, "time": at.UTC().Format(time.RFC3339), "limit": strconv.Itoa(maxRows), "timeout": queryTimeout}, nil
}

// CanaryArgs are the arguments the canaries of the Coach's call rule are
// made from (callrule.Rule.Canaries): a query on the scope at an instant
// no Prometheus has samples of, so that a canary the gateway lets through
// reads nothing.
func CanaryArgs(namespace string) (map[string]any, error) {
	return QueryArgs(QuerySamples, namespace, time.Minute, time.Unix(0, 0))
}
