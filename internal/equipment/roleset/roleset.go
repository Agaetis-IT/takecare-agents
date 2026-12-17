// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package roleset gathers the six roles' instruction sets (spec 18
// §3.3): what this operator carries, by the role kind the equipment list
// names, with their digests. config/equipment/digests.yaml is written from
// it, and its tests are the sets' guards.
package roleset

import (
	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/doc"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/guide"
	"github.com/agaetis-it/takecare-agents/internal/kine"
	"github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/surveyagent"
)

// Set is a role kind's instruction set.
type Set struct {
	Role v1alpha1.EquipmentRole
	// Dirs are the role's packages, from the repository's root, with the
	// packages under them: every file they embed is a part or an
	// exclusion.
	Dirs       []string
	Parts      []equipment.Part
	Exclusions []equipment.Exclusion
}

// Digest is the set's digest.
func (s Set) Digest() string { return equipment.InstructionSetDigest(s.Parts) }

// Sets are the six role kinds' sets, in the list's order.
func Sets() []Set {
	return []Set{
		{v1alpha1.EquipmentRoleDoc, []string{"internal/doc"}, doc.InstructionSet(), doc.InstructionExclusions()},
		{v1alpha1.EquipmentRoleKine, []string{"internal/kine"}, kine.InstructionSet(), kine.InstructionExclusions()},
		{v1alpha1.EquipmentRoleMecano, []string{"internal/mecano"}, mecano.InstructionSet(), mecano.InstructionExclusions()},
		{v1alpha1.EquipmentRoleGuide, []string{"internal/guide"}, guide.InstructionSet(), guide.InstructionExclusions()},
		{v1alpha1.EquipmentRoleIntendant, []string{"internal/surveyagent"}, surveyagent.InstructionSet(), surveyagent.InstructionExclusions()},
		{v1alpha1.EquipmentRoleCoach, []string{"internal/coach"}, coach.InstructionSet(), coach.InstructionExclusions()},
	}
}

// Digests are the digests of the instruction sets this operator carries,
// by role kind.
func Digests() map[v1alpha1.EquipmentRole]string {
	out := map[v1alpha1.EquipmentRole]string{}
	for _, s := range Sets() {
		out[s.Role] = s.Digest()
	}
	return out
}
