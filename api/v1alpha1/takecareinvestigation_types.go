// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// Investigation phases: the shared run phases plus TimedOut (spec 02).
const (
	PhaseQueued             = RunQueued
	PhaseRunning            = RunRunning
	PhaseCompleted          = RunCompleted
	PhaseFailed             = RunFailed
	PhaseDropped            = RunDropped
	PhaseTimedOut  RunPhase = "TimedOut"
)

// TakeCareInvestigationSpec records the alert an investigation answers. The
// operator writes it once; it never changes (spec 02).
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the spec of an investigation is immutable"
type TakeCareInvestigationSpec struct {
	RoleRef RoleRef `json:"roleRef"`

	Alert AlertRecord `json:"alert"`

	// Level of the role when the investigation was created.
	Level Level `json:"level"`

	// Silent investigations are never published (status only).
	// +optional
	Silent bool `json:"silent,omitempty"`
}

// RoleRef names the role resource that owns a record: an investigation,
// a survey or a review.
type RoleRef struct {
	// +kubebuilder:validation:Enum=TakeCareDoc;TakeCareIntendant;TakeCareKine;TakeCareMecano;TakeCareCoach
	Kind string `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// AlertRecord is the alert as received.
type AlertRecord struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Alertmanager's fingerprint of the alert.
	// +optional
	Fingerprint string `json:"fingerprint,omitempty"`
	// +optional
	Service string `json:"service,omitempty"`
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// The workload cluster the alert comes from (ADR 0016 §5); empty for
	// the unnamed cluster, which is every alert today.
	// +optional
	Cluster string `json:"cluster,omitempty"`
	// The workload the alert is about, from its labels: the incident key
	// with the namespace (spec 02 §1).
	// +optional
	Workload string `json:"workload,omitempty"`
	// +optional
	FiredAt metav1.Time `json:"firedAt,omitempty"`
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
	// The alert source the adapter received it from (ADR 0015 §4).
	// +kubebuilder:validation:Enum=alertmanager
	// +optional
	Source AlertSource `json:"source,omitempty"`
	// The Map entry the alert resolved to, when the Map knows it: the
	// incident key once the intake resolves entities (ADR 0015 §4).
	// +optional
	Entity EntityKey `json:"entity,omitempty"`
}

// AlertSource names an alert source adapter.
type AlertSource string

// SourceAlertmanager is the Alertmanager webhook adapter.
const SourceAlertmanager AlertSource = "alertmanager"

// TakeCareInvestigationStatus is the investigation's record: the shared run
// status, and what is the Doc's: the diagnosis, its publication, the other
// alerts of the same incident, the resolution.
// +kubebuilder:validation:XValidation:rule="!has(self.phase) || self.phase in ['Queued', 'Running', 'Completed', 'Failed', 'TimedOut', 'Dropped']",message="phase must be Queued, Running, Completed, Failed, TimedOut or Dropped"
type TakeCareInvestigationStatus struct {
	RunStatus `json:",inline"`

	// The agent's answer, unchanged.
	// +optional
	Diagnosis string `json:"diagnosis,omitempty"`

	// +optional
	Published *Publication `json:"published,omitempty"`

	// Other alerts of the same incident (same namespace and workload, within
	// the Doc's cooldown), handled by this investigation instead of their own.
	// +kubebuilder:validation:MaxItems=50
	// +listType=atomic
	// +optional
	Alerts []GroupedAlert `json:"alerts,omitempty"`

	// +optional
	ResolvedAt *metav1.Time `json:"resolvedAt,omitempty"`

	// The confidence the Doc stated on the last line of a completed
	// answer, as recorded: High, Medium or Low, Unstated when the answer
	// states none. A stated High is recorded Medium when the alert's
	// entity or namespace is one of the Doc's blind spots. Measured only:
	// it does not change publication.
	// +optional
	Confidence Confidence `json:"confidence,omitempty"`

	// ConfidenceCapped: the Doc stated High and the operator recorded
	// Medium, because the alert is in the Doc's blind spots.
	// +optional
	ConfidenceCapped bool `json:"confidenceCapped,omitempty"`
}

// Confidence is the confidence level of a diagnosis.
// +kubebuilder:validation:Enum=High;Medium;Low;Unstated
type Confidence string

// Confidence levels.
const (
	ConfidenceHigh     Confidence = "High"
	ConfidenceMedium   Confidence = "Medium"
	ConfidenceLow      Confidence = "Low"
	ConfidenceUnstated Confidence = "Unstated"
)

// GroupedAlert is an alert folded into an investigation of the same incident.
type GroupedAlert struct {
	Name        string      `json:"name"`
	Fingerprint string      `json:"fingerprint"`
	FiredAt     metav1.Time `json:"firedAt"`
}

// Publication is the outcome of publishing the diagnosis.
type Publication struct {
	Connector   string `json:"connector,omitempty"`
	Destination string `json:"destination,omitempty"`
	OK          bool   `json:"ok"`
	Reason      string `json:"reason,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,shortName=tcinvestigation,categories=takecare
// +kubebuilder:printcolumn:name="Alert",type=string,JSONPath=`.spec.alert.name`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Published",type=boolean,JSONPath=`.status.published.ok`
// +kubebuilder:printcolumn:name="Confidence",type=string,JSONPath=`.status.confidence`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// TakeCareInvestigation records one handled alert. It is created by the
// operator, never by a user, and doubles as the deduplication state.
type TakeCareInvestigation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCareInvestigationSpec   `json:"spec"`
	Status TakeCareInvestigationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareInvestigationList is a list of TakeCareInvestigation.
type TakeCareInvestigationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareInvestigation `json:"items"`
}
