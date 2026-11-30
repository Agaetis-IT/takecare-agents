// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/report"
)

const (
	idRemoved = "RemovedAPI/batch/v1beta1/CronJob"
	idDrift   = "Drift/" + demoApp
	idCert    = "Certificate/demo-apps/billing-tls"
)

// completedMaintenance is a maintenance of the demo, as the runner records
// it at Practitioner.
func completedMaintenance() *v1alpha1.TakeCareMaintenance {
	mt := &v1alpha1.TakeCareMaintenance{Name: maintenanceName, Namespace: operatorNS}
	mt.Spec.MecanoRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareMecano, Name: Kind}
	mt.Spec.Trigger = v1alpha1.MaintenanceTriggerSchedule
	mt.Status.Phase = v1alpha1.RunCompleted
	mt.Status.Findings = []v1alpha1.MaintenanceFinding{
		{ID: idCert, Kind: v1alpha1.FindingCertificate, Component: "demo-apps/billing-tls", Text: "Expires in 9 days; renewal not seen.", Severity: v1alpha1.SeveritySoon},
		{ID: idDrift, Kind: v1alpha1.FindingDrift, Component: demoApp, Text: "Runs 0.2.0,\nGit declares 0.3.0.", Severity: v1alpha1.SeverityLater},
		{ID: idRemoved, Kind: v1alpha1.FindingRemovedAPI, Text: "batch/v1beta1 CronJob nightly-export is removed in 1.25: move it to batch/v1.", Severity: v1alpha1.SeverityNow},
	}
	mt.Status.Plan = &v1alpha1.MaintenancePlan{
		Steps: []v1alpha1.PlanStep{
			{ID: "1", Text: "Move nightly-export to batch/v1 in Git.", Findings: []string{idRemoved}, Class: v1alpha1.ActionReversible},
			{ID: "2", Text: "Upgrade the demo app to 0.3.0.", Findings: []string{idDrift}, Class: v1alpha1.ActionDisruptive},
		},
		Tested:       v1alpha1.PlanNotTested,
		PullRequests: []v1alpha1.PullRequestRef{{Repository: repo, URL: prURLOK, Branch: Branch(maintenanceName)}},
	}
	mt.Status.TraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	mt.Status.Usage = &v1alpha1.Usage{ModelCalls: 6, InputTokens: 48210, OutputTokens: 1904, EstimatedCost: "0.0318 USD"}
	return mt
}

// The maintenance's message per level and trigger (spec 12 §11, golden):
// Block Kit and the same content as text.
func TestPublicationGolden(t *testing.T) {
	apprentice := completedMaintenance()
	apprentice.Spec.MecanoRef.Name = "payments"
	apprentice.Status.Plan = nil
	apprentice.Status.Usage = nil
	onDemand := completedMaintenance()
	onDemand.Spec.Trigger = v1alpha1.MaintenanceTriggerOnDemand
	onDemand.Status.Plan.Tested, onDemand.Status.Plan.PullRequests = v1alpha1.PlanOnCopy, nil
	many := completedMaintenance()
	many.Status.Findings = nil
	for i := 1; i <= 14; i++ {
		sev := v1alpha1.SeverityLater
		if i%5 == 0 {
			sev = v1alpha1.SeverityNow
		}
		many.Status.Findings = append(many.Status.Findings, v1alpha1.MaintenanceFinding{
			ID: fmt.Sprintf("Behind/component-%02d", i), Kind: v1alpha1.FindingBehind, Text: strings.Repeat("Behind its line. ", 28), Severity: sev,
		})
	}
	many.Status.FindingsOmitted = 2
	many.Status.Usage.Approximate = true
	empty := completedMaintenance()
	empty.Status.Findings, empty.Status.Plan.Steps, empty.Status.Plan.PullRequests = nil, nil, nil
	for name, tc := range map[string]struct {
		mt       *v1alpha1.TakeCareMaintenance
		level    v1alpha1.Level
		added    []string
		reason   string
		nickname string
	}{
		"publication-practitioner": {mt: completedMaintenance(), level: v1alpha1.LevelPractitioner, added: []string{idRemoved}},
		"publication-apprentice":   {mt: apprentice, level: v1alpha1.LevelApprentice, reason: "the platform declares no Prometheus (observability.metrics.prometheusURL)"},
		"publication-ondemand":     {mt: onDemand, level: v1alpha1.LevelPractitioner},
		"publication-many":         {mt: many, level: v1alpha1.LevelPractitioner, added: []string{"Behind/component-05", "Behind/component-13"}},
		"publication-empty":        {mt: empty, level: v1alpha1.LevelPractitioner},
		"publication-nickname":     {mt: completedMaintenance(), level: v1alpha1.LevelPractitioner, added: []string{idRemoved}, nickname: "Rescue One"},
	} {
		t.Run(name, func(t *testing.T) {
			p := NewPublication(tc.mt, tc.level, tc.added, tc.reason)
			p.Nickname = tc.nickname
			m := p.Message()
			blocks, err := json.MarshalIndent(m.Blocks, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			golden.Assert(t, name+".json", append(blocks, '\n'))
			golden.Assert(t, name+".txt", []byte(m.Text))
		})
	}
}

// At Apprentice the message holds neither the plan nor a pull request,
// even when the record holds them (spec 12 §10).
func TestPublicationApprenticeHidesThePlan(t *testing.T) {
	m := NewPublication(completedMaintenance(), v1alpha1.LevelApprentice, nil, "").Message()
	for _, bad := range []string{"Plan", "pull request", prURLOK} {
		if strings.Contains(m.Text, bad) {
			t.Errorf("the Apprentice's message holds %q:\n%s", bad, m.Text)
		}
	}
	if !strings.Contains(m.Text, ApprenticeBanner) {
		t.Errorf("no banner:\n%s", m.Text)
	}
}

// The model's text and the names never become Slack markup: &, < and >
// are escaped, in the blocks and in the notification text, which Slack
// reads as mrkdwn too; every mrkdwn text is verbatim, every section is
// within Block Kit's bound; a pull request's link is markup only when
// nothing in it can close the link (docs.slack.dev).
func TestPublicationCannotInject(t *testing.T) {
	mt := completedMaintenance()
	mt.Status.Findings[0].Text = "<!channel> see <https://evil.example|here> & " + strings.Repeat("x", 5000)
	mt.Status.Findings[1].ID = "<@U123>"
	mt.Status.Plan.Steps[0].Text = "<!here>"
	mt.Status.Plan.PullRequests = append(mt.Status.Plan.PullRequests, v1alpha1.PullRequestRef{Repository: "team/other", URL: "https://forge.example/x|<!everyone>/pull/1"})
	m := NewPublication(mt, v1alpha1.LevelPractitioner, nil, "").Message()
	var raw strings.Builder
	enc := json.NewEncoder(&raw)
	enc.SetEscapeHTML(false) // the blocks as Slack reads them: < and > as is
	if err := enc.Encode(m.Blocks); err != nil {
		t.Fatal(err)
	}
	got := raw.String()
	for _, bad := range []string{"<!channel>", "<https://evil", "<@U123>", "<!here>", "<!everyone>"} {
		if strings.Contains(got, bad) {
			t.Errorf("the blocks hold %q as markup", bad)
		}
	}
	if !strings.Contains(got, "<"+prURLOK+"|"+repo+">") {
		t.Errorf("the listed pull request is not a link: %s", got)
	}
	if n, v := strings.Count(got, `"type":"mrkdwn"`), strings.Count(got, `"verbatim":true`); n == 0 || n != v {
		t.Errorf("%d mrkdwn texts, %d verbatim", n, v)
	}
	if rest := strings.NewReplacer("&amp;", "", "&lt;", "", "&gt;", "").Replace(m.Text); strings.ContainsAny(rest, "&<>") {
		t.Errorf("the text holds markup:\n%s", m.Text)
	}
	for _, want := range []string{"&lt;!channel&gt; see &lt;https://evil.example|here&gt; &amp;", "&lt;@U123&gt;", "&lt;!here&gt;", "|&lt;!everyone&gt;/pull/1"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("the text lacks %q:\n%s", want, m.Text)
		}
	}
	for _, b := range m.Blocks {
		if txt, ok := b.(map[string]any)["text"].(map[string]any); ok {
			if s := txt["text"].(string); len(s) > 3000 {
				t.Errorf("a %s block of %d bytes", b.(map[string]any)["type"], len(s))
			}
		}
	}
}

// The nickname takes the name's place in the header, "nickname · Mécano"
// (concept C21): as typed in the plain_text header, escaped in the
// notification text, which Slack reads as mrkdwn.
func TestPublicationNickname(t *testing.T) {
	const here = "<!here>"
	p := Publication{Mecano: mecanoName, Nickname: here, Scheduled: true}
	for _, tc := range []struct{ got, want string }{
		{p.header(), here + " · Mécano · scheduled maintenance"},
		{firstLine(p.Message().Text), "&lt;!here&gt; · Mécano · scheduled maintenance"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
	p.Nickname = ""
	if got, want := p.header(), "Mécano payments · scheduled maintenance"; got != want {
		t.Errorf("without a nickname: %q, want %q", got, want)
	}
}

// The header stays within 150 characters with the longest nickname, and
// the notification text escapes the header line after any cut, so that a
// cut never lands inside an entity. A nickname of spaces only counts as
// none.
func TestPublicationHeaderEscape(t *testing.T) {
	long := Publication{Mecano: mecanoName, Nickname: strings.Repeat("&", 32), Scheduled: true}
	h := long.header()
	if n := utf8.RuneCountInString(h); n > headerLimit {
		t.Errorf("header of %d characters, want at most %d: %q", n, headerLimit, h)
	}
	first := firstLine(long.Message().Text)
	if first != report.Escape(h) {
		t.Errorf("text's first line %q, want the header escaped", first)
	}
	if rest := strings.NewReplacer("&amp;", "", "&lt;", "", "&gt;", "").Replace(first); strings.ContainsAny(rest, "&<>") {
		t.Errorf("text's first line has a cut entity or markup: %q", first)
	}

	spaces := Publication{Mecano: mecanoName, Nickname: "   ", Scheduled: true}
	if got, want := spaces.header(), "Mécano payments · scheduled maintenance"; got != want {
		t.Errorf("spaces only: header %q, want %q", got, want)
	}
}

// The header is cut at Block Kit's 150 characters, an ellipsis last: a
// header of exactly 150 stays whole, one more is cut (docs.slack.dev,
// header block). A Mécano's name may be far longer than a nickname.
func TestPublicationHeaderCut(t *testing.T) {
	frame := utf8.RuneCountInString("Mécano  · scheduled maintenance") // the header without the name
	exact := Publication{Mecano: strings.Repeat("m", headerLimit-frame), Scheduled: true}
	if h := exact.header(); utf8.RuneCountInString(h) != headerLimit || strings.HasSuffix(h, "…") {
		t.Errorf("a header of exactly %d characters is changed: %d, %q", headerLimit, utf8.RuneCountInString(h), h)
	}
	long := Publication{Mecano: strings.Repeat("é", 253), Scheduled: true}
	h := long.header()
	if n := utf8.RuneCountInString(h); n != headerLimit || !strings.HasSuffix(h, "…") || !strings.HasPrefix(h, "Mécano ééé") {
		t.Errorf("header of %d characters, want %d and cut: %q", n, headerLimit, h)
	}
	if !utf8.ValidString(h) {
		t.Errorf("the cut splits a character: %q", h)
	}
	if first := firstLine(long.Message().Text); first != h {
		t.Errorf("text's first line %q, want the cut header", first)
	}
}

// firstLine is a text's first line, its header.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// Names of the hand-built publications.
const mecanoName = "payments"
