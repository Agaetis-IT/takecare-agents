// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package ranger

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

const ropeGateway = "takecare-rope"

// The Ranger's policies on the Rope Gateway at Practitioner, exactly as
// applied (spec 16 §11, ADR 0027 §6): the journal with the caller, and the
// gateway's request limit alone, without its token budget.
func TestRenderRopeGolden(t *testing.T) {
	tokens, requests, burst := int64(2000000), int32(120), int32(20)
	rg := &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
		Level: v1alpha1.LevelPractitioner,
		Caps:  v1alpha1.Caps{Gateway: &v1alpha1.Budget{TokensPerHour: &tokens, RequestsPerMinute: &requests, Burst: &burst}},
	}}
	got := renderRope(rg, ropeGateway)
	if len(got) != 2 {
		t.Fatalf("%d policies on the Rope Gateway, want the journal and the limit", len(got))
	}
	for _, p := range got {
		golden.Assert(t, "rope-"+p.name+".yaml", policyYAML(t, p))
	}
}

// The Rope Gateway's journal lines name the caller by the token's issuer
// and subject under takecare.caller_identity, never under takecare.caller,
// which on a turn's trace is the approved list's entry name (spec 09 §7):
// one key, one kind of value. At every level, since the journal is there
// from Apprentice on.
func TestRopeJournalCallerKey(t *testing.T) {
	for _, level := range []v1alpha1.Level{v1alpha1.LevelApprentice, v1alpha1.LevelPractitioner, v1alpha1.LevelExpert} {
		t.Run(string(level), func(t *testing.T) {
			var added []any
			for _, p := range renderRope(&v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{Level: level}}, ropeGateway) {
				if p.name != policyRopeJournal {
					continue
				}
				log := p.spec["frontend"].(map[string]any)["accessLog"].(map[string]any)
				added = log["attributes"].(map[string]any)["add"].([]any)
			}
			keys := map[string]string{}
			for _, a := range added {
				m := a.(map[string]any)
				keys[m[keyName].(string)] = m["expression"].(string)
			}
			if got, want := keys[semconv.CallerIdentity], `jwt.iss + " " + jwt.sub`; got != want {
				t.Errorf("%s = %q, want %q", semconv.CallerIdentity, got, want)
			}
			if expr, ok := keys[semconv.Caller]; ok {
				t.Errorf("the journal sets %s = %q: that key is the approved list's entry name", semconv.Caller, expr)
			}
			// The gateway's own http.path carries the query, which the caller
			// writes before any token is checked (spec 16 §11).
			if keys["http.path"] != "request.path" {
				t.Errorf("http.path = %q, want the path without its query", keys["http.path"])
			}
			if len(keys) != 3 || keys[semconv.Journal] == "" {
				t.Errorf("journal attributes %v, want the mark, the caller's identity and the path only", keys)
			}
		})
	}
}

// What the Rope Gateway gets by level and caps: the journal always, the
// request limit once enforcing and only from a request limit; never a
// guard, a token budget, a per-model Marker or an extra one.
func TestRenderRopeByLevel(t *testing.T) {
	tokens, requests := int64(10), int32(30)
	both := &v1alpha1.Budget{TokensPerHour: &tokens, RequestsPerMinute: &requests}
	for _, tc := range []struct {
		name string
		spec v1alpha1.TakeCareRangerSpec
		want []string
	}{
		{"apprentice: the journal only", v1alpha1.TakeCareRangerSpec{Caps: v1alpha1.Caps{Gateway: both}}, []string{journalLog}},
		{"practitioner without a request limit", v1alpha1.TakeCareRangerSpec{
			Level: v1alpha1.LevelPractitioner, Caps: v1alpha1.Caps{Gateway: &v1alpha1.Budget{TokensPerHour: &tokens}},
		}, []string{journalLog}},
		{"practitioner with one", v1alpha1.TakeCareRangerSpec{Level: v1alpha1.LevelPractitioner, Caps: v1alpha1.Caps{Gateway: both}}, []string{journalLog, "request-limit:Limit"}},
		{"expert: no extra Marker on the Rope", v1alpha1.TakeCareRangerSpec{
			Level: v1alpha1.LevelExpert, Caps: v1alpha1.Caps{Gateway: both},
			Extra: &v1alpha1.ExtraMarkers{SourceCIDRs: []string{testCIDR}},
		}, []string{journalLog, "request-limit:Limit"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, p := range renderRope(&v1alpha1.TakeCareRanger{Spec: tc.spec}, ropeGateway) {
				if refs := p.spec[keyTargetRefs].([]any); len(refs) != 1 || refs[0].(map[string]any)[keyName] != ropeGateway {
					t.Errorf("%s targets %v, want the Rope Gateway only", p.name, refs)
				}
				for _, m := range p.markers {
					if m.Target != "Gateway/"+ropeGateway {
						t.Errorf("Marker %s targets %s", m.Name, m.Target)
					}
					got = append(got, m.Name+":"+m.Action)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("markers %v, want %v", got, tc.want)
			}
		})
	}
}

// The Ranger's entry the Bib's policy repeats on each Rope route: none
// below Practitioner, when suspended or without a request limit; the
// burst only when set.
func TestRopeRequestLimit(t *testing.T) {
	tokens, requests, burst := int64(10), int32(30), int32(5)
	for _, tc := range []struct {
		name string
		spec v1alpha1.TakeCareRangerSpec
		want map[string]any
	}{
		{"apprentice", v1alpha1.TakeCareRangerSpec{Caps: v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: &requests}}}, nil},
		{"suspended", v1alpha1.TakeCareRangerSpec{Level: v1alpha1.LevelPractitioner, Suspend: true, Caps: v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: &requests}}}, nil},
		{"no gateway budget", v1alpha1.TakeCareRangerSpec{Level: v1alpha1.LevelPractitioner}, nil},
		{"tokens only", v1alpha1.TakeCareRangerSpec{Level: v1alpha1.LevelPractitioner, Caps: v1alpha1.Caps{Gateway: &v1alpha1.Budget{TokensPerHour: &tokens}}}, nil},
		{"a request limit", v1alpha1.TakeCareRangerSpec{Level: v1alpha1.LevelPractitioner, Caps: v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: &requests}}},
			map[string]any{"requests": int64(30), "unit": "Minutes"}},
		{"a request limit and a burst", v1alpha1.TakeCareRangerSpec{Level: v1alpha1.LevelExpert, Caps: v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: &requests, Burst: &burst}}},
			map[string]any{"requests": int64(30), "burst": int64(5), "unit": "Minutes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := RopeRequestLimit(&v1alpha1.TakeCareRanger{Spec: tc.spec})
			if ok != (tc.want != nil) || len(got) != len(tc.want) {
				t.Fatalf("limit %v (%v), want %v", got, ok, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("%s = %v, want %v", k, got[k], v)
				}
			}
		})
	}
}

// The journal on the platform's Gateway carries the caller's identity at
// every level, as the Rope's does: each agent's Bib and the operator's
// (lot B3, spec 09 §7). The Ranger's level does not change it.
func TestInternalJournalHasTheCaller(t *testing.T) {
	for _, lvl := range []v1alpha1.Level{"", v1alpha1.LevelApprentice, v1alpha1.LevelPractitioner, v1alpha1.LevelExpert} {
		found := 0
		for _, p := range render(&v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{Level: lvl}}, "gw", nil, a2aRoutes{}) {
			if p.name != policyJournal {
				continue
			}
			found++
			add := p.spec["frontend"].(map[string]any)["accessLog"].(map[string]any)["attributes"].(map[string]any)["add"].([]any)
			want := []any{
				map[string]any{keyName: semconv.Journal, "expression": `"ranger"`},
				map[string]any{keyName: semconv.CallerIdentity, "expression": `jwt.iss + " " + jwt.sub`},
			}
			if diff := cmp.Diff(want, add); diff != "" {
				t.Errorf("level %q: the platform's journal (-want +got):\n%s", lvl, diff)
			}
		}
		if found != 1 {
			t.Errorf("level %q: %d journal policies, want 1", lvl, found)
		}
	}
}

// With the Rope, its policies wait for its Gateway (Ready says so), follow
// it once created, carry the Rope's Markers, and go with the level: the
// limit is pruned back at Apprentice, the journal stays. envtest.
func TestRopeGatewayFollowed(t *testing.T) {
	h := startRope(t, nil, ropeGateway)
	requests := int32(60)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		Level: v1alpha1.LevelPractitioner,
		Caps:  v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: &requests}},
	}}))
	// The guards are always rendered: the masking of the shipped shapes
	// does not depend on the filtering's switch.
	for _, p := range []string{policyCaps, policyGuards, policyJournal} {
		h.eventually(p, func() (bool, string) { _, err := h.policy(p); return err == nil, fmt.Sprint(err) })
		h.accept(p, true, "")
	}
	rg := h.condition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonMarkersPending)
	if c := meta.FindStatusCondition(rg.Status.Conditions, v1alpha1.ConditionReady); !strings.Contains(c.Message, "Gateway "+ropeGateway) {
		t.Errorf("Ready message = %q, want the Rope Gateway named", c.Message)
	}
	if got := h.policies(); slices.Contains(got, policyRopeJournal) {
		t.Fatalf("policies %v before the Rope Gateway exists", got)
	}

	h.gateway(ropeGateway)
	want := []string{policyCaps, policyGuards, policyJournal, policyRopeJournal, policyRopeLimit}
	h.eventually("the Rope's policies", func() (bool, string) {
		got := h.policies()
		return slices.Equal(got, want), fmt.Sprint(got)
	})
	for _, p := range []string{policyRopeJournal, policyRopeLimit} {
		h.accept(p, true, "")
	}
	rg = h.condition(v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	var rope []string
	for _, m := range rg.Status.Markers {
		if m.Target == "Gateway/"+ropeGateway {
			rope = append(rope, m.Name)
		}
	}
	if !slices.Equal(rope, []string{"journal", "request-limit"}) {
		t.Errorf("Markers on the Rope Gateway %v", rope)
	}

	h.update(func(rg *v1alpha1.TakeCareRanger) { rg.Spec.Level = v1alpha1.LevelApprentice })
	h.eventually("the Rope's limit pruned", func() (bool, string) {
		got := h.policies()
		return slices.Equal(got, []string{policyGuards, policyJournal, policyRopeJournal}), fmt.Sprint(got)
	})
}
