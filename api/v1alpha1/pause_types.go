// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// AnnotationPausedUntil is a person's temporary pause of a role (ADR
// 0023): an RFC 3339 time in UTC with the Z suffix, set on a TakeCareDoc,
// TakeCareIntendant, TakeCareKine, TakeCareMecano or TakeCareCoach, never on a
// TakeCareRanger. The operator reads it and never writes it.
const AnnotationPausedUntil = "takecare.agaetis.fr/paused-until"

// ConditionPaused says whether a person's pause is honored on the role
// (ADR 0023). Ready is not changed by a pause.
const ConditionPaused = "Paused"

// Reasons of the Paused condition (ADR 0023).
const (
	// ReasonPaused (True): the pause is honored, until the time in the
	// message.
	ReasonPaused = "Paused"
	// ReasonNotPaused (False): the role carries no pause annotation.
	ReasonNotPaused = "NotPaused"
	// ReasonPauseEnded (False): the pause's time has passed; the role runs
	// again, and the annotation stays until a person removes it.
	ReasonPauseEnded = "PauseEnded"
	// ReasonInvalidPause (False): the value is not an RFC 3339 time in UTC
	// with the Z suffix and whole seconds.
	ReasonInvalidPause = "InvalidPause"
	// ReasonPastPause (False): the time had already passed when the
	// operator first saw it.
	ReasonPastPause = "PastPause"
	// ReasonPauseTooLong (False): the time is more than 24 hours after the
	// operator first saw it.
	ReasonPauseTooLong = "PauseTooLong"
)

// PauseStatus is the pause annotation's value as the operator first saw
// it: a restart or a leader change reads it back, so the 24 hours are not
// counted again (ADR 0023). A new value is a new pause.
type PauseStatus struct {
	// The annotation's time.
	Until metav1.Time `json:"until"`
	// When the operator first saw that value.
	Since metav1.Time `json:"since"`
}
