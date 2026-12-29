// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"maps"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// What the pinned add-on writes around a vector (mcp-prometheus v0.17.0,
// recorded in testdata): this head, one row a line, and a notice in place
// of what passes 50,000 characters.
const (
	answerHead  = "Query executed successfully.\nResult Type: vector\nResult: "
	truncated   = "RESULT TRUNCATED"
	labelNS     = "namespace"
	labelKind   = "kind"
	labelOwner  = "workload"
	labelBox    = "container"
	labelRes    = "resource"
	labelHPA    = "horizontalpodautoscaler"
	labelQuota  = "resourcequota"
	labelNode   = "node"
	labelHost   = "host_network"
	labelRange  = "pod_cidr"
	labelName   = "__name__"
	labelBound  = "direction"
	labelState  = "state"
	labelGroup  = "node_group"
	maxCores    = 1e6
	maxMeasured = 1e15
)

// series names one value of an answer by the labels its query groups by:
// a workload, an autoscaler or a quota, then its container or resource. A
// node's are its name, whether its pods are on the host's network (kind),
// its range (container) and a resource; the node autoscaler's, the name of
// the series (kind), a node group, a state (container) and a direction
// (resource).
type series struct{ kind, name, container, resource string }

func bySeries(a, b series) int {
	return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.name, b.name), cmp.Compare(a.container, b.container), cmp.Compare(a.resource, b.resource))
}

// answer holds the values of one query on one namespace.
type answer map[series]float64

// sorted are its series in one order, whatever the server's.
func (a answer) sorted() []series { return slices.SortedFunc(maps.Keys(a), bySeries) }

// has says whether the series has a value: one that is not a number, zero
// over zero, is none.
func (a answer) has(s series) bool {
	v, ok := a[s]
	return ok && !math.IsNaN(v)
}

// answerLabels are the labels of each query's rows, beside the namespace.
var answerLabels = map[QueryID][]string{
	QueryCPU:    {labelKind, labelOwner},
	QueryMemory: {labelKind, labelOwner, labelBox},

	QueryCPUByContainer: {labelKind, labelOwner, labelBox},
	QueryReplicas:       {labelKind, labelOwner},
	QueryThrottled:      {labelKind, labelOwner, labelBox},
	QueryOOMKilled:      {labelKind, labelOwner, labelBox},
	QueryRequests:       {labelKind, labelOwner, labelBox, labelRes},
	QueryLimits:         {labelKind, labelOwner, labelBox, labelRes},
	QueryAtMaximum:      {labelHPA},
	QueryQuotas:         {labelQuota, labelRes},
	QueryPending:        {labelKind, labelOwner},
	QuerySamples:        {},

	QueryNodeAllocatable: {labelNode, labelRes},
	QueryNodeRequested:   {labelNode, labelRes},
	QueryNodePods:        {labelNode, labelHost},
	QueryNodeTaints:      {labelNode},
	QueryNodeRanges:      {labelNode, labelRange},
	QueryNodeAutoscaler:  {labelName, labelBound, labelState, labelGroup},
}

// absent are the labels a row may lack: a node's range, when it has none,
// and those of the autoscaler's series that are another one's.
var absent = map[string]bool{labelRange: true, labelBound: true, labelState: true, labelGroup: true}

// shaped says whether a row has the labels of its query and no other: the
// namespace asked for, none for a cluster-wide query.
func shaped(row map[string]string, labels []string, namespace string) bool {
	n := 0
	if namespace != "" {
		if n++; row[labelNS] != namespace {
			return false
		}
	}
	for _, l := range labels {
		v, there := row[l]
		if !there && absent[l] {
			continue
		}
		if n++; !validLabel(l, v) {
			return false
		}
	}
	return n == len(row)
}

// parseAnswer reads the answer to a query on a namespace, or on none, at an
// instant. Anything it does not expect makes the whole answer unknown, never
// a shorter one. errPart is one that says it is cut, or that has as many rows
// as the limit asked for: the add-on does not say when more were left out.
func parseAnswer(res mcp.Result, id QueryID, namespace string, at time.Time) (answer, error) {
	text, ok := strings.CutPrefix(res.Text, answerHead)
	labels, known := answerLabels[id]
	switch {
	case strings.Contains(res.Text, truncated):
		return nil, errPart
	case !ok || !known || res.Texts != 1:
		return nil, errShape
	case text == "":
		return answer{}, nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) >= maxRows {
		return nil, errPart
	}
	out := make(answer, len(lines))
	for _, line := range lines {
		row, rest, ok := parseLabels(line)
		if !ok || !shaped(row, labels, namespace) {
			return nil, errShape
		}
		number, stamp, ok := strings.Cut(rest, " @[")
		v, err := strconv.ParseFloat(number, 64)
		s := series{kind: cmp.Or(row[labelKind], row[labelHost], row[labelName]), name: cmp.Or(row[labelOwner], row[labelHPA], row[labelQuota], row[labelNode], row[labelGroup]),
			container: cmp.Or(row[labelBox], row[labelRange], row[labelState]), resource: cmp.Or(row[labelRes], row[labelBound])}
		if _, twice := out[s]; twice || !ok || err != nil || stamp != strconv.FormatInt(at.Unix(), 10)+"]" || !measurable(id, v) {
			return nil, errShape
		}
		out[s] = v
	}
	return out, nil
}

// parseLabels reads {name="value", ...} and returns what follows the arrow.
// Prometheus quotes a value as Go does. Before the labels, or in their place,
// it writes the name of a series that keeps it.
func parseLabels(line string) (row map[string]string, rest string, ok bool) {
	row = map[string]string{}
	if i := strings.IndexAny(line, "{ "); i > 0 {
		row[labelName], line = line[:i], line[i:]
		if end, alone := strings.CutPrefix(line, " => "); alone {
			return row, end, true
		}
	}
	rest, ok = strings.CutPrefix(line, "{")
	for ok {
		var name string
		if name, rest, ok = strings.Cut(rest, "="); !ok {
			break
		}
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			break
		}
		value, err := strconv.Unquote(quoted)
		if _, twice := row[name]; err != nil || twice {
			break
		}
		row[name], rest = value, rest[len(quoted):]
		if end, last := strings.CutPrefix(rest, "} => "); last {
			return row, end, true
		}
		rest, ok = strings.CutPrefix(rest, ", ")
	}
	return nil, "", false
}

// cloudName is what the clouds name a node group with.
var cloudName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)

// validLabel holds a label to what Kubernetes admits as that name: it goes
// into the result.
func validLabel(label, value string) bool {
	switch label {
	case labelKind:
		return value == kindDeployment[1] || value == kindStatefulSet[1]
	case labelBox:
		return len(validation.IsDNS1123Label(value)) == 0
	case labelRes:
		return len(validation.IsQualifiedName(value)) == 0
	case labelHost:
		return value == "true" || value == "false"
	case labelRange:
		_, err := netip.ParsePrefix(value)
		return err == nil
	case labelName, labelBound, labelState, labelGroup:
		// A node group's name is its cloud's: a path or a URL, at times.
		return len(value) <= maxText && cloudName.MatchString(value)
	}
	return len(validation.IsDNS1123Subdomain(value)) == 0
}

// measurable says whether a value can be that query's. Zero over zero is
// what a container that never ran, or an empty quota of zero, gives; a used
// quota of zero is infinite. The bounds keep the projection's integers from
// overflowing.
func measurable(id QueryID, v float64) bool {
	switch {
	case math.IsNaN(v):
		return id == QueryThrottled || id == QueryQuotas
	case math.IsInf(v, 1):
		return id == QueryQuotas
	case id == QueryCPU, id == QueryCPUByContainer:
		return v >= 0 && v <= maxCores
	case id == QueryNodeAutoscaler, id == QueryNodeRequested:
		// The autoscaler's bounds are past any cluster's when it has none, and
		// what a pod asks of a node it names is whatever its author wrote:
		// amountOf bounds both.
		return v >= 0 && !math.IsInf(v, 1)
	case id == QueryOOMKilled:
		return v == 0 || v == restartUntold || v == killedForMemory
	}
	return v >= 0 && v <= maxMeasured
}

// ofResource is a container's series for a resource.
func (s series) ofResource(r corev1.ResourceName) series {
	s.resource = string(r)
	return s
}
