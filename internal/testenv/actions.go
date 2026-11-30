// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// StartActions is StartOperator with the people's ClusterRoles, the
// admission policies and their bindings the takecare chart renders
// (templates/operator/actions.yaml, ADR 0023), created as an installation
// gets them. envtest runs no controller manager, so the aggregated
// ClusterRole takecare-actions stays empty: a test binds takecare-verdict
// or takecare-pause itself.
func StartActions(t *testing.T) Env {
	t.Helper()
	env := StartOperator(t)
	c, err := client.New(env.Admin, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range ActionsObjects(t) {
		if err := c.Create(context.Background(), obj); err != nil {
			t.Fatalf("create %s %s: %v", obj.GetKind(), obj.GetName(), err)
		}
	}
	return env
}

// As is the admin's connection impersonating a person: the API server
// authorizes and admits the request as that user, as it does with
// kubectl --as.
func (e Env) As(user string, groups ...string) *rest.Config {
	cfg := rest.CopyConfig(e.Admin)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: append([]string{authenticated}, groups...)}
	return cfg
}

// authenticated is the group of every authenticated user.
const authenticated = "system:authenticated"

// ActionsObjects renders templates/operator/actions.yaml from the takecare
// chart.
func ActionsObjects(t *testing.T) []*unstructured.Unstructured {
	t.Helper()
	helm := os.Getenv("HELM")
	if helm == "" {
		t.Fatal("HELM is not set: run `make test`, which downloads the pinned Helm and the charts' dependencies")
	}
	cmd := exec.Command(helm, "template", "takecare", filepath.Join(RepoRoot(), "charts", "takecare"), "-n", OperatorNamespace, //nolint:gosec // the test's own binary and arguments
		"-f", filepath.Join(RepoRoot(), "charts", "takecare", "values-demo.yaml"),
		"--show-only", "templates/operator/actions.yaml")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm template takecare (actions): %v\n%s", err, stderr.String())
	}
	var objs []*unstructured.Unstructured
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(out), 4096)
	for {
		u := &unstructured.Unstructured{}
		err := dec.Decode(&u.Object)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decode the rendered actions: %v", err)
		}
		if len(u.Object) > 0 {
			objs = append(objs, u)
		}
	}
	kinds := map[string]int{}
	for _, o := range objs {
		kinds[o.GetKind()]++
	}
	if kinds["ClusterRole"] != 3 || kinds["ValidatingAdmissionPolicy"] != 3 || kinds["ValidatingAdmissionPolicyBinding"] != 3 {
		t.Fatalf("the rendered actions are not three ClusterRoles, three policies and their bindings: %v", kinds)
	}
	return objs
}
