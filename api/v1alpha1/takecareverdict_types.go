// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// KindTakeCareVerdict is a person's verdict on a run (ADR 0023).
const KindTakeCareVerdict = "TakeCareVerdict"

// MaxVerdictItems bounds a verdict's items, as a review's actions.
const MaxVerdictItems = 20

// MaxVerdictNote bounds a verdict's note, in characters.
const MaxVerdictNote = 1024

// ConditionRecorded says whether a verdict counts: its target exists and
// its run has ended (ADR 0023).
const ConditionRecorded = "Recorded"

// Reasons of the Recorded condition.
const (
	ReasonRecorded       = "Recorded"
	ReasonTargetNotFound = "TargetNotFound"
	ReasonTargetNotEnded = "TargetNotEnded"
)

// VerdictValue is a person's judgement.
// +kubebuilder:validation:Enum=Right;Partly;Wrong
type VerdictValue string

// Verdict values.
const (
	VerdictRight  VerdictValue = "Right"
	VerdictPartly VerdictValue = "Partly"
	VerdictWrong  VerdictValue = "Wrong"
)

// VerdictTargetKind is the kind of a run a verdict judges.
// +kubebuilder:validation:Enum=TakeCareInvestigation;TakeCareReview;TakeCareMaintenance;TakeCarePeakReview
type VerdictTargetKind string

// The kinds a verdict judges.
const (
	VerdictOnInvestigation VerdictTargetKind = "TakeCareInvestigation"
	VerdictOnReview        VerdictTargetKind = "TakeCareReview"
	VerdictOnMaintenance   VerdictTargetKind = "TakeCareMaintenance"
	VerdictOnPeakReview    VerdictTargetKind = "TakeCarePeakReview"
)

// VerdictTargetRef names the record judged, in the verdict's namespace.
type VerdictTargetRef struct {
	Kind VerdictTargetKind `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
}

// VerdictItem is a verdict on one action of a review (spec 11 §2) or one
// step of a plan (spec 12 §2), by its id.
type VerdictItem struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	ID    string       `json:"id"`
	Value VerdictValue `json:"value"`
}

// TakeCareVerdictSpec is what a person judged. The whole spec is
// immutable: a person who changes their mind creates a new verdict, and
// the newest of an actor on a target counts.
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the spec of a verdict is immutable"
// +kubebuilder:validation:XValidation:rule="self.targetRef.kind != 'TakeCareInvestigation' || !has(self.items) || size(self.items) == 0",message="a verdict on an investigation has no items"
type TakeCareVerdictSpec struct {
	TargetRef VerdictTargetRef `json:"targetRef"`

	Value VerdictValue `json:"value"`

	// Verdicts on the review's actions or the plan's steps.
	// +kubebuilder:validation:MaxItems=20
	// +listType=map
	// +listMapKey=id
	// +optional
	Items []VerdictItem `json:"items,omitempty"`

	// Free text. The client refuses a credential shape; the API caps the
	// length only.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Note string `json:"note,omitempty"`

	// The Kubernetes username of the person who created the verdict,
	// checked against the request's user by the chart's admission policy.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Actor string `json:"actor"`
}

// TakeCareVerdictStatus is the verdict's link to its target, written once
// by the operator.
type TakeCareVerdictStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// The target's UID when the verdict was recorded.
	// +optional
	TargetUID types.UID `json:"targetUID,omitempty"`

	// The target run's trace.
	// +optional
	TraceID string `json:"traceID,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,shortName=tcverdict,categories=takecare
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=`.spec.targetRef.name`
// +kubebuilder:printcolumn:name="Value",type=string,JSONPath=`.spec.value`
// +kubebuilder:printcolumn:name="Actor",type=string,JSONPath=`.spec.actor`
// +kubebuilder:printcolumn:name="Recorded",type=string,JSONPath=`.status.conditions[?(@.type=="Recorded")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// TakeCareVerdict is a person's verdict on a Doc's investigation, a
// Kiné's review or a Mécano's plan (ADR 0023): created by the person with
// their own identity, never changed.
type TakeCareVerdict struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCareVerdictSpec   `json:"spec"`
	Status TakeCareVerdictStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareVerdictList is a list of TakeCareVerdict.
type TakeCareVerdictList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareVerdict `json:"items"`
}
