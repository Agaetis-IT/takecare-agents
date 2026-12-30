// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// KindTakeCareGuide is the Guide's kind, as records name their role.
const KindTakeCareGuide = "TakeCareGuide"

// GuideAgentPrefix starts the name of a Guide's engine agent, followed by
// the Guide's name: a Kubernetes service name and a label value (63).
const GuideAgentPrefix = "takecare-guide-"

// MaxGuideName is the longest name a Guide can have. The CEL rule on
// TakeCareGuide states the same number; a test keeps them equal.
const MaxGuideName = 63 - len(GuideAgentPrefix)

// MessageGuideName is the refusal of a longer name, or of one with a dot,
// by the API server and, for a Guide stored before the rule, on its status.
const MessageGuideName = "a Guide's name is at most 48 characters, without a dot: its engine agent takecare-guide-<name> is a Kubernetes service name (63)"

// ConditionRopeReady (TakeCareGuide) says that the Rope's route and its
// Bib policy are accepted by the gateway and every named entry resolved in
// the approved list (spec 16 §3.1).
const ConditionRopeReady = "RopeReady"

// MaxGuideAudience bounds the entries a Guide names, callers and people
// together (spec 16 §3.1).
const MaxGuideAudience = 64

// TakeCareGuideSpec configures the Guide (spec 16): it answers the teams'
// questions on the ground of its scope, read-only, for the callers and the
// people its Rope serves.
// +kubebuilder:validation:XValidation:rule="size(self.rope.callers) + size(self.rope.people) <= 64",message="spec.rope.callers and spec.rope.people name at most 64 entries together"
type TakeCareGuideSpec struct {
	RoleCommonSpec `json:",inline"`

	// Connectors given to the Guide's agent, by name; each is bound as
	// the types it declares among knowledge, cluster, map and history. A
	// knowledge connector is required (spec 16 §3.1).
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=name
	Connectors []GuideConnector `json:"connectors"`

	// The Guide's A2A endpoint and who may call it (spec 16 §5).
	Rope GuideRope `json:"rope"`
}

// GuideConnector names one TakeCareConnector of the operator namespace.
type GuideConnector struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
}

// GuideRope is the Guide's audience, one list per mode, and its bounds.
// +kubebuilder:validation:XValidation:rule="size(self.callers) + size(self.people) > 0",message="the Rope serves at least one caller or one person"
// +kubebuilder:validation:XValidation:rule="self.waitSeconds <= self.timeoutSeconds",message="rope.waitSeconds is at most rope.timeoutSeconds"
type GuideRope struct {
	// Lead climber: assistants of the approved list (kind Assistant), one
	// turn per call.
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:default={}
	// +listType=set
	// +optional
	Callers []string `json:"callers,omitempty"`

	// Full mode: persons of the approved list (kind Person), through
	// takecare guide.
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:default={}
	// +listType=set
	// +optional
	People []string `json:"people,omitempty"`

	// One run's deadline.
	// +kubebuilder:validation:Minimum=30
	// +kubebuilder:validation:Maximum=600
	// +kubebuilder:default=120
	// +optional
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`

	// How long a send blocks before it returns a working task.
	// +kubebuilder:validation:Minimum=5
	// +kubebuilder:validation:Maximum=120
	// +kubebuilder:default=60
	// +optional
	WaitSeconds int32 `json:"waitSeconds,omitempty"`

	// Runs at a time for this Guide.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=8
	// +kubebuilder:default=2
	// +optional
	Concurrency int32 `json:"concurrency,omitempty"`

	// Calls waiting beyond them; zero means none waits.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=50
	// +kubebuilder:default=10
	// +optional
	Queue *int32 `json:"queue,omitempty"`

	// +kubebuilder:default={}
	// +optional
	CallerLimit GuideCallerLimit `json:"callerLimit,omitzero"`

	// +kubebuilder:default={}
	// +optional
	Conversation GuideConversation `json:"conversation,omitzero"`
}

// GuideCallerLimit is one rate for every caller of the Guide, one bucket
// each, at the gateway (spec 16 §5.5).
type GuideCallerLimit struct {
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=120
	// +kubebuilder:default=10
	// +optional
	RequestsPerMinute int32 `json:"requestsPerMinute,omitempty"`
	// Calls beyond the rate a bucket holds; zero means none.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=20
	// +kubebuilder:default=3
	// +optional
	Burst *int32 `json:"burst,omitempty"`
}

// The defaults of the Rope fields that accept zero, so they are pointers: a
// nil one, from a client that left it out, reads as the CRD default.
const (
	DefaultGuideQueue int32 = 10
	DefaultGuideBurst int32 = 3
)

// QueueOrDefault is the queue, nil read as DefaultGuideQueue.
func (r GuideRope) QueueOrDefault() int32 {
	if r.Queue == nil {
		return DefaultGuideQueue
	}
	return *r.Queue
}

// BurstOrDefault is the burst, nil read as DefaultGuideBurst.
func (l GuideCallerLimit) BurstOrDefault() int32 {
	if l.Burst == nil {
		return DefaultGuideBurst
	}
	return *l.Burst
}

// GuideConversation bounds a full-mode conversation (spec 16 §6.3).
type GuideConversation struct {
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=50
	// +kubebuilder:default=20
	// +optional
	MaxTurns int32 `json:"maxTurns,omitempty"`
	// A conversation with no turn for this long ends.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=168
	// +kubebuilder:default=24
	// +optional
	IdleHours int32 `json:"idleHours,omitempty"`
}

// TakeCareGuideStatus is the observed state of the Guide.
type TakeCareGuideStatus struct {
	RoleStatus `json:",inline"`

	// +optional
	Rope *GuideRopeStatus `json:"rope,omitempty"`

	// Each entry the Guide names, assistant or person, and its resolution
	// in the approved list: one of Resolved, NotInList, IssuerMissing,
	// WrongKind. An entry not resolved is left out of the Rope's policy.
	// +kubebuilder:validation:MaxItems=128
	// +listType=atomic
	// +optional
	Callers []GuideCallerStatus `json:"callers,omitempty"`
}

// GuideRopeStatus is the Rope as rendered.
type GuideRopeStatus struct {
	// The Rope's public address, from the chart's host; empty without the
	// Rope.
	// +optional
	URL string `json:"url,omitempty"`
}

// GuideCallerStatus is one named entry and its resolution.
type GuideCallerStatus struct {
	Name       string     `json:"name"`
	Kind       CallerKind `json:"kind"`
	Resolution string     `json:"resolution"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,shortName=tcguide,categories=takecare
// +kubebuilder:printcolumn:name="Level",type=string,JSONPath=`.status.level`
// +kubebuilder:printcolumn:name="Nickname",type=string,JSONPath=`.spec.displayName`,priority=1
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Rope",type=string,JSONPath=`.status.conditions[?(@.type=="RopeReady")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="oldSelf.hasValue() || (size(self.metadata.name) <= 48 && !self.metadata.name.contains('.'))",optionalOldSelf=true,message="a Guide's name is at most 48 characters, without a dot: its engine agent takecare-guide-<name> is a Kubernetes service name (63)"

// TakeCareGuide is the Guide: it answers the teams' questions on their
// infrastructure and walks them through their runbooks, read-only.
type TakeCareGuide struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCareGuideSpec   `json:"spec"`
	Status TakeCareGuideStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareGuideList is a list of TakeCareGuide.
type TakeCareGuideList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareGuide `json:"items"`
}
