// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// recordedAt is the instant the recorded answers were asked at.
var recordedAt = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// recorded are the answers of the pinned add-on on the pinned Prometheus
// (testdata/mcp-prometheus-0.17.0), by namespace and query.
func recorded(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("testdata/mcp-prometheus-0.17.0/answers.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	if err := yaml.UnmarshalStrict(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func parsed(text string, id QueryID, ns string) (answer, error) {
	return parseAnswer(mcp.Result{Text: text, Texts: 1}, id, ns, recordedAt)
}

// Every recorded answer is read whole, with the numbers the samples were
// written to give.
func TestParseRecorded(t *testing.T) {
	on := func(kind, name, container, resource string) series { return series{kind, name, container, resource} }
	const deployment, statefulSet, app = "Deployment", "StatefulSet", "app"
	want := map[string]answer{
		"shop Q-CPU": {on(deployment, "web", "", ""): 2.6, on(deployment, "api", "", ""): 0.5, on(statefulSet, "db", "", ""): 0.6},
		"shop Q-MEM": {on(deployment, "web", app, ""): 300 << 20, on(deployment, "api", app, ""): 400 << 20, on(deployment, "api", "proxy", ""): 50 << 20, on(statefulSet, "db", "db", ""): 1 << 30},
		"shop Q-REP": {on(deployment, "web", "", ""): 4, on(deployment, "api", "", ""): 1, on(deployment, "blank", "", ""): 1, on(statefulSet, "db", "", ""): 3},
		"shop Q-THR": {on(deployment, "web", app, ""): 0, on(deployment, "api", app, ""): 0, on(statefulSet, "db", "db", ""): 0.4},
		"shop Q-OOM": {on(deployment, "web", app, ""): 0, on(deployment, "api", app, ""): 1, on(deployment, "api", "proxy", ""): 0,
			on(deployment, "blank", app, ""): 0, on(statefulSet, "db", "db", ""): 0},
		"shop Q-HPA":  {on("", "web", "", ""): 7},
		"shop Q-QUO":  {on("", "team", "", "requests.cpu"): 0.95, on("", "team", "", "limits.cpu"): math.Inf(1), on("", "team", "", "pods"): math.NaN()},
		"shop Q-PEND": {on(statefulSet, "db", "", ""): 7},
		"heir Q-HPA":  {on("", "api", "", ""): 7},
		"pair Q-HPA":  {on("", "api", "", ""): 8},
		"twin Q-REQ":  {on(deployment, "api", app, "cpu"): 0.25, on(deployment, "api", app, "memory"): 256 << 20},
		"pair Q-LIM":  {on(deployment, "api", app, "cpu"): 1, on(deployment, "api", app, "memory"): 512 << 20},
		"late Q-DATA": {series{}: 62},
		"empty Q-CPU": {}, "empty Q-DATA": {}, "empty Q-QUO": {},
	}
	read := 0
	for name, text := range recorded(t) {
		ns, id, _ := strings.Cut(name, " ")
		if answerLabels[QueryID(id)] == nil {
			continue // the notice of a cut answer, and Q-CPUC, not asked yet
		}
		read++
		got, err := parsed(text, QueryID(id), ns)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if numbers, ok := want[name]; ok {
			if diff := cmp.Diff(numbers, got, cmp.AllowUnexported(series{}), cmpopts.EquateApprox(0, 1e-9), cmpopts.EquateNaNs()); diff != "" {
				t.Errorf("%s (-want +got):\n%s", name, diff)
			}
			delete(want, name)
		}
	}
	if len(want) > 0 || read < 60 {
		t.Errorf("%d answers read, not recorded: %v", read, slices.Collect(maps.Keys(want)))
	}
}

// An answer that is not exactly what the add-on writes is refused whole: no
// row of it is read, and none is taken for missing.
func TestParseRefuses(t *testing.T) {
	const (
		row  = `{kind="Deployment", namespace="shop", workload="api"} => 0.5 @[1797768000]`
		web  = `{kind="Deployment", namespace="shop", workload="web"} => 0.5 @[1797768000]`
		quo  = `{namespace="shop", resource="pods", resourcequota="team"} => `
		thr  = `{container="app", kind="Deployment", namespace="shop", workload="api"} => `
		when = " @[1797768000]"
	)
	edit := func(old, instead string) string { return answerHead + strings.Replace(row, old, instead, 1) }
	many := func(n int) string {
		rows := make([]string, n)
		for i := range rows {
			rows[i] = strings.Replace(row, `"api"`, fmt.Sprintf(`"api-%d"`, i), 1)
		}
		return answerHead + strings.Join(rows, "\n")
	}
	end := recorded(t)["long's end"]
	if !strings.Contains(end, truncated) {
		t.Fatalf("the add-on's notice is not recorded: %q", end)
	}
	for _, tc := range []struct {
		name, text string
		id         QueryID
		want       error
	}{
		{"as written", answerHead + row, QueryCPU, nil},
		{"two rows", answerHead + row + "\n" + web, QueryCPU, nil},
		{"no row", answerHead, QueryCPU, nil},
		{"one row less than the limit", many(499), QueryCPU, nil},
		{"as many rows as the limit", many(500), QueryCPU, errPart},
		{"cut by the add-on", many(400) + end, QueryCPU, errPart},
		{"cut in the middle of a row", answerHead + row + "\n" + web[:40], QueryCPU, errShape},
		{"nothing", "", QueryCPU, errShape},
		{"the start of the head", answerHead[:40], QueryCPU, errShape},
		{"another type of result", strings.Replace(answerHead, "vector", "matrix", 1) + row, QueryCPU, errShape},
		{"text after the rows", answerHead + row + "\nWarnings: partial response", QueryCPU, errShape},
		{"an empty line after the rows", answerHead + row + "\n", QueryCPU, errShape},
		{"text before the head", "Note\n" + answerHead + row, QueryCPU, errShape},
		{"another instant", edit("1797768000", "1797767940"), QueryCPU, errShape},
		{"no instant", edit(when, ""), QueryCPU, errShape},
		{"a row of another namespace", edit(`"shop"`, `"payments"`), QueryCPU, errShape},
		{"no namespace", edit(`namespace="shop", `, ""), QueryCPU, errShape},
		{"a label more", edit(`{`, `{instance="10.0.0.1:8080", `), QueryCPU, errShape},
		{"a label less", edit(`, workload="api"`, ""), QueryCPU, errShape},
		{"a label instead of another", edit(`workload=`, `pod=`), QueryCPU, errShape},
		{"a label twice", edit(`{`, `{kind="Deployment", `), QueryCPU, errShape},
		{"a series twice", answerHead + row + "\n" + row, QueryCPU, errShape},
		{"a row of another kind", edit(`"Deployment"`, `"DaemonSet"`), QueryCPU, errShape},
		{"a name that is not one", edit(`"api"`, `"a\u202eb"`), QueryCPU, errShape},
		{"an empty name", edit(`"api"`, `""`), QueryCPU, errShape},
		{"a value without its quotes", edit(`"api"`, `api`), QueryCPU, errShape},
		{"text for a number", edit("0.5", "much"), QueryCPU, errShape},
		{"a negative use", edit("0.5", "-0.5"), QueryCPU, errShape},
		{"a use that is not a number", edit("0.5", "NaN"), QueryCPU, errShape},
		{"an infinite use", edit("0.5", "+Inf"), QueryCPU, errShape},
		{"a million cores", edit("0.5", "1e+06"), QueryCPU, nil},
		{"more", edit("0.5", "1000001"), QueryCPU, errShape},
		{"a count past an integer", edit("0.5", "1e+16"), QueryReplicas, errShape},
		{"a quota of zero in use", answerHead + quo + "+Inf" + when, QueryQuotas, nil},
		{"a quota of zero", answerHead + quo + "NaN" + when, QueryQuotas, nil},
		{"less than nothing", answerHead + quo + "-Inf" + when, QueryQuotas, errShape},
		{"a resource that is not one", answerHead + strings.Replace(quo, "pods", "a b", 1) + "1" + when, QueryQuotas, errShape},
		{"a container that never ran", answerHead + thr + "NaN" + when, QueryThrottled, nil},
		{"an infinite share", answerHead + thr + "+Inf" + when, QueryThrottled, errShape},
		{"a container's name that is not one", answerHead + strings.Replace(thr, `"app"`, `"App"`, 1) + "0" + when, QueryThrottled, errShape},
		{"no kill", answerHead + thr + "0" + when, QueryOOMKilled, nil},
		{"a restart for a reason no series tells", answerHead + thr + "0.5" + when, QueryOOMKilled, nil},
		{"a kill", answerHead + thr + "1" + when, QueryOOMKilled, nil},
		{"neither of the three", answerHead + thr + "0.25" + when, QueryOOMKilled, errShape},
		{"more than a kill", answerHead + thr + "2" + when, QueryOOMKilled, errShape},
		{"a query it does not ask", answerHead, "Q-NONE", errShape},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parsed(tc.text, tc.id, testNS)
			if !errors.Is(err, tc.want) || (got == nil) != (tc.want != nil) {
				t.Errorf("parseAnswer = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
	for _, texts := range []int{0, 2} {
		if _, err := parseAnswer(mcp.Result{Text: answerHead + row, Texts: texts}, QueryCPU, testNS, recordedAt); !errors.Is(err, errShape) {
			t.Errorf("%d texts: %v", texts, err)
		}
	}
}

// The windows read are whole steps of their queries, hold the span asked,
// and never pass what a query may read.
func TestAligned(t *testing.T) {
	at := func(day, hour, minute, second int) time.Time {
		return time.Date(2026, 12, day, hour, minute, second, 0, time.UTC)
	}
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name               string
		from, to           time.Time
		wantFrom, wantTo   time.Time
		parts              int
		first, last, steps time.Duration
	}{
		{"whole minutes", at(1, 7, 0, 0), at(1, 22, 0, 0), at(1, 7, 0, 0), at(1, 22, 0, 0), 6, 150 * time.Minute, 150 * time.Minute, time.Minute},
		{"seconds: a minute more at each end", at(1, 7, 0, 30), at(1, 8, 0, 30), at(1, 7, 0, 0), at(1, 8, 1, 0), 6, 10 * time.Minute, 11 * time.Minute, time.Minute},
		{"a minute", at(1, 7, 0, 0), at(1, 7, 1, 0), at(1, 7, 0, 0), at(1, 7, 1, 0), 1, time.Minute, time.Minute, time.Minute},
		{"19 minutes are one part", at(1, 7, 0, 0), at(1, 7, 19, 0), at(1, 7, 0, 0), at(1, 7, 19, 0), 1, 19 * time.Minute, 19 * time.Minute, time.Minute},
		{"20 are two", at(1, 7, 0, 0), at(1, 7, 20, 0), at(1, 7, 0, 0), at(1, 7, 20, 0), 2, 10 * time.Minute, 10 * time.Minute, time.Minute},
		{"two days, by the minute", at(1, 7, 1, 0), at(3, 7, 1, 0), at(1, 7, 1, 0), at(3, 7, 1, 0), 6, 8 * time.Hour, 8 * time.Hour, time.Minute},
		{"more, by five", at(1, 7, 1, 0), at(3, 7, 2, 0), at(1, 7, 0, 0), at(3, 7, 5, 0), 6, 8 * time.Hour, 8*time.Hour + time.Minute, 5 * time.Minute},
		{"seven days", at(1, 7, 0, 0), at(8, 7, 0, 0), at(1, 7, 0, 0), at(8, 7, 0, 0), 6, 28 * time.Hour, 28 * time.Hour, 5 * time.Minute},
		{"seven days between two steps: the end is kept", at(1, 7, 1, 0), at(8, 7, 1, 0), at(1, 7, 5, 0), at(8, 7, 5, 0), 6, 28 * time.Hour, 28 * time.Hour, 5 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := aligned(tc.from, tc.to)
			if !w.from.Equal(tc.wantFrom) || !w.to.Equal(tc.wantTo) || w.length() > 7*day {
				t.Errorf("window = %s", w)
			}
			parts := w.slices()
			if len(parts) != tc.parts || parts[0].length() != tc.first || parts[len(parts)-1].length() != tc.last {
				t.Errorf("parts = %v", parts)
			}
			next := w.from
			for _, p := range parts {
				if !p.from.Equal(next) {
					t.Errorf("a part starts at %s, want %s", p.from, next)
				}
				next = p.to
				if _, err := QueryArgs(QueryCPU, testNS, p.length(), p.to); err != nil {
					t.Error(err)
				}
			}
			if !next.Equal(w.to) {
				t.Errorf("the parts end at %s", next)
			}
			if got := w.lasted(3); got != 3*tc.steps {
				t.Errorf("three steps lasted %s", got)
			}
			if got := w.lasted(1e15); got != maxWindow {
				t.Errorf("any number of steps lasted %s", got)
			}
		})
	}
}

// refusing answers every query with an error of the server's own.
type refusing struct{}

func (refusing) Call(context.Context, mcp.Endpoint, string, map[string]any) (mcp.Result, error) {
	return mcp.Result{IsError: true, Text: "found duplicate series", Texts: 1}, nil
}

// What a review asked and what it kept, its notes among it, count against
// its bounds from one namespace to the next.
func TestSpentAcross(t *testing.T) {
	at := span{in: window{recordedAt.Add(-time.Hour), recordedAt}, peaks: []v1alpha1.PeakName{"p"}}
	// A past peak takes 21 queries a namespace, of which the six of Q-DATA
	// alone are asked when they are refused.
	for _, tc := range []struct {
		name        string
		asked, kept int
		want        []v1alpha1.PeakBlindSpotReason
	}{
		{"room for both", maxQueries - 27, 0, []v1alpha1.PeakBlindSpotReason{v1alpha1.PeakBlindAnswerUnknown, v1alpha1.PeakBlindAnswerUnknown}},
		{"for the first only", maxQueries - 26, 0, []v1alpha1.PeakBlindSpotReason{v1alpha1.PeakBlindAnswerUnknown, v1alpha1.PeakBlindAnswerCut}},
		{"notes up to the bound", 0, maxKept - 1, []v1alpha1.PeakBlindSpotReason{v1alpha1.PeakBlindAnswerUnknown, v1alpha1.PeakBlindAnswerCut}},
		{"and at it", 0, maxKept, []v1alpha1.PeakBlindSpotReason{v1alpha1.PeakBlindAnswerCut, v1alpha1.PeakBlindAnswerCut}},
	} {
		m, rv := &meters{caller: refusing{}, asked: tc.asked}, &review{notes: make([]v1alpha1.PeakNote, tc.kept)}
		got := make([]v1alpha1.PeakBlindSpotReason, 0, 2)
		for _, namespace := range []string{testNS, "other"} {
			if _, err := m.usage(t.Context(), rv, replayed, namespace, at); err != nil {
				t.Fatal(err)
			}
			got = append(got, rv.unseen[len(rv.unseen)-1].Reason)
		}
		if diff := cmp.Diff(tc.want, got); diff != "" {
			t.Errorf("%s: why each namespace is blind (-want +got):\n%s", tc.name, diff)
		}
	}
}

// The bounds of a review, each at its edge: a server that stays silent, the
// queries, and what is kept.
func TestSpent(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		asked, silent, n, kept int
		want                   v1alpha1.PeakBlindSpotReason
	}{
		{"nothing yet", 0, 0, 21, 0, ""},
		{"the last queries", maxQueries - 21, 0, 21, 0, ""},
		{"one too many", maxQueries - 20, 0, 21, 0, v1alpha1.PeakBlindAnswerCut},
		{"31 silent", 31, 31, 21, 0, ""},
		{"32", 32, 32, 21, 0, v1alpha1.PeakBlindConnectorNotReady},
		{"all but one kept", 0, 0, 21, maxKept - 1, ""},
		{"no more", 0, 0, 21, maxKept, v1alpha1.PeakBlindAnswerCut},
	} {
		m := &meters{asked: tc.asked, silent: tc.silent, last: v1alpha1.PeakBlindConnectorNotReady}
		if got := m.spent("shop", tc.n, tc.kept); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	// A namespace's own: 8 failures and it is asked no more, the others are.
	m := &meters{mute: map[string]failures{"shop": {8, v1alpha1.PeakBlindAnswerCut}, "pay": {7, v1alpha1.PeakBlindAnswerCut}}, silent: 15}
	for namespace, want := range map[string]v1alpha1.PeakBlindSpotReason{"shop": v1alpha1.PeakBlindAnswerCut, "pay": "", "web": ""} {
		if got := m.spent(namespace, 21, 0); got != want {
			t.Errorf("%s: %q, want %q", namespace, got, want)
		}
	}
	// The widest review: four peaks, 64 namespaces, each taking the most
	// queries there are.
	for _, r := range []reading{baselines, replayed} {
		if most := 4 * 64 * (2*maxSlices + len(r.feeds) - 1); most > maxQueries {
			t.Errorf("the widest review asks %d queries, past %d", most, maxQueries)
		}
	}
}
