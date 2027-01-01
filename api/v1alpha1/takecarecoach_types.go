// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// KindTakeCareCoach is the Coach's kind, as records name their role
// (RoleRef).
const KindTakeCareCoach = "TakeCareCoach"

// CoachAgentPrefix starts the name of a Coach's engine agent, followed by
// the Coach's name. kagent names the agent's Service after it, and sets it
// as a label value: both at most 63 characters.
const CoachAgentPrefix = "takecare-coach-"

// MaxCoachName is the longest name a Coach can have (spec 19 §3.1): its
// engine agent's name must stay a Kubernetes service name. The CEL rule on
// TakeCareCoach states the same number; a test keeps them equal. The rule
// holds at creation only (a name never changes).
const MaxCoachName = 47

// MessageCoachName is the refusal of a longer name, or of one with a dot,
// by the API server and, for a Coach stored before the rule, on its status.
const MessageCoachName = "a Coach's name is at most 47 characters, without a dot: its engine agent takecare-coach-<name> is a Kubernetes service name (63)"

// Bounds of a Coach (spec 19 §3.1, §6.3). The markers below state the same
// numbers; a test keeps them equal.
const (
	// MaxCoachNamespaces bounds a Coach's scope: its metrics route's
	// argument rule writes the namespaces literally.
	MaxCoachNamespaces = 64
	// MaxCoachPeaks bounds spec.peaks.
	MaxCoachPeaks = 32
	// MaxFloorLines bounds the Coach's status and a review's Plan: floor
	// lines and per-workload floorIncomplete entries, all peaks together.
	MaxFloorLines = 1000
	// MaxFloorIncomplete is MaxFloorLines per-workload entries and one
	// scope-wide entry per peak.
	MaxFloorIncomplete = MaxFloorLines + MaxCoachPeaks
	// MaxFloorContainers bounds a floor line's containers; a workload with
	// more gets a FloorTooLarge entry instead of its line.
	MaxFloorContainers = 16
	// MaxFloorBytes bounds the serialized floor and floorIncomplete of a
	// Coach's status, so that the object stays under etcd's request limit
	// at the longest names. The controller holds it, not the CRD. 1 MiB
	// less 32 KiB: the room the Coach's conditions, its other status
	// fields, its pause and their managedFields take (api/v1alpha1's size
	// test).
	MaxFloorBytes = 1<<20 - 32<<10
)

// ReviewAfterNone is reviews.after's value for no replay after a peak.
const ReviewAfterNone = "none"

// ConditionPeaksValid (TakeCareCoach) says whether every declared peak can
// be reviewed: False with the peak and the rule it breaks.
const ConditionPeaksValid = "PeaksValid"

// TakeCareCoachSpec configures the Coach, the peak readiness role (spec
// 19): before each declared peak it says what gave at the last ones, what
// would give at the next one, and which changes would close it.
// +kubebuilder:validation:XValidation:rule="has(self.scope.namespaces) && size(self.scope.namespaces) > 0",message="the Coach needs scope.namespaces: it reads workloads, which live in namespaces"
// +kubebuilder:validation:XValidation:rule="!has(self.scope.namespaces) || size(self.scope.namespaces) <= 64",message="a Coach's scope names at most 64 namespaces"
// +kubebuilder:validation:XValidation:rule="!has(self.contentTools) || self.contentTools.all(t, t.matches('^[A-Za-z0-9_.-]+$'))",message="a content tool's name is made of A-Z, a-z, 0-9, _, - and . (MCP's tool names)"
// +kubebuilder:validation:XValidation:rule="!has(self.report) || ((!has(self.report.apprentice) || size(self.report.apprentice) <= 253) && (!has(self.report.practitioner) || size(self.report.practitioner) <= 253))",message="a report destination is at most 253 characters"
type TakeCareCoachSpec struct {
	RoleCommonSpec `json:",inline"`

	// Connectors bound to the Coach, by slot. The cluster and metrics
	// connectors are required.
	Connectors CoachConnectors `json:"connectors"`

	// Destinations of the report connector, by level.
	// +optional
	Report ReportDestinations `json:"report,omitempty"`

	// The peaks of activity the team declares: past ones are replayed,
	// future ones projected.
	// +kubebuilder:validation:MaxItems=32
	// +listType=map
	// +listMapKey=name
	// +optional
	Peaks []Peak `json:"peaks,omitempty"`

	// The margin kept, and how early the capacity must be in place.
	// +kubebuilder:default={}
	// +optional
	Readiness CoachReadiness `json:"readiness,omitempty"`

	// When each peak is reviewed, besides at once when it is declared or
	// changed.
	// +kubebuilder:default={}
	// +optional
	Reviews CoachReviewSettings `json:"reviews,omitempty"`
}

// CoachConnectors lists TakeCareConnector names, by slot (spec 19 §3.1).
// Each is an object's name: a DNS subdomain of at most 253 characters.
type CoachConnectors struct {
	// The objects: workloads, autoscalers, quotas, disruption budgets.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +listType=set
	Cluster []string `json:"cluster"`
	// The customer's Prometheus, read in place by the collector only,
	// never given to the agent.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Metrics string `json:"metrics"`
	// Entities and their dependencies.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +optional
	Map string `json:"map,omitempty"`
	// What changed since the last peak.
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +listType=set
	// +optional
	Changes []string `json:"changes,omitempty"`
	// Incidents and the Kiné's reviews, for context.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +optional
	History string `json:"history,omitempty"`
	// The team's peak runbooks.
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +listType=set
	// +optional
	Knowledge []string `json:"knowledge,omitempty"`
	// The report connector: where the operator publishes the reviews.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +optional
	Report string `json:"report,omitempty"`
}

// PeakName names a peak: a DNS label of at most 40 characters.
// +kubebuilder:validation:MinLength=1
// +kubebuilder:validation:MaxLength=40
// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
type PeakName string

// Peak is one window of activity, with the load it is expected to bring.
// +kubebuilder:validation:XValidation:rule="self.end > self.start",message="a peak ends after it starts"
// +kubebuilder:validation:XValidation:rule="self.end - self.start <= duration('168h')",message="a peak lasts at most 7 days"
type Peak struct {
	// Unique in the list.
	Name PeakName `json:"name"`
	// RFC 3339, in UTC with the Z suffix.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=date-time
	// +kubebuilder:validation:Pattern=`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`
	Start metav1.Time `json:"start"`
	// RFC 3339, in UTC with the Z suffix. A peak whose end is past is
	// replayed.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=date-time
	// +kubebuilder:validation:Pattern=`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`
	End metav1.Time `json:"end"`
	// The load expected, in percent of the baseline: 300 is three times.
	// +kubebuilder:validation:Minimum=100
	// +kubebuilder:validation:Maximum=2000
	LoadPercent int32 `json:"loadPercent"`
	// What loadPercent multiplies. Empty: the same window a whole number of
	// weeks earlier, the latest one that has ended when the review starts.
	// +kubebuilder:default={}
	// +optional
	Baseline PeakBaseline `json:"baseline,omitempty"`
}

// PeakBaseline is an explicit baseline window, in the past, or empty for
// the peak's own window a whole number of weeks earlier, the latest one that
// has ended when the review starts.
// +kubebuilder:validation:XValidation:rule="has(self.from) == has(self.to)",message="a baseline sets both from and to, or neither"
// +kubebuilder:validation:XValidation:rule="!has(self.from) || !has(self.to) || self.to > self.from",message="a baseline ends after it starts"
// +kubebuilder:validation:XValidation:rule="!has(self.from) || !has(self.to) || self.to - self.from <= duration('168h')",message="a baseline lasts at most 7 days"
type PeakBaseline struct {
	// RFC 3339, in UTC with the Z suffix.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=date-time
	// +kubebuilder:validation:Pattern=`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`
	// +optional
	From *metav1.Time `json:"from,omitempty"`
	// RFC 3339, in UTC with the Z suffix.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=date-time
	// +kubebuilder:validation:Pattern=`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`
	// +optional
	To *metav1.Time `json:"to,omitempty"`
}

// CoachReadiness is what ready means for this team.
// +kubebuilder:validation:XValidation:rule="!has(self.warmup) || (duration(self.warmup) >= duration('0s') && duration(self.warmup) <= duration('24h'))",message="readiness.warmup is between 0 and 24h"
type CoachReadiness struct {
	// The margin kept above the projected need, in percent.
	// +kubebuilder:default=20
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	HeadroomPercent *int32 `json:"headroomPercent,omitempty"`
	// The peak's preparation: the floor applies from the peak's start
	// minus warmup.
	// +kubebuilder:default="1h"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +optional
	Warmup *metav1.Duration `json:"warmup,omitempty"`
}

// CoachReviewSettings sets the Coach's reviews.
// +kubebuilder:validation:XValidation:rule="!has(self.before) || self.before.all(d, duration(d) >= duration('1h') && duration(d) <= duration('720h'))",message="each reviews.before offset is between 1h and 720h"
// +kubebuilder:validation:XValidation:rule="!has(self.after) || self.after == 'none' || (duration(self.after) >= duration('0s') && duration(self.after) <= duration('720h'))",message="reviews.after is none, or between 0 and 720h"
// +kubebuilder:validation:XValidation:rule="!has(self.timeout) || (duration(self.timeout) > duration('0s') && duration(self.timeout) <= duration('2h'))",message="reviews.timeout is positive, at most 2h"
type CoachReviewSettings struct {
	// How long before each future peak's start it is reviewed.
	// +kubebuilder:default={"168h","24h"}
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=4
	// +kubebuilder:validation:items:Type=string
	// +kubebuilder:validation:items:MaxLength=32
	// +listType=set
	// +optional
	Before []metav1.Duration `json:"before,omitempty"`
	// How long after each peak's end it is replayed, or "none".
	// +kubebuilder:default="2h"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=32
	// +optional
	After string `json:"after,omitempty"`
	// A review's deadline, counted from its start.
	// +kubebuilder:default="15m"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`
}

// PeakWorkloadKind is a kind of workload the Coach projects (spec 19 §4.1).
// +kubebuilder:validation:Enum=Deployment;StatefulSet
type PeakWorkloadKind string

// The kinds of workload.
const (
	WorkloadDeployment  PeakWorkloadKind = "Deployment"
	WorkloadStatefulSet PeakWorkloadKind = "StatefulSet"
)

// WorkloadRef names a workload of the Coach's scope.
type WorkloadRef struct {
	Namespace Namespace        `json:"namespace"`
	Kind      PeakWorkloadKind `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
}

// PeakWindow is when something must hold.
type PeakWindow struct {
	From metav1.Time `json:"from"`
	To   metav1.Time `json:"to"`
}

// FloorLine is the capacity one workload needs at one peak, without the
// margin: a capacity, not today's settings (spec 19 §8). The Nutri never
// recommends below it.
type FloorLine struct {
	Peak     PeakName    `json:"peak"`
	Workload WorkloadRef `json:"workload"`
	// The Map key; empty without a Map.
	// +optional
	Entity EntityKey `json:"entity,omitempty"`
	// From the peak's start minus readiness.warmup to its end.
	Window PeakWindow `json:"window"`
	// The projected pods; fixed workloads (no autoscaler) only.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MinPods *int32 `json:"minPods,omitempty"`
	// The total CPU requests the peak needs.
	CPURequests resource.Quantity `json:"cpuRequests"`
	// The per-pod minimum cpuRequests implies.
	CPURequestPerPodMin resource.Quantity `json:"cpuRequestPerPodMin"`
	// The memory each container needs.
	// +kubebuilder:validation:MaxItems=16
	// +listType=atomic
	// +optional
	Containers []FloorContainer `json:"containers,omitempty"`
}

// FloorContainer is a container's projected working set.
type FloorContainer struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name   string            `json:"name"`
	Memory resource.Quantity `json:"memory"`
}

// FloorIncompleteReason says why there is no floor line.
// +kubebuilder:validation:Enum=NotReviewed;PeakChanged;ProjectionBlind;FloorTooLarge;ProjectionByReplicas
type FloorIncompleteReason string

// Why there is no floor line.
const (
	// FloorNotReviewed: no completed review covers the peak yet.
	FloorNotReviewed FloorIncompleteReason = "NotReviewed"
	// FloorPeakChanged: the peak's window, load or baseline changed after
	// its last review.
	FloorPeakChanged FloorIncompleteReason = "PeakChanged"
	// FloorProjectionBlind: the workload's projection is a blind spot.
	FloorProjectionBlind FloorIncompleteReason = "ProjectionBlind"
	// FloorTooLarge: past a bound of the floor's lists.
	FloorTooLarge FloorIncompleteReason = "FloorTooLarge"
	// FloorProjectionByReplicas: the workload scales on something else
	// than a CPU utilization the linear model knows.
	FloorProjectionByReplicas FloorIncompleteReason = "ProjectionByReplicas"
)

// FloorIncomplete is a workload, or the Coach's whole scope, without a
// floor line at a peak: nothing there may be reduced until the window ends.
type FloorIncomplete struct {
	Peak PeakName `json:"peak"`
	// Empty: every workload of the Coach's scope.
	// +optional
	Workload *WorkloadRef          `json:"workload,omitempty"`
	Window   PeakWindow            `json:"window"`
	Reason   FloorIncompleteReason `json:"reason"`
}

// NextPeakReview is the next review the Coach's peaks plan.
type NextPeakReview struct {
	Peak PeakName `json:"peak"`
	// The reviews.before offset it runs at; empty for the replay after the
	// peak's end.
	// +optional
	Offset *metav1.Duration `json:"offset,omitempty"`
}

// PeaksChange is a change of the Coach's peaks whose immediate review has
// not been created yet: reviewed 5 minutes after its last edit, at most 15
// after the first (spec 19 §7). Kept in status, so that a restart neither
// loses it nor starts the 15 minutes again.
type PeaksChange struct {
	// A hash of the future peaks' names, windows, loads and baselines at
	// the last edit.
	// +kubebuilder:validation:MaxLength=64
	Hash  string      `json:"hash"`
	First metav1.Time `json:"first"`
	Last  metav1.Time `json:"last"`
}

// TakeCareCoachStatus is the observed state of the Coach. Its
// observedGeneration is set only once floor and floorIncomplete reflect
// the spec at that generation: below metadata.generation, the floor is not
// known.
type TakeCareCoachStatus struct {
	RoleStatus `json:",inline"`

	// The pause annotation's value as the operator first saw it (ADR
	// 0023); unset when the role carries none or an unreadable one.
	// +optional
	Pause *PauseStatus `json:"pause,omitempty"`

	// The last TakeCarePeakReview started.
	// +optional
	LastReview string `json:"lastReview,omitempty"`
	// +optional
	LastReviewTime *metav1.Time `json:"lastReviewTime,omitempty"`
	// When the next planned review runs, and which one it is.
	// +optional
	NextReviewTime *metav1.Time `json:"nextReviewTime,omitempty"`
	// +optional
	NextReview *NextPeakReview `json:"nextReview,omitempty"`

	// What started the due review that waits for the running one to end.
	// +optional
	PendingTrigger PeakReviewTrigger `json:"pendingTrigger,omitempty"`

	// A change of the peaks not yet given to a review.
	// +optional
	PeaksChange *PeaksChange `json:"peaksChange,omitempty"`

	// RenderPendingSince is set while a new rendering of the engine's agent
	// waits for a running review to end (a re-rendered agent restarts and
	// loses its task). The gateway's policies are never deferred.
	// +optional
	RenderPendingSince *metav1.Time `json:"renderPendingSince,omitempty"`

	// The floor of each future peak, from the newest completed, non-silent
	// review covering it: what the Nutri reads. At most 1,000 lines,
	// per-workload floorIncomplete entries included.
	// +kubebuilder:validation:MaxItems=1000
	// +listType=atomic
	// +optional
	Floor []FloorLine `json:"floor,omitempty"`

	// What has no floor line at a future peak, and why.
	// +kubebuilder:validation:MaxItems=1032
	// +listType=atomic
	// +optional
	FloorIncomplete []FloorIncomplete `json:"floorIncomplete,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,shortName=tccoach,categories=takecare
// +kubebuilder:printcolumn:name="Level",type=string,JSONPath=`.status.level`
// +kubebuilder:printcolumn:name="Nickname",type=string,JSONPath=`.spec.displayName`,priority=1
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Last review",type=string,JSONPath=`.status.lastReview`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="oldSelf.hasValue() || (size(self.metadata.name) <= 47 && !self.metadata.name.contains('.'))",optionalOldSelf=true,message="a Coach's name is at most 47 characters, without a dot: its engine agent takecare-coach-<name> is a Kubernetes service name (63)"

// TakeCareCoach is the Coach: it checks what will hold at the next peak of
// activity and prepares the fixes, read-only.
type TakeCareCoach struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCareCoachSpec   `json:"spec"`
	Status TakeCareCoachStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareCoachList is a list of TakeCareCoach.
type TakeCareCoachList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareCoach `json:"items"`
}
