// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package discovery

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	promv1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

const (
	exprUp    = "up == 0"
	nameAfter = "After"
)

// apiRule is an alerting rule as Prometheus' /api/v1/rules answers it.
type apiRule struct {
	Type           string            `json:"type"`
	Name           string            `json:"name"`
	Query          string            `json:"query"`
	Duration       float64           `json:"duration"`
	Labels         map[string]string `json:"labels"`
	Annotations    map[string]string `json:"annotations"`
	Alerts         []any             `json:"alerts"`
	Health         string            `json:"health"`
	EvaluationTime float64           `json:"evaluationTime"`
	LastEvaluation string            `json:"lastEvaluation"`
	State          string            `json:"state"`
}

func loadedRule(name, expr string, duration float64) apiRule {
	return apiRule{Type: "alerting", Name: name, Query: expr, Duration: duration, Labels: map[string]string{}, Annotations: map[string]string{},
		Health: "ok", EvaluationTime: 4.9e-05, LastEvaluation: "2026-12-26T11:13:04.905+01:00", State: "inactive"}
}

// printed is the answer of the pinned server for these rules, one group
// each: client_golang's own types, printed as the server prints them.
func printed(t *testing.T, group string, rules ...apiRule) string {
	t.Helper()
	type apiGroup struct {
		Name     string    `json:"name"`
		File     string    `json:"file"`
		Interval float64   `json:"interval"`
		Rules    []apiRule `json:"rules"`
	}
	groups := make([]apiGroup, 0, len(rules))
	for _, r := range rules {
		groups = append(groups, apiGroup{group, "/etc/prometheus/my rules.yml", 0.5, []apiRule{r}})
	}
	raw, err := json.Marshal(map[string]any{"groups": groups})
	if err != nil {
		t.Fatal(err)
	}
	var res promv1.RulesResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("Prometheus Rules:\n%+v", res)
}

// Every name and duration a real server prints is read, and hides no other
// rule: Prometheus takes any text as an alert's or a group's name, and %+v
// prints a duration of a million seconds with an exponent.
func TestParseRulesNamesAndDurations(t *testing.T) {
	after := loadedRule(nameAfter, "up == 1", 0)
	for _, name := range []string{"High-Error", "High Error", "job:errors:high", "Été 高", "5xx", `say "hi`, "{{ x }}", "a File:b", "a\nb", "%s", " "} {
		t.Run("alert "+name, func(t *testing.T) {
			got, err := parseRules(mcp.Result{Text: printed(t, "g", loadedRule(name, exprUp, 60), after)})
			if want := []rule{{name, exprUp}, {nameAfter, "up == 1"}}; err != nil || !slices.Equal(got, want) {
				t.Errorf("got %q, %v; want %q", got, err, want)
			}
		})
	}
	for _, group := range []string{"my group", "a/b", "x{y}", "a File:b", "Été"} {
		t.Run("group "+group, func(t *testing.T) {
			if got, err := parseRules(mcp.Result{Text: printed(t, group, after, after)}); err != nil || len(got) != 2 {
				t.Errorf("got %q, %v; want the two rules", got, err)
			}
		})
	}
	for seconds, want := range map[float64]string{0: "0", 0.5: "0.5", 0.001: "0.001", 90: "90", 1e6: "1e+06", 30 * 86400: "2.592e+06", 1234567.5: "1.2345675e+06"} {
		t.Run("for "+want, func(t *testing.T) {
			text := printed(t, "g", loadedRule("Real", "up == 0", seconds), after)
			if !strings.Contains(text, " Duration:"+want+" Labels:") {
				t.Fatalf("Go prints %v otherwise: %s", seconds, text)
			}
			if got, err := parseRules(mcp.Result{Text: text}); err != nil || len(got) != 2 {
				t.Errorf("got %q, %v; want the two rules", got, err)
			}
		})
	}
}

// A rule under a name the Map does not admit is said, by count, and keeps
// neither the other rules nor the entry's other changes from being
// proposed; a generic one is not said. The name itself reaches no line.
func TestAlertingNamesOutsideTheMap(t *testing.T) {
	const down = `up{service="billing-api"} == 0`
	long := strings.Repeat("L", 300)
	all := text(printed(t, "my group",
		loadedRule("Billing down", down, 0.5), loadedRule("BillingDown", down, 1e6), loadedRule("Generic-one", "up == 0", 0),
		loadedRule("Twice-loaded", "up == 0", 0), loadedRule("Twice-loaded", "up == 1", 0),
		loadedRule(long, "up == 0", 0), loadedRule(long, "up == 1", 0)))
	res := surveyWithRules(t, fakeRules(t, rulesFixture(t, "get_rules-byname.json"), all), demoIndex(t))
	p, ok := proposal(res, keyBilling)
	if !ok || !strings.Contains(p.Entry, "name: BillingDown") || !strings.Contains(p.Entry, "expr: sum by (service, namespace)") || strings.Contains(p.Entry, "Billing down") {
		t.Errorf("service/billing-api: %+v", p)
	}
	want := []NotSeen{{Ref: long[:maxNotSeenRef], Reason: reasonAmbiguous}, {Ref: promConnector, Reason: fmt.Sprintf(reasonAlertNames, 2)}}
	if l := alertingLayer(res); !slices.Equal(l.NotSeen, want) {
		t.Errorf("notSeen %v, want %v", l.NotSeen, want)
	}
}
