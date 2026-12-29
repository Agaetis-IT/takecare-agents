// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package collecttest runs the Coach's collector on a case folder: the
// only thing the acceptance tests call.
//
// A case folder holds:
//
//	case.yaml      the review: Case below
//	objects.yaml   Kubernetes objects, multi-document, status included; may
//	               be absent
//	answers.yaml   optional: raw answers that replace the derived ones, as a
//	               list of Answer
//	series.yaml    optional, with case.yaml's metrics: what the metrics add-on
//	               answers, as a list of Series
//	expected.yaml  the whole Result, in the API's field names
//
// From objects.yaml the runner derives what kubernetes-mcp-server v0.0.67
// answers: resources_list as a table (names only, never a spec field) and
// resources_get as the whole object. A kind and namespace with no object
// answers the server's empty list. The derived shapes are checked against
// the recorded answers by a test of this package.
package collecttest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// Case is case.yaml.
type Case struct {
	// Description says which sentence of the spec the case checks.
	Description string    `json:"description"`
	Now         time.Time `json:"now"`
	// Peaks are the review's; empty for every future peak.
	Peaks []v1alpha1.PeakName        `json:"peaks,omitempty"`
	Coach v1alpha1.TakeCareCoachSpec `json:"coach"`
	// Clusters say what each connector of coach.connectors.cluster reads.
	// Empty: the first one reads the whole scope.
	Clusters []Cluster `json:"clusters,omitempty"`
	// Metrics says that the review has proven its metrics route; absent, it
	// has not.
	Metrics *struct {
		NotReady bool `json:"notReady,omitempty"`
	} `json:"metrics,omitempty"`
}

// Cluster is one connector of a case.
type Cluster struct {
	Connector string `json:"connector"`
	// Namespaces it reads. Empty: the whole scope.
	Namespaces []string `json:"namespaces,omitempty"`
	NotReady   bool     `json:"notReady,omitempty"`
	// NodePools says that its opt-in lets NodePools be read.
	NodePools bool `json:"nodePools,omitempty"`
}

// Answer is one raw answer: the call it answers, and exactly one of File,
// Result and Fail.
type Answer struct {
	// Connector may be left out when the case has one.
	Connector  string `json:"connector,omitempty"`
	Tool       string `json:"tool"` // resources_list or resources_get
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name,omitempty"` // resources_get only
	// File is a recorded tools/call result, relative to
	// internal/coach/collect/testdata/kms-v0.0.67.
	File string `json:"file,omitempty"`
	// Result is a tools/call result written here: content,
	// structuredContent, isError.
	Result map[string]any `json:"result,omitempty"`
	// Fail is how the call itself fails: timeout, unreachable, or
	// notAllowed (the client refuses it, or the tool is missing).
	Fail string `json:"fail,omitempty"`
}

// Run runs the case in dir and compares its whole Result with
// expected.yaml, field by field: a key left out of expected.yaml must be
// empty. It fails on an unknown key in any file, a raw answer never asked
// for, and a missing file.
func Run(t *testing.T, dir string) {
	t.Helper()
	c, err := load(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := collect.Collect(t.Context(), c.replay, c.input)
	if err != nil {
		t.Fatalf("%s: Collect: %v", dir, err)
	}
	if err := c.check(got); err != nil {
		t.Errorf("%s: %s\n%v", dir, c.description, err)
	}
}

// RunAll runs every folder of root as a subtest. It fails when there is
// none.
func RunAll(t *testing.T, root string) {
	t.Helper()
	dirs, err := caseDirs(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) { Run(t, dir) })
	}
}

func caseDirs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read the cases: %w", err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(root, e.Name()))
		}
	}
	if len(dirs) == 0 {
		return nil, fmt.Errorf("no case folder in %s", root)
	}
	return dirs, nil
}

// loaded is a case ready to run.
type loaded struct {
	description string
	input       collect.Input
	replay      *Replay
	expected    collect.Result
}

func load(dir string) (*loaded, error) {
	var c Case
	if err := readYAML(filepath.Join(dir, "case.yaml"), &c); err != nil {
		return nil, err
	}
	switch {
	case c.Description == "":
		return nil, fmt.Errorf("%s: case.yaml says no description", dir)
	case c.Now.IsZero():
		return nil, fmt.Errorf("%s: case.yaml says no now", dir)
	case len(c.Coach.Connectors.Cluster) == 0:
		return nil, fmt.Errorf("%s: the Coach names no cluster connector", dir)
	}
	out := &loaded{description: c.Description}
	if err := readYAML(filepath.Join(dir, "expected.yaml"), &out.expected); err != nil {
		return nil, err
	}
	scope := make([]string, 0, len(c.Coach.Scope.Namespaces))
	for _, ns := range c.Coach.Scope.Namespaces {
		scope = append(scope, string(ns))
	}
	if len(c.Clusters) == 0 {
		c.Clusters = []Cluster{{Connector: c.Coach.Connectors.Cluster[0]}}
	}
	out.input = collect.Input{Spec: c.Coach, Peaks: c.Peaks, Now: c.Now}
	for _, cl := range c.Clusters {
		if len(cl.Namespaces) == 0 {
			cl.Namespaces = scope
		}
		ep := Endpoint(cl.Connector, cl.Namespaces)
		ep.CoachNodePools = cl.NodePools
		out.input.Clusters = append(out.input.Clusters, collect.Cluster{Connector: cl.Connector, Namespaces: cl.Namespaces, NotReady: cl.NotReady, Endpoint: ep})
	}
	objects, err := readObjects(filepath.Join(dir, "objects.yaml"))
	if err != nil {
		return nil, err
	}
	var answers []Answer
	if err := readYAML(filepath.Join(dir, "answers.yaml"), &answers); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for i := range answers {
		if answers[i].Connector == "" {
			if len(c.Clusters) > 1 {
				return nil, fmt.Errorf("%s: answer %d names no connector, and the case has %d", dir, i, len(c.Clusters))
			}
			answers[i].Connector = c.Clusters[0].Connector
		}
	}
	if out.replay, err = NewReplay(objects, answers); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	return out, out.metrics(dir, c, scope)
}

// metrics gives the case its metrics connector and what it answers.
func (c *loaded) metrics(dir string, from Case, scope []string) error {
	var series []Series
	if err := readYAML(filepath.Join(dir, "series.yaml"), &series); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if from.Metrics == nil {
		if len(series) > 0 {
			return fmt.Errorf("%s: series.yaml, and no metrics in case.yaml", dir)
		}
		return nil
	}
	ep, err := MetricsEndpoint(scope)
	if err != nil {
		return err
	}
	c.input.Metrics = &collect.Metrics{Endpoint: ep, NotReady: from.Metrics.NotReady}
	if _, err := c.replay.With(series); err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	return nil
}

// check compares the results as they serialize, so that an empty list and
// a missing one are the same, then the raw answers' use.
func (c *loaded) check(got collect.Result) error {
	want, err := plain(c.expected)
	if err != nil {
		return err
	}
	have, err := plain(got)
	if err != nil {
		return err
	}
	var errs []error
	if diff := cmp.Diff(want, have); diff != "" {
		errs = append(errs, fmt.Errorf("result (-expected +got):\n%s", diff))
	}
	for _, call := range c.replay.Unused() {
		errs = append(errs, fmt.Errorf("the raw answer to %s was never asked for", call))
	}
	return errors.Join(errs...)
}

func plain(r collect.Result) (map[string]any, error) {
	raw, err := yaml.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("write the result: %w", err)
	}
	var out map[string]any
	if err := yaml.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("read the result back: %w", err)
	}
	return out, nil
}

// readYAML decodes a file, refusing an unknown or repeated key.
func readYAML(path string, into any) error {
	raw, err := os.ReadFile(path) //nolint:gosec // a test's own case folder
	if err != nil {
		return fmt.Errorf("read a case's file: %w", err)
	}
	if err := yaml.UnmarshalStrict(raw, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// Endpoint is a cluster connector's endpoint as the Coach's runner gives
// it: its two tools classed read and state.
func Endpoint(connector string, namespaces []string) mcp.Endpoint {
	return mcp.Endpoint{
		URL:        replayScheme + connector,
		Types:      []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster},
		StateTools: map[string]bool{toolList: true, toolGet: true},
		Namespaces: namespaces,
		Coach:      true,
	}
}
