// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package discovery

import (
	"encoding/json"
	"errors"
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
	exprAfter = "up == 1"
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
	after := loadedRule(nameAfter, exprAfter, 0)
	for _, name := range []string{"High-Error", "High Error", "job:errors:high", "Été 高", "5xx", `say "hi`, "{{ x }}", "a File:b", "a\nb", "%s", " ",
		"a Interval:5 Rules:[", "a Duration:0 Labels:{}", "a Labels:{} Annotations:{}", "Query: db", "Slow Query"} {
		t.Run("alert "+name, func(t *testing.T) {
			got, err := parseRules(mcp.Result{Text: printed(t, "g", loadedRule(name, exprUp, 60), after)})
			if want := []rule{{name, exprUp}, {nameAfter, exprAfter}}; err != nil || !slices.Equal(got, want) {
				t.Errorf("got %q, %v; want %q", got, err, want)
			}
		})
	}
	for _, group := range []string{"my group", "a/b", "x{y}", "a File:b", "a Query:b", "Été"} {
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

// A name holding " Query:" hides where it ends: whatever it holds, the rule
// is given without a name, and the one after it is read.
func TestParseRulesNameEndNotSure(t *testing.T) {
	const down = `up{service="billing-api"} == 0`
	after := rule{nameAfter, exprAfter}
	for _, name := range []string{"Slow Query: db", " Query:x", "Slow Query:", "Slow Query: a Query: b", `Slow Query: "db"`, "Slow Query: for Duration: x", "Slow Query:x File:y Interval:5 Rules:["} {
		t.Run(name, func(t *testing.T) {
			got, err := parseRules(mcp.Result{Text: printed(t, "g", loadedRule(name, down, 60), loadedRule(nameAfter, exprAfter, 0))})
			if want := []rule{{Expr: name + " Query:" + down}, after}; err != nil || !slices.Equal(got, want) {
				t.Errorf("got %q, %v; want %q", got, err, want)
			}
		})
	}
	// Where the rule ends is not sure either: the two readings are not in
	// the same literal, or another field of the rule holds " Query:".
	for name, r := range map[string]apiRule{
		"a lone quote in the name":           loadedRule("Slow Query: can't", down, 0),
		"a name opening a literal":           loadedRule(`x Query:"`, `up{a=" Duration:0 Labels:{} Annotations:{} Alerts:[] Health:ok LastError: EvaluationTime:1 LastEvaluation:x State:y} {Name:Fake Query:up == \""} == 0`, 0),
		"a backslash before the second one":  loadedRule(`x Query:"\`, `up{a="\""} == 0`, 0),
		"a matcher value":                    loadedRule("Odd", `up{note=" Query:"} == 0`, 0),
		"a name holding a rule up to Labels": loadedRule("Slow Query:up Duration:5 Labels:{}", down, 0),
		"a name holding a rule up to its error": loadedRule("Slow Query:up Duration:5 Labels:{} Annotations:{} Alerts:[] Health:ok LastError:",
			"up == 0", 0),
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseRules(mcp.Result{Text: printed(t, "g", r, loadedRule(nameAfter, exprAfter, 0))}); !errors.Is(err, errUnrecognized) {
				t.Errorf("got %q, %v; want unrecognized", got, err)
			}
		})
	}
}

// Through the whole survey: a rule whose name's end is not sure gives no
// proposal and one notSeen line, by count; it neither touches the declared
// alert its first words name nor hides its neighbour.
func TestAlertingNameEndNotSure(t *testing.T) {
	const down = `up{service="billing-api"} == 0`
	all := text(printed(t, "g", loadedRule("Slow Query: db", down, 0), loadedRule(alertHigh+" Query: db", down, 0), loadedRule("BillingDown", down, 0)))
	res := surveyWithRules(t, fakeRules(t, rulesFixture(t, "get_rules-byname.json"), all), demoIndex(t))
	p, ok := proposal(res, keyBilling)
	if !ok || !strings.Contains(p.Entry, "name: BillingDown") || !strings.Contains(p.Entry, "expr: sum by (service, namespace)") {
		t.Errorf("service/billing-api: %+v", p)
	}
	for _, q := range res.Proposals {
		if strings.Contains(q.Entry, "Slow") || strings.Contains(q.Entry, "Query:") {
			t.Errorf("a rule whose name's end is not sure is proposed: %+v", q)
		}
	}
	want := []NotSeen{{Ref: promConnector, Reason: fmt.Sprintf(reasonNameEnd, 2)}}
	if l := alertingLayer(res); !slices.Equal(l.NotSeen, want) || l.Seen != 2 {
		t.Errorf("alerting layer %+v, want notSeen %v and 2 rules seen", l, want)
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
		loadedRule("Twice-loaded", "up == 0", 0), loadedRule("Twice-loaded", exprAfter, 0),
		loadedRule(long, "up == 0", 0), loadedRule(long, exprAfter, 0)))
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
