// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kine

import (
	"context"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// unitConnector is a connector of type typ with ts as its tools, Ready or not.
func unitConnector(name string, typ v1alpha1.ConnectorType, ready bool, ts ...v1alpha1.ToolStatus) *v1alpha1.TakeCareConnector {
	c := &v1alpha1.TakeCareConnector{Name: name, Namespace: ns}
	c.Spec.Types, c.Spec.MCP.Addon, c.Status.Tools = []v1alpha1.ConnectorType{typ}, name, ts
	status := metav1.ConditionFalse
	if ready {
		status = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: status, Reason: reasonTest})
	return c
}

// A review whose agent answered without calling a tool is started once
// more, within its deadline; still none, it ends Failed with nothing of the
// answer recorded and nothing posted (spec 11 §6). The check is off when no
// Ready connector gives the agent a tool.
func TestAReviewThatCalledNoTool(t *testing.T) {
	read := v1alpha1.ToolStatus{Name: invList, Class: v1alpha1.ToolRead}
	const second = "t-2"
	for _, tc := range []struct {
		name   string
		noTool []string
		lost   bool
		ready  bool
		// late is a review whose deadline has passed when its task ends.
		late   bool
		phase  v1alpha1.RunPhase
		reason string
		starts int
		posts  int
	}{
		{name: "twice", noTool: []string{firstTask, second}, ready: true, phase: v1alpha1.RunFailed, reason: runs.NoToolCalled, starts: 2},
		{name: "once", noTool: []string{firstTask}, ready: true, phase: v1alpha1.RunCompleted, starts: 2, posts: 1},
		{name: "after a lost task", noTool: []string{second}, lost: true, ready: true, phase: v1alpha1.RunFailed, reason: runs.NoToolCalled, starts: 2},
		{name: "a tool called", ready: true, phase: v1alpha1.RunCompleted, starts: 1, posts: 1},
		{name: "its source down", noTool: []string{firstTask, second}, phase: v1alpha1.RunCompleted, starts: 1, posts: 1},
		{name: "past the deadline", noTool: []string{firstTask, second}, ready: true, late: true, phase: v1alpha1.RunFailed, reason: runs.NoToolCalled, starts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &fakePoster{}
			with, _, _ := publishing(p)
			k := reportingKine(v1alpha1.LevelPractitioner)
			k.Spec.Connectors.History = []string{connHist}
			rv := unitReview("review-t", v1alpha1.RunQueued)
			rv.Spec.Level = v1alpha1.LevelPractitioner
			c := fakeAPI(t, k, gatewayPlatform(), reportConnector(), unitConnector(connHist, v1alpha1.ConnectorHistory, tc.ready, read), rv)
			er := newRuns(modeComplete, answerJSON)
			er.noTool, er.lostFirst = tc.noTool, tc.lost
			w := newRunner(c, c, er)
			with(w)
			if tc.late {
				// The executor follows on the wall clock; the runner's own
				// is past the deadline once the task was sent.
				w.Now = func() time.Time {
					if n, _, _, _ := er.seen(); n > 0 {
						return time.Now().Add(24 * time.Hour)
					}
					return time.Now()
				}
			}
			queue(w, rv)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = w.Start(ctx)
			}()
			st := waitReview(t, c, rv.Name, "ended", ended).Status
			if tc.posts > 0 {
				waitPublished(t, c, rv.Name)
			}
			cancel()
			<-done // Start waits for every publication it started
			if st.Phase != tc.phase || st.Reason != tc.reason {
				t.Errorf("phase %s (%q), want %s (%q)", st.Phase, st.Reason, tc.phase, tc.reason)
			}
			if kept := st.Problem != nil || len(st.Actions) > 0 || st.PostMortem != ""; kept != (tc.phase == v1alpha1.RunCompleted) {
				t.Errorf("problem %+v, actions %v, post-mortem %q", st.Problem, st.Actions, st.PostMortem)
			}
			if starts, _, _, _ := er.seen(); starts != tc.starts {
				t.Errorf("%d starts, want %d", starts, tc.starts)
			}
			if got := len(p.posted()); got != tc.posts {
				t.Errorf("%d posts, want %d", got, tc.posts)
			}
		})
	}
}

// The check is on only when a Ready connector gives the agent a tool, as
// the Kiné's controller renders it.
func TestGivenTool(t *testing.T) {
	read := v1alpha1.ToolStatus{Name: invList, Class: v1alpha1.ToolRead}
	content := v1alpha1.ToolStatus{Name: invGet, Class: v1alpha1.ToolRead, Content: true}
	enforced := &v1alpha1.TakeCareEquipmentList{Name: equipment.ListName}
	enforced.Spec.Enforcement = v1alpha1.EnforcementEnforce
	hist, know := v1alpha1.ConnectorHistory, v1alpha1.ConnectorKnowledge
	for _, tc := range []struct {
		name    string
		objs    []client.Object
		content []string
		want    bool
	}{
		{"a read tool", []client.Object{unitConnector(connHist, hist, true, read)}, nil, true},
		{"no connector", nil, nil, false},
		{"not Ready", []client.Object{unitConnector(connHist, hist, false, read)}, nil, false},
		{"one of two Ready", []client.Object{unitConnector(connHist, hist, false, read), unitConnector(connKnow, know, true, read)}, nil, true},
		{"bound as a type it does not declare", []client.Object{unitConnector(connHist, know, true, read)}, nil, false},
		{"a content tool withheld", []client.Object{unitConnector(connHist, hist, true, content)}, nil, false},
		{"a content tool listed", []client.Object{unitConnector(connHist, hist, true, content)}, []string{invGet}, true},
		{"left out by the list", []client.Object{unitConnector(connHist, hist, true, read), enforced}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := readyUnitKine(kineName)
			k.Spec.Connectors.History, k.Spec.Connectors.Knowledge = []string{connHist}, []string{connKnow}
			k.Spec.ContentTools = tc.content
			if got := (&Runner{Client: fakeAPI(t, tc.objs...)}).givenTool(t.Context(), k); got != tc.want {
				t.Errorf("givenTool = %v, want %v", got, tc.want)
			}
		})
	}
}
