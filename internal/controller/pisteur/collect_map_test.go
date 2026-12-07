// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// mapOnly answers map_at from a fake's entries, whatever the endpoint.
type mapOnly struct{ f *fakeCluster }

func (m mapOnly) Call(_ context.Context, _ mcp.Endpoint, _ string, args map[string]any) (mcp.Result, error) {
	return m.f.mapAt(args)
}

// A Map whose answer holds a key the API refuses as a finding's entity does
// not stop the sweep: the API server admits the status, the finding carries
// the valid key of its object, and Degraded counts the key left out. Kept,
// that key would be the finding's entity (it sorts first) and the whole
// status write would be refused, at this sweep and every later one.
func TestMapKeyTheAPIRefuses(t *testing.T) {
	// GW-02's object on a platform with no Ranger, as a Map source names it.
	source := []map[string]string{{sourceKubernetes: "/TakeCareRanger/main"}}
	f := &fakeCluster{entries: map[string][]map[string]string{
		"agent/ranger":    source,
		"identity/ranger": source,
	}}
	h := start(t, func(r *Reconciler) { r.Caller = mapOnly{f} })
	c := connectorOf(connMap, []v1alpha1.ConnectorType{v1alpha1.ConnectorMap}, nil)
	h.must(h.c.Create(h.ctx, c))
	c.Status.Tools = []v1alpha1.ToolStatus{{Name: mcp.MapListTool, Class: v1alpha1.ToolRead, Source: v1alpha1.ToolSourceAnnotation}}
	meta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Test"})
	h.must(h.c.Status().Update(h.ctx, c))
	h.eventually("the ready Map connector in the operator's cache", func() (bool, string) {
		var cached v1alpha1.TakeCareConnector
		err := h.cache.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: connMap}, &cached)
		return err == nil && meta.IsStatusConditionTrue(cached.Status.Conditions, v1alpha1.ConditionReady), fmt.Sprint(err)
	})

	h.pisteur(func(p *v1alpha1.TakeCarePisteur) { p.Spec.Connectors.Map = connMap })
	p := h.sweptWith("GW-02 RangerAbsent")
	if got := p.Status.Findings[0].Entity; got != "identity/ranger" {
		t.Errorf("the finding's entity: %q, want the valid key of its object", got)
	}
	d := meta.FindStatusCondition(p.Status.Conditions, v1alpha1.ConditionDegraded)
	if d == nil || !strings.Contains(d.Message, "keys of the Map that are no entity key: 1") {
		t.Errorf("Degraded does not count the key left out: %+v", d)
	}
}
