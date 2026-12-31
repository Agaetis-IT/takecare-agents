// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// At an upgrade the operator may write the ModelConfig before the new
// release's admission policy is in force: the write is refused, and it
// comes back by itself once the policy admits it, with no other event, on
// a Coach whose agent is Ready.
func TestModelConfigRefusedAtTheUpgradeComesBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := testenv.StartOperatorAdmission(t)
	f := startOn(t, env)
	operator, err := client.New(env.Operator, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.platform(t)
	f.connector(t, connK8s, v1alpha1.ConnectorCluster, k8sTools, true)
	f.connector(t, connProm, v1alpha1.ConnectorMetrics, tools([]string{collect.QueryTool, queryRange}), true)
	f.coach(t, coachName, nil)
	f.agentReady(t)
	f.waitCondition(t, coachName, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)

	const headers = "defaultHeaders"
	header := func() any {
		m, err := f.get(modelConfigGVK, engineNS, coachAgent)
		if err != nil {
			t.Fatal(err)
		}
		return m.Object["spec"].(map[string]any)[headers]
	}
	// 0.9.0's policy knows no defaultHeaders.
	key := client.ObjectKey{Name: "takecare-operator-model-configs"}
	policy := func() *unstructured.Unstructured {
		p := &unstructured.Unstructured{}
		p.SetGroupVersionKind(schema.GroupVersionKind{Group: "admissionregistration.k8s.io", Version: "v1", Kind: "ValidatingAdmissionPolicy"})
		if err := f.c.Get(ctx, key, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	validate := func(validations []any) {
		if err := testenv.Update(ctx, f.c, policy(), func(p *unstructured.Unstructured) {
			p.Object["spec"].(map[string]any)["validations"] = validations
		}); err != nil {
			t.Fatal(err)
		}
	}
	current, _, _ := unstructured.NestedSlice(policy().Object, "spec", "validations")
	var old []any
	for _, v := range current {
		v := v.(map[string]any)
		expression := v["expression"].(string)
		if strings.Contains(expression, ".?"+headers) {
			continue
		}
		before := maps.Clone(v)
		before["expression"] = strings.Replace(expression, ", '"+headers+"'", "", 1)
		old = append(old, before)
	}
	if len(old) != len(current)-1 {
		t.Fatalf("0.9.0's policy has %d validations of %d, want one less", len(old), len(current))
	}
	validate(old)
	write := func(value string, opts ...client.PatchOption) error {
		m := &unstructured.Unstructured{}
		m.SetGroupVersionKind(modelConfigGVK)
		m.SetNamespace(engineNS)
		m.SetName(coachAgent)
		return operator.Patch(ctx, m, client.RawPatch(types.MergePatchType, []byte(`{"spec":{"`+headers+`":`+value+`}}`)), opts...)
	}
	eventually(t, "0.9.0's policy in force", func() (bool, string) {
		err := write(`{"Connection":"close"}`, client.DryRunAll)
		return err != nil && strings.Contains(err.Error(), key.Name), fmt.Sprint(err)
	})
	// The ModelConfig as 0.9.0 rendered it: its event is the last one.
	if err := write("null"); err != nil {
		t.Fatal(err)
	}
	f.waitCondition(t, coachName, v1alpha1.ConditionModelResolved, metav1.ConditionFalse, engine.ReasonObjectDrifted)
	c := f.getCoach(t, coachName)
	if !meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionEngineReady) || header() != nil {
		t.Fatalf("while refused: header %v, %s; want none, the agent Ready", header(), describe(c))
	}

	validate(current)
	eventually(t, "the header with no other event", func() (bool, string) {
		return cmp.Equal(header(), any(map[string]any{"Connection": "close"})), describe(f.getCoach(t, coachName))
	})
	f.waitCondition(t, coachName, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
}
