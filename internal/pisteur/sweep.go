// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"cmp"
	"encoding/json"
	"slices"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Result is one sweep's outcome, before the controller dates it.
type Result struct {
	// Findings are every open finding of the enabled checks, sorted by
	// severity, check and object, the floor not applied.
	Findings []v1alpha1.PisteurFinding
	// Checks is each check of the catalog and its state.
	Checks []v1alpha1.PisteurCheckStatus
	// Markers are the Ranger changes that would close findings.
	Markers []v1alpha1.ProposedMarker
}

// NamespaceChecks are the checks that read the agents or the MCP servers
// of a namespace: a namespace of the scope the sweep could not read is
// their blind spot, and RightsChecks'.
var NamespaceChecks = []v1alpha1.PisteurCheck{
	v1alpha1.CheckMCP01, v1alpha1.CheckMCP02, v1alpha1.CheckMCP03, v1alpha1.CheckAGT01, v1alpha1.CheckAGT03, v1alpha1.CheckAGT04,
	v1alpha1.CheckGW01, v1alpha1.CheckSUP01, v1alpha1.CheckTRC01,
}

// RightsChecks are K8S-01 to K8S-03.
var RightsChecks = []v1alpha1.PisteurCheck{v1alpha1.CheckK8S01, v1alpha1.CheckK8S02, v1alpha1.CheckK8S03}

// Sweep runs the catalog's enabled checks on an inventory.
func Sweep(inv *Inventory, disabled []v1alpha1.PisteurCheck) Result {
	var all []v1alpha1.PisteurFinding
	all = append(all, mcpChecks(inv)...)
	all = append(all, agentChecks(inv)...)
	all = append(all, rightsChecks(inv)...)
	all = append(all, gatewayChecks(inv)...)
	all = append(all, workloadChecks(inv)...)
	all = slices.DeleteFunc(all, func(f v1alpha1.PisteurFinding) bool { return slices.Contains(disabled, f.Check) })
	Sort(all)
	for i := range all {
		o := all[i].Object
		all[i].Entity = inv.Entities[o.Namespace+"/"+o.Kind+"/"+o.Name]
	}

	blind := map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{
		// Until the Bib of TakeCare's agents (spec 16 lot G6), every agent
		// would fail AGT-02: a blind spot, never a finding (spec 17 §5.2).
		v1alpha1.CheckAGT02: {v1alpha1.BlindSpotBibNotAvailable},
	}
	// The operator lists no Service in the engine's namespace: an MCP
	// server there that is not a RemoteMCPServer is not seen (spec 17 §5).
	for _, id := range append([]v1alpha1.PisteurCheck{v1alpha1.CheckMCP01, v1alpha1.CheckMCP03}, RightsChecks...) {
		blind[id] = append(blind[id], v1alpha1.BlindSpotServicesNotListed)
	}
	// ClusterRoleBindings, and RoleBindings to a ClusterRole other than
	// cluster-admin, are read through a bound kubernetes connector with the
	// readRBAC opt-in only (spec 17 §5.3).
	add := func(r v1alpha1.CheckBlindSpotReason, ids ...v1alpha1.PisteurCheck) {
		for _, id := range ids {
			if !slices.Contains(blind[id], r) {
				blind[id] = append(blind[id], r)
			}
		}
	}
	if !inv.ClusterRBACRead {
		add(cmp.Or(inv.ClusterRBACReason, v1alpha1.BlindSpotConnectorMissing), RightsChecks...)
	}
	if len(inv.NotRead) > 0 {
		add(v1alpha1.BlindSpotConnectorMissing, append(slices.Clone(NamespaceChecks), RightsChecks...)...)
	}
	for _, c := range Catalog {
		for _, r := range inv.Blind[c.ID] {
			add(r, c.ID)
		}
	}
	if secretEnvFrom(inv) && !slices.Contains(disabled, v1alpha1.CheckAGT03) {
		blind[v1alpha1.CheckAGT03] = append(blind[v1alpha1.CheckAGT03], v1alpha1.BlindSpotEnvFromNotInspected)
	}
	res := Result{Findings: all}
	for _, c := range Catalog {
		st := v1alpha1.PisteurCheckStatus{Check: c.ID}
		for _, f := range all {
			if f.Check == c.ID {
				st.Count++
			}
		}
		switch {
		case slices.Contains(disabled, c.ID):
			st.State, st.Count = v1alpha1.CheckDisabled, 0
		case !c.Implemented:
			st.State = v1alpha1.CheckNotImplemented
		case st.Count > 0:
			st.State = v1alpha1.CheckFailed
		case len(blind[c.ID]) > 0:
			st.State = v1alpha1.CheckBlindSpot
		default:
			st.State = v1alpha1.CheckPassed
		}
		if st.State != v1alpha1.CheckDisabled && st.State != v1alpha1.CheckNotImplemented {
			st.Reasons = blind[c.ID]
		}
		res.Checks = append(res.Checks, st)
	}
	res.Markers = markers(inv, res.Findings)
	return res
}

// secretEnvFrom says whether an agent's pod takes variables from a whole
// Secret: AGT-03 cannot read their names (spec 17 §5.2).
func secretEnvFrom(inv *Inventory) bool {
	for _, a := range inv.Agents {
		for _, p := range a.Pods {
			if len(p.SecretEnvFrom) > 0 {
				return true
			}
		}
	}
	return false
}

// Sort orders findings by severity, check and object.
func Sort(fs []v1alpha1.PisteurFinding) {
	slices.SortFunc(fs, func(a, b v1alpha1.PisteurFinding) int {
		return cmp.Or(
			cmp.Compare(a.Severity.Rank(), b.Severity.Rank()),
			cmp.Compare(a.Check, b.Check),
			cmp.Compare(a.Object.Namespace, b.Object.Namespace),
			cmp.Compare(a.Object.Kind, b.Object.Kind),
			cmp.Compare(a.Object.Name, b.Object.Name),
		)
	})
}

// Counts are the open findings by family and severity, in the catalog's
// order.
func Counts(fs []v1alpha1.PisteurFinding) []v1alpha1.PisteurCount {
	n := map[v1alpha1.PisteurCount]int32{}
	for _, f := range fs {
		n[v1alpha1.PisteurCount{Family: f.Family, Severity: f.Severity}]++
	}
	out := make([]v1alpha1.PisteurCount, 0, len(n))
	for k, v := range n {
		k.Open = v
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b v1alpha1.PisteurCount) int {
		return cmp.Or(cmp.Compare(a.Family, b.Family), cmp.Compare(a.Severity.Rank(), b.Severity.Rank()))
	})
	return out
}

// The proposed Markers' ids.
const (
	MarkerIDBudgets = "m-budgets"
	MarkerIDMasking = "m-masking"
)

// DefaultGatewayCap is the request limit the Budgets Marker proposes for
// the whole gateway when no cap applies: a starting point a person tunes
// before merging, never applied by the Pisteur.
const DefaultGatewayCap = 60

// markers are the Ranger changes, as RFC 6902 operations on TakeCareRanger
// main's spec, that would close AGT-01's and GW-02's findings (spec 17
// §6.2). An absent Ranger has no spec to patch: nothing is proposed; the
// how-to says to create it.
func markers(inv *Inventory, fs []v1alpha1.PisteurFinding) []v1alpha1.ProposedMarker {
	if inv.Ranger == nil {
		return nil
	}
	closes := func(id v1alpha1.PisteurCheck) []string {
		var out []string
		for _, f := range fs {
			if f.Check == id {
				out = append(out, f.ID)
			}
		}
		return out
	}
	toLevel := op("replace", "/level", v1alpha1.LevelPractitioner)
	var out []v1alpha1.ProposedMarker
	if ids := closes(v1alpha1.CheckAGT01); len(ids) > 0 {
		var patch []v1alpha1.JSONPatchOperation
		if has(fs, v1alpha1.CheckAGT01, v1alpha1.ReasonRangerBelowPractitioner) {
			patch = append(patch, toLevel)
		}
		if inv.Ranger.Spec.Caps.Gateway == nil {
			patch = append(patch, op("add", "/caps/gateway", map[string]int{"requestsPerMinute": DefaultGatewayCap}))
		}
		out = append(out, v1alpha1.ProposedMarker{ID: MarkerIDBudgets, Marker: v1alpha1.MarkerBudgets, Closes: ids, RangerPatch: patch})
	}
	if ids := closes(v1alpha1.CheckGW02); len(ids) > 0 {
		var patch []v1alpha1.JSONPatchOperation
		if has(fs, v1alpha1.CheckGW02, v1alpha1.ReasonNoMasking) {
			patch = append(patch, op("add", "/masking/builtins", []v1alpha1.MaskingBuiltin{"CreditCard", "Email", "PhoneNumber", "Ssn"}))
		}
		if has(fs, v1alpha1.CheckGW02, v1alpha1.ReasonMaskingAudit) || (has(fs, v1alpha1.CheckGW02, v1alpha1.ReasonNoMasking) && below(inv.Ranger)) {
			patch = append(patch, toLevel)
		}
		out = append(out, v1alpha1.ProposedMarker{ID: MarkerIDMasking, Marker: v1alpha1.MarkerMasking, Closes: ids, RangerPatch: patch})
	}
	for i := range out {
		for j := range fs {
			if slices.Contains(out[i].Closes, fs[j].ID) {
				fs[j].Marker = out[i].ID
			}
		}
	}
	return out
}

func below(rg *v1alpha1.TakeCareRanger) bool {
	return rg.Spec.Suspend || rg.Spec.Level == "" || rg.Spec.Level == v1alpha1.LevelApprentice
}

func has(fs []v1alpha1.PisteurFinding, id v1alpha1.PisteurCheck, r v1alpha1.FindingReason) bool {
	return slices.ContainsFunc(fs, func(f v1alpha1.PisteurFinding) bool {
		return f.Check == id && slices.ContainsFunc(f.Evidence, func(e v1alpha1.FindingEvidence) bool { return e.Reason == r })
	})
}

func op(kind, path string, value any) v1alpha1.JSONPatchOperation {
	raw, _ := json.Marshal(value) // the values above always marshal
	return v1alpha1.JSONPatchOperation{Op: kind, Path: path, Value: &apiextensionsv1.JSON{Raw: raw}}
}
