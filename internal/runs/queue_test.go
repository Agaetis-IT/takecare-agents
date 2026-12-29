// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"fmt"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
)

func key(n string) types.NamespacedName {
	return types.NamespacedName{Namespace: "takecare-system", Name: n}
}

func TestQueueIsBoundedAndOldestFirst(t *testing.T) {
	q := NewQueue(2)
	t0 := time.Now()
	if !q.Add(key("b"), t0.Add(time.Second)) || !q.Add(key("a"), t0) {
		t.Fatal("two runs fit in a queue of two")
	}
	if !q.Add(key("a"), t0) {
		t.Error("adding a queued run again is a success")
	}
	if q.Add(key("c"), t0.Add(2*time.Second)) {
		t.Error("a third run must be refused by a queue of two")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	first, err := q.Next(ctx)
	if err != nil || first.Name != "a" {
		t.Fatalf("first = %v, %v; want the oldest, a", first, err)
	}
	if !q.Add(key("c"), t0.Add(2*time.Second)) {
		t.Error("a freed slot takes the next run")
	}
	q.Remove(key("b"))
	if second, _ := q.Next(ctx); second.Name != "c" {
		t.Errorf("second = %v, want c", second)
	}
	if _, err := q.Next(ctx); err == nil {
		t.Error("an empty queue blocks until the context ends")
	}
}

func TestNextExceptSkipsHeldRuns(t *testing.T) {
	q := NewQueue(0)
	t0 := time.Now()
	q.Add(key("a-1"), t0)
	q.Add(key("b-1"), t0.Add(time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	heldA := func(k types.NamespacedName) bool { return k.Name[0] == 'a' }
	if k, ok, err := q.NextExcept(ctx, heldA); err != nil || !ok || k.Name != "b-1" {
		t.Fatalf("NextExcept = %v, %v, %v; want b-1, the oldest not held", k, ok, err)
	}
	if _, ok, err := q.NextExcept(ctx, heldA); err != nil || ok {
		t.Fatalf("every pending run held: want false at once, got %v, %v", ok, err)
	}
	if !q.Contains(key("a-1")) {
		t.Error("a held run stays queued")
	}
	select {
	case <-q.Added():
	default:
		t.Error("Added was not signaled")
	}
}

func TestNextWakesOnAdd(t *testing.T) {
	q := NewQueue(0)
	got := make(chan string, 1)
	go func() {
		k, err := q.Next(context.Background())
		if err == nil {
			got <- k.Name
		}
	}()
	time.Sleep(50 * time.Millisecond)
	q.Add(key("late"), time.Now())
	select {
	case n := <-got:
		if n != "late" {
			t.Errorf("got %s", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Next did not wake on Add")
	}
}

// PutBack queues a held-back run in its place, bounded as Add, without
// signaling Added; Add, which every role's queuer uses, still signals.
func TestPutBackIsQuiet(t *testing.T) {
	q := NewQueue(2)
	t0 := time.Now()
	if !q.Add(key("new"), t0.Add(time.Second)) {
		t.Fatal("Add refused a run")
	}
	select {
	case <-q.Added():
	default:
		t.Fatal("Add did not signal Added")
	}
	if !q.PutBack(key("held"), t0) {
		t.Fatal("PutBack refused a run that fits")
	}
	if !q.PutBack(key("held"), t0) {
		t.Fatal("PutBack refused a run already queued")
	}
	select {
	case <-q.Added():
		t.Error("PutBack signaled Added")
	default:
	}
	if q.PutBack(key("third"), t0) {
		t.Error("PutBack passed the queue's bound")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if first, err := q.Next(ctx); err != nil || first.Name != "held" {
		t.Errorf("first = %v, %v; want held, put back with its older creation", first, err)
	}
}

// A run its caller holds takes none of the capacity and keeps its place;
// one taken out, removed or put back counts again as any other.
func TestHoldTakesNoPlace(t *testing.T) {
	q := NewQueue(1)
	t0 := time.Now()
	for i := range 3 {
		q.Hold(key(fmt.Sprint("held-", i)), t0.Add(time.Duration(i)*time.Second))
	}
	if q.Full() || !q.Add(key("new"), t0.Add(time.Minute)) || !q.Full() || q.Add(key("other"), t0) || q.Len() != 4 {
		t.Fatalf("%d pending, full: %t", q.Len(), q.Full())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if first, err := q.Next(ctx); err != nil || first.Name != "held-0" || !q.Full() {
		t.Errorf("first = %v, %v", first, err)
	}
	q.Remove(key("held-1"))
	if q.PutBack(key("held-0"), t0) || !q.Full() {
		t.Error("a place was free")
	}
	q.Remove(key("new"))
	if !q.PutBack(key("held-0"), t0) || !q.Full() {
		t.Error("a run put back takes no place")
	}
}
