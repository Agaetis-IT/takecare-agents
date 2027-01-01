// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// noTool is an answer whose whole history holds no call.
var noTool = poll{res: engine.Result{Outcome: engine.OutcomeCompleted, Text: diagnosis, NoToolCall: true}, done: true}

// A run whose agent answered without calling a tool is started once more,
// within its two attempts; still none, it ends Failed, its text kept and
// never published, the usage of both attempts counted. A history that was
// not read, or not whole, is never taken for "no call" (spec 02 §2).
func TestARunThatCalledNoTool(t *testing.T) {
	unread := poll{res: engine.Result{Outcome: engine.OutcomeCompleted, Text: diagnosis, CallsUnread: "unread"}, done: true}
	partial := poll{res: engine.Result{Outcome: engine.OutcomeCompleted, Text: diagnosis, CallsPartial: true}, done: true}
	for _, tc := range []struct {
		name     string
		scripts  map[string][]poll
		phase    v1alpha1.RunPhase
		reason   string
		attempts int32
		posts    int
		// ready is each connector given to the Doc, Ready or not; down is
		// what the record and the publication then say it went without.
		ready []bool
		down  string
	}{
		{"twice", map[string][]poll{task1: {noTool}, task2: {noTool}, task3: {completed}}, v1alpha1.PhaseFailed, runs.NoToolCalled, 2, 0, []bool{true}, ""},
		{"once", map[string][]poll{task1: {noTool}, task2: {completed}}, v1alpha1.PhaseCompleted, "", 2, 1, []bool{true}, ""},
		{"after a lost task", map[string][]poll{task1: {lost}, task2: {noTool}, task3: {completed}}, v1alpha1.PhaseFailed, runs.NoToolCalled, 2, 0, []bool{true}, ""},
		{"unread", map[string][]poll{task1: {unread}}, v1alpha1.PhaseCompleted, "", 1, 1, []bool{true}, ""},
		{"an agent given no tool", map[string][]poll{task1: {noTool}}, v1alpha1.PhaseCompleted, "", 1, 1, nil, ""},
		{"partial", map[string][]poll{task1: {partial}}, v1alpha1.PhaseCompleted, "", 1, 1, []bool{true}, ""},
		{"every source down", map[string][]poll{task1: {noTool}}, v1alpha1.PhaseCompleted, "", 1, 1, []bool{false, false}, k8sConn + ", " + promConn},
		{"one source left", map[string][]poll{task1: {noTool}, task2: {noTool}}, v1alpha1.PhaseFailed, runs.NoToolCalled, 2, 0, []bool{false, true}, k8sConn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			poster := &fakePoster{}
			f, _ := publishing(t, &fakeUsage{}, poster, v1alpha1.ReportDestinations{Practitioner: onCall})
			f.engine.scripts = tc.scripts
			f.giveTool(t, tc.ready...)
			f.start()
			f.investigation(t, "doc-no-tool", nil)
			inv := f.waitPhase(t, "doc-no-tool", tc.phase)
			if inv.Status.Reason != tc.reason || inv.Status.Attempts != tc.attempts || inv.Status.Diagnosis != diagnosis {
				t.Errorf("reason %q, attempts %d, text %q; want %q, %d and the text kept", inv.Status.Reason, inv.Status.Attempts, inv.Status.Diagnosis, tc.reason, tc.attempts)
			}
			f.waitMeasured(t, "doc-no-tool")
			if tc.posts > 0 {
				f.waitPublished(t, "doc-no-tool")
			}
			if got := len(poster.destinations()); got != tc.posts {
				t.Errorf("%d publications, want %d", got, tc.posts)
			}
			if f.engine.starts != int(tc.attempts) {
				t.Errorf("%d sends for %d attempts", f.engine.starts, tc.attempts)
			}
			down := ""
			if inv.Status.Degraded != nil {
				down = strings.Join(inv.Status.Degraded.Connectors, ", ")
			}
			if down != tc.down {
				t.Errorf("degraded without %q, want %q", down, tc.down)
			}
			if tc.posts > 0 && down != "" && !strings.Contains(fmt.Sprint(poster.calls), "Degraded: investigated without "+down+".") {
				t.Errorf("published without its Degraded line: %v", poster.calls)
			}
		})
	}
}

// giveTool binds to the Doc a connector with a read tool per ready, Ready
// or not.
func (f *workerFixture) giveTool(t *testing.T, ready ...bool) {
	t.Helper()
	names := []string{k8sConn, promConn}[:len(ready)]
	for i, name := range names {
		c := &v1alpha1.TakeCareConnector{Name: name, Namespace: ns}
		c.Spec.Types, c.Spec.MCP.Addon = []v1alpha1.ConnectorType{v1alpha1.ConnectorKnowledge}, name
		if err := f.c.Create(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		c.Status.Tools = []v1alpha1.ToolStatus{{Name: "pods_list", Class: v1alpha1.ToolRead, Source: v1alpha1.ToolSourceAnnotation}}
		status := metav1.ConditionFalse
		if ready[i] {
			status = metav1.ConditionTrue
		}
		meta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: status, Reason: testReason})
		if err := f.c.Status().Update(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	var d v1alpha1.TakeCareDoc
	if err := f.c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: docName}, &d); err != nil {
		t.Fatal(err)
	}
	d.Spec.Connectors.Knowledge = names
	if err := f.c.Update(t.Context(), &d); err != nil {
		t.Fatal(err)
	}
}

// waitMeasured waits for the usage of an ended record to be measured.
func (f *workerFixture) waitMeasured(t *testing.T, name string) {
	t.Helper()
	eventually(t, "the usage of "+name+" measured", func() bool {
		return meta.IsStatusConditionTrue(f.get(t, name).Status.Conditions, ConditionUsageAttributed)
	})
}

// A second attempt that cannot be sent ends StartFailed, the first
// attempt's usage measured: it did reach the engine.
func TestASecondAttemptNotSentIsMeasured(t *testing.T) {
	t.Parallel()
	f, _ := publishing(t, &fakeUsage{}, &fakePoster{}, v1alpha1.ReportDestinations{Practitioner: onCall})
	f.engine.scripts = map[string][]poll{task1: {noTool}}
	f.giveTool(t, true)
	f.engine.beforeDone = func() {
		f.engine.mu.Lock()
		defer f.engine.mu.Unlock()
		f.engine.startErr = errors.New("connection refused")
	}
	f.start()
	f.investigation(t, "doc-second-send", nil)
	if inv := f.waitPhase(t, "doc-second-send", v1alpha1.PhaseFailed); !strings.HasPrefix(inv.Status.Reason, ReasonStartFailed+": ") {
		t.Errorf("reason %q", inv.Status.Reason)
	}
	f.waitMeasured(t, "doc-second-send")
}

// After a restart of the operator, a run left at its first attempt is
// started once more, one left at its second is not: never a third send,
// and its end is NoToolCalled all the same.
func TestAResumedRunThatCalledNoTool(t *testing.T) {
	t.Parallel()
	f := startWorker(t, map[string][]poll{taskLeft: {noTool}, "task-second": {noTool}, task1: {completed}})
	f.doc(t, true, nil)
	f.giveTool(t, true)
	started := metav1.Now()
	left := func(attempts int32, task string) *v1alpha1.TakeCareInvestigationStatus {
		return &v1alpha1.TakeCareInvestigationStatus{Phase: v1alpha1.PhaseRunning, StartedAt: &started, Attempts: attempts,
			TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", Engine: &v1alpha1.EngineRun{Kind: engineKind, Agent: agentName, TaskID: task}}
	}
	f.investigation(t, "doc-left-first", left(1, taskLeft))
	f.investigation(t, "doc-left-second", left(2, "task-second"))
	f.start()
	if inv := f.waitPhase(t, "doc-left-first", v1alpha1.PhaseCompleted); inv.Status.Attempts != 2 || inv.Status.Engine.TaskID != task1 {
		t.Errorf("left at the first: attempts %d, task %q", inv.Status.Attempts, inv.Status.Engine.TaskID)
	}
	if inv := f.waitPhase(t, "doc-left-second", v1alpha1.PhaseFailed); inv.Status.Reason != runs.NoToolCalled || inv.Status.Attempts != 2 || inv.Status.Diagnosis != diagnosis {
		t.Errorf("left at the second: %+v", inv.Status)
	}
	if f.engine.starts != 1 {
		t.Errorf("%d sends, want the first's second attempt only", f.engine.starts)
	}
}

// The check is on only when the Doc's agent is given a tool, as its
// controller renders it: a read tool of a connector it binds that the
// equipment list does not leave out, a content tool only when listed.
func TestGivenTools(t *testing.T) {
	conn := func(tools ...v1alpha1.ToolStatus) *v1alpha1.TakeCareConnector {
		c := &v1alpha1.TakeCareConnector{Name: k8sConn, Namespace: ns}
		c.Spec.MCP.Addon = k8sConn
		c.Status.Tools = tools
		return c
	}
	read := v1alpha1.ToolStatus{Name: "pods_list", Class: v1alpha1.ToolRead}
	content := v1alpha1.ToolStatus{Name: "pods_log", Class: v1alpha1.ToolRead, Content: true}
	enforced := &v1alpha1.TakeCareEquipmentList{Name: equipment.ListName}
	enforced.Spec.Enforcement = v1alpha1.EnforcementEnforce
	for _, tc := range []struct {
		name    string
		objs    []client.Object
		content []string
		want    bool
	}{
		{"a read tool", []client.Object{conn(read)}, nil, true},
		{"no connector", nil, nil, false},
		{"never discovered", []client.Object{conn()}, nil, false},
		{"an act tool only", []client.Object{conn(v1alpha1.ToolStatus{Name: "scale", Class: v1alpha1.ToolAct})}, nil, false},
		{"a content tool withheld", []client.Object{conn(content)}, nil, false},
		{"a content tool listed", []client.Object{conn(content)}, []string{"pods_log"}, true},
		{"left out by the list", []client.Object{conn(read), enforced}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &v1alpha1.TakeCareDoc{Name: docName, Namespace: ns}
			d.Spec.Connectors.Map, d.Spec.ContentTools = []string{k8sConn}, tc.content
			w := &Worker{Client: fakeAPI(t, tc.objs...)}
			if got := w.givenTools(t.Context(), d, nil); got != tc.want {
				t.Errorf("givenTools = %v, want %v", got, tc.want)
			}
		})
	}
	// Its only source is down, the Map here: the run is degraded, and the
	// same reading turns the check off.
	d := &v1alpha1.TakeCareDoc{Name: docName, Namespace: ns}
	d.Spec.Connectors.Map = []string{k8sConn}
	w := &Worker{Client: fakeAPI(t, conn(read))}
	degraded, err := w.degradation(t.Context(), d)
	if err != nil || degraded == nil || len(degraded.Connectors) != 1 {
		t.Fatalf("degraded = %+v, error %v; want the Map", degraded, err)
	}
	if w.givenTools(t.Context(), d, degraded) {
		t.Error("the check is on for a Doc whose only source is down")
	}
}
