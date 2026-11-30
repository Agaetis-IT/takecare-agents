// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// PersonManager is the field manager PauseCycle writes the annotation
// with, as a person's client would.
const PersonManager = "takecare-person"

// pauseWait bounds each step of PauseCycle.
const pauseWait = 20 * time.Second

// Clock is the time the role's reconciler reads: Advance moves it.
type Clock interface {
	Now() time.Time
	Advance(d time.Duration)
}

// WallClock is the real time, for a reconciler without a test clock:
// Advance sleeps.
var WallClock Clock = wallClock{}

type wallClock struct{}

func (wallClock) Now() time.Time          { return time.Now() }
func (wallClock) Advance(d time.Duration) { time.Sleep(d) }

// PauseCycle drives a role's pause annotation as a person would, with
// their own field manager, through a pause, one too long, one already
// past, one unreadable and a short one that ends, and checks at each step
// the role's Paused condition, its status.pause and its events (ADR 0023).
// It then checks that the operator never wrote the annotation: the person
// still owns it alone, with its last value, after the pause ended.
//
// The times are read from clk, the reconciler's: the short pause ends when
// clk advances past it, and a label change then wakes the reconciler.
func PauseCycle(t *testing.T, c client.Client, clk Clock, gvk schema.GroupVersionKind, key client.ObjectKey) {
	t.Helper()
	ctx := context.Background()
	get := func() *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		if err := c.Get(ctx, key, u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	set := func(value string) {
		t.Helper()
		v := "null"
		if value != "" {
			v = fmt.Sprintf("%q", value)
		}
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetNamespace(key.Namespace)
		u.SetName(key.Name)
		patch := client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"metadata":{"annotations":{%q:%s}}}`, v1alpha1.AnnotationPausedUntil, v))
		if err := c.Patch(ctx, u, patch, client.FieldOwner(PersonManager)); err != nil {
			t.Fatal(err)
		}
	}
	paused := func(reason string, until string) {
		t.Helper()
		var last string
		deadline := time.Now().Add(pauseWait)
		for time.Now().Before(deadline) {
			u := get()
			conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
			got := ""
			for _, raw := range conds {
				cond, _ := raw.(map[string]any)
				if cond["type"] == v1alpha1.ConditionPaused {
					got = fmt.Sprint(cond["reason"])
					last = fmt.Sprintf("%v", cond)
				}
			}
			at, found, _ := unstructured.NestedString(u.Object, "status", "pause", "until")
			if got == reason && (until == "" && !found || at == until) {
				return
			}
			last += fmt.Sprintf(" status.pause.until=%q", at)
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("%s %s: Paused is not %s (until %q): %s", gvk.Kind, key.Name, reason, until, last)
	}
	at := func(d time.Duration) string {
		return clk.Now().UTC().Add(d).Truncate(time.Second).Format(time.RFC3339)
	}
	poke := func() {
		t.Helper()
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetNamespace(key.Namespace)
		u.SetName(key.Name)
		patch := client.RawPatch(types.MergePatchType, fmt.Appendf(nil, `{"metadata":{"labels":{"takecare-test/poke":"%d"}}}`, time.Now().UnixNano()))
		if err := c.Patch(ctx, u, patch); err != nil {
			t.Fatal(err)
		}
	}

	paused(v1alpha1.ReasonNotPaused, "")
	long := at(time.Hour)
	set(long)
	paused(v1alpha1.ReasonPaused, long)
	tooLong := at(48 * time.Hour)
	set(tooLong)
	paused(v1alpha1.ReasonPauseTooLong, tooLong)
	past := at(-time.Hour)
	set(past)
	paused(v1alpha1.ReasonPastPause, past)
	set("tomorrow")
	paused(v1alpha1.ReasonInvalidPause, "")
	short := at(4 * time.Second)
	set(short)
	paused(v1alpha1.ReasonPaused, short)
	clk.Advance(5 * time.Second)
	poke()
	paused(v1alpha1.ReasonPauseEnded, short)

	u := get()
	if got := u.GetAnnotations()[v1alpha1.AnnotationPausedUntil]; got != short {
		t.Errorf("the ended pause's annotation is %q, want %q left in place", got, short)
	}
	for _, m := range u.GetManagedFields() {
		if m.FieldsV1 != nil && strings.Contains(m.FieldsV1.GetRawString(), "f:"+v1alpha1.AnnotationPausedUntil) && m.Manager != PersonManager {
			t.Errorf("the annotation is owned by %s (%s): the operator never writes it", m.Manager, m.Operation)
		}
	}
	for _, reason := range []string{"Paused", "PauseEnded", "PauseIgnored"} {
		waitEvent(t, c, u, reason)
	}
	set("")
	paused(v1alpha1.ReasonNotPaused, "")
}

// waitEvent waits for an event of the reason regarding the object.
func waitEvent(t *testing.T, c client.Client, obj *unstructured.Unstructured, reason string) {
	t.Helper()
	deadline := time.Now().Add(pauseWait)
	for time.Now().Before(deadline) {
		var list eventsv1.EventList
		if err := c.List(context.Background(), &list, client.InNamespace(obj.GetNamespace())); err != nil {
			t.Fatal(err)
		}
		for _, e := range list.Items {
			if e.Reason == reason && e.Regarding.UID == obj.GetUID() {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Errorf("no %s event on %s %s", reason, obj.GetKind(), obj.GetName())
}
