// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package pisteur holds the Pisteur's Apprentice catalog (spec 17 §5):
// deterministic, model-free checks of the agent platform over an inventory
// the controller reads. The same inventory gives the same findings. A check
// that cannot read what it needs reports a blind spot, never a pass.
package pisteur

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Check is one entry of the catalog: its family, its severity and the
// reasons its findings may carry (spec 17 §6.1). MCP-04 alone fixes its
// severity per reason.
type Check struct {
	ID       v1alpha1.PisteurCheck
	Family   v1alpha1.PisteurFamily
	Severity v1alpha1.PisteurSeverity
	Reasons  []v1alpha1.FindingReason
	// Implemented is false for the checks the running operator does not
	// carry yet: they are reported NotImplemented, never Passed.
	Implemented bool
}

// Catalog is the whole Apprentice catalog, in its order.
var Catalog = []Check{
	{ID: v1alpha1.CheckMCP01, Family: v1alpha1.FamilyMCP, Severity: v1alpha1.SeverityHigh, Reasons: reasons(v1alpha1.ReasonNoIngressPolicy, v1alpha1.ReasonIngressFromOther), Implemented: true},
	{ID: v1alpha1.CheckMCP02, Family: v1alpha1.FamilyMCP, Severity: v1alpha1.SeverityHigh, Reasons: reasons(v1alpha1.ReasonSchemeHTTP), Implemented: true},
	{ID: v1alpha1.CheckMCP03, Family: v1alpha1.FamilyMCP, Severity: v1alpha1.SeverityMedium, Reasons: reasons(v1alpha1.ReasonNotInConnectors), Implemented: true},
	{ID: v1alpha1.CheckMCP04, Family: v1alpha1.FamilyMCP, Severity: v1alpha1.SeverityMedium, Reasons: reasons(v1alpha1.ReasonOverriddenToRead, v1alpha1.ReasonWriteVerbName), Implemented: true},
	{ID: v1alpha1.CheckAGT01, Family: v1alpha1.FamilyAgent, Severity: v1alpha1.SeverityMedium, Reasons: reasons(v1alpha1.ReasonRangerAbsent, v1alpha1.ReasonRangerBelowPractitioner, v1alpha1.ReasonNoCap), Implemented: true},
	{ID: v1alpha1.CheckAGT02, Family: v1alpha1.FamilyAgent, Severity: v1alpha1.SeverityHigh, Reasons: reasons(v1alpha1.ReasonRangerAbsent, v1alpha1.ReasonNoIdentityMarker), Implemented: true},
	{ID: v1alpha1.CheckAGT03, Family: v1alpha1.FamilyAgent, Severity: v1alpha1.SeverityCritical, Reasons: reasons(v1alpha1.ReasonNotGateway, v1alpha1.ReasonProviderKeyVariable), Implemented: true},
	{ID: v1alpha1.CheckAGT04, Family: v1alpha1.FamilyAgent, Severity: v1alpha1.SeverityCritical, Reasons: reasons(v1alpha1.ReasonClassAboveLevel, v1alpha1.ReasonAllowListWider), Implemented: true},
	{ID: v1alpha1.CheckK8S01, Family: v1alpha1.FamilyRights, Severity: v1alpha1.SeverityHigh, Reasons: reasons(v1alpha1.ReasonVerbWildcard, v1alpha1.ReasonResourceWildcard), Implemented: true},
	{ID: v1alpha1.CheckK8S02, Family: v1alpha1.FamilyRights, Severity: v1alpha1.SeverityHigh, Reasons: reasons(v1alpha1.ReasonSecretsRead), Implemented: true},
	{ID: v1alpha1.CheckK8S03, Family: v1alpha1.FamilyRights, Severity: v1alpha1.SeverityCritical, Reasons: reasons(v1alpha1.ReasonClusterAdmin), Implemented: true},
	{ID: v1alpha1.CheckGW01, Family: v1alpha1.FamilyGateway, Severity: v1alpha1.SeverityHigh, Reasons: reasons(v1alpha1.ReasonNoEgressPolicy, v1alpha1.ReasonEgressToOther), Implemented: true},
	{ID: v1alpha1.CheckGW02, Family: v1alpha1.FamilyGateway, Severity: v1alpha1.SeverityMedium, Reasons: reasons(v1alpha1.ReasonRangerAbsent, v1alpha1.ReasonNoMasking, v1alpha1.ReasonMaskingAudit), Implemented: true},
	{ID: v1alpha1.CheckSUP01, Family: v1alpha1.FamilySupplyChain, Severity: v1alpha1.SeverityMedium, Reasons: reasons(v1alpha1.ReasonTagOnly), Implemented: true},
	{ID: v1alpha1.CheckTRC01, Family: v1alpha1.FamilyTraces, Severity: v1alpha1.SeverityMedium, Reasons: reasons(v1alpha1.ReasonNoTraceExport, v1alpha1.ReasonEngineTracingOff), Implemented: true},
}

func reasons(r ...v1alpha1.FindingReason) []v1alpha1.FindingReason { return r }

// Lookup returns a check of the catalog.
func Lookup(id v1alpha1.PisteurCheck) (Check, bool) {
	i := slices.IndexFunc(Catalog, func(c Check) bool { return c.ID == id })
	if i < 0 {
		return Check{}, false
	}
	return Catalog[i], true
}

// severity is a finding's severity: its check's, or its reason's for
// MCP-04 (spec 17 §5.1).
func severity(c Check, reason v1alpha1.FindingReason) v1alpha1.PisteurSeverity {
	if c.ID == v1alpha1.CheckMCP04 && reason == v1alpha1.ReasonOverriddenToRead {
		return v1alpha1.SeverityHigh
	}
	return c.Severity
}

// Remedy is where the how-to says how to close a check's findings.
func Remedy(id v1alpha1.PisteurCheck) string {
	b := []byte(id)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return "docs/how-to/pisteur-findings.md#" + string(b)
}

// FindingID is a finding's id: a hash of the check and the object, stable
// across sweeps.
func FindingID(id v1alpha1.PisteurCheck, o v1alpha1.ObjectReference) string {
	sum := sha256.Sum256([]byte(string(id) + "\x00" + o.Group + "\x00" + o.Kind + "\x00" + o.Namespace + "\x00" + o.Name))
	return "f-" + hex.EncodeToString(sum[:])[:8]
}

// newFinding builds a finding of a check on an object from its evidence;
// its severity follows the first piece's reason. Each check admits only
// its own reasons: a test holds every finding to admits.
func newFinding(id v1alpha1.PisteurCheck, o v1alpha1.ObjectReference, ev ...v1alpha1.FindingEvidence) v1alpha1.PisteurFinding {
	c, _ := Lookup(id)
	return v1alpha1.PisteurFinding{
		ID: FindingID(id, o), Check: id, Family: c.Family, Severity: severity(c, ev[0].Reason),
		Object: o, Evidence: ev, Remedy: Remedy(id),
	}
}

// admits says whether a check's enum admits a reason.
func admits(id v1alpha1.PisteurCheck, r v1alpha1.FindingReason) bool {
	c, ok := Lookup(id)
	return ok && slices.Contains(c.Reasons, r)
}
