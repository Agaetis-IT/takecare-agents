// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/apiserver/pkg/admission/plugin/policy/validating"
	"k8s.io/apiserver/pkg/cel/openapi/resolver"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	kindConfigMap  = "ConfigMap"
	instructionsMD = "instructions.md"
	// mutTrue makes a clause of the reserve true in a mutant.
	mutTrue     = "true"
	varReserved = "reserved"
)

var (
	configMapGVK    = schema.GroupVersionKind{Version: "v1", Kind: kindConfigMap}
	heldFinalizers  = []string{"example.invalid/a", "example.invalid/b", "example.invalid/c"}
	sandboxAgentGVK = agentGVK.GroupVersion().WithKind("SandboxAgent")
	harnessGVK      = agentGVK.GroupVersion().WithKind("AgentHarness")
	bindingGVK      = vapGVK.GroupVersion().WithKind("ValidatingAdmissionPolicyBinding")
)

// TestEngineReservedAgents: in the engine namespace, the Agents named with
// a role's prefix and their instructions' ConfigMaps are the operator's.
// Nobody else creates or changes one; kagent's status writes and a
// deletion are admitted, and other ConfigMaps under a role's prefix stay
// free.
func TestEngineReservedAgents(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	dry := client.DryRunAll
	renderOwn(t, f, bibAgentName, true)
	instructions := bibAgentName + "-instructions"
	eventually(t, "the reserve applies to Agents", func() error {
		return refusedWith(f.admin.Create(ctx, byoAgent("takecare-doc-theirs"), dry), policyReserve, msgReserved)
	})
	own := stored(t, f, agentGVK, bibAgentName)
	refused := map[string]func() error{
		"a person's BYO Agent under a role's prefix": func() error {
			return f.admin.Create(ctx, byoAgent("takecare-kine-theirs"), dry)
		},
		"a person's Agent under a generated name with a role's prefix": func() error {
			a := byoAgent("")
			a.SetGenerateName("takecare-guide-")
			return f.admin.Create(ctx, a, dry)
		},
		"a person's Agent named otherwise, with a role's prefix as its generated name": func() error {
			a := byoAgent("persons-named")
			a.SetGenerateName("takecare-guide-")
			return f.admin.Create(ctx, a, dry)
		},
		"a person's SandboxAgent under a generated name with a role's prefix": func() error {
			s := byoAgent("")
			s.SetGroupVersionKind(sandboxAgentGVK)
			s.SetGenerateName("takecare-kine-")
			return f.admin.Create(ctx, s, dry)
		},
		"a person's SandboxAgent named like the operator's Agent": func() error {
			s := byoAgent(bibAgentName)
			s.SetGroupVersionKind(sandboxAgentGVK)
			return f.admin.Create(ctx, s, dry)
		},
		"a person's kagent.dev/v1alpha1 Agent under a role's prefix": func() error {
			return f.admin.Create(ctx, v1alpha1Object("Agent", "takecare-doc-old"), dry)
		},
		"a person's kagent.dev/v1alpha1 ModelConfig under a role's prefix": func() error {
			return f.admin.Create(ctx, v1alpha1Object("ModelConfig", "takecare-doc-old"), dry)
		},
		"a person's AgentHarness under a role's prefix": func() error {
			h := &unstructured.Unstructured{}
			h.SetGroupVersionKind(harnessGVK)
			h.SetName("takecare-mecano-theirs")
			h.SetNamespace(engineNS)
			return f.admin.Create(ctx, h, dry)
		},
		"a person's change of the operator's Agent, its hash kept": func() error {
			return f.admin.Patch(ctx, own.DeepCopy(), mergePatch(`{"spec":{"declarative":{"modelConfig":"`+personsModel+`"}}}`), dry)
		},
		"a person's no-op update of the operator's Agent": func() error {
			return f.admin.Patch(ctx, own.DeepCopy(), mergePatch(`{}`), dry)
		},
		"a person's same-content apply of the operator's Agent": func() error {
			return f.admin.Patch(ctx, own.DeepCopy(), client.Apply, client.FieldOwner("someone-else"), client.ForceOwnership, dry) //nolint:staticcheck // the API server's apply
		},
		"a person's annotation on the operator's Agent": func() error {
			return f.admin.Patch(ctx, own.DeepCopy(), mergePatch(`{"metadata":{"annotations":{"example.invalid/note":"a"}}}`), dry)
		},
		"a person's finalizer on the operator's Agent": func() error {
			return f.admin.Patch(ctx, own.DeepCopy(), mergePatch(`{"metadata":{"finalizers":["example.invalid/hold"]}}`), dry)
		},
		"a person's instructions under a role's prefix": func() error {
			return f.admin.Create(ctx, configMap(engineNS, "takecare-mecano-theirs-instructions", nil), dry)
		},
		"a person's change of the operator's instructions": func() error {
			cm := &corev1.ConfigMap{Name: instructions, Namespace: engineNS}
			return f.admin.Patch(ctx, cm, mergePatch(`{"data":{"instructions.md":"another prompt"}}`), dry)
		},
		"a person's label on the operator's instructions": func() error {
			cm := &corev1.ConfigMap{Name: instructions, Namespace: engineNS}
			return f.admin.Patch(ctx, cm, mergePatch(`{"metadata":{"labels":{"example.invalid/team":"x"}}}`), dry)
		},
	}
	for name, try := range refused {
		if err := refusedWith(try(), policyReserve, msgReserved); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, try := range otherServiceAccounts(t, f) {
		if err := refusedWith(try(), policyReserve, msgReserved); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// kagent's controller writes the status of each reserved kind, a
	// subresource: the SandboxAgent and the AgentHarness are written as
	// before the reserve.
	sandbox := byoAgent("takecare-doc-status")
	sandbox.SetGroupVersionKind(sandboxAgentGVK)
	harness := &unstructured.Unstructured{}
	harness.SetGroupVersionKind(harnessGVK)
	harness.SetName("takecare-doc-status")
	harness.SetNamespace(engineNS)
	unbound(t, f, func() {
		for _, o := range []*unstructured.Unstructured{sandbox, harness} {
			if err := f.admin.Create(ctx, o); err != nil {
				t.Fatalf("create %s: %v", o.GetKind(), err)
			}
		}
	})
	for _, o := range []*unstructured.Unstructured{
		stored(t, f, agentGVK, bibAgentName), stored(t, f, modelConfigGVK, bibAgentName),
		stored(t, f, mcpServerGVK, bibServer(t, f)), obj(sandbox), obj(harness),
	} {
		if err := f.admin.Status().Patch(ctx, o, mergePatch(`{"status":{"observedGeneration":1}}`), dry); err != nil {
			t.Errorf("kagent's status write on %s %s: %v", o.GetKind(), o.GetName(), err)
		}
	}
	if err := f.admin.Create(ctx, configMap(engineNS, "takecare-doc-bib-skills-init", nil), dry); err != nil {
		t.Errorf("a ConfigMap under a role's prefix, not instructions: %v", err)
	}
	if err := f.admin.Create(ctx, byoAgent("persons-agent"), dry); err != nil {
		t.Errorf("a person's Agent under another name: %v", err)
	}
	if err := f.admin.Delete(ctx, &corev1.ConfigMap{Name: instructions, Namespace: engineNS}, dry); err != nil {
		t.Errorf("a deletion of the operator's instructions: %v", err)
	}
}

// otherServiceAccounts are writes of the engine's role objects made as
// ServiceAccounts other than the operator's: one of the operator's own
// namespace and kagent's controller. Each is also in system:masters, so
// that RBAC admits the write and the reserve alone judges it.
func otherServiceAccounts(t *testing.T, f *operatorFixture) map[string]func() error {
	t.Helper()
	ctx := context.Background()
	dry := client.DryRunAll
	own := stored(t, f, agentGVK, bibAgentName)
	cases := map[string]func() error{}
	for who, user := range map[string]string{
		"a ServiceAccount of the operator's namespace": botSA,
		"kagent's controller":                          "system:serviceaccount:" + engineNS + ":kagent-controller",
	} {
		namespace := strings.Split(user, ":")[2]
		c := newClient(t, f.env.As(user, "system:serviceaccounts", "system:serviceaccounts:"+namespace, "system:masters"))
		cases[who+": an Agent under a role's prefix"] = func() error {
			return c.Create(ctx, byoAgent("takecare-doc-theirs"), dry)
		}
		cases[who+": an annotation on the operator's Agent"] = func() error {
			return c.Patch(ctx, own.DeepCopy(), mergePatch(`{"metadata":{"annotations":{"example.invalid/note":"a"}}}`), dry)
		}
		cases[who+": a ModelConfig under a role's prefix"] = func() error {
			return c.Create(ctx, v1alpha1Object("ModelConfig", "takecare-doc-theirs"), dry)
		}
		cases[who+": instructions under a role's prefix"] = func() error {
			return c.Create(ctx, configMap(engineNS, "takecare-doc-theirs-instructions", nil), dry)
		}
	}
	return cases
}

// TestEngineReserveUsernameMutant: the reserve matches every username but
// the operator's, ServiceAccounts included. With its match condition made
// to spare every system: username (a scratch change of the policy the
// test's API server holds, rendered from the chart), the writes of other
// ServiceAccounts are admitted, so that such a weakening fails a test.
func TestEngineReserveUsernameMutant(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	renderOwn(t, f, bibAgentName, true)
	cases := otherServiceAccounts(t, f)
	original := &unstructured.Unstructured{}
	original.SetGroupVersionKind(vapGVK)
	if err := f.admin.Get(ctx, client.ObjectKey{Name: policyReserve}, original); err != nil {
		t.Fatal(err)
	}
	conditions, _, _ := unstructured.NestedSlice(original.Object, "spec", "matchConditions")
	const from = "request.userInfo.username != 'system:serviceaccount:" + ns + ":takecare-operator'"
	mutated := make([]any, 0, len(conditions))
	found := false
	for _, c := range conditions {
		m := maps.Clone(c.(map[string]any))
		if m["expression"] == from {
			m["expression"] = "!request.userInfo.username.startsWith('system:')"
			found = true
		}
		mutated = append(mutated, m)
	}
	if !found {
		t.Fatalf("%s matches no %q: %v", policyReserve, from, conditions)
	}
	for name, try := range cases {
		if err := refusedWith(try(), policyReserve, msgReserved); err != nil {
			t.Fatalf("%s, before the mutant: %v", name, err)
		}
	}
	setReserveField(t, f, mutated, "spec", "matchConditions")
	for name, try := range cases {
		if err := poll(try); err != nil {
			t.Errorf("%s, with every system: username spared: %v", name, err)
		}
	}
	setReserveField(t, f, conditions, "spec", "matchConditions")
	for name, try := range cases {
		eventually(t, "the reserve restored, "+name, func() error { return refusedWith(try(), policyReserve, msgReserved) })
	}
}

// TestEngineReserveDeletion: on a reserved object being deleted, the one
// write a person (the garbage collector) may make is the removal of
// finalizers with nothing else changed; on a live object, not even that.
func TestEngineReserveDeletion(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	dry := client.DryRunAll
	renderOwn(t, f, bibAgentName, true)
	// Objects the operator never writes, under a role's prefix, held by
	// finalizers: written with the reserve unbound, as before an upgrade.
	held := heldFinalizers
	sandbox := byoAgent("takecare-doc-sandbox")
	sandbox.SetGroupVersionKind(sandboxAgentGVK)
	bare := &unstructured.Unstructured{}
	bare.SetGroupVersionKind(harnessGVK)
	bare.SetName("takecare-doc-bare")
	bare.SetNamespace(engineNS)
	heldCM := &unstructured.Unstructured{}
	heldCM.SetGroupVersionKind(configMapGVK)
	heldCM.SetName("takecare-doc-held-instructions")
	heldCM.SetNamespace(engineNS)
	heldCM.Object["data"] = map[string]any{instructionsMD: "x"}
	unbound(t, f, func() {
		for _, o := range []*unstructured.Unstructured{sandbox, bare, heldCM} {
			o.SetFinalizers(held)
			if err := f.admin.Create(ctx, o); err != nil {
				t.Fatalf("create %s %s: %v", o.GetKind(), o.GetName(), err)
			}
		}
	})
	live := map[string]client.Patch{
		"a finalizer removed from a live object": mergePatch(`{"metadata":{"finalizers":["example.invalid/a","example.invalid/b"]}}`),
		"a no-op update of a live object":        mergePatch(`{}`),
	}
	for name, p := range live {
		if err := refusedWith(f.admin.Patch(ctx, obj(heldCM), p, dry), policyReserve, msgReserved); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The deletions: the operator's in the foreground (the API server sets
	// foregroundDeletion, which the collector removes), the others held by
	// their finalizers.
	ref := func(gvk schema.GroupVersionKind, name string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetName(name)
		u.SetNamespace(engineNS)
		return u
	}
	agent := ref(agentGVK, bibAgentName)
	terminating := []*unstructured.Unstructured{
		agent, ref(modelConfigGVK, bibAgentName), ref(mcpServerGVK, bibServer(t, f)),
		ref(heldCM.GroupVersionKind(), bibAgentName+"-instructions"), sandbox, bare, heldCM,
	}
	for _, o := range terminating {
		if err := f.admin.Delete(ctx, obj(o), client.PropagationPolicy("Foreground")); err != nil {
			t.Fatalf("delete %s %s: %v", o.GetKind(), o.GetName(), err)
		}
	}
	strip := `"finalizers":null`
	refused := map[string]struct {
		o *unstructured.Unstructured
		p string
	}{
		"labels":               {agent, `{"metadata":{` + strip + `,"labels":{"example.invalid/x":"y"}}}`},
		"annotations":          {agent, `{"metadata":{` + strip + `,"annotations":{"example.invalid/x":"y"}}}`},
		"ownerReferences":      {agent, `{"metadata":{` + strip + `,"ownerReferences":[{"apiVersion":"v1","kind":"ConfigMap","name":"x","uid":"00000000-0000-0000-0000-000000000001"}]}}`},
		"generateName":         {agent, `{"metadata":{` + strip + `,"generateName":"takecare-doc-"}}`},
		"spec":                 {agent, `{"metadata":{` + strip + `},"spec":{"description":"another"}}`},
		"spec on a sandbox":    {sandbox, `{"metadata":{` + strip + `},"spec":{"description":"another"}}`},
		"data":                 {heldCM, `{"metadata":{` + strip + `},"data":{"instructions.md":"y"}}`},
		"binaryData":           {heldCM, `{"metadata":{` + strip + `},"binaryData":{"k":"eQ=="}}`},
		"immutable":            {heldCM, `{"metadata":{` + strip + `},"immutable":false}`},
		"finalizer multiset":   {heldCM, `{"metadata":{"finalizers":["example.invalid/a","example.invalid/a"]}}`},
		"no finalizer removed": {heldCM, `{}`},
	}
	for name, c := range refused {
		if err := refusedWith(f.admin.Patch(ctx, obj(c.o), mergePatch(c.p), dry), policyReserve, msgReserved); err != nil {
			t.Errorf("%s changed with the finalizers' removal on %s: %v", name, c.o.GetKind(), err)
		}
	}
	// The collector's removal, one finalizer then the rest, on each kind.
	if err := f.admin.Patch(ctx, obj(heldCM), mergePatch(`{"metadata":{"finalizers":["example.invalid/a","example.invalid/c"]}}`)); err != nil {
		t.Errorf("one finalizer removed from a ConfigMap being deleted: %v", err)
	}
	for _, o := range terminating {
		if err := f.admin.Patch(ctx, obj(o), mergePatch(`{"metadata":{`+strip+`}}`)); err != nil {
			t.Errorf("the finalizers' removal on %s %s being deleted: %v", o.GetKind(), o.GetName(), err)
			continue
		}
		if err := f.admin.Get(ctx, client.ObjectKeyFromObject(o), obj(o)); !apierrors.IsNotFound(err) {
			t.Errorf("%s %s once its finalizers are removed: want NotFound, got %v", o.GetKind(), o.GetName(), err)
		}
	}
}

// TestEngineReserveCost: the reserve judges a 512 KiB instructions
// ConfigMap within the CEL cost budget, and the API server's type check
// finds nothing to warn about. envtest runs no controller manager, whose
// status controller writes status.typeChecking: the test runs the same
// checker against the API server's schemas.
func TestEngineReserveCost(t *testing.T) {
	env := testenv.StartOperatorAdmission(t)
	f := &operatorFixture{admin: newClient(t, env.Admin), operator: newClient(t, env.Operator)}
	ctx := context.Background()
	eventually(t, "the reserve applies", func() error {
		return refusedWith(f.admin.Create(ctx, byoAgent("takecare-doc-theirs"), client.DryRunAll), policyReserve, msgReserved)
	})
	big := &unstructured.Unstructured{}
	big.SetGroupVersionKind(configMapGVK)
	big.SetName("takecare-doc-big-instructions")
	big.SetNamespace(engineNS)
	big.Object["data"] = map[string]any{instructionsMD: strings.Repeat("x", 512<<10)}
	big.SetFinalizers(heldFinalizers[:2])
	unbound(t, f, func() {
		if err := f.admin.Create(ctx, big.DeepCopy()); err != nil {
			t.Fatal(err)
		}
	})
	if err := refusedWith(f.admin.Patch(ctx, obj(big), mergePatch(`{"data":{"instructions.md":"y"}}`), client.DryRunAll), policyReserve, msgReserved); err != nil {
		t.Errorf("a change of a 512 KiB instructions ConfigMap: %v", err)
	}
	if err := f.admin.Delete(ctx, obj(big)); err != nil {
		t.Fatal(err)
	}
	if err := f.admin.Patch(ctx, obj(big), mergePatch(`{"metadata":{"finalizers":["example.invalid/b"]}}`)); err != nil {
		t.Errorf("one finalizer removed from a 512 KiB ConfigMap being deleted: %v", err)
	}
	if err := f.admin.Patch(ctx, obj(big), mergePatch(`{"metadata":{"finalizers":null}}`)); err != nil {
		t.Errorf("the last finalizer removed from a 512 KiB ConfigMap being deleted: %v", err)
	}
	p := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	if err := f.admin.Get(ctx, client.ObjectKey{Name: policyReserve}, p); err != nil {
		t.Fatal(err)
	}
	dc, err := discovery.NewDiscoveryClientForConfig(env.Admin)
	if err != nil {
		t.Fatal(err)
	}
	checker := &validating.TypeChecker{SchemaResolver: &resolver.ClientDiscoveryResolver{Discovery: dc}, RestMapper: f.admin.RESTMapper()}
	if w := checker.Check(p); len(w) != 0 {
		t.Errorf("the reserve's type check warns: %v", w)
	}
	// The checker skips a rule whose versions hold a wildcard, as the
	// kagent rule's do: a copy names each served version, so that the
	// kagent kinds are checked too.
	for _, version := range []string{agentGVK.Version, "v1alpha1"} {
		explicit := p.DeepCopy()
		explicit.Spec.MatchConstraints.ResourceRules[0].APIVersions = []string{version}
		if w := checker.Check(explicit); len(w) != 0 {
			t.Errorf("the reserve's type check, kagent.dev/%s: %v", version, w)
		}
	}
	// The checker skips a kind whose schema it cannot resolve: an ill-typed
	// probe must be reported for each kind, or the check did not run.
	probe := p.DeepCopy()
	probe.Spec.MatchConstraints.ResourceRules[0].APIVersions = []string{agentGVK.Version}
	probe.Spec.Validations = append(probe.Spec.Validations, admissionregistrationv1.Validation{Expression: "object.metadata.name == 1"})
	w := checker.Check(probe)
	if len(w) != 1 {
		t.Fatalf("the ill-typed probe: %d warnings, want 1: %v", len(w), w)
	}
	for _, kind := range []string{"Kind=Agent", "Kind=SandboxAgent", "Kind=AgentHarness", "Kind=ModelConfig", "Kind=RemoteMCPServer", "Kind=ConfigMap"} {
		if !strings.Contains(w[0].Warning, kind+":") {
			t.Errorf("the type check did not check %s: %s", kind, w[0].Warning)
		}
	}
}

// v1alpha1Object is a kagent.dev/v1alpha1 object of kind in the engine
// namespace, as kagent's older API serves it.
func v1alpha1Object(kind, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: agentGVK.Group, Version: "v1alpha1", Kind: kind})
	u.SetName(name)
	u.SetNamespace(engineNS)
	u.Object["spec"] = map[string]any{"description": "a person's"}
	if kind == "ModelConfig" {
		u.Object["spec"] = map[string]any{"model": "m"}
	}
	return u
}

// TestEngineReserveMutants: each clause of the reserve is needed. With one
// clause made true (or, for spec, read without the optional access), a
// case the reserve decides goes the other way, so that a weakened clause
// fails a test. Every clause of the collector's exception has its mutant
// but the operation's, whose removal fails closed: a creation has no old
// object to read.
func TestEngineReserveMutants(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	dry := client.DryRunAll
	renderOwn(t, f, bibAgentName, true)
	held := heldFinalizers
	cm := func(name string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(configMapGVK)
		u.SetName(name)
		u.SetNamespace(engineNS)
		u.Object["data"] = map[string]any{instructionsMD: "x"}
		u.SetFinalizers(held)
		return u
	}
	live, gone := cm("takecare-doc-live-instructions"), cm("takecare-doc-gone-instructions")
	sandbox := byoAgent("takecare-doc-gone")
	sandbox.SetGroupVersionKind(sandboxAgentGVK)
	sandbox.SetFinalizers(held)
	unbound(t, f, func() {
		for _, o := range []*unstructured.Unstructured{live, gone, sandbox} {
			if err := f.admin.Create(ctx, o); err != nil {
				t.Fatalf("create %s %s: %v", o.GetKind(), o.GetName(), err)
			}
		}
	})
	for _, o := range []*unstructured.Unstructured{gone, sandbox} {
		if err := f.admin.Delete(ctx, obj(o)); err != nil {
			t.Fatal(err)
		}
	}
	strip := `"finalizers":["example.invalid/a"]`
	admitted := func(o *unstructured.Unstructured, patch string) func() bool {
		return func() bool { return f.admin.Patch(ctx, obj(o), mergePatch(patch), dry) == nil }
	}
	refused := func(o *unstructured.Unstructured, patch string) func() bool {
		return func() bool { return f.admin.Patch(ctx, obj(o), mergePatch(patch), dry) != nil }
	}
	created := func(o client.Object) func() bool { return func() bool { return f.admin.Create(ctx, o, dry) == nil } }
	named := byoAgent("persons-named")
	named.SetGenerateName("takecare-guide-")
	const removed = "finalizersRemoved"
	mutants := []struct {
		name, variable, from, to string
		// caught says the mutant decides a case otherwise than the reserve.
		caught func() bool
	}{
		{"deletionTimestamp", removed, "oldObject.metadata.?deletionTimestamp.hasValue()", mutTrue, admitted(live, `{"metadata":{`+strip+`}}`)},
		{"generateName", removed, "object.metadata.?generateName == oldObject.metadata.?generateName", mutTrue, admitted(gone, `{"metadata":{`+strip+`,"generateName":"takecare-doc-"}}`)},
		{"labels kept", removed, "object.metadata.?labels == oldObject.metadata.?labels", mutTrue, admitted(gone, `{"metadata":{`+strip+`,"labels":{"example.invalid/x":"y"}}}`)},
		{"annotations kept", removed, "object.metadata.?annotations == oldObject.metadata.?annotations", mutTrue, admitted(gone, `{"metadata":{`+strip+`,"annotations":{"example.invalid/x":"y"}}}`)},
		{"ownerReferences", removed, "object.metadata.?ownerReferences == oldObject.metadata.?ownerReferences", mutTrue, admitted(gone, `{"metadata":{`+strip+`,"ownerReferences":[{"apiVersion":"v1","kind":"ConfigMap","name":"x","uid":"00000000-0000-0000-0000-000000000001"}]}}`)},
		{"fewer", removed, "variables.nf.size() < variables.of.size()", mutTrue, admitted(gone, `{}`)},
		{"multiset", removed, "variables.nf.all(f, variables.nf.filter(x, x == f).size() <= variables.of.filter(x, x == f).size())", mutTrue, admitted(gone, `{"metadata":{"finalizers":["example.invalid/a","example.invalid/a"]}}`)},
		{"spec kept", removed, "dyn(object).?spec == dyn(oldObject).?spec", mutTrue, admitted(sandbox, `{"metadata":{`+strip+`},"spec":{"description":"another"}}`)},
		{"data kept", removed, "dyn(object).?data == dyn(oldObject).?data", mutTrue, admitted(gone, `{"metadata":{`+strip+`},"data":{"instructions.md":"y"}}`)},
		{"binaryData", removed, "dyn(object).?binaryData == dyn(oldObject).?binaryData", mutTrue, admitted(gone, `{"metadata":{`+strip+`},"binaryData":{"k":"eQ=="}}`)},
		{"immutable", removed, "dyn(object).?immutable == dyn(oldObject).?immutable", mutTrue, admitted(gone, `{"metadata":{`+strip+`},"immutable":false}`)},
		{"spec read without the optional access", removed, "dyn(object).?spec == dyn(oldObject).?spec", "dyn(object).spec == dyn(oldObject).spec", refused(gone, `{"metadata":{`+strip+`}}`)},
		{"reserved: the generated name", varReserved, "[object.metadata.name, object.metadata.?generateName.orValue('')]", "[object.metadata.name]", created(named)},
		{"reserved: the prefixes", varReserved, "variables.prefixes.exists(p, n.startsWith(p))", mutTrue, func() bool { return f.admin.Create(ctx, byoAgent("persons-agent"), dry) != nil }},
		{"reserved: the instructions alone", varReserved, "(request.resource.group == 'kagent.dev' || n.endsWith('-instructions'))", mutTrue, func() bool {
			return f.admin.Create(ctx, configMap(engineNS, "takecare-doc-bib-skills-init", nil), dry) != nil
		}},
		{"reserved: the instructions", varReserved, "(request.resource.group == 'kagent.dev' || n.endsWith('-instructions'))", "request.resource.group == 'kagent.dev'", created(configMap(engineNS, "takecare-mecano-theirs-instructions", nil))},
	}
	original := &unstructured.Unstructured{}
	original.SetGroupVersionKind(vapGVK)
	if err := f.admin.Get(ctx, client.ObjectKey{Name: policyReserve}, original); err != nil {
		t.Fatal(err)
	}
	variables, _, _ := unstructured.NestedSlice(original.Object, "spec", "variables")
	// Every clause of the exception but the operation's has a mutant.
	covered := map[string]bool{"request.operation == 'UPDATE'": true}
	for _, m := range mutants {
		if m.variable == removed {
			covered[m.from] = true
		}
	}
	for _, v := range variables {
		if v.(map[string]any)["name"] != removed {
			continue
		}
		for clause := range strings.SplitSeq(v.(map[string]any)["expression"].(string), "&&") {
			if c := strings.TrimSpace(clause); !covered[c] {
				t.Errorf("the clause %q has no mutant", c)
			}
		}
	}
	for _, m := range mutants {
		if m.caught() {
			t.Errorf("%s: the reserve itself decides its case otherwise", m.name)
			continue
		}
		setVariable(t, f, variables, m.variable, m.from, m.to)
		err := poll(func() error {
			if m.caught() {
				return nil
			}
			return errors.New("the mutant decides as the reserve")
		})
		if err != nil {
			t.Errorf("mutant %s: %v", m.name, err)
		}
		setReserveField(t, f, variables, "spec", "variables")
		eventually(t, "the reserve restored after "+m.name, func() error {
			if m.caught() {
				return errors.New("not yet")
			}
			return nil
		})
	}
	// The validation itself: without the exception, the collector's
	// removal is refused.
	validations, _, _ := unstructured.NestedSlice(original.Object, "spec", "validations")
	weak := maps.Clone(validations[0].(map[string]any))
	weak["expression"] = "!variables.reserved"
	setValidations(t, f, policyReserve, []any{weak})
	if err := poll(func() error {
		if refused(gone, `{"metadata":{`+strip+`}}`)() {
			return nil
		}
		return errors.New("the collector's removal still admitted")
	}); err != nil {
		t.Errorf("the validation without the exception: %v", err)
	}
	setValidations(t, f, policyReserve, validations)
}

// TestEngineReserveFinalizers: the collector's removal is judged on the
// multiset of finalizers, whose cost grows with their square: at a count
// an object really holds it is admitted. Measured against the API
// server's CEL budget: admitted up to 300 finalizers on one reserved
// object, refused from about 325 (spec 02).
func TestEngineReserveFinalizers(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	many := make([]string, 64)
	for i := range many {
		many[i] = fmt.Sprintf("example.invalid/f%02d", i)
	}
	o := &unstructured.Unstructured{}
	o.SetGroupVersionKind(configMapGVK)
	o.SetName("takecare-doc-many-instructions")
	o.SetNamespace(engineNS)
	o.SetFinalizers(many)
	unbound(t, f, func() {
		if err := f.admin.Create(ctx, o.DeepCopy()); err != nil {
			t.Fatal(err)
		}
	})
	if err := f.admin.Delete(ctx, obj(o)); err != nil {
		t.Fatal(err)
	}
	fewer, _ := json.Marshal(map[string]any{"metadata": map[string]any{"finalizers": many[1:]}})
	if err := f.admin.Patch(ctx, obj(o), mergePatch(string(fewer))); err != nil {
		t.Errorf("one of 64 finalizers removed from a ConfigMap being deleted: %v", err)
	}
	if err := f.admin.Patch(ctx, obj(o), mergePatch(`{"metadata":{"finalizers":null}}`)); err != nil {
		t.Errorf("the other 63 removed: %v", err)
	}
}

// obj is a fresh object of o's kind, namespace and name.
func obj(o *unstructured.Unstructured) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(o.GroupVersionKind())
	u.SetName(o.GetName())
	u.SetNamespace(o.GetNamespace())
	return u
}

// unbound runs write with the reserve's binding removed, as before the
// chart installed it, then restores the binding (at the test's end too,
// should write stop it) and waits until the reserve refuses again.
func unbound(t *testing.T, f *operatorFixture, write func()) {
	t.Helper()
	ctx := context.Background()
	b := &unstructured.Unstructured{}
	b.SetGroupVersionKind(bindingGVK)
	if err := f.admin.Get(ctx, client.ObjectKey{Name: policyReserve}, b); err != nil {
		t.Fatal(err)
	}
	restore := func() error {
		again := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": b.GetAPIVersion(), "kind": b.GetKind(),
			"metadata": map[string]any{"name": b.GetName(), "labels": b.GetLabels()},
			"spec":     b.Object["spec"],
		}}
		return client.IgnoreAlreadyExists(f.admin.Create(ctx, again))
	}
	if err := f.admin.Delete(ctx, b); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restore() })
	probe := func() error { return f.admin.Create(ctx, byoAgent("takecare-doc-probe"), client.DryRunAll) }
	eventually(t, "the reserve unbound", probe)
	write()
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the reserve bound again", func() error { return refusedWith(probe(), policyReserve, msgReserved) })
}

// setVariable replaces from with to in the expression of the reserve's
// variable name, on the live policy.
func setVariable(t *testing.T, f *operatorFixture, variables []any, name, from, to string) {
	t.Helper()
	mutated := make([]any, 0, len(variables))
	found := false
	for _, v := range variables {
		m := maps.Clone(v.(map[string]any))
		if expr, _ := m["expression"].(string); m["name"] == name && strings.Contains(expr, from) {
			m["expression"] = strings.Replace(expr, from, to, 1)
			found = true
		}
		mutated = append(mutated, m)
	}
	if !found {
		t.Fatalf("the reserve's variable %s holds no %q", name, from)
	}
	setReserveField(t, f, mutated, "spec", "variables")
}

// setReserveField sets a field of the live reserve, retried on conflicts.
func setReserveField(t *testing.T, f *operatorFixture, value []any, path ...string) {
	t.Helper()
	ctx := context.Background()
	const policy = policyReserve
	err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, settle, true, func(ctx context.Context) (bool, error) {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(vapGVK)
		if err := f.admin.Get(ctx, client.ObjectKey{Name: policy}, u); err != nil {
			return false, err
		}
		if err := unstructured.SetNestedSlice(u.Object, value, path...); err != nil {
			return false, err
		}
		return f.admin.Update(ctx, u) == nil, nil
	})
	if err != nil {
		t.Fatalf("set %v of %s: %v", path, policy, err)
	}
}
