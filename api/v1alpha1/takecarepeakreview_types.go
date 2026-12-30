// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// MaxPeakReviewName is the longest name a peak review can have (spec 19
// §3.3). The CEL rule on TakeCarePeakReview states the same bound; a test
// keeps them equal. The rule holds at creation only.
const MaxPeakReviewName = 63

// MessagePeakReviewName is the refusal of a longer name, by the API server.
const MessagePeakReviewName = "a peak review's name is at most 63 characters"

// Bounds of a peak review's Plan (spec 19 §6). The markers below state the
// same numbers; a test keeps them equal.
const (
	// MaxReviewedPeaks is how many peaks a review may name.
	MaxReviewedPeaks = 4
	// MaxPeakFindings bounds status.findings.
	MaxPeakFindings = 100
	// MaxPeakChanges bounds status.plan.changes.
	MaxPeakChanges = 50
	// MaxReviewFloorBytes bounds the serialized floor and floorIncomplete
	// of a review's Plan, held by the collector beside MaxFloorLines lines.
	MaxReviewFloorBytes = 1 << 19
	// MaxReviewResultBytes bounds the rest of a review's serialized
	// results, the agent's texts included: with the floor's bound, the
	// stored review stays under 1.25 MiB.
	MaxReviewResultBytes = 1 << 19
	// MaxPeakBlindSpots bounds status.blindSpots.
	MaxPeakBlindSpots = 200
	// MaxPeakNotes bounds status.notes.
	MaxPeakNotes = 100
	// MaxPastPeakFindings bounds status.record.findings.
	MaxPastPeakFindings = 100
	// MaxPastPeakBlindSpots bounds status.record.blindSpots.
	MaxPastPeakBlindSpots = 100
	// MaxPastPeakSettings bounds status.record.settings.
	MaxPastPeakSettings = 300
	// MaxPastPeakRuns bounds status.record.runs.
	MaxPastPeakRuns = 100
	// MaxPastPeakRecordBytes bounds the serialized status.record, beside
	// MaxReviewFloorBytes and MaxReviewResultBytes: with the three at their
	// bounds, the stored review stays under 1.25 MiB. What gave is kept
	// first, then the blind spots, the runs and the settings.
	MaxPastPeakRecordBytes = 1 << 17
)

// PeakReviewTrigger says what started a peak review (spec 19 §7).
// +kubebuilder:validation:Enum=PeakDeclared;BeforePeak;AfterPeak;OnDemand
type PeakReviewTrigger string

// Peak review triggers.
const (
	// PeakReviewTriggerDeclared: the immediate review of new or changed
	// peaks.
	PeakReviewTriggerDeclared PeakReviewTrigger = "PeakDeclared"
	// PeakReviewTriggerBefore: an offset of reviews.before.
	PeakReviewTriggerBefore PeakReviewTrigger = "BeforePeak"
	// PeakReviewTriggerAfter: the replay after a peak's end.
	PeakReviewTriggerAfter PeakReviewTrigger = "AfterPeak"
	// PeakReviewTriggerOnDemand: a review created by hand.
	PeakReviewTriggerOnDemand PeakReviewTrigger = "OnDemand"
)

// CoachRef is the Coach of a peak review: a RoleRef, which the released
// kinds share, with a bound on the name.
type CoachRef struct {
	// +kubebuilder:validation:Enum=TakeCareDoc;TakeCareIntendant;TakeCareKine;TakeCareMecano;TakeCareCoach
	Kind string `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
}

// TakeCarePeakReviewSpec records what a review answers. The operator, or a
// person for an on-demand review, writes it once; it never changes.
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the spec of a peak review is immutable"
// +kubebuilder:validation:XValidation:rule="self.coachRef.kind == 'TakeCareCoach'",message="a peak review belongs to a TakeCareCoach"
// +kubebuilder:validation:XValidation:rule="size(self.coachRef.name) <= 253 && self.coachRef.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$')",message="coachRef.name is a Coach's name: lower case letters, digits, - and ., starting and ending with a letter or a digit"
// +kubebuilder:validation:XValidation:rule="!(self.trigger in ['BeforePeak', 'AfterPeak']) || (has(self.peaks) && size(self.peaks) == 1)",message="a BeforePeak or AfterPeak review covers exactly one peak"
// +kubebuilder:validation:XValidation:rule="self.trigger != 'PeakDeclared' || (has(self.peaks) && size(self.peaks) > 0)",message="a PeakDeclared review names the peaks it covers"
type TakeCarePeakReviewSpec struct {
	CoachRef CoachRef `json:"coachRef"`

	// +kubebuilder:default=OnDemand
	// +optional
	Trigger PeakReviewTrigger `json:"trigger,omitempty"`

	// The peaks covered, by name. Empty on an on-demand review: every
	// future peak of the Coach.
	// +kubebuilder:validation:MaxItems=4
	// +listType=set
	// +optional
	Peaks []PeakName `json:"peaks,omitempty"`

	// The Coach's effective level when the review was created. Empty on a
	// review made by hand: the Coach's effective level when it starts.
	// +optional
	Level Level `json:"level,omitempty"`

	// Silent reviews are never published and never set the Coach's floor
	// (status only), for the bench.
	// +optional
	Silent bool `json:"silent,omitempty"`
}

// ReviewedPeak is a peak as the review read it, so that a later change of
// the Coach does not change what the review said.
type ReviewedPeak struct {
	Name  PeakName    `json:"name"`
	Start metav1.Time `json:"start"`
	End   metav1.Time `json:"end"`
	// +kubebuilder:validation:Minimum=100
	// +kubebuilder:validation:Maximum=2000
	LoadPercent int32 `json:"loadPercent"`
	// The baseline window used, resolved: <from>/<to>, in UTC.
	// +kubebuilder:validation:MaxLength=41
	// +kubebuilder:validation:Pattern=`^[0-9TZ:-]{20}/[0-9TZ:-]{20}$`
	Baseline string `json:"baseline"`
}

// PeakCheck is a check of the readiness model (spec 19 §5).
// +kubebuilder:validation:Enum=P-HPA;P-QUO;P-PEND;P-THR;P-OOM;P-MEM;H-MAX;H-HEAD;H-REQ;H-ACT;H-FIX;R-QUO;R-HEAD;R-LIM;D-ZERO;D-NONE;D-OVER;N-CAP;N-HEAD;N-AUTO;N-ADDR;N-FIT;U-REQ;U-LIM;V-MAX;V-HPA;V-MULTI
type PeakCheck string

// The model's checks.
const (
	CheckPastHPA         PeakCheck = "P-HPA"
	CheckPastQuota       PeakCheck = "P-QUO"
	CheckPastPending     PeakCheck = "P-PEND"
	CheckPastThrottled   PeakCheck = "P-THR"
	CheckPastOOM         PeakCheck = "P-OOM"
	CheckPastMemory      PeakCheck = "P-MEM"
	CheckHPAMax          PeakCheck = "H-MAX"
	CheckHPAHeadroom     PeakCheck = "H-HEAD"
	CheckHPARequest      PeakCheck = "H-REQ"
	CheckHPAActive       PeakCheck = "H-ACT"
	CheckFixedReplicas   PeakCheck = "H-FIX"
	CheckQuota           PeakCheck = "R-QUO"
	CheckQuotaHeadroom   PeakCheck = "R-HEAD"
	CheckLimitRange      PeakCheck = "R-LIM"
	CheckPDBZero         PeakCheck = "D-ZERO"
	CheckPDBNone         PeakCheck = "D-NONE"
	CheckPDBOverlap      PeakCheck = "D-OVER"
	CheckNodeCapacity    PeakCheck = "N-CAP"
	CheckNodeHeadroom    PeakCheck = "N-HEAD"
	CheckNodeAutoscaling PeakCheck = "N-AUTO"
	CheckPodAddresses    PeakCheck = "N-ADDR"
	CheckNodeFit         PeakCheck = "N-FIT"
	CheckRequestUse      PeakCheck = "U-REQ"
	CheckLimitUse        PeakCheck = "U-LIM"
	CheckVPAMax          PeakCheck = "V-MAX"
	CheckVPAWithHPA      PeakCheck = "V-HPA"
	CheckVPAMultiple     PeakCheck = "V-MULTI"
)

// PeakLayer groups the checks by what they look at.
// +kubebuilder:validation:Enum=past;autoscaling;vertical;quota;disruption;nodes;requests;dependencies
type PeakLayer string

// The layers.
const (
	LayerPast         PeakLayer = "past"
	LayerAutoscaling  PeakLayer = "autoscaling"
	LayerVertical     PeakLayer = "vertical"
	LayerQuota        PeakLayer = "quota"
	LayerDisruption   PeakLayer = "disruption"
	LayerNodes        PeakLayer = "nodes"
	LayerRequests     PeakLayer = "requests"
	LayerDependencies PeakLayer = "dependencies"
)

// PeakSeverity is what a finding means for its peak: the first three for a
// future peak, the last two for a past one.
// +kubebuilder:validation:Enum=Gives;Tight;Watch;Gave;WouldHaveGiven
type PeakSeverity string

// Severities.
const (
	// PeakGives: a hard ceiling is crossed at the projected need.
	PeakGives PeakSeverity = "Gives"
	// PeakTight: it fits, with less than the margin.
	PeakTight PeakSeverity = "Tight"
	// PeakWatch: a weakness that does not bind at this load.
	PeakWatch PeakSeverity = "Watch"
	// PeakGave: a ceiling was hit during the past peak.
	PeakGave PeakSeverity = "Gave"
	// PeakWouldHaveGiven: the past peak came within the margin.
	PeakWouldHaveGiven PeakSeverity = "WouldHaveGiven"
)

// PeakFinding is one check's result, built by the collector; only its text
// is the agent's.
type PeakFinding struct {
	// <check>/<peak>/<namespace>/<kind>/<name>, stable across reviews.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	ID       string       `json:"id"`
	Check    PeakCheck    `json:"check"`
	Layer    PeakLayer    `json:"layer"`
	Peak     PeakName     `json:"peak"`
	Severity PeakSeverity `json:"severity"`
	// The Map key; empty without a Map.
	// +optional
	Entity EntityKey `json:"entity,omitempty"`
	// The object that gives; unset when none does on its own (the nodes'
	// capacity).
	// +optional
	Object *ObjectReference `json:"object,omitempty"`
	// The numbers the check compared, each with where it was read.
	// +kubebuilder:validation:MaxItems=20
	// +listType=atomic
	// +optional
	Facts []PeakFact `json:"facts,omitempty"`
	// The agent's reading.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Text string `json:"text,omitempty"`
}

// PeakFact is one figure of a finding.
type PeakFact struct {
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z][A-Za-z0-9]*$`
	Name string `json:"name"`
	// In canonical units: cores, bytes, pods, seconds.
	// +kubebuilder:validation:MaxLength=253
	Value string `json:"value"`
	// The catalogue's query or the object's field it was read from.
	// +kubebuilder:validation:MaxLength=253
	From string `json:"from"`
}

// PeakVerdict is the collector's answer for a peak, never the agent's.
// +kubebuilder:validation:Enum=Ready;AtRisk;NotReady;Unknown
type PeakVerdict string

// Verdicts.
const (
	// PeakReady: nothing gives and nothing is tight.
	PeakReady PeakVerdict = "Ready"
	// PeakAtRisk: something is tight, nothing gives.
	PeakAtRisk PeakVerdict = "AtRisk"
	// PeakNotReady: something gives.
	PeakNotReady PeakVerdict = "NotReady"
	// PeakUnknown: a check that could have given was blind.
	PeakUnknown PeakVerdict = "Unknown"
)

// PeakVerdictLine is a peak's verdict. Only its summary is the agent's.
type PeakVerdictLine struct {
	Peak    PeakName    `json:"peak"`
	Verdict PeakVerdict `json:"verdict"`
	// The agent's summary of the peak.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Summary string `json:"summary,omitempty"`
}

// PeakChangeKind is a change the Coach may propose. None lowers a
// capacity or a protection.
// +kubebuilder:validation:Enum=RaiseHPAMax;RaiseReplicas;RaiseQuota;RaiseRequest;RaiseLimit;RaiseVPAMax;AddNodeCapacity;AddPDB
type PeakChangeKind string

// The kinds of change.
const (
	ChangeRaiseHPAMax     PeakChangeKind = "RaiseHPAMax"
	ChangeRaiseReplicas   PeakChangeKind = "RaiseReplicas"
	ChangeRaiseQuota      PeakChangeKind = "RaiseQuota"
	ChangeRaiseRequest    PeakChangeKind = "RaiseRequest"
	ChangeRaiseLimit      PeakChangeKind = "RaiseLimit"
	ChangeRaiseVPAMax     PeakChangeKind = "RaiseVPAMax"
	ChangeAddNodeCapacity PeakChangeKind = "AddNodeCapacity"
	ChangeAddPDB          PeakChangeKind = "AddPDB"
)

// PeakChange is a change that would close findings, computed by the
// collector, for a person to apply in Git. Only its text is the agent's.
type PeakChange struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	ID   string         `json:"id"`
	Kind PeakChangeKind `json:"kind"`
	// The findings it closes, by id. Atomic: a set would store each id a
	// second time in managedFields.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=100
	// +kubebuilder:validation:items:MaxLength=512
	// +listType=atomic
	Closes []string `json:"closes"`
	// The object to change; unset when the cluster shows none (nodes to
	// add with no autoscaler read).
	// +optional
	Target *ObjectReference `json:"target,omitempty"`
	// The field's path in the target.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Field string `json:"field,omitempty"`
	// Today's value; empty when the field is not set.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	From string `json:"from,omitempty"`
	// The projected need with the margin, rounded up.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	To string `json:"to,omitempty"`
	// When it must hold; unset when lasting.
	// +optional
	Window *PeakWindow `json:"window,omitempty"`
	// Always reversible in 1.0 (spec 19 §6.3).
	Class ActionClass `json:"class"`
	// The agent's reason.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Text string `json:"text,omitempty"`
}

// PeakPlan is the Plan: the changes ready to go and the floor.
type PeakPlan struct {
	// +kubebuilder:validation:MaxItems=50
	// +listType=map
	// +listMapKey=id
	// +optional
	Changes []PeakChange `json:"changes,omitempty"`
	// The capacity that must stay in place through each future peak: at
	// most 1,000 lines, per-workload floorIncomplete entries included.
	// +kubebuilder:validation:MaxItems=1000
	// +listType=atomic
	// +optional
	Floor []FloorLine `json:"floor,omitempty"`
	// What has no floor line, and why.
	// +kubebuilder:validation:MaxItems=1032
	// +listType=atomic
	// +optional
	FloorIncomplete []FloorIncomplete `json:"floorIncomplete,omitempty"`
}

// PeakBlindSpotReason says why a check could not be computed: a closed
// list (spec 19 §6.4).
// +kubebuilder:validation:Enum=ConnectorNotReady;MetricsRouteUnproven;NoBaselineData;NoDataInWindow;NoSeries;AnswerCut;AnswerUnknown;PDBNotListed;VPANotListed;NodeAutoscalingUnknown;PodIPsNotRead;NoMap;DependencyOutOfScope;DependencyNotRead;UnknownFindingId
type PeakBlindSpotReason string

// The blind spots' reasons.
const (
	PeakBlindConnectorNotReady      PeakBlindSpotReason = "ConnectorNotReady"
	PeakBlindMetricsRouteUnproven   PeakBlindSpotReason = "MetricsRouteUnproven"
	PeakBlindNoBaselineData         PeakBlindSpotReason = "NoBaselineData"
	PeakBlindNoDataInWindow         PeakBlindSpotReason = "NoDataInWindow"
	PeakBlindNoSeries               PeakBlindSpotReason = "NoSeries"
	PeakBlindAnswerCut              PeakBlindSpotReason = "AnswerCut"
	PeakBlindAnswerUnknown          PeakBlindSpotReason = "AnswerUnknown"
	PeakBlindPDBNotListed           PeakBlindSpotReason = "PDBNotListed"
	PeakBlindVPANotListed           PeakBlindSpotReason = "VPANotListed"
	PeakBlindNodeAutoscalingUnknown PeakBlindSpotReason = "NodeAutoscalingUnknown"
	PeakBlindPodIPsNotRead          PeakBlindSpotReason = "PodIPsNotRead"
	PeakBlindNoMap                  PeakBlindSpotReason = "NoMap"
	PeakBlindDependencyOutOfScope   PeakBlindSpotReason = "DependencyOutOfScope"
	PeakBlindDependencyNotRead      PeakBlindSpotReason = "DependencyNotRead"
	// PeakBlindUnknownFindingID: the agent's answer named a finding or a
	// change the collector did not compute; it is dropped.
	PeakBlindUnknownFindingID PeakBlindSpotReason = "UnknownFindingId"
)

// PeakBlindSpot is what a review could not see.
type PeakBlindSpot struct {
	Reason PeakBlindSpotReason `json:"reason"`
	// Empty: every peak of the review.
	// +optional
	Peak PeakName `json:"peak,omitempty"`
	// +optional
	Workload *WorkloadRef `json:"workload,omitempty"`
	// What was not read, when it is not a workload: a connector, a Map
	// entry, a node.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	Ref string `json:"ref,omitempty"`
	// The checks it blinds.
	// +kubebuilder:validation:MaxItems=27
	// +listType=set
	// +optional
	Checks []PeakCheck `json:"checks,omitempty"`
}

// PeakNoteReason qualifies a projection without blinding it.
// +kubebuilder:validation:Enum=ProjectionByReplicas;BaselineSaturated;VPAAutoDeprecated
type PeakNoteReason string

// The notes.
const (
	NoteProjectionByReplicas PeakNoteReason = "ProjectionByReplicas"
	NoteBaselineSaturated    PeakNoteReason = "BaselineSaturated"
	NoteVPAAutoDeprecated    PeakNoteReason = "VPAAutoDeprecated"
)

// PeakNote is a note on a workload's projection at a peak.
type PeakNote struct {
	Reason   PeakNoteReason `json:"reason"`
	Peak     PeakName       `json:"peak"`
	Workload WorkloadRef    `json:"workload"`
}

// PeakReviewCounts counts a review's results, for its printer columns, and
// what each list held past its bound.
type PeakReviewCounts struct {
	// The worst verdict of the review's peaks: NotReady, then Unknown,
	// then AtRisk, then Ready.
	// +optional
	Verdict PeakVerdict `json:"verdict,omitempty"`
	// Every finding, those omitted included.
	// +kubebuilder:validation:Minimum=0
	Findings int32 `json:"findings"`
	// The findings of severity Gives.
	// +kubebuilder:validation:Minimum=0
	Gives int32 `json:"gives"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	FindingsOmitted int32 `json:"findingsOmitted,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	ChangesOmitted int32 `json:"changesOmitted,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	BlindSpotsOmitted int32 `json:"blindSpotsOmitted,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	NotesOmitted int32 `json:"notesOmitted,omitempty"`
}

// MetricsRouteVerdict is what the gateway did with the canaries of a review.
// +kubebuilder:validation:Enum=Proven;LetThrough;ToolListRefused;NotChecked
type MetricsRouteVerdict string

// Verdicts on the metrics route's argument rule (spec 19 §11). Only the
// first one opens the route.
const (
	// MetricsRouteProven: the rule refused every canary.
	MetricsRouteProven MetricsRouteVerdict = "Proven"
	// MetricsRouteLetThrough: the gateway let a canary through.
	MetricsRouteLetThrough MetricsRouteVerdict = "LetThrough"
	// MetricsRouteToolListRefused: a canary passed the rule and the route's
	// tool list refused it.
	MetricsRouteToolListRefused MetricsRouteVerdict = "ToolListRefused"
	// MetricsRouteNotChecked: a canary got no answer that says anything, or
	// the rule changed while the canaries ran.
	MetricsRouteNotChecked MetricsRouteVerdict = "NotChecked"
)

// MetricsRouteProof is what a review's canaries found on the argument rule
// of its Coach's metrics route, before any query (spec 19 §11). It holds
// for the rule of that digest on that connector, and for no other.
type MetricsRouteProof struct {
	// The metrics connector the route leads to.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Connector string `json:"connector"`
	// The digest of the rule the canaries met: its policy's UID and
	// generation, and its expression.
	// +kubebuilder:validation:MaxLength=71
	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	RuleDigest string              `json:"ruleDigest"`
	Verdict    MetricsRouteVerdict `json:"verdict"`
	// When the last canary was answered.
	CheckedAt metav1.Time `json:"checkedAt"`
}

// PastPeakRecord is what the operator read of a past peak, kept with the
// review that replayed it: the series and the settings it was read from do
// not last. It says by itself which peak of which Coach it is about and
// what gave, so that it can be copied elsewhere without the review. Written
// once, before the agent runs, never by it.
type PastPeakRecord struct {
	Coach PastPeakCoach `json:"coach"`

	// The peak as the review read it: its window, the load expected and the
	// baseline. With the Coach, it names the occurrence.
	Peak ReviewedPeak `json:"peak"`

	// The Coach's scope at the replay, which the figures cover.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +listType=atomic
	Namespaces []Namespace `json:"namespaces"`

	// The level the Coach ran the review at.
	Level Level `json:"level"`

	// When the record was made.
	RecordedAt metav1.Time `json:"recordedAt"`

	// The scope's CPU over the peak's window, in percent of its baseline's:
	// the sums of each workload's highest use. Unset when either was not
	// read.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000000
	// +optional
	ObservedLoadPercent *int32 `json:"observedLoadPercent,omitempty"`

	// When the settings that come from objects were read: they are those
	// of that time, not of the peak's. Unset when no object was read.
	// +optional
	ObjectsReadAt *metav1.Time `json:"objectsReadAt,omitempty"`

	// What gave, or came within the margin.
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	// +optional
	Findings []PastPeakFinding `json:"findings,omitempty"`

	// What the replay could not see: with one, more may have given than the
	// findings say.
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	// +optional
	BlindSpots []PeakBlindSpot `json:"blindSpots,omitempty"`

	// The settings in force, by workload; a namespace's quotas have none.
	// +kubebuilder:validation:MaxItems=300
	// +listType=atomic
	// +optional
	Settings []PastPeakSettings `json:"settings,omitempty"`

	// TakeCare's own runs that started in the window, on a namespace of the
	// scope, the oldest first.
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	// +optional
	Runs []PastPeakRun `json:"runs,omitempty"`

	// What each list held past the record's bounds.
	// +optional
	Omitted *PastPeakOmitted `json:"omitted,omitempty"`
}

// PastPeakCoach names the Coach of a record in full, for a copy kept
// elsewhere. It says whose peak it was and resolves nothing (ADR 0036).
type PastPeakCoach struct {
	Namespace Namespace `json:"namespace"`
	// +kubebuilder:validation:Enum=TakeCareCoach
	Kind string `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
	// It tells the Coach from a later one of the same name.
	UID types.UID `json:"uid"`
}

// PastPeakFinding is what one check of the past peak found: the review's
// finding without the agent's text.
// +kubebuilder:validation:XValidation:rule="self.check.startsWith('P-')",message="a past peak's finding comes from a check of the past peaks"
// +kubebuilder:validation:XValidation:rule="self.severity in ['Gave', 'WouldHaveGiven']",message="a past peak's finding is Gave or WouldHaveGiven"
type PastPeakFinding struct {
	Check    PeakCheck    `json:"check"`
	Severity PeakSeverity `json:"severity"`
	// The Map key; empty without a Map.
	// +optional
	Entity EntityKey `json:"entity,omitempty"`
	// The object that gave.
	Object ObjectReference `json:"object"`
	// The numbers the check compared, each with where it was read.
	// +kubebuilder:validation:MaxItems=20
	// +listType=atomic
	// +optional
	Facts []PeakFact `json:"facts,omitempty"`
}

// PastPeakSettings are the settings of one workload, or of a namespace.
type PastPeakSettings struct {
	Namespace Namespace `json:"namespace"`
	// +optional
	Workload *WorkloadRef `json:"workload,omitempty"`
	// Each with the catalogue's query or the object's field it was read
	// from: a query gives the peak's own value, a field the value at
	// objectsReadAt.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +listType=atomic
	Values []PeakFact `json:"values"`
}

// PastPeakRun names a run of another role, in the Coach's namespace. The
// run's own record may be deleted before this one.
type PastPeakRun struct {
	// +kubebuilder:validation:Enum=TakeCareInvestigation;TakeCareReview;TakeCareMaintenance
	Kind string `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name      string      `json:"name"`
	StartedAt metav1.Time `json:"startedAt"`
}

// PastPeakOmitted counts what a record leaves out, list by list.
type PastPeakOmitted struct {
	// +kubebuilder:validation:Minimum=0
	// +optional
	Findings int32 `json:"findings,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	BlindSpots int32 `json:"blindSpots,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	Settings int32 `json:"settings,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	Runs int32 `json:"runs,omitempty"`
}

// TakeCarePeakReviewStatus is a review's run and its Plan.
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.record) || (has(self.record) && self.record == oldSelf.record)",message="the record of a past peak is written once"
// +kubebuilder:validation:XValidation:rule="!has(self.phase) || self.phase in ['Queued', 'Running', 'Completed', 'Failed', 'Dropped']",message="phase must be Queued, Running, Completed, Failed or Dropped"
type TakeCarePeakReviewStatus struct {
	RunStatus `json:",inline"`

	// The context ID of the review's last send to the engine, written
	// before the send: after an operator restart, the task that send may
	// have opened is looked up by it before any new send (spec 12 §9).
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9-]+$`
	// +optional
	SendContextID string `json:"sendContextID,omitempty"`

	// What the review's canaries found on the argument rule of its Coach's
	// metrics route, written before any query: the route admits the query
	// tool on the newest one, when it proves the rule the route carries.
	// Unset when the review sent no canary.
	// +optional
	MetricsRoute *MetricsRouteProof `json:"metricsRoute,omitempty"`

	// The durable record of the past peak: on an AfterPeak review only.
	// +optional
	Record *PastPeakRecord `json:"record,omitempty"`

	// The peaks as the review read them when it started.
	// +kubebuilder:validation:MaxItems=32
	// +listType=map
	// +listMapKey=name
	// +optional
	Peaks []ReviewedPeak `json:"peaks,omitempty"`

	// Sorted by severity, peak and workload.
	// +kubebuilder:validation:MaxItems=100
	// +listType=map
	// +listMapKey=id
	// +optional
	Findings []PeakFinding `json:"findings,omitempty"`

	// One per future peak reviewed.
	// +kubebuilder:validation:MaxItems=32
	// +listType=map
	// +listMapKey=peak
	// +optional
	Verdicts []PeakVerdictLine `json:"verdicts,omitempty"`

	// +optional
	Plan *PeakPlan `json:"plan,omitempty"`

	// What the review could not see, with the reason.
	// +kubebuilder:validation:MaxItems=200
	// +listType=atomic
	// +optional
	BlindSpots []PeakBlindSpot `json:"blindSpots,omitempty"`

	// What qualifies a projection.
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	// +optional
	Notes []PeakNote `json:"notes,omitempty"`

	// +optional
	Counts *PeakReviewCounts `json:"counts,omitempty"`

	// The publication through the Coach's report connector: unset while
	// the operator still has to publish, or says why nothing is published.
	// +optional
	Published *Publication `json:"published,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,categories=takecare
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Trigger",type=string,JSONPath=`.spec.trigger`
// +kubebuilder:printcolumn:name="Peak",type=string,JSONPath=`.spec.peaks`
// +kubebuilder:printcolumn:name="Verdict",type=string,JSONPath=`.status.counts.verdict`
// +kubebuilder:printcolumn:name="Findings",type=integer,JSONPath=`.status.counts.findings`
// +kubebuilder:printcolumn:name="Gives",type=integer,JSONPath=`.status.counts.gives`
// +kubebuilder:printcolumn:name="Published",type=boolean,JSONPath=`.status.published.ok`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="oldSelf.hasValue() || size(self.metadata.name) <= 63",optionalOldSelf=true,message="a peak review's name is at most 63 characters"
// +kubebuilder:validation:XValidation:rule="!has(self.status) || !has(self.status.record) || self.spec.trigger == 'AfterPeak'",message="only an AfterPeak review carries a record"

// TakeCarePeakReview is one review by the Coach: what gave at the past
// peaks, what would give at the next ones, and the Plan.
type TakeCarePeakReview struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCarePeakReviewSpec   `json:"spec"`
	Status TakeCarePeakReviewStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCarePeakReviewList is a list of TakeCarePeakReview.
type TakeCarePeakReviewList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCarePeakReview `json:"items"`
}
