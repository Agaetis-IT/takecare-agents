// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// SurveyTrigger says what started a survey (spec 10 §3).
// +kubebuilder:validation:Enum=Schedule;OnDemand;MapRevision;Registration
type SurveyTrigger string

// Survey triggers.
const (
	// TriggerSchedule: the Intendant's schedule.
	TriggerSchedule SurveyTrigger = "Schedule"
	// TriggerOnDemand: a survey created by hand or by `takecare discover`.
	TriggerOnDemand SurveyTrigger = "OnDemand"
	// TriggerMapRevision: the map connector serves a new revision.
	TriggerMapRevision SurveyTrigger = "MapRevision"
	// TriggerRegistration: a TakeCareConnector or an agent appears or changes.
	TriggerRegistration SurveyTrigger = "Registration"
)

// ProposalAction is what a proposal does to the Map.
// +kubebuilder:validation:Enum=Add;Update;Remove
type ProposalAction string

// Proposal actions.
const (
	ProposalAdd    ProposalAction = "Add"
	ProposalUpdate ProposalAction = "Update"
	ProposalRemove ProposalAction = "Remove"
)

// ProposalSource says who made a proposal: the deterministic import or the
// agent pass (spec 10 §4, §5).
// +kubebuilder:validation:Enum=Import;Agent
type ProposalSource string

// Proposal sources.
const (
	ProposalFromImport ProposalSource = "Import"
	ProposalFromAgent  ProposalSource = "Agent"
)

// TakeCareSurveySpec records what a survey answers. The operator, or a
// human for an on-demand survey, writes it once; it never changes.
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the spec of a survey is immutable"
// +kubebuilder:validation:XValidation:rule="self.intendantRef.kind == 'TakeCareIntendant'",message="a survey belongs to a TakeCareIntendant"
type TakeCareSurveySpec struct {
	IntendantRef RoleRef `json:"intendantRef"`

	// +kubebuilder:default=OnDemand
	// +optional
	Trigger SurveyTrigger `json:"trigger,omitempty"`

	// The Map revision to survey against. Empty: the revision the map
	// connector serves when the survey starts.
	// +kubebuilder:validation:MaxLength=128
	// +optional
	MapRevision string `json:"mapRevision,omitempty"`

	// The digest of the settled registrations the operator observed when
	// it created the survey (spec 10 §3); empty on a survey made by hand.
	// +kubebuilder:validation:MaxLength=64
	// +optional
	Registrations string `json:"registrations,omitempty"`

	// The settled registrations behind that digest, one entry each:
	// "<Kind> <name> <generation>", the name with its namespace when it is
	// not the survey's; at most 200, none past that. A Registration
	// survey's reason is the difference with the previous survey's set.
	// +kubebuilder:validation:MaxItems=200
	// +kubebuilder:validation:items:MaxLength=320
	// +listType=atomic
	// +optional
	RegistrationSet []string `json:"registrationSet,omitempty"`

	// Why the operator created the survey, in plain words.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	Reason string `json:"reason,omitempty"`
}

// SurveyLayer is what a survey found on one layer of the ground.
type SurveyLayer struct {
	// The layer: environment, compute, network, identity, storage,
	// alerting or knowledge.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// Objects read on the ground.
	// +kubebuilder:validation:Minimum=0
	Seen int32 `json:"seen"`
	// Objects that match an existing entry.
	// +kubebuilder:validation:Minimum=0
	Matched int32 `json:"matched"`
	// Proposals made from this layer.
	// +kubebuilder:validation:Minimum=0
	Proposed int32 `json:"proposed"`
	// What a connector could not read, with its reason: never silence.
	// +kubebuilder:validation:MaxItems=50
	// +listType=atomic
	// +optional
	NotSeen []NotSeen `json:"notSeen,omitempty"`
}

// NotSeen is a part of the ground a survey could not read.
type NotSeen struct {
	// What was not read: a namespace, a connector, an API group.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Ref string `json:"ref"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	Reason string `json:"reason"`
}

// ProposalCounts counts a survey's proposals, the full set included.
type ProposalCounts struct {
	// +kubebuilder:validation:Minimum=0
	Add int32 `json:"add"`
	// +kubebuilder:validation:Minimum=0
	Update int32 `json:"update"`
	// +kubebuilder:validation:Minimum=0
	Remove int32 `json:"remove"`
	// +kubebuilder:validation:Minimum=0
	Total int32 `json:"total"`
}

// Proposal is one change the survey proposes to the Map (spec 10 §7). It
// carries names and hostnames, never a value.
type Proposal struct {
	// Stable across surveys: a hash of the action and the key.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	ID string `json:"id"`
	// +kubebuilder:validation:Enum=Add;Update;Remove
	Action ProposalAction `json:"action"`
	Key    EntityKey      `json:"key"`
	// The entry's file as spec 08 §4 would hold it (YAML).
	// +kubebuilder:validation:MaxLength=8192
	// +optional
	Entry string `json:"entry,omitempty"`
	// The tool calls that support the proposal, by name; never their output.
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:MaxLength=253
	// +listType=atomic
	// +optional
	Evidence []string `json:"evidence,omitempty"`
	// +kubebuilder:validation:Enum=Import;Agent
	Source ProposalSource `json:"source"`
}

// Inventory lists the agents and MCP servers in circulation on the
// cluster (spec 10 §8): the counts over all of them, the items for the
// first 100.
type Inventory struct {
	// The kagent Agents: the engine namespace's, and those in the
	// Intendant's scope when the kubernetes connector may list them.
	// +kubebuilder:validation:Minimum=0
	Agents int32 `json:"agents"`
	// The TakeCareConnectors, each an MCP server.
	// +kubebuilder:validation:Minimum=0
	MCPServers int32 `json:"mcpServers"`
	// The tools in circulation: the connectors' discovered tools. An
	// agent's given tools are among them and are not counted again; each
	// item keeps its own.
	// +kubebuilder:validation:Minimum=0
	Tools int32 `json:"tools"`
	// The first 100 items, sorted by kind, namespace and name; the counts
	// above count them all.
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	// +optional
	Items []InventoryItem `json:"items,omitempty"`
	// How many Bib drift lines the survey found (ADR 0030, decision 6);
	// the first 50 are listed.
	// +kubebuilder:validation:Minimum=0
	// +optional
	BibDrifts int32 `json:"bibDrifts,omitempty"`
	// The first 50 drift lines, sorted by agent, reason and object: the
	// ways a TakeCare agent's Bib differs from what its role declared. A
	// drift is reported, never repaired.
	// +kubebuilder:validation:MaxItems=50
	// +listType=atomic
	// +optional
	BibDrift []BibDrift `json:"bibDrift,omitempty"`
}

// BibState is whether a TakeCare agent's Bib is in force (ADR 0030,
// decision 6).
// +kubebuilder:validation:Enum=InForce;Pending;Missing
type BibState string

// The Bib states.
const (
	// BibInForce: the Agent carries the sidecar, and every model and MCP
	// route of its role has its Bib policy, accepted whole by the gateway,
	// with the cluster's issuer and the expected subjects, and no drift.
	BibInForce BibState = "InForce"
	// BibPending: the sidecar is rendered, and the policies wait for the
	// agent to be Ready with it, or for the gateway to accept them, while
	// the role reports BibPending.
	BibPending BibState = "Pending"
	// BibMissing: anything else; a drift line says why.
	BibMissing BibState = "Missing"
)

// BibDriftReason is one way an agent's Bib differs from its role's.
// +kubebuilder:validation:Enum=NoBibPolicy;BibNotAccepted;IssuerMismatch;SubjectMismatch;NoSidecar;ForeignJWT;ForeignAllow;OverrideLock
type BibDriftReason string

// The Bib drift reasons.
const (
	// BibDriftNoPolicy: a role route without its Bib policy, outside
	// BibPending.
	BibDriftNoPolicy BibDriftReason = "NoBibPolicy"
	// BibDriftNotAccepted: the gateway refuses the policy, or accepts it in
	// part.
	BibDriftNotAccepted BibDriftReason = "BibNotAccepted"
	// BibDriftIssuer: the policy's issuer is not the cluster's.
	BibDriftIssuer BibDriftReason = "IssuerMismatch"
	// BibDriftSubject: the policy's rule does not admit exactly the
	// expected subjects.
	BibDriftSubject BibDriftReason = "SubjectMismatch"
	// BibDriftNoSidecar: the Agent does not carry the sidecar.
	BibDriftNoSidecar BibDriftReason = "NoSidecar"
	// BibDriftForeignJWT: another policy on a role route, the Gateway or a
	// listener of it carries a JWT block, which replaces the Bib's
	// provider.
	BibDriftForeignJWT BibDriftReason = "ForeignJWT"
	// BibDriftForeignAllow: another policy there carries an Allow rule.
	BibDriftForeignAllow BibDriftReason = "ForeignAllow"
	// BibDriftOverrideLock: another policy there sets inheritance Override
	// with an authorization, which drops the route's own rules.
	BibDriftOverrideLock BibDriftReason = "OverrideLock"
)

// BibDrift is one drift line of the inventory.
type BibDrift struct {
	Reason BibDriftReason `json:"reason"`
	// The agent whose Bib drifts; empty for a policy on the Gateway or a
	// listener of it, which concerns them all.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	Agent string `json:"agent,omitempty"`
	// The object, Kind/name: HTTPRoute/x, AgentgatewayPolicy/y, Agent/z.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=300
	Ref string `json:"ref"`
}

// InventoryItem is one agent or connector of the inventory.
type InventoryItem struct {
	// +kubebuilder:validation:Enum=Agent;Connector
	Kind string `json:"kind"`
	// The namespace, prefixed by its cluster's name and a slash for a
	// workload cluster: a cluster name (63), a slash, a namespace (63).
	// +kubebuilder:validation:MaxLength=127
	Namespace string `json:"namespace"`
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
	// A connector's tools as discovered; an engine agent's tools as it is
	// given them; 0 for an agent listed through the kubernetes connector,
	// whose listing does not say.
	// +kubebuilder:validation:Minimum=0
	Tools int32 `json:"tools"`
	// The agent's Bib subject, system:serviceaccount:<namespace>:<name>,
	// on TakeCare's own agents only (spec 16 §17.1).
	// +kubebuilder:validation:MaxLength=339
	// +optional
	Subject string `json:"subject,omitempty"`
	// Whether the agent's Bib is in force, on TakeCare's own agents only.
	// +optional
	Bib BibState `json:"bib,omitempty"`
}

// TakeCareSurveyStatus is a survey's run and what it found.
type TakeCareSurveyStatus struct {
	RunStatus `json:",inline"`

	// The Map revision surveyed against.
	// +optional
	MapRevision string `json:"mapRevision,omitempty"`

	// +kubebuilder:validation:MaxItems=20
	// +listType=map
	// +listMapKey=name
	// +optional
	Layers []SurveyLayer `json:"layers,omitempty"`

	// +optional
	ProposalCounts *ProposalCounts `json:"proposalCounts,omitempty"`

	// The first proposals; the full set is in proposalsConfigMap.
	// +kubebuilder:validation:MaxItems=50
	// +listType=map
	// +listMapKey=id
	// +optional
	Proposals []Proposal `json:"proposals,omitempty"`

	// The ConfigMap, owned by the survey, that holds the full set of
	// proposals.
	// +optional
	ProposalsConfigMap string `json:"proposalsConfigMap,omitempty"`

	// +optional
	Inventory *Inventory `json:"inventory,omitempty"`

	// Entities of the Intendant's scope the survey could not read.
	// +kubebuilder:validation:MaxItems=200
	// +listType=map
	// +listMapKey=entity
	// +optional
	BlindSpots []BlindSpot `json:"blindSpots,omitempty"`

	// The digest's publication through the Intendant's report connector
	// (spec 10 §6): unset while the operator still has to publish it, or
	// says why nothing is published.
	// +optional
	Published *Publication `json:"published,omitempty"`

	// The survey's proposals to the equipment list (spec 18 §6.1).
	// +optional
	EquipmentProposals *EquipmentProposals `json:"equipmentProposals,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,shortName=tcsurvey,categories=takecare
// +kubebuilder:printcolumn:name="Intendant",type=string,JSONPath=`.spec.intendantRef.name`
// +kubebuilder:printcolumn:name="Trigger",type=string,JSONPath=`.spec.trigger`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Revision",type=string,JSONPath=`.status.mapRevision`
// +kubebuilder:printcolumn:name="Proposals",type=integer,JSONPath=`.status.proposalCounts.total`
// +kubebuilder:printcolumn:name="Published",type=boolean,JSONPath=`.status.published.ok`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// TakeCareSurvey is one survey of the ground by the Intendant: a record of
// what it read, could not read, and proposes.
type TakeCareSurvey struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCareSurveySpec   `json:"spec"`
	Status TakeCareSurveyStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareSurveyList is a list of TakeCareSurvey.
type TakeCareSurveyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareSurvey `json:"items"`
}
