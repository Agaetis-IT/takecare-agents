// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/equipment/roleset"
)

// toolsetsKey is the key of the equipment ConfigMap that holds the tool
// sets seen, by name and digest, for the next survey (spec 18 §6.1).
const toolsetsKey = "toolsets"

// LayerEquipment is the layer that says why a survey made no equipment
// proposal: a list that does not validate.
const LayerEquipment = "equipment"

// equipmentRef names the equipment list in a not-seen line.
const equipmentRef = "takecareequipmentlist/" + equipment.ListName

// equipmentProposals computes a survey's proposals to the equipment list
// (spec 18 §6.1), operator code, no model: from the list, the connectors
// and the role kinds of the Intendant's namespace, the instruction sets
// this operator carries, and the previous survey's record. The list, the
// connectors and the roles are read outside the cache: a survey is rare,
// and a first cached read of a kind would start its informer inside the
// survey's time. It writes the full set, with the tool sets seen, into the
// survey's equipment ConfigMap. A list that does not validate gives no
// proposal and its not-seen line.
func (w *Runner) equipmentProposals(ctx context.Context, s *v1alpha1.TakeCareSurvey, in *v1alpha1.TakeCareIntendant) (*v1alpha1.EquipmentProposals, *v1alpha1.SurveyLayer, error) {
	l, err := equipment.Read(ctx, w.Reader)
	if err != nil {
		return nil, nil, err
	}
	var conns v1alpha1.TakeCareConnectorList
	if err := w.Reader.List(ctx, &conns, client.InNamespace(in.Namespace)); err != nil {
		return nil, nil, fmt.Errorf("list the connectors: %w", err)
	}
	carried, err := w.carried(ctx, in.Namespace)
	if err != nil {
		return nil, nil, err
	}
	input := equipment.ProposalInput{List: l, Connectors: conns.Items, Carried: carried}
	input.PrevUnused, input.PrevToolsets = w.previousRecord(ctx, s)
	res := equipment.Propose(input)
	if res.Invalid != nil {
		reason := "the equipment list does not validate, no equipment proposal: " + res.Invalid.Error()
		return nil, &v1alpha1.SurveyLayer{Name: LayerEquipment, NotSeen: []v1alpha1.NotSeen{{Ref: equipmentRef, Reason: reason[:min(len(reason), 1024)]}}}, nil
	}
	name := equipmentName(s.Name)
	data, err := equipmentData(res)
	if err != nil {
		return nil, nil, err
	}
	if err := w.recordProposals(ctx, s, name, data); err != nil {
		return nil, nil, err
	}
	out := &v1alpha1.EquipmentProposals{Counts: res.Counts(), ConfigMap: name, Unused: res.Unused}
	out.Items = res.Items[:min(len(res.Items), v1alpha1.MaxEquipmentProposals)]
	return out, nil, nil
}

// equipmentData is the equipment ConfigMap's data: each proposal by its
// id, and the tool sets seen, within maxProposalsData; the proposals that
// do not fit are left out, and review says how many it did not read. The
// tool sets count within the bound first: their tools and names are
// bounded (equipment.MaxToolsetTools, a tool name's bound), and a record
// past it anyway is left out, the next survey's Update then naming no
// tool.
func equipmentData(res equipment.Proposed) (map[string]string, error) {
	sets, err := yaml.Marshal(res.Toolsets)
	if err != nil {
		return nil, fmt.Errorf("marshal the tool sets: %w", err)
	}
	if len(toolsetsKey)+len(sets) > maxProposalsData {
		sets = []byte("{}\n")
	}
	data := map[string]string{toolsetsKey: string(sets)}
	size := len(toolsetsKey) + len(sets)
	for _, p := range res.Items {
		b, err := yaml.Marshal(p)
		if err != nil {
			return nil, fmt.Errorf("marshal equipment proposal %s: %w", p.ID, err)
		}
		if size+len(p.ID)+len(b) > maxProposalsData {
			break
		}
		data[p.ID], size = string(b), size+len(p.ID)+len(b)
	}
	return data, nil
}

// roleLists holds an empty list of each role kind, by role.
func roleLists() map[v1alpha1.EquipmentRole]client.ObjectList {
	return map[v1alpha1.EquipmentRole]client.ObjectList{
		v1alpha1.EquipmentRoleDoc:       &v1alpha1.TakeCareDocList{},
		v1alpha1.EquipmentRoleKine:      &v1alpha1.TakeCareKineList{},
		v1alpha1.EquipmentRoleMecano:    &v1alpha1.TakeCareMecanoList{},
		v1alpha1.EquipmentRoleGuide:     &v1alpha1.TakeCareGuideList{},
		v1alpha1.EquipmentRoleIntendant: &v1alpha1.TakeCareIntendantList{},
		v1alpha1.EquipmentRoleCoach:     &v1alpha1.TakeCareCoachList{},
	}
}

// warmRoleKinds reads each role kind once in the operator's namespace,
// before the runner takes a survey: the first read of a kind can wait
// about a second (on a fresh API server, its resource's storage starts
// then), which would otherwise fall inside the first survey's time, its
// import's share of the pass timeout included (spec 10 §4). An error only
// costs that wait later.
func (w *Runner) warmRoleKinds(ctx context.Context) {
	if w.Reader == nil || w.OperatorNamespace == "" {
		return
	}
	for r, l := range roleLists() {
		if err := w.Reader.List(ctx, l, client.InNamespace(w.OperatorNamespace), client.Limit(1)); err != nil {
			log.FromContext(ctx).V(1).Info("a role kind is not read yet", "role", string(r), "error", err.Error())
		}
	}
}

// carried holds, for each role kind with a resource in namespace, the
// digest of the instruction set this operator carries.
func (w *Runner) carried(ctx context.Context, namespace string) (map[v1alpha1.EquipmentRole]string, error) {
	lists := roleLists()
	digests := roleset.Digests()
	out := map[v1alpha1.EquipmentRole]string{}
	for _, r := range equipment.Roles() {
		l := lists[r]
		if err := w.Reader.List(ctx, l, client.InNamespace(namespace)); err != nil {
			return nil, fmt.Errorf("list the %s roles: %w", r, err)
		}
		if meta.LenList(l) > 0 {
			out[r] = digests[r]
		}
	}
	return out, nil
}

// previousRecord is what the Intendant's previous Completed survey
// recorded: the entries and digests it found unused, and the tool sets
// its ConfigMap holds. Nothing when it has none or it cannot be read: the
// next survey then proposes no Remove, and an Update names no tool.
func (w *Runner) previousRecord(ctx context.Context, s *v1alpha1.TakeCareSurvey) ([]string, equipment.Toolsets) {
	logger := log.FromContext(ctx).WithValues("survey", s.Name)
	var ss v1alpha1.TakeCareSurveyList
	if err := w.Client.List(ctx, &ss, client.InNamespace(s.Namespace)); err != nil {
		logger.Error(err, "list the surveys: the previous survey's equipment record is not read")
		return nil, nil
	}
	var prev *v1alpha1.TakeCareSurvey
	for i := range ss.Items {
		o := &ss.Items[i]
		if o.Name == s.Name || o.Spec.IntendantRef.Name != s.Spec.IntendantRef.Name || o.Status.Phase != v1alpha1.RunCompleted ||
			o.Status.EquipmentProposals == nil || o.CreationTimestamp.After(s.CreationTimestamp.Time) {
			continue
		}
		if prev == nil || o.CreationTimestamp.After(prev.CreationTimestamp.Time) ||
			o.CreationTimestamp.Equal(&prev.CreationTimestamp) && o.Name > prev.Name {
			prev = o
		}
	}
	if prev == nil {
		return nil, nil
	}
	eq := prev.Status.EquipmentProposals
	var cm corev1.ConfigMap
	if err := w.Reader.Get(ctx, client.ObjectKey{Namespace: prev.Namespace, Name: eq.ConfigMap}, &cm); err != nil {
		if !apierrors.IsNotFound(err) {
			logger.Error(err, "read the previous survey's equipment ConfigMap", "configMap", eq.ConfigMap)
		}
		return eq.Unused, nil
	}
	var sets equipment.Toolsets
	if err := yaml.Unmarshal([]byte(cm.Data[toolsetsKey]), &sets); err != nil {
		logger.Error(err, "read the previous survey's tool sets", "configMap", eq.ConfigMap)
		return eq.Unused, nil
	}
	return eq.Unused, sets
}
