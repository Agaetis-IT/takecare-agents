// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"encoding/json"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// A Go client that leaves the Rope's optional fields out must send none of
// them: a zero it sends is kept by the API server, which then never applies
// the CRD's default and refuses the zero against the minimum.
func TestEmptyRopeSendsNoDefaultedField(t *testing.T) {
	raw, err := json.Marshal(&v1alpha1.TakeCareGuide{})
	if err != nil {
		t.Fatal(err)
	}
	var obj struct {
		Spec struct {
			Rope map[string]json.RawMessage `json:"rope"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"callers", "people", "timeoutSeconds", "waitSeconds", "concurrency", "queue", "callerLimit", "conversation",
	} {
		if v, ok := obj.Spec.Rope[key]; ok {
			t.Errorf("an empty Rope sends %s = %s", key, v)
		}
	}

	nested, err := json.Marshal(v1alpha1.GuideRope{
		CallerLimit:  v1alpha1.GuideCallerLimit{RequestsPerMinute: 1},
		Conversation: v1alpha1.GuideConversation{MaxTurns: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	var rope struct {
		CallerLimit  map[string]json.RawMessage `json:"callerLimit"`
		Conversation map[string]json.RawMessage `json:"conversation"`
	}
	if err := json.Unmarshal(nested, &rope); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		obj map[string]json.RawMessage
		key string
	}{{rope.CallerLimit, "burst"}, {rope.Conversation, "idleHours"}} {
		if v, ok := c.obj[c.key]; ok {
			t.Errorf("an unset %s is sent as %s", c.key, v)
		}
	}
	if _, ok := rope.CallerLimit["requestsPerMinute"]; !ok {
		t.Error("a set requestsPerMinute is not sent")
	}
}

// Queue and burst accept zero, so a nil one is the default and a zero is
// kept.
func TestRopeZeroOrDefault(t *testing.T) {
	var rope v1alpha1.GuideRope
	if got := rope.QueueOrDefault(); got != v1alpha1.DefaultGuideQueue {
		t.Errorf("nil queue = %d, want %d", got, v1alpha1.DefaultGuideQueue)
	}
	if got := rope.CallerLimit.BurstOrDefault(); got != v1alpha1.DefaultGuideBurst {
		t.Errorf("nil burst = %d, want %d", got, v1alpha1.DefaultGuideBurst)
	}
	rope.Queue, rope.CallerLimit.Burst = new(int32(0)), new(int32(0))
	if got := rope.QueueOrDefault(); got != 0 {
		t.Errorf("zero queue = %d, want 0", got)
	}
	if got := rope.CallerLimit.BurstOrDefault(); got != 0 {
		t.Errorf("zero burst = %d, want 0", got)
	}
}
