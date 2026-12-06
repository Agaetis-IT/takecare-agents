// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	kevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Spec 17 §7: one event per finding opened or resolved, through client-go's
// own broadcaster, which folds events of the same type, action, reason,
// regarding and related object into one series whatever their note. One
// sweep opening two Warning findings and resolving two gives four events,
// each with its own note.
func TestOneEventPerFinding(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	cs := fake.NewClientset()
	b := kevents.NewBroadcaster(&kevents.EventSinkImpl{Interface: cs.EventsV1()})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := b.StartRecordingToSinkWithContext(ctx); err != nil {
		t.Fatal(err)
	}
	defer b.Shutdown()
	rec, ok := b.NewRecorder(scheme, "takecare-operator").(recorder.EventRecorder)
	if !ok {
		t.Fatal("client-go's recorder lost AnnotatedEventf")
	}
	r := &Reconciler{Recorder: rec}
	p := &v1alpha1.TakeCarePisteur{Name: Name, UID: "u"}
	agent := func(name string) v1alpha1.ObjectReference {
		return v1alpha1.ObjectReference{Group: kagentGroup, Kind: "Agent", Namespace: engineNS, Name: name}
	}
	finding := func(check v1alpha1.PisteurCheck, o v1alpha1.ObjectReference, id string) v1alpha1.PisteurFinding {
		return v1alpha1.PisteurFinding{ID: id, Check: check, Severity: v1alpha1.SeverityCritical, Family: v1alpha1.FamilyAgent, Object: o}
	}
	r.findingEvents(p, &sweep{
		// Same check on two objects, then two checks on one object.
		opened: []v1alpha1.PisteurFinding{
			finding(v1alpha1.CheckAGT03, agent("a"), "f-0000000a"),
			finding(v1alpha1.CheckAGT03, agent("b"), "f-0000000b"),
		},
		resolved: []v1alpha1.PisteurFinding{
			finding(v1alpha1.CheckAGT01, agent("c"), "f-0000000c"),
			finding(v1alpha1.CheckAGT03, agent("c"), "f-0000000d"),
		},
	})
	want := []string{"f-0000000a", "f-0000000b", "f-0000000c", "f-0000000d"}
	var got []string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		evs, err := cs.EventsV1().Events(metav1.NamespaceDefault).List(ctx, metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		got = got[:0]
		for _, e := range evs.Items {
			for _, id := range want {
				if strings.Contains(e.Note, id) {
					got = append(got, id)
				}
			}
			if e.Related == nil || e.Related.Kind != "Agent" || e.Related.APIVersion != kagentGroup+"/"+kagentVersion || e.Action != "AGT-01" && e.Action != "AGT-03" {
				t.Errorf("event %q: related %+v, action %q", e.Note, e.Related, e.Action)
			}
		}
		slices.Sort(got)
		if slices.Equal(got, want) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("events for %v, want one per finding %v", got, want)
}

func TestRelatedVersions(t *testing.T) {
	for _, tc := range []struct {
		in   v1alpha1.ObjectReference
		want string
	}{
		{v1alpha1.ObjectReference{Kind: "Pod"}, "v1"},
		{v1alpha1.ObjectReference{Group: "networking.k8s.io", Kind: "NetworkPolicy"}, "networking.k8s.io/v1"},
		{v1alpha1.ObjectReference{Group: v1alpha1.GroupVersion.Group, Kind: "TakeCareRanger"}, v1alpha1.GroupVersion.String()},
		{v1alpha1.ObjectReference{Group: "example.invalid", Kind: "X"}, "example.invalid"},
	} {
		if got := related(tc.in); got.APIVersion != tc.want || got.Kind != tc.in.Kind {
			t.Errorf("related(%+v) = %+v, want apiVersion %s", tc.in, got, tc.want)
		}
	}
}
