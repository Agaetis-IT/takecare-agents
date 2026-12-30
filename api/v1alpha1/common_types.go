// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"regexp"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Keys of the labels and annotations the operator reads and writes.
const (
	LabelRole           = "takecare.agaetis.fr/role"
	LabelFingerprint    = "takecare.agaetis.fr/fingerprint"
	LabelAlertNamespace = "takecare.agaetis.fr/alert-namespace"
	LabelAlertName      = "takecare.agaetis.fr/alertname"
	// LabelAlertEntity is the Map entry the alert resolved to, label-safe
	// ("/" as "."), for listing.
	LabelAlertEntity = "takecare.agaetis.fr/alert-entity"
	// LabelAlertCluster is the named cluster the alert comes from.
	LabelAlertCluster = "takecare.agaetis.fr/alert-cluster"
	// LabelConnectorCredential binds a Secret to the one connector, named
	// by the label's value, that may send it as a header.
	LabelConnectorCredential = "takecare.agaetis.fr/connector-credential"

	// AnnotationIncident and AnnotationReset trigger the actions of a TakeCareDemo.
	AnnotationIncident = "takecare.agaetis.fr/incident"
	AnnotationReset    = "takecare.agaetis.fr/reset"
)

// Standard condition types shared by the TakeCare kinds (ADR 0003, specs 01, 02, 03, 05).
const (
	ConditionReady          = "Ready"
	ConditionDegraded       = "Degraded"
	ConditionLevelSupported = "LevelSupported"
	// ConditionModelResolved reports that the role's model names an entry of the platform's models.
	ConditionModelResolved   = "ModelResolved"
	ConditionConnectorsReady = "ConnectorsReady"
	ConditionEngineReady     = "EngineReady"
	ConditionGatewayReady    = "GatewayReady"
	ConditionModelsReady     = "ModelsReady"
	ConditionObservability   = "ObservabilityReady"
	ConditionProductionReady = "ProductionReady"
	ConditionReachable       = "Reachable"
	ConditionToolsDiscovered = "ToolsDiscovered"
	ConditionSceneryReady    = "SceneryReady"
	// ConditionToolsPinned (a connector) says whether its tool set has a
	// digest: the same answer in both sessions of a discovery round, no
	// name twice (spec 18 §3.2).
	ConditionToolsPinned = "ToolsPinned"
	// ConditionEquipped (a role) says what the equipment list left out of
	// it, or would under Audit (spec 18 §5.5).
	ConditionEquipped = "Equipped"
	// ConditionUsageAttributed (a run's record) says whether its usage
	// could be measured: False with ReasonNotMeasured and why, never a
	// wrong number (spec 02 §5, spec 06).
	ConditionUsageAttributed = "UsageAttributed"
)

// ConditionBibReady (TakeCarePlatform) says whether the cluster's
// ServiceAccount issuer and its keys, which every Bib policy of TakeCare's
// agents renders inline, were read at the last attempt (ADR 0030, decision
// 4; spec 01). A failed read keeps the last keys and the routes keep
// working, so it does not gate the platform's Ready.
const ConditionBibReady = "BibReady"

// Reasons of BibReady: the keys read (Ready); the last read failed and the
// keys of an earlier one are kept (DiscoveryUnreadable); no read ever
// succeeded, so every Bib policy refuses all calls (IssuerUnknown).
const (
	ReasonBibReady            = "Ready"
	ReasonDiscoveryUnreadable = "DiscoveryUnreadable"
	ReasonIssuerUnknown       = "IssuerUnknown"
)

// EngineReady reasons of a role whose agent carries the Bib (ADR 0030,
// decision 8): BibPending (True) while a route's Bib policy is not yet
// applied, or not yet accepted by the gateway, the route keeping its path
// identity meanwhile; BibRejected (False) when the gateway refuses one.
const (
	ReasonBibPending  = "BibPending"
	ReasonBibRejected = "BibRejected"
)

// Usage condition reasons of a run's record (spec 02 §5).
const (
	ReasonMeasured    = "Measured"
	ReasonNotMeasured = "NotMeasured"
)

// The backstop's end of a Running record whose end was never written (spec
// 02 §5, spec 10 §5): its reason, and why its usage is not measured.
const (
	ReasonAbandoned       = "Abandoned"
	MessageEndNotRecorded = "the run's end was not recorded"
)

// Condition reasons shared by the roles, set from step 2's foundations on.
const (
	// ReasonBlindSpots (Degraded=True): some entities of the scope have no
	// access; they are listed in status.blindSpots (ADR 0014 §2).
	ReasonBlindSpots = "BlindSpots"
	// ReasonEmptyScope (Ready=False): the scope's selectors match nothing
	// (ADR 0014 §1).
	ReasonEmptyScope = "EmptyScope"
	// ReasonScopeOverlap (Ready=False): another role of the same kind
	// already covers an entity of this scope; the older one keeps it
	// (ADR 0015 §5).
	ReasonScopeOverlap = "ScopeOverlap"
	// ReasonNameTooLong (Ready=False, or BackendAccepted=False for a
	// connector): an object stored with a name past its kind's bound,
	// before the API refused it; nothing that would carry the name is
	// rendered.
	ReasonNameTooLong = "NameTooLong"
	// ReasonNameInvalid (Ready=False): an object stored with a name its
	// kind now refuses for its characters, before the API refused it;
	// nothing that would carry the name is rendered.
	ReasonNameInvalid = "NameInvalid"
)

// Level is the intervention level of a role.
// +kubebuilder:validation:Enum=Apprentice;Practitioner;Expert
type Level string

// Intervention levels.
const (
	LevelApprentice   Level = "Apprentice"
	LevelPractitioner Level = "Practitioner"
	LevelExpert       Level = "Expert"
)

// RoleCommonSpec is shared by every TakeCare<Role> kind.
type RoleCommonSpec struct {
	// Intervention level. Defaults to Apprentice.
	// +kubebuilder:default=Apprentice
	// +optional
	Level Level `json:"level,omitempty"`

	// What the role works on: namespaces, Map entries, or both. Each kind
	// says which selectors it accepts (spec 06 §1).
	Scope Scope `json:"scope"`

	// Overrides the model declared in the TakeCarePlatform.
	// +optional
	Model *ModelRef `json:"model,omitempty"`

	// Pause without deletion: the role stops handling anything.
	// +optional
	Suspend bool `json:"suspend,omitempty"`

	// A nickname for the role, shown as "nickname · role" in its posts,
	// its reports and the takecare status; its name, labels, trace
	// attributes and identity stay the resource's. Never a real
	// colleague's first name (not enforced). Printable: no control or
	// format character (an emoji built with a zero-width joiner is
	// refused), no letter that shows nothing. Escaped where a message
	// would read markup.
	// +optional
	DisplayName DisplayName `json:"displayName,omitempty"`

	// Tools classed content (their result carries payload: logs, object
	// contents, ConfigMap data) the role may use, at every level; a
	// content tool not listed here never enters the role's allow-list
	// (ADR 0014 §5). Not enforced yet. A name is at most 128 characters,
	// MCP's bound for a tool's name.
	// +kubebuilder:validation:MaxItems=50
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=128
	// +listType=set
	// +optional
	ContentTools []string `json:"contentTools,omitempty"`
}

// DisplayName is a role's nickname: printable, on one line, at most 32
// characters. No control, format or separator character, so that it
// cannot break a line of a post or hide text: an emoji built with a
// zero-width joiner (a format character) is refused, a single-codepoint
// emoji is accepted. The Hangul fillers and the blank Braille pattern,
// letters that show nothing, are refused too.
// +kubebuilder:validation:MinLength=1
// +kubebuilder:validation:MaxLength=32
// +kubebuilder:validation:XValidation:rule="!self.matches(r'[\\p{C}\\p{Zl}\\p{Zp}\\x{115F}\\x{1160}\\x{3164}\\x{FFA0}\\x{2800}]')",message="displayName must be printable, on one line"
type DisplayName string

// Byline is how a role signs what it shows (concept C21): "nickname ·
// role" with a nickname, else the role alone; a nickname of spaces only
// counts as none. Where the text is read as Slack mrkdwn, the caller
// escapes the nickname first.
func (n DisplayName) Byline(role string) string {
	if t := strings.TrimSpace(string(n)); t != "" {
		return t + " · " + role
	}
	return role
}

// Scope selects what a role works on: namespaces, Map entries, or both.
// +kubebuilder:validation:XValidation:rule="(has(self.namespaces) && size(self.namespaces) > 0) || (has(self.entities) && size(self.entities) > 0)",message="scope needs at least one selector: namespaces or entities"
type Scope struct {
	// Namespaces the role may read (and, at the Expert level, modify).
	// +listType=set
	// +optional
	Namespaces []Namespace `json:"namespaces,omitempty"`

	// Map entries in scope, by key (spec 08); only validated entries
	// count. Routing by entity lands with ADR 0015's intake.
	// +kubebuilder:validation:MaxItems=200
	// +listType=set
	// +optional
	Entities []EntityKey `json:"entities,omitempty"`
}

// EntityKey is a Map entry's key, type/name, with one of spec 08's eleven
// type prefixes.
// +kubebuilder:validation:MaxLength=253
// +kubebuilder:validation:Pattern=`^(service|compute|datastore|storage|network|identity|external|team|environment|observability|runbook)/[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
type EntityKey string

// EntityKeyPattern and EntityKeyMaxLength are EntityKey's markers, for the
// code that takes a key from outside the API (a Map's answer): a test
// keeps them equal to the generated CRD's.
const (
	EntityKeyPattern   = `^(service|compute|datastore|storage|network|identity|external|team|environment|observability|runbook)/[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	EntityKeyMaxLength = 253
)

var entityKeyPattern = regexp.MustCompile(EntityKeyPattern)

// Valid says whether the key is one the API server admits.
func (k EntityKey) Valid() bool {
	return len(k) <= EntityKeyMaxLength && entityKeyPattern.MatchString(string(k))
}

// Namespace is a Kubernetes namespace name.
// +kubebuilder:validation:MinLength=1
// +kubebuilder:validation:MaxLength=63
// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
type Namespace string

// GuardrailCommonSpec is the spec shared by every guardrail kind (spec 06):
// a level and a pause, no scope, no model, no connectors; a guardrail is
// deterministic and runs nothing.
type GuardrailCommonSpec struct {
	// Intervention level. Defaults to Apprentice.
	// +kubebuilder:default=Apprentice
	// +optional
	Level Level `json:"level,omitempty"`

	// Pause without deletion: the guardrail renders nothing.
	// +optional
	Suspend bool `json:"suspend,omitempty"`

	// A nickname for the guardrail, shown as "nickname · Ranger" in its
	// alerts and the takecare status; its name, labels and identity stay
	// the resource's. Never a real colleague's first name (not enforced).
	// Printable: no control or format character (an emoji built with a
	// zero-width joiner is refused), no letter that shows nothing.
	// +optional
	DisplayName DisplayName `json:"displayName,omitempty"`
}

// ModelRef names an entry of the platform's spec.models. Whether the entry
// exists is checked by the role's controller (condition ModelResolved), since
// it is a reference across resources.
type ModelRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
}

// SecretKeyRef points at a key of a Secret.
type SecretKeyRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`
}

// RoleStatus is the status shared by every TakeCare<Role> kind.
type RoleStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Effective level, which differs from spec.level when the requested one is not supported.
	// +optional
	Level Level `json:"level,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Entities of the scope the role cannot read, filled from coverage
	// (ADR 0014 §2); empty until coverage is computed.
	// +kubebuilder:validation:MaxItems=200
	// +listType=map
	// +listMapKey=entity
	// +optional
	BlindSpots []BlindSpot `json:"blindSpots,omitempty"`
}

// BlindSpotReason says why an entity is not covered.
// +kubebuilder:validation:Enum=NoAccess;ConnectorNotReady;NotInMap;NotValidated
type BlindSpotReason string

// Blind spot reasons.
const (
	// BlindSpotNoAccess: no bound connector can read the entity.
	BlindSpotNoAccess BlindSpotReason = "NoAccess"
	// BlindSpotConnectorNotReady: the connector that reads it is not ready.
	BlindSpotConnectorNotReady BlindSpotReason = "ConnectorNotReady"
	// BlindSpotNotInMap: the entity's key is not in the Map.
	BlindSpotNotInMap BlindSpotReason = "NotInMap"
	// BlindSpotNotValidated: the entity's entry is proposed, not validated.
	BlindSpotNotValidated BlindSpotReason = "NotValidated"
)

// BlindSpot is an entity of the scope the role cannot read.
type BlindSpot struct {
	Entity EntityKey       `json:"entity"`
	Reason BlindSpotReason `json:"reason"`
	// +optional
	Message string `json:"message,omitempty"`
}

// RunPhase is where a run of an agent role stands. The shared phases are
// below; each record kind validates its own set, which may add phases.
type RunPhase string

// Shared run phases (spec 06 §3).
const (
	RunQueued    RunPhase = "Queued"
	RunRunning   RunPhase = "Running"
	RunCompleted RunPhase = "Completed"
	RunFailed    RunPhase = "Failed"
	RunDropped   RunPhase = "Dropped"
)

// RunStatus is the status every agent role's record shares (spec 06 §3): a
// run of the role on the engine, its outcome, cost and trace. The record
// kinds embed it and add what is theirs (a diagnosis, a review, a plan).
type RunStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +optional
	Phase RunPhase `json:"phase,omitempty"`

	// Why the run is in its phase: for Failed, TimedOut and Dropped, why it
	// ended; for Queued, why it waits (DocNotRunnable, WaitingForSlot).
	// +optional
	Reason string `json:"reason,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// +optional
	CompletedAt *metav1.Time `json:"completedAt,omitempty"`

	// How many times the run was started: a task lost to a restart is
	// retried once, then the run fails with the reason.
	// +kubebuilder:validation:Minimum=0
	// +optional
	Attempts int32 `json:"attempts,omitempty"`

	// Which engine ran it. Free strings: the engine is not an API concept,
	// only something the operator records (ADR 0007).
	// +optional
	Engine *EngineRun `json:"engine,omitempty"`

	// Set when the run went on without some of its sources (a connector
	// down): the output says so, the run is not failed for it.
	// +optional
	Degraded *Degradation `json:"degraded,omitempty"`

	// +optional
	Usage *Usage `json:"usage,omitempty"`

	// +optional
	TraceID string `json:"traceID,omitempty"`
}

// EngineRun identifies one engine task.
type EngineRun struct {
	Kind   string `json:"kind,omitempty"`
	Agent  string `json:"agent,omitempty"`
	TaskID string `json:"taskID,omitempty"`
}

// Degradation says which sources a run went without, and why.
type Degradation struct {
	// +listType=set
	// +optional
	Connectors []string `json:"connectors,omitempty"`
	// +optional
	Reason string `json:"reason,omitempty"`
}

// Usage is the model usage of one run.
type Usage struct {
	ModelCalls        int64 `json:"modelCalls"`
	InputTokens       int64 `json:"inputTokens"`
	CachedInputTokens int64 `json:"cachedInputTokens,omitempty"`
	OutputTokens      int64 `json:"outputTokens"`
	// Estimated cost with its currency, for example "0.0093 USD".
	EstimatedCost string `json:"estimatedCost,omitempty"`
	// True when the usage could not be attributed to this run alone: runs
	// overlapped, or another role shares the model (spec 02 §5).
	Approximate bool `json:"approximate,omitempty"`
}
