// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pause

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func at(v string) map[string]string { return map[string]string{v1alpha1.AnnotationPausedUntil: v} }

func rec(until, since time.Time) *v1alpha1.PauseStatus {
	return &v1alpha1.PauseStatus{Until: metav1.NewTime(until), Since: metav1.NewTime(since)}
}

func TestRead(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		recorded    *v1alpha1.PauseStatus
		now         time.Time
		want        string
		wantSince   time.Time
	}{
		{"no annotation", nil, nil, t0, v1alpha1.ReasonNotPaused, time.Time{}},
		{"other annotations only", map[string]string{"a": "b"}, nil, t0, v1alpha1.ReasonNotPaused, time.Time{}},
		{"one hour ahead, first seen", at("2026-12-01T11:00:00Z"), nil, t0, v1alpha1.ReasonPaused, t0},
		{"24h ahead", at("2026-12-02T10:00:00Z"), nil, t0, v1alpha1.ReasonPaused, t0},
		{"24h and the tolerance", at("2026-12-02T10:05:00Z"), nil, t0, v1alpha1.ReasonPaused, t0},
		{"past the tolerance", at("2026-12-02T10:05:01Z"), nil, t0, v1alpha1.ReasonPauseTooLong, t0},
		{"first seen past", at("2026-12-01T09:59:59Z"), nil, t0, v1alpha1.ReasonPastPause, t0},
		{"first seen at its end", at("2026-12-01T10:00:00Z"), nil, t0, v1alpha1.ReasonPastPause, t0},
		{"recorded, still running", at("2026-12-01T11:00:00Z"), rec(t0.Add(time.Hour), t0.Add(-time.Hour)), t0, v1alpha1.ReasonPaused, t0.Add(-time.Hour)},
		{"recorded, ended", at("2026-12-01T11:00:00Z"), rec(t0.Add(time.Hour), t0), t0.Add(time.Hour), v1alpha1.ReasonPauseEnded, t0},
		{"recorded past stays past", at("2026-12-01T09:00:00Z"), rec(t0.Add(-time.Hour), t0), t0.Add(time.Hour), v1alpha1.ReasonPastPause, t0},
		// A restart does not count the 24 hours again: the bound is from
		// the recorded first sight, not from now.
		{"recorded too long stays too long", at("2026-12-02T12:00:00Z"), rec(t0.Add(26*time.Hour), t0), t0.Add(20 * time.Hour), v1alpha1.ReasonPauseTooLong, t0},
		{"new value, new pause", at("2026-12-01T12:00:00Z"), rec(t0.Add(time.Hour), t0.Add(-20*time.Hour)), t0, v1alpha1.ReasonPaused, t0},
		{"offset", at("2026-12-01T12:00:00+01:00"), nil, t0, v1alpha1.ReasonInvalidPause, time.Time{}},
		{"fractional seconds", at("2026-12-01T11:00:00.5Z"), nil, t0, v1alpha1.ReasonInvalidPause, time.Time{}},
		{"lower-case z", at("2026-12-01T11:00:00z"), nil, t0, v1alpha1.ReasonInvalidPause, time.Time{}},
		{"date only", at("2026-12-01"), nil, t0, v1alpha1.ReasonInvalidPause, time.Time{}},
		{"right shape, impossible date", at("2026-13-01T11:00:00Z"), nil, t0, v1alpha1.ReasonInvalidPause, time.Time{}},
		{"empty", at(""), nil, t0, v1alpha1.ReasonInvalidPause, time.Time{}},
		{"trailing newline", at("2026-12-01T11:00:00Z\n"), nil, t0, v1alpha1.ReasonInvalidPause, time.Time{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Read(tt.annotations, tt.recorded, tt.now)
			if s.Reason != tt.want {
				t.Fatalf("reason = %s, want %s (%s)", s.Reason, tt.want, s.Message())
			}
			if !s.Since.Equal(tt.wantSince) {
				t.Errorf("since = %v, want %v", s.Since, tt.wantSince)
			}
			if s.Honored() != (tt.want == v1alpha1.ReasonPaused) {
				t.Errorf("honored = %v", s.Honored())
			}
			if st := s.Status(); (st == nil) != s.Until.IsZero() {
				t.Errorf("status = %+v for until %v", st, s.Until)
			}
		})
	}
}

func TestConditionAndEvents(t *testing.T) {
	paused := Read(at("2026-12-01T11:00:00Z"), nil, t0)
	c := paused.Condition(3, t0)
	if c.Status != metav1.ConditionTrue || c.Reason != v1alpha1.ReasonPaused || !strings.Contains(c.Message, "2026-12-01T11:00:00Z") || c.ObservedGeneration != 3 {
		t.Errorf("paused condition = %+v", c)
	}
	if typ, reason, _, ok := paused.Event(nil); !ok || typ != corev1.EventTypeNormal || reason != EventPaused {
		t.Errorf("first event = %s %s %v", typ, reason, ok)
	}
	if _, _, _, ok := paused.Event(&c); ok {
		t.Error("an unchanged pause writes an event again")
	}
	if w := paused.Wake(t0); w != time.Hour+time.Second {
		t.Errorf("wake = %v", w)
	}

	ended := Read(at("2026-12-01T11:00:00Z"), paused.Status(), t0.Add(time.Hour))
	if typ, reason, _, ok := ended.Event(&c); !ok || typ != corev1.EventTypeNormal || reason != EventPauseEnded {
		t.Errorf("end event = %s %s %v", typ, reason, ok)
	}
	if ended.Wake(t0) != 0 || ended.Condition(3, t0).Status != metav1.ConditionFalse {
		t.Error("an ended pause still wakes or holds")
	}

	for _, v := range []string{"tomorrow", "2026-12-01T09:00:00Z", "2026-12-03T10:00:00Z"} {
		s := Read(at(v), nil, t0)
		if typ, reason, msg, ok := s.Event(&c); !ok || typ != corev1.EventTypeWarning || reason != EventPauseIgnored || !strings.Contains(msg, "ignored") {
			t.Errorf("%s: event = %s %s %q %v", v, typ, reason, msg, ok)
		}
	}

	none := Read(nil, nil, t0)
	if _, _, _, ok := none.Event(nil); ok {
		t.Error("a role never paused writes an event")
	}
	if none.Condition(1, t0).Reason != v1alpha1.ReasonNotPaused {
		t.Error("a role never paused is not NotPaused")
	}
	if !strings.HasPrefix(paused.Waiting("Kiné", "kine"), "Paused: the Kiné kine is paused until 2026-12-01T11:00:00Z") {
		t.Errorf("waiting = %q", paused.Waiting("Kiné", "kine"))
	}
}

func TestEarliest(t *testing.T) {
	for _, tt := range []struct{ a, b, want time.Duration }{{0, 0, 0}, {0, 2, 2}, {3, 0, 3}, {3, 2, 2}} {
		if got := Earliest(tt.a, tt.b); got != tt.want {
			t.Errorf("Earliest(%v, %v) = %v", tt.a, tt.b, got)
		}
	}
}
