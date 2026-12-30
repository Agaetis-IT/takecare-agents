// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// Bounds of a conversation's record (spec 16 §5.5, §6.3): a question of
// 4 KiB, an answer of 16 KiB, 32 sources, 50 turns.
const (
	MaxQuestionBytes = 4096
	MaxAnswerBytes   = 16384
	MaxSources       = 32
	MaxTurns         = 50
)

// ConversationEnded is the phase of a full-mode conversation that reached
// its turns or its idle time (spec 16 §6.3).
const ConversationEnded RunPhase = "Ended"

// ConditionEnded says why a full-mode conversation ended (spec 16 §6.3):
// the operator sets it True, once, with the phase Ended, its reason the
// cause. The record's reason stays its last turn's.
const ConditionEnded = "Ended"

// Reasons of the Ended condition: the conversation held its Guide's
// maxTurns turns, its stored turns reached their bound, it had no turn
// for idleHours, or its Guide was deleted.
const (
	ReasonEndMaxTurns   = "MaxTurns"
	ReasonEndStoredSize = "StoredSize"
	ReasonEndIdle       = "Idle"
	ReasonEndGuideGone  = "GuideGone"
)

// ConversationMode says where the conversation lives (spec 16 §1).
// +kubebuilder:validation:Enum=LeadClimber;Full
type ConversationMode string

// Conversation modes.
const (
	ModeLeadClimber ConversationMode = "LeadClimber"
	ModeFull        ConversationMode = "Full"
)

// ConversationChannel is how the question reached the Guide.
// +kubebuilder:validation:Enum=Rope;CLI
type ConversationChannel string

// Conversation channels.
const (
	ChannelRope ConversationChannel = "Rope"
	ChannelCLI  ConversationChannel = "CLI"
)

// TurnOutcome is how a turn ended (spec 16 §3.2).
// +kubebuilder:validation:Enum=Answered;Asked;Refused;Failed
type TurnOutcome string

// Turn outcomes.
const (
	TurnAnswered TurnOutcome = "Answered"
	TurnAsked    TurnOutcome = "Asked"
	TurnRefused  TurnOutcome = "Refused"
	TurnFailed   TurnOutcome = "Failed"
)

// TakeCareConversationSpec says whose conversation it is. The operator
// writes it once; it never changes.
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the spec of a conversation is immutable"
// +kubebuilder:validation:XValidation:rule="self.mode == 'Full' || self.channel == 'Rope'",message="a lead-climber call comes through the Rope"
type TakeCareConversationSpec struct {
	// The TakeCareGuide answering.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=48
	Guide   string              `json:"guide"`
	Mode    ConversationMode    `json:"mode"`
	Channel ConversationChannel `json:"channel"`
	// The approved list's entry name, assistant or person.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Caller string `json:"caller"`
	// Whose token opened it: the SHA-256, in hexadecimal, of the token's
	// issuer, a zero byte and its subject. Only a call of that same issuer
	// and subject reads the conversation or adds a turn, even once the
	// entry's name is given to someone else. A record without it, written
	// before the field, is served to nobody.
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{64}$`
	// +optional
	CallerDigest string `json:"callerDigest,omitempty"`
	// The Guide's level at creation.
	// +optional
	Level Level `json:"level,omitempty"`
}

// ConversationSource is what an answer cites, read by a tool call of the
// run (spec 16 §5.4).
type ConversationSource struct {
	// +kubebuilder:validation:Enum=Runbook;MapEntity;KubernetesObject
	Kind string `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	Ref string `json:"ref"`
}

// RunbookStep is the step of a runbook a turn walked (Practitioner).
type RunbookStep struct {
	// +kubebuilder:validation:MaxLength=512
	Name string `json:"name"`
	// +kubebuilder:validation:Minimum=1
	Step int32 `json:"step"`
	// +kubebuilder:validation:Minimum=1
	Of int32 `json:"of"`
}

// ConversationTurn is one question and its answer, both masked (spec 16
// §9). A refused question keeps no text.
type ConversationTurn struct {
	Time metav1.Time `json:"time"`
	// The approved list's entry name.
	// +kubebuilder:validation:MaxLength=63
	Author string `json:"author"`
	// Which message asked it: 128 bits, in hexadecimal, of the SHA-256 of
	// the caller's entry name, a zero byte and the A2A messageId its sender
	// chose. The same message sent again gets this turn, never a second one.
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{32}$`
	// +optional
	MessageDigest string `json:"messageDigest,omitempty"`
	// +kubebuilder:validation:MaxLength=4096
	// +optional
	Question string `json:"question,omitempty"`
	// +kubebuilder:validation:MaxLength=16384
	// +optional
	Answer string `json:"answer,omitempty"`
	// +kubebuilder:validation:MaxItems=32
	// +listType=atomic
	// +optional
	Sources []ConversationSource `json:"sources,omitempty"`
	// +optional
	Runbook *RunbookStep `json:"runbook,omitempty"`
	// +optional
	Outcome TurnOutcome `json:"outcome,omitempty"`
	// +optional
	TraceID string `json:"traceID,omitempty"`
}

// TakeCareConversationStatus is the run and its turns.
type TakeCareConversationStatus struct {
	RunStatus `json:",inline"`

	// The last turn's outcome.
	// +optional
	Outcome TurnOutcome `json:"outcome,omitempty"`

	// How many turns the record holds, for the printer column.
	// +optional
	TurnCount int32 `json:"turnCount,omitempty"`

	// When the last turn ended; the retention counts from it.
	// +optional
	LastTurnTime *metav1.Time `json:"lastTurnTime,omitempty"`

	// +kubebuilder:validation:MaxItems=50
	// +listType=atomic
	// +optional
	Turns []ConversationTurn `json:"turns,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,shortName=tcconversation,categories=takecare
// +kubebuilder:printcolumn:name="Guide",type=string,JSONPath=`.spec.guide`
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=`.spec.mode`
// +kubebuilder:printcolumn:name="Channel",type=string,JSONPath=`.spec.channel`
// +kubebuilder:printcolumn:name="Caller",type=string,JSONPath=`.spec.caller`
// +kubebuilder:printcolumn:name="Turns",type=integer,JSONPath=`.status.turnCount`
// +kubebuilder:printcolumn:name="Outcome",type=string,JSONPath=`.status.outcome`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// TakeCareConversation is the record of one Rope call of an assistant, or
// of one conversation of a person, with the Guide (spec 16 §3.2). The
// operator creates it; its questions and answers are masked and kept 30
// days after the last turn (§9).
type TakeCareConversation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCareConversationSpec   `json:"spec"`
	Status TakeCareConversationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareConversationList is a list of TakeCareConversation.
type TakeCareConversationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareConversation `json:"items"`
}
