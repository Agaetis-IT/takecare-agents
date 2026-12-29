// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collecttest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// Series is what the metrics add-on answers to one query of the catalog
// on a namespace, or on the cluster: rows, or another outcome. A query on
// the cluster that no series answers has no row.
type Series struct {
	Query collect.QueryID `json:"query"`
	// Namespace is empty for a query on the cluster, and for it alone.
	Namespace string `json:"namespace,omitempty"`
	// From and To narrow it to the windows that lie within them. The first
	// series of the file that fits a call answers it.
	From time.Time `json:"from,omitzero"`
	To   time.Time `json:"to,omitzero"`
	// Rows are "<labels> <value>", the labels joined by slashes: kind and
	// workload, then the container, then the resource; an autoscaler's name;
	// a quota's name and its resource; none for Q-DATA; a node, then the
	// resource, whether its pods are on the host's network, or its range, if
	// any; a series of the cluster autoscaler without the start of its name,
	// then its direction, state or node group, if any. An empty list is an
	// answer without a row.
	Rows []string `json:"rows,omitempty"`
	// Text is a whole answer instead, Error that of a query that failed, and
	// Fail how the call itself does, as Answer's.
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
	Fail  string `json:"fail,omitempty"`
}

const (
	labelKind      = "kind"
	labelWorkload  = "workload"
	labelContainer = "container"
	labelResource  = "resource"
	labelNode      = "node"
	labelSeries    = "__name__"
)

// rowLabels are the names of a row's labels, as the queries group by them.
var rowLabels = map[collect.QueryID][]string{
	collect.QueryCPU:            {labelKind, labelWorkload},
	collect.QueryMemory:         {labelKind, labelWorkload, labelContainer},
	collect.QueryCPUByContainer: {labelKind, labelWorkload, labelContainer},
	collect.QueryReplicas:       {labelKind, labelWorkload},
	collect.QueryThrottled:      {labelKind, labelWorkload, labelContainer},
	collect.QueryOOMKilled:      {labelKind, labelWorkload, labelContainer},
	collect.QueryRequests:       {labelKind, labelWorkload, labelContainer, labelResource},
	collect.QueryLimits:         {labelKind, labelWorkload, labelContainer, labelResource},
	collect.QueryAtMaximum:      {"horizontalpodautoscaler"},
	collect.QueryQuotas:         {"resourcequota", labelResource},
	collect.QueryPending:        {labelKind, labelWorkload},
	collect.QuerySamples:        {},

	collect.QueryNodeAllocatable: {labelNode, labelResource},
	collect.QueryNodeRequested:   {labelNode, labelResource},
	collect.QueryNodePods:        {labelNode, "host_network"},
	collect.QueryNodeTaints:      {labelNode},
	collect.QueryNodeRanges:      {labelNode, "pod_cidr"},
	collect.QueryNodeAutoscaler:  {labelSeries, ""},
}

// onCluster says whether a query takes no namespace.
func onCluster(id collect.QueryID) bool {
	names := rowLabels[id]
	return len(names) > 0 && (names[0] == labelNode || names[0] == labelSeries)
}

// autoscalerLabel is the one the cluster autoscaler gives a series, beside
// its name.
func autoscalerLabel(series string) string {
	switch {
	case strings.HasPrefix(series, "node_group_"):
		return "node_group"
	case series == "nodes_count":
		return "state"
	}
	return "direction"
}

// AnswerHead starts every vector mcp-prometheus v0.17.0 answers.
const AnswerHead = "Query executed successfully.\nResult Type: vector\nResult: "

// Vector writes the rows as the add-on does, at the instant.
func Vector(id collect.QueryID, namespace string, at time.Time, rows []string) (string, error) {
	names, known := rowLabels[id]
	if !known {
		return "", fmt.Errorf("the collector does not ask %s", id)
	}
	lines := make([]string, 0, len(rows))
	for _, r := range rows {
		labels, value, found := strings.Cut(r, " ")
		if !found {
			labels, value = "", r
		}
		var values []string
		if labels != "" {
			// A quota's resource may have a slash of its own.
			values = strings.SplitN(labels, "/", max(1, len(names)))
		}
		if len(values) != len(names) && (len(values) != 1 || id != collect.QueryNodeRanges && id != collect.QueryNodeAutoscaler) {
			return "", fmt.Errorf("%s: the row %q has %d labels, want %v", id, r, len(values), names)
		}
		var pairs []string
		if !onCluster(id) {
			pairs = append(pairs, "namespace="+strconv.Quote(namespace))
		}
		series := ""
		for i, v := range values {
			name := names[i]
			if name == labelSeries {
				series = "cluster_autoscaler_" + v
				continue
			}
			pairs = append(pairs, cmp.Or(name, autoscalerLabel(values[0]))+"="+strconv.Quote(v))
		}
		slices.Sort(pairs)
		if series == "" || len(pairs) > 0 {
			series += "{" + strings.Join(pairs, ", ") + "}"
		}
		lines = append(lines, fmt.Sprintf("%s => %s @[%d]", series, value, at.Unix()))
	}
	return AnswerHead + strings.Join(lines, "\n"), nil
}

// MetricsEndpoint is a metrics connector's endpoint as the Coach's runner
// gives it: the catalog's queries on the namespaces, nothing else.
func MetricsEndpoint(namespaces []string) (mcp.Endpoint, error) {
	rule, err := collect.CallRule(namespaces)
	if err != nil {
		return mcp.Endpoint{}, fmt.Errorf("render the Coach's rule: %w", err)
	}
	return mcp.Endpoint{
		URL:          replayScheme + "metrics",
		Types:        []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics},
		StateTools:   map[string]bool{collect.QueryTool: true},
		Coach:        true,
		CoachQueries: rule,
	}, nil
}

// With adds the answers of the metrics add-on to the replay.
func (r *Replay) With(series []Series) (*Replay, error) {
	for i, s := range series {
		if _, err := s.outcome(time.Unix(0, 0)); err != nil {
			return nil, fmt.Errorf("series %d: %w", i, err)
		}
		if (s.Namespace == "") != onCluster(s.Query) || s.From.IsZero() != s.To.IsZero() {
			return nil, fmt.Errorf("series %d: name its namespace, unless its query is on the cluster, and both from and to or neither", i)
		}
	}
	r.series, r.used = series, make([]bool, len(series))
	return r, nil
}

func (s Series) outcome(at time.Time) (outcome, error) {
	set := 0
	for _, given := range []bool{len(s.Rows) > 0, s.Text != "", s.Error != "", s.Fail != ""} {
		if given {
			set++
		}
	}
	switch {
	case set > 1:
		return outcome{}, errors.New("give at most one of rows, text, error and fail")
	case s.Fail != "":
		return failure(s.Fail)
	case s.Error != "":
		return outcome{res: mcp.Result{IsError: true, Texts: 1, Text: "Error executing query: " + s.Error}}, nil
	}
	text, err := Vector(s.Query, s.Namespace, at, s.Rows)
	return outcome{res: mcp.Result{Texts: 1, Text: cmp.Or(s.Text, text)}}, err
}

var (
	windowText    = regexp.MustCompile(`\[(\d+)m(?::\d+m)?\]`)
	namespaceText = regexp.MustCompile(`namespace="([^"]+)"`)
)

// Asked reads back which query a call sends, on what and over what. A call
// that is not exactly one the catalog renders is none.
func Asked(args map[string]any) (id collect.QueryID, namespace string, from, to time.Time, err error) {
	query, _ := args["query"].(string)
	instant, _ := args["time"].(string)
	to, err = time.Parse(time.RFC3339, instant)
	if m := namespaceText.FindStringSubmatch(query); m != nil {
		namespace = m[1]
	}
	window := time.Minute
	// The window is the last range written; a rate's own comes before it.
	if all := windowText.FindAllStringSubmatch(query, -1); all != nil {
		n, _ := strconv.Atoi(all[len(all)-1][1])
		window = time.Duration(n) * time.Minute
	}
	for id := range rowLabels {
		same, renderErr := collect.QueryArgs(id, namespace, window, to)
		if renderErr == nil && same["query"] == query {
			return id, namespace, to.Add(-window), to, err
		}
	}
	return "", "", from, to, errors.New("replay: not a query of the catalog")
}

func (r *Replay) query(ctx context.Context, ep mcp.Endpoint, args map[string]any) (mcp.Result, error) {
	id, namespace, from, to, err := Asked(args)
	if err != nil {
		return mcp.Result{}, err
	}
	if !ep.Allowed(collect.QueryTool, args) {
		return mcp.Result{}, fmt.Errorf("replay: %w: %s", mcp.ErrCallForbidden, id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, s := range r.series {
		if s.Query != id || s.Namespace != namespace || !s.From.IsZero() && (from.Before(s.From) || to.After(s.To)) {
			continue
		}
		r.used[i] = true
		out, err := s.outcome(to)
		if err != nil {
			return mcp.Result{}, err
		}
		return out.res, cmp.Or(ctx.Err(), out.err)
	}
	if onCluster(id) {
		return mcp.Result{Texts: 1, Text: AnswerHead}, ctx.Err()
	}
	return mcp.Result{}, fmt.Errorf("replay: no series for %s on %s at %s", id, namespace, to.Format(time.RFC3339))
}
