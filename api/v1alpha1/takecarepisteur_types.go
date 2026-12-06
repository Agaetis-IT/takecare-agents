// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// KindTakeCarePisteur is the Pisteur's kind.
const KindTakeCarePisteur = "TakeCarePisteur"

// PisteurFindingsConfigMap holds the Pisteur's full set of findings, in the
// operator's namespace (spec 17 §6.1).
const PisteurFindingsConfigMap = "takecare-pisteur-findings"

// MaxPisteurFindings bounds status.findings; the full set is in the
// findings ConfigMap.
const MaxPisteurFindings = 100

// PisteurCheck is a check of the Apprentice catalog (spec 17 §5).
// +kubebuilder:validation:Enum=MCP-01;MCP-02;MCP-03;MCP-04;AGT-01;AGT-02;AGT-03;AGT-04;K8S-01;K8S-02;K8S-03;GW-01;GW-02;SUP-01;TRC-01
type PisteurCheck string

// The catalog's checks.
const (
	CheckMCP01 PisteurCheck = "MCP-01"
	CheckMCP02 PisteurCheck = "MCP-02"
	CheckMCP03 PisteurCheck = "MCP-03"
	CheckMCP04 PisteurCheck = "MCP-04"
	CheckAGT01 PisteurCheck = "AGT-01"
	CheckAGT02 PisteurCheck = "AGT-02"
	CheckAGT03 PisteurCheck = "AGT-03"
	CheckAGT04 PisteurCheck = "AGT-04"
	CheckK8S01 PisteurCheck = "K8S-01"
	CheckK8S02 PisteurCheck = "K8S-02"
	CheckK8S03 PisteurCheck = "K8S-03"
	CheckGW01  PisteurCheck = "GW-01"
	CheckGW02  PisteurCheck = "GW-02"
	CheckSUP01 PisteurCheck = "SUP-01"
	CheckTRC01 PisteurCheck = "TRC-01"
)

// PisteurChecks is the whole catalog, in its order.
var PisteurChecks = []PisteurCheck{
	CheckMCP01, CheckMCP02, CheckMCP03, CheckMCP04,
	CheckAGT01, CheckAGT02, CheckAGT03, CheckAGT04,
	CheckK8S01, CheckK8S02, CheckK8S03,
	CheckGW01, CheckGW02, CheckSUP01, CheckTRC01,
}

// PisteurSeverity is a finding's severity, fixed in the catalog.
// +kubebuilder:validation:Enum=Critical;High;Medium;Low
type PisteurSeverity string

// Severities, most severe first.
const (
	SeverityCritical PisteurSeverity = "Critical"
	SeverityHigh     PisteurSeverity = "High"
	SeverityMedium   PisteurSeverity = "Medium"
	SeverityLow      PisteurSeverity = "Low"
)

// PisteurSeverities lists them, most severe first.
var PisteurSeverities = []PisteurSeverity{SeverityCritical, SeverityHigh, SeverityMedium, SeverityLow}

// Rank orders severities: 0 for Critical, 3 for Low, 4 for anything else.
func (s PisteurSeverity) Rank() int {
	for i, v := range PisteurSeverities {
		if v == s {
			return i
		}
	}
	return len(PisteurSeverities)
}

// PisteurFamily groups the checks, as the counts and the Psy's report do.
// +kubebuilder:validation:Enum=mcp;agent;rights;gateway;supply-chain;traces
type PisteurFamily string

// The families.
const (
	FamilyMCP         PisteurFamily = "mcp"
	FamilyAgent       PisteurFamily = "agent"
	FamilyRights      PisteurFamily = "rights"
	FamilyGateway     PisteurFamily = "gateway"
	FamilySupplyChain PisteurFamily = "supply-chain"
	FamilyTraces      PisteurFamily = "traces"
)

// FindingReason is a finding's evidence key: a closed list, each check
// admitting only its own (spec 17 §6.1).
// +kubebuilder:validation:Enum=NoIngressPolicy;IngressFromOther;SchemeHTTP;NotInConnectors;OverriddenToRead;WriteVerbName;RangerAbsent;RangerBelowPractitioner;NoCap;NoIdentityMarker;NotGateway;ProviderKeyVariable;ClassAboveLevel;AllowListWider;VerbWildcard;ResourceWildcard;SecretsRead;ClusterAdmin;NoEgressPolicy;EgressToOther;NoMasking;MaskingAudit;TagOnly;NoTraceExport;EngineTracingOff
type FindingReason string

// The findings' reasons.
const (
	ReasonNoIngressPolicy         FindingReason = "NoIngressPolicy"
	ReasonIngressFromOther        FindingReason = "IngressFromOther"
	ReasonSchemeHTTP              FindingReason = "SchemeHTTP"
	ReasonNotInConnectors         FindingReason = "NotInConnectors"
	ReasonOverriddenToRead        FindingReason = "OverriddenToRead"
	ReasonWriteVerbName           FindingReason = "WriteVerbName"
	ReasonRangerAbsent            FindingReason = "RangerAbsent"
	ReasonRangerBelowPractitioner FindingReason = "RangerBelowPractitioner"
	ReasonNoCap                   FindingReason = "NoCap"
	ReasonNoIdentityMarker        FindingReason = "NoIdentityMarker"
	ReasonNotGateway              FindingReason = "NotGateway"
	ReasonProviderKeyVariable     FindingReason = "ProviderKeyVariable"
	ReasonClassAboveLevel         FindingReason = "ClassAboveLevel"
	ReasonAllowListWider          FindingReason = "AllowListWider"
	ReasonVerbWildcard            FindingReason = "VerbWildcard"
	ReasonResourceWildcard        FindingReason = "ResourceWildcard"
	ReasonSecretsRead             FindingReason = "SecretsRead"
	ReasonClusterAdmin            FindingReason = "ClusterAdmin"
	ReasonNoEgressPolicy          FindingReason = "NoEgressPolicy"
	ReasonEgressToOther           FindingReason = "EgressToOther"
	ReasonNoMasking               FindingReason = "NoMasking"
	ReasonMaskingAudit            FindingReason = "MaskingAudit"
	ReasonTagOnly                 FindingReason = "TagOnly"
	ReasonNoTraceExport           FindingReason = "NoTraceExport"
	ReasonEngineTracingOff        FindingReason = "EngineTracingOff"
)

// CheckBlindSpotReason says why a check could not read what it needs: a
// closed list, disjoint from the findings' reasons (spec 17 §6.3).
// +kubebuilder:validation:Enum=ConnectorMissing;ConnectorUnreachable;RBACOptInMissing;KagentKindNotListed;BibNotAvailable;NotAKagentAgent;ServicesNotListed;EnvFromNotInspected
type CheckBlindSpotReason string

// The checks' blind spot reasons.
const (
	BlindSpotConnectorMissing     CheckBlindSpotReason = "ConnectorMissing"
	BlindSpotConnectorUnreachable CheckBlindSpotReason = "ConnectorUnreachable"
	BlindSpotRBACOptInMissing     CheckBlindSpotReason = "RBACOptInMissing"
	BlindSpotKagentKindNotListed  CheckBlindSpotReason = "KagentKindNotListed"
	BlindSpotBibNotAvailable      CheckBlindSpotReason = "BibNotAvailable"
	BlindSpotNotAKagentAgent      CheckBlindSpotReason = "NotAKagentAgent"
	BlindSpotServicesNotListed    CheckBlindSpotReason = "ServicesNotListed"
	// BlindSpotEnvFromNotInspected: an agent's pod takes variables from a
	// whole Secret (envFrom); their names are in the Secret, which the
	// Pisteur never reads, so AGT-03 cannot say whether a provider's key
	// is among them.
	BlindSpotEnvFromNotInspected CheckBlindSpotReason = "EnvFromNotInspected"
)

// CheckState is where a check of the catalog stands after a sweep.
// +kubebuilder:validation:Enum=Passed;Failed;Disabled;BlindSpot;NotImplemented
type CheckState string

// The checks' states. NotImplemented marks a check of the catalog the
// running operator does not carry yet: never a pass.
const (
	CheckPassed         CheckState = "Passed"
	CheckFailed         CheckState = "Failed"
	CheckDisabled       CheckState = "Disabled"
	CheckBlindSpot      CheckState = "BlindSpot"
	CheckNotImplemented CheckState = "NotImplemented"
)

// MarkerKind is a Marker of spec 09 §4.
// +kubebuilder:validation:Enum=Masking;Filtering;Budgets;RequestLimits;AllowedModels;Identity;Extra
type MarkerKind string

// The Markers a proposal may name.
const (
	MarkerMasking       MarkerKind = "Masking"
	MarkerFiltering     MarkerKind = "Filtering"
	MarkerBudgets       MarkerKind = "Budgets"
	MarkerRequestLimits MarkerKind = "RequestLimits"
	MarkerAllowedModels MarkerKind = "AllowedModels"
	MarkerIdentity      MarkerKind = "Identity"
	MarkerExtra         MarkerKind = "Extra"
)

// TakeCarePisteurSpec configures the Pisteur, the guardrail that tests the
// agents' security (spec 17): model-free, read-only checks at Apprentice.
// +kubebuilder:validation:XValidation:rule="!has(self.contentTools) || size(self.contentTools) == 0",message="the Pisteur reads no payload: contentTools must be empty"
type TakeCarePisteurSpec struct {
	RoleCommonSpec `json:",inline"`

	// Connectors bound to the Pisteur, by type.
	// +optional
	Connectors PisteurConnectors `json:"connectors,omitempty"`

	// When the scheduled sweep runs, as a cron expression in UTC.
	// +kubebuilder:default="0 */6 * * *"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=100
	// +kubebuilder:validation:XValidation:rule="!self.contains('TZ=')",message="the schedule is in UTC: TZ= and CRON_TZ= are refused"
	// +optional
	Schedule string `json:"schedule,omitempty"`

	// Which checks run, and from which severity findings are listed.
	// +kubebuilder:default={}
	// +optional
	Checks PisteurChecksSpec `json:"checks,omitempty"`
}

// PisteurConnectors lists TakeCareConnector names, by type.
type PisteurConnectors struct {
	// The kubernetes connectors the customer's namespaces are read
	// through.
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=253
	// +listType=set
	// +optional
	Cluster []string `json:"cluster,omitempty"`
	// The Map connector the findings are keyed by.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	Map string `json:"map,omitempty"`
}

// PisteurChecksSpec switches checks off and sets the listing floor.
type PisteurChecksSpec struct {
	// Check ids switched off, each reported as Disabled in status.
	// +kubebuilder:validation:MaxItems=15
	// +listType=set
	// +optional
	Disabled []PisteurCheck `json:"disabled,omitempty"`

	// Findings below it are counted, not listed.
	// +kubebuilder:default=Low
	// +optional
	SeverityFloor PisteurSeverity `json:"severityFloor,omitempty"`
}

// TakeCarePisteurStatus is what the last sweep found (spec 17 §6).
type TakeCarePisteurStatus struct {
	RoleStatus `json:",inline"`

	// +optional
	LastSweep *PisteurSweep `json:"lastSweep,omitempty"`
	// When the schedule runs the next sweep.
	// +optional
	NextSweepTime *metav1.Time `json:"nextSweepTime,omitempty"`

	// Open findings by family and severity, those below the floor
	// included.
	// +kubebuilder:validation:MaxItems=24
	// +listType=atomic
	// +optional
	Counts []PisteurCount `json:"counts,omitempty"`

	// The first open findings at or above the floor, sorted by severity,
	// check and object.
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	// +optional
	Findings []PisteurFinding `json:"findings,omitempty"`

	// The ConfigMap, in the operator's namespace, that holds every finding.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	FindingsConfigMap string `json:"findingsConfigMap,omitempty"`

	// The Ranger changes that would close findings, for a person to merge.
	// +kubebuilder:validation:MaxItems=16
	// +listType=atomic
	// +optional
	ProposedMarkers []ProposedMarker `json:"proposedMarkers,omitempty"`

	// Each check of the catalog and its state.
	// +kubebuilder:validation:MaxItems=15
	// +listType=map
	// +listMapKey=check
	// +optional
	Checks []PisteurCheckStatus `json:"checks,omitempty"`
}

// SweepOutcome is how a sweep ended.
// +kubebuilder:validation:Enum=Completed;Failed
type SweepOutcome string

// Sweep outcomes.
const (
	SweepCompleted SweepOutcome = "Completed"
	SweepFailed    SweepOutcome = "Failed"
)

// PisteurSweep is one sweep's record.
type PisteurSweep struct {
	StartedAt metav1.Time `json:"startedAt"`
	// +optional
	CompletedAt *metav1.Time `json:"completedAt,omitempty"`
	Outcome     SweepOutcome `json:"outcome"`
	// +kubebuilder:validation:MaxLength=32
	// +optional
	TraceID string `json:"traceID,omitempty"`
}

// PisteurCount is the open findings of a family at a severity.
type PisteurCount struct {
	Family   PisteurFamily   `json:"family"`
	Severity PisteurSeverity `json:"severity"`
	// +kubebuilder:validation:Minimum=0
	Open int32 `json:"open"`
}

// PisteurFinding is one open finding: keys and references only, never
// free text, never a value read from a Secret, a variable or a log.
type PisteurFinding struct {
	// A hash of the check and the object: stable across sweeps.
	// +kubebuilder:validation:MaxLength=16
	ID       string          `json:"id"`
	Check    PisteurCheck    `json:"check"`
	Family   PisteurFamily   `json:"family"`
	Severity PisteurSeverity `json:"severity"`
	// The Map key whose entry declares the object; empty when none.
	// +optional
	Entity EntityKey       `json:"entity,omitempty"`
	Object ObjectReference `json:"object"`
	// +kubebuilder:validation:MaxItems=16
	// +listType=atomic
	Evidence  []FindingEvidence `json:"evidence"`
	FirstSeen metav1.Time       `json:"firstSeen"`
	LastSeen  metav1.Time       `json:"lastSeen"`
	// The proposed Marker that would close it, when one exists.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	Marker string `json:"marker,omitempty"`
	// Where the how-to says how to close it.
	// +kubebuilder:validation:MaxLength=253
	Remedy string `json:"remedy"`
}

// ObjectReference names a Kubernetes object.
type ObjectReference struct {
	// +kubebuilder:validation:MaxLength=253
	// +optional
	Group string `json:"group,omitempty"`
	// +kubebuilder:validation:MaxLength=63
	Kind string `json:"kind"`
	// +kubebuilder:validation:MaxLength=63
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
}

// FindingEvidence is one piece of a finding's evidence: an object, a path
// in it, and the catalog's fixed key.
type FindingEvidence struct {
	Ref ObjectReference `json:"ref"`
	// A path in the object, list items named by their key.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Field  string        `json:"field,omitempty"`
	Reason FindingReason `json:"reason"`
}

// ProposedMarker is a Ranger change, as RFC 6902 operations on
// TakeCareRanger main's spec, that would close findings.
type ProposedMarker struct {
	// +kubebuilder:validation:MaxLength=63
	ID     string     `json:"id"`
	Marker MarkerKind `json:"marker"`
	// The findings it would close.
	// +kubebuilder:validation:MaxItems=100
	// +listType=set
	Closes []string `json:"closes"`
	// +kubebuilder:validation:MaxItems=16
	// +listType=atomic
	RangerPatch []JSONPatchOperation `json:"rangerPatch"`
}

// JSONPatchOperation is one RFC 6902 operation.
type JSONPatchOperation struct {
	// +kubebuilder:validation:Enum=add;replace
	Op string `json:"op"`
	// +kubebuilder:validation:MaxLength=253
	Path string `json:"path"`
	// +optional
	Value *apiextensionsv1.JSON `json:"value,omitempty"`
}

// PisteurCheckStatus is a check's state after the last sweep.
type PisteurCheckStatus struct {
	Check PisteurCheck `json:"check"`
	State CheckState   `json:"state"`
	// Open findings of the check, below the floor included.
	// +kubebuilder:validation:Minimum=0
	// +optional
	Count int32 `json:"count,omitempty"`
	// Why the check could not read everything it needs.
	// +kubebuilder:validation:MaxItems=8
	// +listType=set
	// +optional
	Reasons []CheckBlindSpotReason `json:"reasons,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Cluster,shortName=tcpisteur,categories=takecare
// +kubebuilder:printcolumn:name="Level",type=string,JSONPath=`.status.level`
// +kubebuilder:printcolumn:name="Nickname",type=string,JSONPath=`.spec.displayName`,priority=1
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Findings",type=string,JSONPath=`.status.conditions[?(@.type=="FindingsOpen")].status`
// +kubebuilder:printcolumn:name="Last sweep",type=date,JSONPath=`.status.lastSweep.completedAt`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'main'",message="the Pisteur is named main: there is one per platform"

// TakeCarePisteur is the guardrail that tests the agents' security (spec
// 17). There is one, named main.
type TakeCarePisteur struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCarePisteurSpec   `json:"spec"`
	Status TakeCarePisteurStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCarePisteurList is a list of TakeCarePisteur.
type TakeCarePisteurList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCarePisteur `json:"items"`
}
