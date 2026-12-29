// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collecttest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

const (
	replayScheme = "replay://"
	toolList     = "resources_list"
	toolGet      = "resources_get"
	recordings   = "internal/coach/collect/testdata/kms-v0.0.67"
)

// How a raw answer's call fails (Answer.Fail).
const (
	failTimeout     = "timeout"
	failUnreachable = "unreachable"
	failNotAllowed  = "notAllowed"
)

// call names one call: what it asks, and of which connector.
type call struct {
	connector, tool, apiVersion, kind, namespace, name string
}

func (c call) String() string {
	return strings.TrimSuffix(strings.Join([]string{c.connector, c.tool, c.apiVersion, c.kind, c.namespace, c.name}, " "), " ")
}

// outcome is what a call gives.
type outcome struct {
	res mcp.Result
	err error
}

// Replay answers the collector's calls from a cluster's objects and from
// raw answers: a collect.Caller. Every connector sees the same objects.
type Replay struct {
	objects []*unstructured.Unstructured
	raw     map[call]outcome
	series  []Series

	mu    sync.Mutex
	asked map[call]int
	used  []bool
}

// NewReplay checks the raw answers: each names a call once and gives one
// outcome.
func NewReplay(objects []*unstructured.Unstructured, answers []Answer) (*Replay, error) {
	r := &Replay{objects: objects, raw: map[call]outcome{}, asked: map[call]int{}}
	for i, a := range answers {
		c := call{a.Connector, a.Tool, a.APIVersion, a.Kind, a.Namespace, a.Name}
		if a.Tool != toolList && a.Tool != toolGet || (a.Tool == toolGet) != (a.Name != "") {
			return nil, fmt.Errorf("answer %d: %q is not a call the collector sends", i, c)
		}
		if _, twice := r.raw[c]; twice {
			return nil, fmt.Errorf("answer %d: %q is answered twice", i, c)
		}
		out, err := a.outcome()
		if err != nil {
			return nil, fmt.Errorf("answer %d: %w", i, err)
		}
		r.raw[c] = out
	}
	return r, nil
}

func (a Answer) outcome() (outcome, error) {
	set := 0
	for _, given := range []bool{a.File != "", a.Result != nil, a.Fail != ""} {
		if given {
			set++
		}
	}
	if set != 1 {
		return outcome{}, errors.New("give exactly one of file, result and fail")
	}
	switch {
	case a.File != "":
		res, err := Recorded(a.File)
		return outcome{res: res}, err
	case a.Result != nil:
		raw, err := json.Marshal(a.Result)
		if err != nil {
			return outcome{}, fmt.Errorf("write the result: %w", err)
		}
		res, err := parseResult(raw)
		return outcome{res: res}, err
	}
	return failure(a.Fail)
}

func failure(how string) (outcome, error) {
	switch how {
	case failTimeout:
		return outcome{err: fmt.Errorf("replay: %w", context.DeadlineExceeded)}, nil
	case failUnreachable:
		return outcome{err: errors.New("replay: connection refused")}, nil
	case failNotAllowed:
		return outcome{err: fmt.Errorf("replay: %w", mcp.ErrCallForbidden)}, nil
	}
	return outcome{}, fmt.Errorf("fail is %s, %s or %s, not %q", failTimeout, failUnreachable, failNotAllowed, how)
}

// Recorded reads a recorded tools/call result by its file's name.
func Recorded(file string) (mcp.Result, error) {
	root, err := moduleRoot()
	if err != nil {
		return mcp.Result{}, err
	}
	raw, err := fs.ReadFile(os.DirFS(filepath.Join(root, recordings)), file)
	if err != nil {
		return mcp.Result{}, fmt.Errorf("read a recorded answer: %w", err)
	}
	return parseResult(raw)
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("find the module: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", errors.New("no go.mod above the test's folder")
		}
		dir = up
	}
}

// parseResult reads a tools/call result the way mcp.Client.Call returns it.
func parseResult(raw []byte) (mcp.Result, error) {
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
		// ResultType is the protocol's own; the client does not return it.
		ResultType string `json:"resultType"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return mcp.Result{}, fmt.Errorf("read a tools/call result: %w", err)
	}
	texts := make([]string, 0, len(r.Content))
	for _, c := range r.Content {
		texts = append(texts, c.Text)
	}
	return mcp.Result{IsError: r.IsError, Text: strings.Join(texts, "\n"), Texts: len(texts), Structured: r.StructuredContent}, nil
}

// Call answers one call: the raw answer given for it, else the one derived
// from the objects. A call the operator's client would refuse is refused.
func (r *Replay) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	if err := ctx.Err(); err != nil {
		return mcp.Result{}, err
	}
	if tool == collect.QueryTool {
		return r.query(ctx, ep, args)
	}
	text := func(k string) string { s, _ := args[k].(string); return s }
	c := call{strings.TrimPrefix(ep.URL, replayScheme), tool, text("apiVersion"), text(labelKind), text("namespace"), text("name")}
	if !ep.Allowed(tool, args) {
		return mcp.Result{}, fmt.Errorf("replay: %w: %s", mcp.ErrCallForbidden, c)
	}
	r.mu.Lock()
	r.asked[c]++
	r.mu.Unlock()
	if out, ok := r.raw[c]; ok {
		return out.res, out.err
	}
	if tool == toolGet {
		return r.get(c)
	}
	return r.list(c)
}

// Unused lists the raw answers never asked for, sorted.
func (r *Replay) Unused() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for c := range r.raw {
		if r.asked[c] == 0 {
			out = append(out, c.String())
		}
	}
	for i, used := range r.used {
		if !used {
			out = append(out, fmt.Sprintf("%s %s, series %d", r.series[i].Query, r.series[i].Namespace, i))
		}
	}
	slices.Sort(out)
	return out
}

func (r *Replay) matching(c call) []*unstructured.Unstructured {
	var out []*unstructured.Unstructured
	for _, o := range r.objects {
		if o.GetAPIVersion() == c.apiVersion && o.GetKind() == c.kind && o.GetNamespace() == c.namespace &&
			(c.name == "" || o.GetName() == c.name) {
			out = append(out, o)
		}
	}
	return out
}

// list is a table answer with the columns every kind has.
func (r *Replay) list(c call) (mcp.Result, error) {
	objects := r.matching(c)
	if len(objects) == 0 {
		return mcp.Result{Texts: 1}, nil
	}
	var text strings.Builder
	text.WriteString("NAMESPACE   APIVERSION   KIND   NAME\n")
	items := make([]map[string]any, 0, len(objects))
	for _, o := range objects {
		fmt.Fprintf(&text, "%s   %s   %s   %s\n", o.GetNamespace(), c.apiVersion, c.kind, o.GetName())
		items = append(items, map[string]any{"apiVersion": c.apiVersion, labelKind: c.kind, "Name": o.GetName(), "Namespace": o.GetNamespace()})
	}
	return structured(text.String(), map[string]any{"items": items})
}

func (r *Replay) get(c call) (mcp.Result, error) {
	objects := r.matching(c)
	if len(objects) == 0 {
		return mcp.Result{IsError: true, Texts: 1, Text: fmt.Sprintf("failed to get resource: %s %q not found", strings.ToLower(c.kind)+"s", c.name)}, nil
	}
	text, err := yaml.Marshal(objects[0].Object)
	if err != nil {
		return mcp.Result{}, fmt.Errorf("replay: %w", err)
	}
	return structured(string(text), objects[0].Object)
}

func structured(text string, content any) (mcp.Result, error) {
	raw, err := json.Marshal(content)
	if err != nil {
		return mcp.Result{}, fmt.Errorf("replay: %w", err)
	}
	return mcp.Result{Text: text, Texts: 1, Structured: raw}, nil
}

// readObjects is Objects on a case's file; none when it is absent.
func readObjects(path string) ([]*unstructured.Unstructured, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // a test's own case folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read a case's objects: %w", err)
	}
	out, err := Objects(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

// Objects reads multi-document YAML objects, each with its apiVersion,
// kind, namespace and name; a NodePool has no namespace.
func Objects(raw []byte) ([]*unstructured.Unstructured, error) {
	var out []*unstructured.Unstructured
	docs := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(raw)))
	for {
		doc, err := docs.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the objects: %w", err)
		}
		o := &unstructured.Unstructured{}
		if err := yaml.UnmarshalStrict(doc, &o.Object); err != nil {
			return nil, fmt.Errorf("object %d: %w", len(out), err)
		}
		if len(o.Object) == 0 {
			continue // a document of comments only
		}
		if o.GetAPIVersion() == "" || o.GetKind() == "" || o.GetName() == "" ||
			(o.GetNamespace() == "") != (o.GetKind() == mcp.CoachNodePool[1]) {
			return nil, fmt.Errorf("object %d lacks an apiVersion, a kind, a namespace or a name", len(out))
		}
		out = append(out, o)
	}
}
