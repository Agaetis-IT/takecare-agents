// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/equipment/roleset"
)

// shopNS is the demo's shop, a namespace and a connector's name.
const shopNS = "shop"

func eqDigest(n int) string { return fmt.Sprintf("sha256:%064x", n) }

func eqObjects() []client.Object {
	at := func(m int) metav1.Time { return metav1.NewTime(time.Date(2026, 12, 10, 10, m, 0, 0, time.UTC)) }
	kube := &v1alpha1.TakeCareConnector{Name: connCluster, Namespace: ns}
	kube.Spec.MCP.Addon = connCluster
	kube.Status.ToolsDigest = eqDigest(2)
	kube.Status.Tools = []v1alpha1.ToolStatus{{Name: "list", Digest: eqDigest(20)}, {Name: "get", Digest: eqDigest(22)}}
	shop := &v1alpha1.TakeCareConnector{Name: shopNS, Namespace: ns}
	shop.Spec.MCP.URL = "https://runbooks.shop.example.internal/mcp"
	shop.Status.ToolsDigest = eqDigest(3)
	prev := &v1alpha1.TakeCareSurvey{Name: "s-1", Namespace: ns, CreationTimestamp: at(1)}
	prev.Spec.IntendantRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareIntendant, Name: Kind}
	prev.Status.Phase = v1alpha1.RunCompleted
	prev.Status.EquipmentProposals = &v1alpha1.EquipmentProposals{ConfigMap: equipmentName("s-1"), Unused: []string{"McpServer/gone"}}
	sets, _ := yaml.Marshal(equipment.Toolsets{eqDigest(1): {{Name: "list", Digest: eqDigest(20)}, {Name: "get", Digest: eqDigest(21)}, {Name: "old", Digest: eqDigest(23)}}})
	cur := &v1alpha1.TakeCareSurvey{Name: "s-2", Namespace: ns, CreationTimestamp: at(2), UID: "uid-2"}
	cur.Spec.IntendantRef = prev.Spec.IntendantRef
	return []client.Object{
		&v1alpha1.TakeCareEquipmentList{Name: equipment.ListName, Spec: v1alpha1.TakeCareEquipmentListSpec{
			MCPServers: []v1alpha1.EquipmentMCPServer{
				{Name: connCluster, Addon: connCluster, ToolsDigests: []v1alpha1.EquipmentDigest{v1alpha1.EquipmentDigest(eqDigest(1))}},
				{Name: "gone", Addon: "gone", ToolsDigests: []v1alpha1.EquipmentDigest{v1alpha1.EquipmentDigest(eqDigest(9))}},
			}}},
		kube, shop, prev, cur,
		&corev1.ConfigMap{Name: equipmentName("s-1"), Namespace: ns, Data: map[string]string{toolsetsKey: string(sets)}},
		&v1alpha1.TakeCareDoc{Name: "doc", Namespace: ns},
	}
}

func eqRunner(t *testing.T, objs ...client.Object) *Runner {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{v1alpha1.AddToScheme, corev1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	return &Runner{Client: c, Reader: c}
}

// Spec 18 §6.1: the survey's equipment proposals, from the cache and the
// previous survey's record: an Add, an Update naming the tools that
// changed, a Remove of an entry unused twice; the full set and the tool
// sets in the survey's own ConfigMap, never in the proposals'.
func TestEquipmentProposalsRecorded(t *testing.T) {
	objs := eqObjects()
	w := eqRunner(t, objs...)
	s := objs[4].(*v1alpha1.TakeCareSurvey)
	in := &v1alpha1.TakeCareIntendant{Name: Kind, Namespace: ns}
	got, layer, err := w.equipmentProposals(t.Context(), s, in)
	if err != nil || layer != nil {
		t.Fatalf("equipment proposals: %v, layer %+v", err, layer)
	}
	lines := make([]string, 0, len(got.Items))
	for _, p := range got.Items {
		lines = append(lines, fmt.Sprintf("%s %s %s %s", p.Action, p.Kind, p.Name, strings.Join(p.Evidence, ";")))
	}
	want := []string{
		"Add Instructions Doc " + roleset.Digests()[v1alpha1.EquipmentRoleDoc],
		"Remove McpServer gone ",
		"Update McpServer kubernetes new " + eqDigest(2) + ";removed tool old;changed tool get",
		"Add McpServer shop " + eqDigest(3),
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("proposals:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if got.Counts != (v1alpha1.ProposalCounts{Add: 2, Update: 1, Remove: 1, Total: 4}) || got.ConfigMap != "survey-s-2-equipment" {
		t.Errorf("counts %+v, ConfigMap %s", got.Counts, got.ConfigMap)
	}
	var cm corev1.ConfigMap
	if err := w.Client.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: got.ConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	if len(cm.Data) != 5 || !strings.Contains(cm.Data[toolsetsKey], eqDigest(22)) || !ownedBySurvey(&cm, "s-2") {
		t.Errorf("the equipment ConfigMap: %d keys, owners %+v, toolsets %q", len(cm.Data), cm.OwnerReferences, cm.Data[toolsetsKey])
	}
	for _, p := range got.Items {
		var back v1alpha1.EquipmentProposal
		if err := yaml.UnmarshalStrict([]byte(cm.Data[p.ID]), &back); err != nil || back.ID != p.ID {
			t.Errorf("the ConfigMap's %s: %v %+v", p.ID, err, back)
		}
	}
	var none corev1.ConfigMap
	if err := w.Client.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: proposalsName("s-2")}, &none); err == nil {
		t.Errorf("the Map's proposals ConfigMap was written by the equipment proposals")
	}
}

// Q9 of the lot: a list that does not validate gives no proposal and one
// not-seen line in an equipment layer; nothing is written.
func TestEquipmentProposalsInvalidList(t *testing.T) {
	objs := eqObjects()
	l := objs[0].(*v1alpha1.TakeCareEquipmentList)
	l.Spec.MCPServers[1].Name = l.Spec.MCPServers[0].Name
	w := eqRunner(t, objs...)
	got, layer, err := w.equipmentProposals(t.Context(), objs[4].(*v1alpha1.TakeCareSurvey), &v1alpha1.TakeCareIntendant{Name: Kind, Namespace: ns})
	if err != nil || got != nil || layer == nil || layer.Name != LayerEquipment || len(layer.NotSeen) != 1 ||
		layer.NotSeen[0].Ref != "takecareequipmentlist/main" || !strings.Contains(layer.NotSeen[0].Reason, "listed twice") {
		t.Fatalf("got %+v, layer %+v, err %v", got, layer, err)
	}
	var cm corev1.ConfigMap
	if err := w.Client.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: equipmentName("s-2")}, &cm); err == nil {
		t.Errorf("an equipment ConfigMap was written for an invalid list")
	}
}

// The digest counts the equipment proposals by action and names them in
// what is left of its first 20 keys, in its own section; its Map part is
// unchanged.
func TestDigestEquipment(t *testing.T) {
	s, ps := digestSurvey()
	before := NewDigest(s, ps).Message()
	s.Status.EquipmentProposals = &v1alpha1.EquipmentProposals{Counts: v1alpha1.ProposalCounts{Add: 30, Update: 1, Total: 31}}
	for i := range 20 {
		s.Status.EquipmentProposals.Items = append(s.Status.EquipmentProposals.Items,
			v1alpha1.EquipmentProposal{Action: v1alpha1.ProposalAdd, Kind: v1alpha1.EquipmentKindMcpServer, Name: fmt.Sprintf("server-%02d", i)})
	}
	s.Status.EquipmentProposals.Items[0].Name = "Not*A*Name"
	d := NewDigest(s, ps)
	if len(d.Keys)+len(d.EquipmentKeys) != DigestKeys || d.EquipmentMore != 31-len(d.EquipmentKeys) || d.EquipmentKeys[0] != "Add McpServer ?" {
		t.Errorf("keys %d + %d, more %d, first %q", len(d.Keys), len(d.EquipmentKeys), d.EquipmentMore, d.EquipmentKeys[0])
	}
	m := d.Message()
	if !strings.Contains(m.Text, EquipmentLine+"Add 30 · Update 1 · Remove 0\n") || !strings.Contains(m.Text, "\nand 14 more\nSurvey ") {
		t.Errorf("the text:\n%s", m.Text)
	}
	if len(m.Blocks) != len(before.Blocks)+1 || !strings.HasPrefix(m.Text, strings.TrimSuffix(before.Text[:strings.Index(before.Text, "Survey ")], "\n")) {
		t.Errorf("the Map part changed:\n%s\nbefore:\n%s", m.Text, before.Text)
	}
}
