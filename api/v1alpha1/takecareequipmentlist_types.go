// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// EquipmentEnforcement says what the operator does with a piece the
// equipment list does not pin (spec 18 §5).
// +kubebuilder:validation:Enum=Audit;Enforce
type EquipmentEnforcement string

// Enforcement modes.
const (
	// EnforcementAudit equips every role as without a list and reports
	// what Enforce would leave out.
	EnforcementAudit EquipmentEnforcement = "Audit"
	// EnforcementEnforce leaves out every piece the list does not pin.
	EnforcementEnforce EquipmentEnforcement = "Enforce"
)

// EquipmentRole is a role kind whose instructions the list pins, by its
// short name.
// +kubebuilder:validation:Enum=Doc;Kine;Mecano;Guide;Intendant;Coach
type EquipmentRole string

// Role kinds of the equipment list.
const (
	EquipmentRoleDoc       EquipmentRole = "Doc"
	EquipmentRoleKine      EquipmentRole = "Kine"
	EquipmentRoleMecano    EquipmentRole = "Mecano"
	EquipmentRoleGuide     EquipmentRole = "Guide"
	EquipmentRoleIntendant EquipmentRole = "Intendant"
	EquipmentRoleCoach     EquipmentRole = "Coach"
)

// EquipmentDigest is a tool set's or an instruction set's digest:
// sha256: and 64 lower-case hex characters.
// +kubebuilder:validation:Pattern=`^sha256:[0-9a-f]{64}$`
// +kubebuilder:validation:MaxLength=71
type EquipmentDigest string

// TakeCareEquipmentListSpec is what an agent may be equipped with,
// approved in the customer's Git (ADR 0019, ADR 0029): MCP servers by the
// digest of their tool set, and TakeCare's instructions by the digest of
// each role's instruction set. Skills and prompts join it later,
// additively (spec 18 §3.4).
// +kubebuilder:validation:XValidation:rule="!has(self.mcpServers) || self.mcpServers.all(s, !has(s.addon) || self.mcpServers.exists_one(t, has(t.addon) && t.addon == s.addon))",message="an addon is listed once"
// +kubebuilder:validation:XValidation:rule="!has(self.mcpServers) || self.mcpServers.all(s, !has(s.url) || self.mcpServers.exists_one(t, has(t.url) && t.url == s.url))",message="a url is listed once"
type TakeCareEquipmentListSpec struct {
	// Audit (the default) equips every role as without a list and reports
	// what Enforce would leave out; Enforce leaves it out.
	// +kubebuilder:default=Audit
	// +optional
	Enforcement EquipmentEnforcement `json:"enforcement,omitempty"`

	// The MCP servers an agent may be equipped with.
	// +kubebuilder:validation:MaxItems=64
	// +listType=map
	// +listMapKey=name
	// +optional
	MCPServers []EquipmentMCPServer `json:"mcpServers,omitempty"`

	// The instruction sets each role kind may run on.
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=role
	// +optional
	Instructions []EquipmentInstructions `json:"instructions,omitempty"`
}

// EquipmentMCPServer is one MCP server and the tool sets reviewed of it.
// +kubebuilder:validation:XValidation:rule="has(self.addon) != has(self.url)",message="set exactly one of addon and url"
type EquipmentMCPServer struct {
	// DNS-1123 label, unique in the list.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`

	// A TakeCare add-on, by its name in the chart.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +optional
	Addon string `json:"addon,omitempty"`

	// A customer's server, as its TakeCareConnector names it: https, or
	// http to a .svc or .svc.cluster.local host; no query, fragment or
	// credentials.
	// +kubebuilder:validation:MaxLength=1024
	// +kubebuilder:validation:Pattern=`^(https://[^\s/?#@]+(/[^\s?#]*)?|http://[^\s/?#@:]+\.svc(\.cluster\.local)?(:[0-9]{1,5})?(/[^\s?#]*)?)$`
	// +optional
	URL string `json:"url,omitempty"`

	// The tool sets reviewed: the digests of the server's answer to
	// tools/list that may equip an agent (ADR 0029).
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=4
	// +kubebuilder:validation:XValidation:rule="self.all(d, self.exists_one(e, e == d))",message="a digest is listed once in its entry"
	ToolsDigests []EquipmentDigest `json:"toolsDigests"`

	// The server's image, for the reader and the Pisteur: declared, never
	// checked by the operator.
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^[^\s@]+@sha256:[0-9a-f]{64}$`
	// +optional
	Image string `json:"image,omitempty"`
}

// EquipmentInstructions is one role kind and the instruction sets
// reviewed for it.
type EquipmentInstructions struct {
	Role EquipmentRole `json:"role"`

	// The instruction sets reviewed (spec 18 §3.3).
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=4
	// +kubebuilder:validation:XValidation:rule="self.all(d, self.exists_one(e, e == d))",message="a digest is listed once in its entry"
	Digests []EquipmentDigest `json:"digests"`
}

// EquipmentPiece is the kind of a piece a role is equipped with.
// +kubebuilder:validation:Enum=mcpServer;instructions
type EquipmentPiece string

// Pieces.
const (
	PieceMCPServer    EquipmentPiece = "mcpServer"
	PieceInstructions EquipmentPiece = "instructions"
)

// Why a piece is left out (spec 18 §5.2).
const (
	// ReasonNotListed: no entry names the connector's server.
	ReasonNotListed = "NotListed"
	// ReasonDigestNotListed: the entry exists, the server's tool set is
	// not one it holds.
	ReasonDigestNotListed = "DigestNotListed"
	// ReasonNotDiscovered: the connector has no tool-set digest yet.
	ReasonNotDiscovered = "NotDiscovered"
	// ReasonNotPinnable: the server's tool set has no digest (ToolsPinned
	// False).
	ReasonNotPinnable = "NotPinnable"
	// ReasonInstructionsNotListed: the role kind's entry does not hold the
	// digest of the instruction set this operator carries.
	ReasonInstructionsNotListed = "InstructionsNotListed"
)

// Reasons of a connector's ToolsPinned condition (spec 18 §3.2).
const (
	// ReasonToolsPinned: both sessions of the round gave the same digest.
	ReasonToolsPinned = "Pinned"
	// ReasonToolsVary: the two sessions of the round gave two digests.
	ReasonToolsVary = "ToolsVary"
	// ReasonDuplicateToolName: one name appears twice in the answer.
	ReasonDuplicateToolName = "DuplicateToolName"
)

// Reasons of a role's Equipped condition (spec 18 §5.5).
const (
	ReasonEquipped         = "Equipped"
	ReasonAuditWouldRefuse = "AuditWouldRefuse"
	ReasonEquipmentRefused = "EquipmentRefused"
	// ReasonEquipmentAccepted is the event of a role whose last piece
	// left out, or that would be, is resolved.
	ReasonEquipmentAccepted = "EquipmentAccepted"
)

// The platform's EquipmentList condition and its reasons (spec 18 §5.5,
// §8): no list, or the list's enforcement.
const (
	ConditionEquipmentList = "EquipmentList"
	ReasonNoList           = "NoList"
	ReasonListAudit        = "Audit"
	ReasonListEnforce      = "Enforce"
)

// EquipmentRefusal is one piece left out of a role, or that would be
// under Audit.
type EquipmentRefusal struct {
	// The role's kind, for instance TakeCareDoc.
	// +kubebuilder:validation:MaxLength=63
	Kind string `json:"kind"`
	// +kubebuilder:validation:MaxLength=63
	Namespace string `json:"namespace"`
	// +kubebuilder:validation:MaxLength=253
	Name  string         `json:"name"`
	Piece EquipmentPiece `json:"piece"`
	// The connector, for an MCP server; empty for instructions.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	Connector string `json:"connector,omitempty"`
	// +kubebuilder:validation:Enum=NotListed;DigestNotListed;NotDiscovered;NotPinnable;InstructionsNotListed
	Reason string `json:"reason"`
}

// TakeCareEquipmentListStatus is the list as the operator read it, and
// what it left out across every role. Its one writer is the equipment
// reconciler.
type TakeCareEquipmentListStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// MCPServers is the number of MCP servers listed.
	// +optional
	MCPServers int32 `json:"mcpServers,omitempty"`

	// Instructions is the number of role kinds whose instructions are
	// listed.
	// +optional
	Instructions int32 `json:"instructions,omitempty"`

	// Refused is the number of pieces left out across every role, or
	// that would be under Audit.
	// +optional
	Refused int32 `json:"refused,omitempty"`

	// The first 20 refusals, sorted by role kind, namespace, name, piece
	// and connector.
	// +kubebuilder:validation:MaxItems=20
	// +listType=atomic
	// +optional
	Refusals []EquipmentRefusal `json:"refusals,omitempty"`
}

// MaxEquipmentRefusals bounds status.refusals.
const MaxEquipmentRefusals = 20

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Cluster,shortName=tcequipment,categories=takecare
// +kubebuilder:printcolumn:name="Enforcement",type=string,JSONPath=`.spec.enforcement`
// +kubebuilder:printcolumn:name="Servers",type=integer,JSONPath=`.status.mcpServers`
// +kubebuilder:printcolumn:name="Refused",type=integer,JSONPath=`.status.refused`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'main'",message="the equipment list is named main: there is one per platform"

// TakeCareEquipmentList is what an agent may be equipped with, applied by
// the customer's GitOps (ADR 0019, ADR 0029, spec 18). There is one, named
// main; the operator only reads it and reports it in its status.
type TakeCareEquipmentList struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +optional
	Spec   TakeCareEquipmentListSpec   `json:"spec,omitempty"`
	Status TakeCareEquipmentListStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareEquipmentListList is a list of TakeCareEquipmentList.
type TakeCareEquipmentListList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareEquipmentList `json:"items"`
}
