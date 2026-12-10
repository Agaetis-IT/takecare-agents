// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

// EquipmentKind is the kind of an equipment list entry a proposal changes
// (spec 18 §6.1).
// +kubebuilder:validation:Enum=McpServer;Instructions
type EquipmentKind string

// Equipment kinds.
const (
	// EquipmentKindMcpServer: an entry of spec.mcpServers, by its name.
	EquipmentKindMcpServer EquipmentKind = "McpServer"
	// EquipmentKindInstructions: an entry of spec.instructions, by its
	// role.
	EquipmentKindInstructions EquipmentKind = "Instructions"
)

// EvidenceEntryFull is the evidence of an Update the list cannot take: its
// entry holds four digests, all in use, so the proposal has no entry and
// cannot be accepted until a person frees one (spec 18 §6.1).
const EvidenceEntryFull = "entryFull"

// MaxEquipmentProposals bounds status.equipmentProposals.items; the full
// set is in the survey's equipment ConfigMap.
const MaxEquipmentProposals = 20

// EquipmentProposals are a survey's proposals to the equipment list (spec
// 18 §6.1): operator code, no model, from the connectors' tool-set
// digests and the instruction sets the operator carries.
type EquipmentProposals struct {
	// Counts the full set.
	Counts ProposalCounts `json:"counts"`

	// The first proposals, sorted by kind and name; the full set is in
	// configMap.
	// +kubebuilder:validation:MaxItems=20
	// +listType=map
	// +listMapKey=id
	// +optional
	Items []EquipmentProposal `json:"items,omitempty"`

	// The ConfigMap, owned by the survey, that holds the full set and the
	// tool sets seen.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	ConfigMap string `json:"configMap,omitempty"`

	// The list's entries and digests nothing used at this survey, as
	// "<kind>/<name>" or "<kind>/<name>/<digest>": the next survey proposes
	// the removal of those it finds unused again.
	// +kubebuilder:validation:MaxItems=400
	// +kubebuilder:validation:items:MaxLength=150
	// +listType=atomic
	// +optional
	Unused []string `json:"unused,omitempty"`
}

// EquipmentProposal is one change the survey proposes to the equipment
// list. It carries names and digests, never a tool's description or schema.
type EquipmentProposal struct {
	// Stable across surveys: 16 hex characters of the SHA-256 of
	// "equipment", the action, the kind and the name, separated by NUL.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	ID string `json:"id"`
	// +kubebuilder:validation:Enum=Add;Update;Remove
	Action ProposalAction `json:"action"`
	Kind   EquipmentKind  `json:"kind"`
	// The entry's name: an MCP server's, or the role kind of instructions.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// The entry as the list would hold it (YAML); empty for a whole
	// entry's Remove and for an Update whose entry is full.
	// +kubebuilder:validation:MaxLength=4096
	// +optional
	Entry string `json:"entry,omitempty"`
	// What supports the proposal: tool names and digests only.
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:MaxLength=253
	// +listType=atomic
	// +optional
	Evidence []string `json:"evidence,omitempty"`
}
