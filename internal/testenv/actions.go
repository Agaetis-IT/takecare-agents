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
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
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

// User is a person's own connection, with a certificate in their name, as
// a kubeconfig holds: for a client that refuses to impersonate.
func (e Env) User(t *testing.T, name string) *rest.Config {
	t.Helper()
	user, err := e.env.AddUser(envtest.User{Name: name}, &rest.Config{QPS: e.Admin.QPS, Burst: e.Admin.Burst})
	if err != nil {
		t.Fatalf("add the user %s: %v", name, err)
	}
	return user.Config()
}

// authenticated is the group of every authenticated user.
const authenticated = "system:authenticated"

// StartOperatorAdmission is StartOperator, whose API server also runs the
// admission policies on the operator's own writes, with the operator's
// refusals left to the test to assert: none fails the test by itself.
func StartOperatorAdmission(t *testing.T) Env {
	t.Helper()
	return startOperator(t, false, func([]string) {})
}

// admissionTimeout bounds the wait for the policies to take effect.
const admissionTimeout = 30 * time.Second

// installAdmission creates the policies on the operator's own writes
// (templates/operator/admission.yaml), as an installation gets them, and
// waits until the API server applies them: every manager under test then
// writes under them, and a write they refuse is a refusal the test
// reports. The probe goes through operator, a connection whose refusals
// are not recorded.
func installAdmission(t *testing.T, admin client.Client, operator *rest.Config) {
	t.Helper()
	ctx := context.Background()
	for _, obj := range AdmissionObjects(t) {
		if err := admin.Create(ctx, obj); err != nil {
			t.Fatalf("create %s %s: %v", obj.GetKind(), obj.GetName(), err)
		}
	}
	c, err := client.New(operator, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	probe := &corev1.ConfigMap{Name: "takecare-admission-probe", Namespace: OperatorNamespace}
	var last error
	err = wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, admissionTimeout, true, func(ctx context.Context) (bool, error) {
		last = c.Create(ctx, probe.DeepCopy(), client.DryRunAll)
		return last != nil && strings.Contains(last.Error(), "takecare-operator-configmaps"), nil
	})
	if err != nil {
		t.Fatalf("the policies on the operator's writes did not apply within %s: last answer %v", admissionTimeout, last)
	}
}

// AdmissionObjects renders templates/operator/admission.yaml from the
// takecare chart, demo profile.
func AdmissionObjects(t *testing.T) []*unstructured.Unstructured {
	t.Helper()
	objs := renderTemplate(t, "templates/operator/admission.yaml")
	kinds := map[string]int{}
	for _, o := range objs {
		kinds[o.GetKind()]++
	}
	if len(kinds) != 2 || kinds["ValidatingAdmissionPolicy"] != 6 || kinds["ValidatingAdmissionPolicyBinding"] != 6 {
		t.Fatalf("the rendered admission is not six policies and their bindings: %v", kinds)
	}
	return objs
}

// BibImage is the Bib sidecar's pinned image (hack/versions.env
// AGENTGATEWAY_IMAGE, the chart's bibSidecar.image): the one image the
// policy on the operator's Agents admits beside an agent.
func BibImage(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(RepoRoot(), "hack", "versions.env"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "AGENTGATEWAY_IMAGE="); ok {
			return v
		}
	}
	t.Fatal("hack/versions.env pins no AGENTGATEWAY_IMAGE")
	return ""
}

// renderTemplate renders one template of the takecare chart, demo profile.
func renderTemplate(t *testing.T, template string) []*unstructured.Unstructured {
	t.Helper()
	helm := os.Getenv("HELM")
	if helm == "" {
		t.Fatal("HELM is not set: run `make test`, which downloads the pinned Helm and the charts' dependencies")
	}
	cmd := exec.Command(helm, "template", "takecare", filepath.Join(RepoRoot(), "charts", "takecare"), "-n", OperatorNamespace, //nolint:gosec // the test's own binary and arguments
		"-f", filepath.Join(RepoRoot(), "charts", "takecare", "values-demo.yaml"),
		"--show-only", template)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm template takecare (%s): %v\n%s", template, err, stderr.String())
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
			t.Fatalf("decode %s: %v", template, err)
		}
		if len(u.Object) > 0 {
			objs = append(objs, u)
		}
	}
	return objs
}

// ActionsObjects renders templates/operator/actions.yaml from the takecare
// chart.
func ActionsObjects(t *testing.T) []*unstructured.Unstructured {
	t.Helper()
	objs := renderTemplate(t, "templates/operator/actions.yaml")
	kinds := map[string]int{}
	for _, o := range objs {
		kinds[o.GetKind()]++
	}
	if kinds["ClusterRole"] != 3 || kinds["ValidatingAdmissionPolicy"] != 5 || kinds["ValidatingAdmissionPolicyBinding"] != 5 {
		t.Fatalf("the rendered actions are not three ClusterRoles, five policies and their bindings: %v", kinds)
	}
	return objs
}
