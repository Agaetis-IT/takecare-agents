// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	wantAudience              = "the Rope serves at least one caller or one person"
	callerShop                = "team-shop-assistant"
	personAlice               = "alice"
	wantUnsupported           = "Unsupported value"
	wantConversationImmutable = "the spec of a conversation is immutable"
)

// guideFixture is spec 16 §3.1's example.
func guideFixture() *v1alpha1.TakeCareGuide {
	return &v1alpha1.TakeCareGuide{
		Name: uniqueName("guide"), Namespace: testNamespace,
		Spec: v1alpha1.TakeCareGuideSpec{
			RoleCommonSpec: v1alpha1.RoleCommonSpec{
				Level: v1alpha1.LevelPractitioner,
				Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{nsDemoApps}},
			},
			Connectors: []v1alpha1.GuideConnector{{Name: connRunbooks}, {Name: "kubernetes"}, {Name: connMap}},
			Rope: v1alpha1.GuideRope{
				Callers: []string{callerShop, "team-payments-assistant"},
				People:  []string{personAlice, "bob"},
			},
		},
	}
}

func entries(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s-%02d", prefix, i)
	}
	return out
}

// Spec 16 §3.1: the Guide's rules.
func TestGuideValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCareGuide)
		want   string
	}{
		{"spec 16's Guide", func(*v1alpha1.TakeCareGuide) {}, ""},
		{"callers only", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.People = nil }, ""},
		{"people only", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.Callers = nil }, ""},
		{"no audience", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.Callers, g.Spec.Rope.People = nil, nil }, wantAudience},
		{"64 entries together", func(g *v1alpha1.TakeCareGuide) {
			g.Spec.Rope.Callers, g.Spec.Rope.People = entries("assistant", 32), entries("person", 32)
		}, ""},
		{"65 entries together", func(g *v1alpha1.TakeCareGuide) {
			g.Spec.Rope.Callers, g.Spec.Rope.People = entries("assistant", 33), entries("person", 32)
		}, "name at most 64 entries together"},
		{"a caller that is not a DNS label", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.Callers = []string{"Team_Shop"} }, "callers"},
		{"no connector", func(g *v1alpha1.TakeCareGuide) { g.Spec.Connectors = nil }, "connectors"},
		{"17 connectors", func(g *v1alpha1.TakeCareGuide) {
			g.Spec.Connectors = nil
			for _, n := range names(17) {
				g.Spec.Connectors = append(g.Spec.Connectors, v1alpha1.GuideConnector{Name: n})
			}
		}, "connectors"},
		{"a timeout below 30 s", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.TimeoutSeconds, g.Spec.Rope.WaitSeconds = 29, 5 }, "timeoutSeconds"},
		{"a wait past the timeout", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.TimeoutSeconds, g.Spec.Rope.WaitSeconds = 60, 61 }, "waitSeconds is at most"},
		{"a concurrency of 9", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.Concurrency = 9 }, "concurrency"},
		{"a queue of 0", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.Queue = new(int32(0)) }, ""},
		{"a queue of 51", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.Queue = new(int32(51)) }, "queue"},
		{"121 requests a minute", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.CallerLimit.RequestsPerMinute = 121 }, "requestsPerMinute"},
		{"a burst of 0", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.CallerLimit.Burst = new(int32(0)) }, ""},
		{"a burst of 21", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.CallerLimit.Burst = new(int32(21)) }, "burst"},
		{"51 turns", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.Conversation.MaxTurns = 51 }, "maxTurns"},
		{"an idle week and an hour", func(g *v1alpha1.TakeCareGuide) { g.Spec.Rope.Conversation.IdleHours = 169 }, "idleHours"},
		{caseUnknownLevel, func(g *v1alpha1.TakeCareGuide) { g.Spec.Level = badLevel }, wantLevel},
		{caseEmptyScope, func(g *v1alpha1.TakeCareGuide) { g.Spec.Scope.Namespaces = nil }, wantSelector},
		{caseNameAtBound, func(g *v1alpha1.TakeCareGuide) { g.Name = padded(g.Name, v1alpha1.MaxGuideName) }, ""},
		{caseNamePastBound, func(g *v1alpha1.TakeCareGuide) { g.Name = padded(g.Name, v1alpha1.MaxGuideName+1) }, v1alpha1.MessageGuideName},
		{"a name with a dot", func(g *v1alpha1.TakeCareGuide) { g.Name += ".v2" }, v1alpha1.MessageGuideName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := guideFixture()
			tt.mutate(g)
			checkError(t, create(t, g), tt.want)
		})
	}
}

// Spec 16 §3.1's defaults.
func TestGuideDefaults(t *testing.T) {
	g := guideFixture()
	g.Spec.Level = ""
	checkError(t, create(t, g), "")
	var got v1alpha1.TakeCareGuide
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(g), &got); err != nil {
		t.Fatal(err)
	}
	r := got.Spec.Rope
	for _, tc := range []struct {
		name      string
		got, want int32
	}{
		{"timeoutSeconds", r.TimeoutSeconds, 120},
		{"waitSeconds", r.WaitSeconds, 60},
		{"concurrency", r.Concurrency, 2},
		{"queue", orMinusOne(r.Queue), 10},
		{"callerLimit.requestsPerMinute", r.CallerLimit.RequestsPerMinute, 10},
		{"callerLimit.burst", orMinusOne(r.CallerLimit.Burst), 3},
		{"conversation.maxTurns", r.Conversation.MaxTurns, 20},
		{"conversation.idleHours", r.Conversation.IdleHours, 24},
	} {
		if tc.got != tc.want {
			t.Errorf("rope.%s = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
	if got.Spec.Level != v1alpha1.LevelApprentice {
		t.Errorf("level = %q, want Apprentice", got.Spec.Level)
	}
}

// orMinusOne reads a defaulted pointer: -1 when the API server left it nil.
func orMinusOne(p *int32) int32 {
	if p == nil {
		return -1
	}
	return *p
}

func conversationFixture() *v1alpha1.TakeCareConversation {
	return &v1alpha1.TakeCareConversation{
		Name: uniqueName("guide-platform"), Namespace: testNamespace,
		Spec: v1alpha1.TakeCareConversationSpec{
			Guide: "platform", Mode: v1alpha1.ModeLeadClimber, Channel: v1alpha1.ChannelRope,
			Caller: callerShop, Level: v1alpha1.LevelApprentice,
		},
	}
}

// Spec 16 §3.2: the record's rules.
func TestConversationValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCareConversation)
		want   string
	}{
		{"a Rope call", func(*v1alpha1.TakeCareConversation) {}, ""},
		{"a person's conversation in the CLI", func(c *v1alpha1.TakeCareConversation) {
			c.Spec.Mode, c.Spec.Channel = v1alpha1.ModeFull, v1alpha1.ChannelCLI
		}, ""},
		{"a lead-climber call in the CLI", func(c *v1alpha1.TakeCareConversation) { c.Spec.Channel = v1alpha1.ChannelCLI }, "a lead-climber call comes through the Rope"},
		{"another mode", func(c *v1alpha1.TakeCareConversation) { c.Spec.Mode = "Chat" }, wantUnsupported},
		{"Slack before G7", func(c *v1alpha1.TakeCareConversation) { c.Spec.Channel = "Slack" }, wantUnsupported},
		{"no caller", func(c *v1alpha1.TakeCareConversation) { c.Spec.Caller = "" }, "caller"},
		{"a Guide's name past 48", func(c *v1alpha1.TakeCareConversation) { c.Spec.Guide = strings.Repeat("g", 49) }, "guide"},
		{"a caller's digest", func(c *v1alpha1.TakeCareConversation) { c.Spec.CallerDigest = strings.Repeat("0a", 32) }, ""},
		{"a caller's digest too short", func(c *v1alpha1.TakeCareConversation) { c.Spec.CallerDigest = strings.Repeat("0a", 31) }, "callerDigest"},
		{"a subject in clear", func(c *v1alpha1.TakeCareConversation) { c.Spec.CallerDigest = "alice-subject" }, "callerDigest"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := conversationFixture()
			tt.mutate(c)
			checkError(t, create(t, c), tt.want)
		})
	}
}

// The record's spec never changes, and its turns hold their bounds.
func TestConversationImmutableAndBounded(t *testing.T) {
	ctx := context.Background()
	c := conversationFixture()
	checkError(t, create(t, c), "")
	c.Spec.Caller = "someone-else"
	checkError(t, k8sClient.Update(ctx, c), wantConversationImmutable)
	// Nobody adds a digest to a record written before the field, nor
	// changes or removes one.
	c.Spec.Caller, c.Spec.CallerDigest = callerShop, strings.Repeat("0a", 32)
	checkError(t, k8sClient.Update(ctx, c), wantConversationImmutable)
	bound := conversationFixture()
	bound.Spec.CallerDigest = strings.Repeat("0a", 32)
	checkError(t, create(t, bound), "")
	for _, digest := range []string{"", strings.Repeat("0b", 32)} {
		bound.Spec.CallerDigest = digest
		checkError(t, k8sClient.Update(ctx, bound), wantConversationImmutable)
	}
	turn := v1alpha1.ConversationTurn{Time: metav1.Now(), Author: callerShop, Outcome: v1alpha1.TurnAnswered}
	for _, tc := range []struct {
		name string
		set  func(*v1alpha1.ConversationTurn)
		want string
	}{
		{"a question at 4 KiB", func(t *v1alpha1.ConversationTurn) { t.Question = strings.Repeat("q", v1alpha1.MaxQuestionBytes) }, ""},
		{"a question past 4 KiB", func(t *v1alpha1.ConversationTurn) { t.Question = strings.Repeat("q", v1alpha1.MaxQuestionBytes+1) }, "question"},
		{"an answer past 16 KiB", func(t *v1alpha1.ConversationTurn) { t.Answer = strings.Repeat("a", v1alpha1.MaxAnswerBytes+1) }, "answer"},
		{"33 sources", func(t *v1alpha1.ConversationTurn) {
			t.Sources = make([]v1alpha1.ConversationSource, v1alpha1.MaxSources+1)
			for i := range t.Sources {
				t.Sources[i] = v1alpha1.ConversationSource{Kind: "Runbook", Ref: fmt.Sprintf("r%d", i)}
			}
		}, "sources"},
		{"a message's digest", func(t *v1alpha1.ConversationTurn) { t.MessageDigest = strings.Repeat("0a", 16) }, ""},
		{"a messageId in clear", func(t *v1alpha1.ConversationTurn) { t.MessageDigest = "m-1" }, "messageDigest"},
		{"another outcome", func(t *v1alpha1.ConversationTurn) { t.Outcome = "Escalated" }, wantUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur := &v1alpha1.TakeCareConversation{}
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(c), cur); err != nil {
				t.Fatal(err)
			}
			tt := turn
			tc.set(&tt)
			cur.Status.Turns = []v1alpha1.ConversationTurn{tt}
			checkError(t, k8sClient.Status().Update(ctx, cur), tc.want)
		})
	}
}
