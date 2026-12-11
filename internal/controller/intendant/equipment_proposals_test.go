// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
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

// A customer's server by URL chooses its tool names: one of 300
// characters (MCP only says SHOULD within 128) leaves the survey's status
// valid against its CRD, every evidence item within 253 characters, where
// the status patch would otherwise fail and lose the whole outcome.
func TestEquipmentProposalsLongToolName(t *testing.T) {
	objs := eqObjects()
	kube := objs[1].(*v1alpha1.TakeCareConnector)
	long := strings.Repeat("x", 300)
	kube.Status.Tools = append(kube.Status.Tools, v1alpha1.ToolStatus{Name: long, Digest: eqDigest(24)})
	w := eqRunner(t, objs...)
	s := objs[4].(*v1alpha1.TakeCareSurvey)
	got, layer, err := w.equipmentProposals(t.Context(), s, &v1alpha1.TakeCareIntendant{Name: Kind, Namespace: ns})
	if err != nil || layer != nil {
		t.Fatalf("equipment proposals: %v, layer %+v", err, layer)
	}
	added := false
	for _, p := range got.Items {
		for _, e := range p.Evidence {
			added = added || strings.HasPrefix(e, "added tool long-name-sha256:")
		}
	}
	if !added {
		t.Errorf("the long tool is not named by its digest: %+v", got.Items)
	}
	s.Status.EquipmentProposals = got
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range validation.ValidateCustomResource(nil, obj, surveySchema(t)) {
		t.Errorf("the survey's status does not validate: %v", e)
	}
	var cm corev1.ConfigMap
	if err := w.Client.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: got.ConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cm.Data[toolsetsKey], long) {
		t.Errorf("the toolsets record holds the 300-character name")
	}
}

// The tool sets count within the ConfigMap's bound: a record past it is
// left out, never written past 900 KiB.
func TestEquipmentDataToolsetsBound(t *testing.T) {
	big := make([]equipment.ToolsetTool, 0, 5000)
	for i := range 5000 {
		big = append(big, equipment.ToolsetTool{Name: fmt.Sprintf("%0128d", i), Digest: eqDigest(i)})
	}
	p := v1alpha1.EquipmentProposal{ID: "0123456789abcdef", Action: v1alpha1.ProposalAdd, Kind: v1alpha1.EquipmentKindMcpServer, Name: "x"}
	data, err := equipmentData(equipment.Proposed{Toolsets: equipment.Toolsets{eqDigest(1): big}, Items: []v1alpha1.EquipmentProposal{p}})
	if err != nil {
		t.Fatal(err)
	}
	size := 0
	for k, v := range data {
		size += len(k) + len(v)
	}
	if size > maxProposalsData || data[toolsetsKey] != "{}\n" || data[p.ID] == "" {
		t.Errorf("%d bytes, toolsets %.40q, proposal kept %t", size, data[toolsetsKey], data[p.ID] != "")
	}
}

// surveySchema validates against the TakeCareSurvey CRD's schema, as the
// API server does on a status patch.
func surveySchema(t *testing.T) validation.SchemaCreateValidator {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "config", "crd", "takecare.agaetis.fr_takecaresurveys.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	for _, v := range crd.Spec.Versions {
		if v.Name != v1alpha1.GroupVersion.Version || v.Schema == nil {
			continue
		}
		var internal apiextensions.JSONSchemaProps
		if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v.Schema.OpenAPIV3Schema, &internal, nil); err != nil {
			t.Fatal(err)
		}
		validator, _, err := validation.NewSchemaValidator(&internal)
		if err != nil {
			t.Fatal(err)
		}
		return validator
	}
	t.Fatalf("no %s schema in the TakeCareSurvey CRD", v1alpha1.GroupVersion.Version)
	return nil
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
