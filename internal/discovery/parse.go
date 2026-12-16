// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package discovery

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// The two labels the import reads; every other label is dropped as the
// answer is parsed (spec 10 §4).
const (
	labelPartOf = "app.kubernetes.io/part-of"
	labelName   = "app.kubernetes.io/name"
)

// Reasons of a notSeen line: fixed phrases, never the server's text.
const (
	reasonForbidden  = "forbidden: the connector's identity may not list it"
	reasonNotServed  = "API not served"
	reasonToolError  = "the tool reported an error"
	reasonCallFailed = "the call failed"
	reasonNotAllowed = "the operator may not call this tool on the connector"
	// reasonInvalidEntry: an entry the import would propose does not pass
	// the Map's schema (mapserver.ValidateEntry); it is not proposed.
	reasonInvalidEntry = "the import's proposal for this entry does not pass the Map's schema: not proposed"
	reasonUnrecognized = "unrecognized %s output"
	// reasonNoLabels: a listing whose items carry no Labels key (see
	// parseList). Its objects are kept; no service is proposed from their
	// labels.
	reasonNoLabels    = "the %s listing through %s gave no labels: no service is proposed from app.kubernetes.io/part-of or app.kubernetes.io/name"
	reasonNoNamespace = "the namespace does not exist"
	// reasonNoServiceName: an unlabeled workload whose every name is
	// another service's (ownNames).
	reasonNoServiceName = "no service is proposed for this workload without labels: its name and its qualified names are other services'"
)

// Fixed phrases a proposal's evidence adds after the tool call, so that a
// reviewer reads why the import proposed it (#426); never the server's text.
const (
	// evidenceNoLabels: a service named after its workload, which has
	// neither label the import groups by.
	evidenceNoLabels = "no app.kubernetes.io/part-of or app.kubernetes.io/name label: the service is named after its workload"
	// evidenceNamespaceGone: an entry whose namespace the cluster no
	// longer lists.
	evidenceNamespaceGone = "its namespace no longer exists"
)

var errUnrecognized = errors.New("unrecognized output")

// object is what the import keeps of a listed object: where it is, what it
// is, and the two labels. Nothing else of the answer reaches a variable.
type object struct {
	Namespace, Kind, Name string
	PartOf, AppName       string
	// Labeled says the listing gave the object's labels: without both
	// labels above, it has neither, rather than the import not knowing.
	Labeled bool
}

// keptLabels reads a LABELS cell ("k=v,k2=v2" or "<none>") and keeps the
// two labels the import uses.
type keptLabels struct {
	partOf, name string
}

// UnmarshalJSON parses the cell and drops every other label.
func (l *keptLabels) UnmarshalJSON(data []byte) error {
	var cell string
	if err := json.Unmarshal(data, &cell); err != nil {
		return errUnrecognized
	}
	*l = parseLabels(cell)
	return nil
}

func parseLabels(cell string) keptLabels {
	var l keptLabels
	if cell == "<none>" {
		return l
	}
	for pair := range strings.SplitSeq(cell, ",") {
		k, v, _ := strings.Cut(pair, "=")
		switch k {
		case labelPartOf:
			l.partOf = v
		case labelName:
			l.name = v
		}
	}
	return l
}

// structuredItem is one item of resources_list's structuredContent, with
// exactly the fields the import keeps: the server's other columns (images,
// selectors, addresses) are not decoded.
type structuredItem struct {
	APIVersion *string     `json:"apiVersion"`
	Kind       *string     `json:"kind"`
	Name       *string     `json:"Name"`
	Namespace  *string     `json:"Namespace"`
	Labels     *keptLabels `json:"Labels"`
}

// parseList reads resources_list's answer for one kind in one namespace:
// its structuredContent, or an empty text for an empty list. Any other
// shape, or an item of another kind or namespace, is unrecognized. The
// Labels key is a by-product of the server's table printer (A6): a listing
// whose items all lack it is read, and says so (labels false); a listing
// where some items carry it and others do not is unrecognized. Every other
// key stays required.
func parseList(res mcp.Result, apiVersion, kind, namespace string) (objects []object, labels bool, err error) {
	if len(res.Structured) == 0 {
		if strings.TrimSpace(res.Text) == "" {
			return nil, true, nil
		}
		return nil, false, errUnrecognized
	}
	var content struct {
		Items *[]structuredItem `json:"items"`
	}
	if err := json.Unmarshal(res.Structured, &content); err != nil || content.Items == nil {
		return nil, false, errUnrecognized
	}
	objects = make([]object, 0, len(*content.Items))
	withLabels := 0
	for _, it := range *content.Items {
		if it.APIVersion == nil || it.Kind == nil || it.Name == nil || it.Namespace == nil ||
			*it.APIVersion != apiVersion || *it.Kind != kind || *it.Namespace != namespace || *it.Name == "" {
			return nil, false, errUnrecognized
		}
		o := object{Namespace: namespace, Kind: kind, Name: *it.Name}
		if it.Labels != nil {
			withLabels++
			o.PartOf, o.AppName, o.Labeled = it.Labels.partOf, it.Labels.name, true
		}
		objects = append(objects, o)
	}
	if withLabels != 0 && withLabels != len(objects) {
		return nil, false, errUnrecognized
	}
	return objects, withLabels == len(objects), nil
}

// namespacesHeader is namespaces_list's table header, which the import
// requires exactly.
var namespacesHeader = []string{"APIVERSION", "KIND", "NAME", "STATUS", "AGE", "LABELS"}

// parseNamespaces reads namespaces_list's text table: the exact header,
// then rows of as many fields, each a v1 Namespace. A table with no row is
// unrecognized: a cluster always has namespaces, and reading it as none
// would say that every namespace of the Map is gone.
func parseNamespaces(res mcp.Result) ([]string, error) {
	lines := strings.Split(strings.TrimRight(res.Text, "\n"), "\n")
	if len(lines) == 0 || !slices.Equal(strings.Fields(lines[0]), namespacesHeader) {
		return nil, errUnrecognized
	}
	var names []string
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) != len(namespacesHeader) || f[0] != "v1" || f[1] != "Namespace" {
			return nil, errUnrecognized
		}
		names = append(names, f[2])
	}
	if len(names) == 0 {
		return nil, errUnrecognized
	}
	return names, nil
}

// failure classes a tool error by the shapes kubernetes-mcp-server v0.0.67
// gives (testdata/README.md); anything else is a tool error, with no text.
func failure(res mcp.Result) string {
	switch {
	case strings.Contains(res.Text, " is forbidden: "):
		return reasonForbidden
	case strings.Contains(res.Text, "no matches for kind"), strings.Contains(res.Text, "the server could not find the requested resource"):
		return reasonNotServed
	}
	return reasonToolError
}
