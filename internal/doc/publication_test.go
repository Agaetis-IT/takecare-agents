// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package doc

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/report"
)

func completed(level v1alpha1.Level) *v1alpha1.TakeCareInvestigation {
	created := time.Date(2026, 10, 16, 3, 0, 12, 0, time.UTC)
	started := metav1.NewTime(created.Add(time.Second))
	inv := investigation()
	inv.CreationTimestamp = metav1.NewTime(created)
	inv.Spec.Level = level
	inv.Status.StartedAt = &started
	inv.Status.TraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	inv.Status.Diagnosis = "Observed: billing-api pod log, 504 from db-proxy at 03:00:05.\nRoot cause: the proxy's idle timeout is shorter than the pool's.\nAction: the platform team aligns the proxy's idle timeout with the pool's."
	inv.Status.Usage = &v1alpha1.Usage{ModelCalls: 7, InputTokens: 41250, CachedInputTokens: 30200, OutputTokens: 1310, EstimatedCost: "0.0075 USD"}
	return inv
}

func TestPublication(t *testing.T) {
	now := time.Date(2026, 10, 16, 3, 0, 51, 0, time.UTC)
	practitioner := completed(v1alpha1.LevelPractitioner)
	practitioner.Status.Diagnosis += "\nConfidence: high — the proxy's setting and the 504 were both read."
	practitioner.Status.Confidence = v1alpha1.ConfidenceHigh
	apprentice := completed(v1alpha1.LevelApprentice)
	apprentice.Status.Confidence = v1alpha1.ConfidenceUnstated
	grouped := completed(v1alpha1.LevelPractitioner)
	grouped.Status.Alerts = []v1alpha1.GroupedAlert{
		{Name: podNotReady, Fingerprint: "before", FiredAt: metav1.NewTime(now.Add(-50 * time.Second))},
		{Name: podCrashLooping, Fingerprint: "after", FiredAt: metav1.NewTime(now.Add(-10 * time.Second))},
	}
	grouped.Status.Usage.Approximate = true
	grouped.Status.Degraded = &v1alpha1.Degradation{Connectors: []string{"prometheus"}}
	grouped.Status.Confidence, grouped.Status.ConfidenceCapped = v1alpha1.ConfidenceMedium, true
	noUsage := completed(v1alpha1.LevelPractitioner)
	noUsage.Status.Usage = nil
	markdown := completed(v1alpha1.LevelPractitioner)
	markdown.Status.Diagnosis = markdownDiagnosis
	for name, tc := range map[string]struct {
		inv      *v1alpha1.TakeCareInvestigation
		reason   string
		sent     map[string]bool
		nickname string
	}{
		"publication-practitioner": {inv: practitioner},
		"publication-apprentice":   {inv: apprentice},
		"publication-grouped":      {inv: grouped, sent: map[string]bool{"before": true}},
		"publication-no-usage":     {inv: noUsage, reason: "Prometheus at http://prometheus is unreachable"},
		"publication-markdown":     {inv: markdown},
		"publication-nickname":     {inv: completed(v1alpha1.LevelPractitioner), nickname: "Rescue One"},
	} {
		t.Run(name, func(t *testing.T) {
			p := NewPublication(tc.inv, now, tc.reason, tc.sent)
			p.Nickname = tc.nickname
			blocks, err := json.MarshalIndent(p.Blocks(), "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			golden.Assert(t, name+".json", append(blocks, '\n'))
			golden.Assert(t, name+".txt", []byte(p.Text()))
		})
	}
}

// markdownDiagnosis is a diagnosis a model wrote in Markdown, as published
// to a real Slack with v0.1.0-rc.1 (shortened).
const markdownDiagnosis = `### Observations
1. In the logs of Pod billing-api-587f5c97c4-9cvzt, the application repeatedly logs **WARN db connection reset by peer**, retrying.
2. Deployment billing-api defines DB_POOL_IDLE_TIMEOUT_SECONDS as 900, whereas DBProxy billing-db-proxy configures idleClientTimeout: 600.

### Ruled-out leads
- Application memory saturation: heap at 212 MB of 512 MB, 0 OOMKills (RB-014).

### Root cause
The pool idle timeout (900 s) exceeds the DBProxy idleClientTimeout (600 s) -> disconnections on idle connections (RB-014).

### Recommended action
The billing team sets DB_POOL_IDLE_TIMEOUT_SECONDS to a value < 600 seconds.`

// The section is cut after the conversion, never inside an escape.
func TestBlocksCutAfterConversion(t *testing.T) {
	p := Publication{Diagnosis: strings.Repeat("a", 2995) + "<<<"}
	section := p.Blocks()[1].(map[string]any)[keyText].(map[string]any)[keyText]
	if want := strings.Repeat("a", 2995) + "…"; section != want {
		t.Errorf("section ends with %q, want the a's and an ellipsis", section.(string)[2990:])
	}
}

// A resumed run does not know which alerts its message carried: those that
// fired after the run started are named.
func TestPublicationLaterAlertsWithoutTheSentSet(t *testing.T) {
	inv := completed(v1alpha1.LevelPractitioner)
	inv.Status.Alerts = []v1alpha1.GroupedAlert{
		{Name: podNotReady, FiredAt: metav1.NewTime(inv.Status.StartedAt.Add(-time.Second))},
		{Name: podCrashLooping, FiredAt: metav1.NewTime(inv.Status.StartedAt.Add(time.Second))},
	}
	if got := NewPublication(inv, time.Now(), "", nil).Later; len(got) != 1 || got[0] != podCrashLooping {
		t.Errorf("later = %v", got)
	}
}

func TestDestination(t *testing.T) {
	d := &v1alpha1.TakeCareDoc{}
	d.Spec.Report = v1alpha1.ReportDestinations{Apprentice: "review", Practitioner: onCall}
	noApprentice := &v1alpha1.TakeCareDoc{}
	noApprentice.Spec.Report = v1alpha1.ReportDestinations{Practitioner: onCall}
	for _, tc := range []struct {
		name   string
		doc    *v1alpha1.TakeCareDoc
		level  v1alpha1.Level
		silent bool
		want   string
		ok     bool
	}{
		{"Apprentice to review", d, v1alpha1.LevelApprentice, false, "review", true},
		{"Apprentice without an Apprentice destination: status only, never on-call", noApprentice, v1alpha1.LevelApprentice, false, "", false},
		{"Practitioner to on-call", d, v1alpha1.LevelPractitioner, false, onCall, true},
		{"Expert as Practitioner", d, v1alpha1.LevelExpert, false, onCall, true},
		{"silent: nowhere", d, v1alpha1.LevelPractitioner, true, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := investigation()
			inv.Spec.Level, inv.Spec.Silent = tc.level, tc.silent
			got, ok := Destination(tc.doc, inv)
			if got != tc.want || ok != tc.ok {
				t.Errorf("Destination = %q, %t", got, ok)
			}
		})
	}
}

// An alert's name comes from Alertmanager, the diagnosis from the model:
// in mrkdwn their markup is escaped, in the blocks and in the
// notification text, which Slack reads as mrkdwn too, and every mrkdwn
// text is verbatim, so that Slack makes no mention or link of them
// (docs.slack.dev, text object).
func TestBlocksNamesCannotInject(t *testing.T) {
	p := Publication{Alert: "a", Service: "b", Diagnosis: "ok @here <!here> & <https://evil.example|see>", Later: []string{"<!channel> & <https://x.example|go>"}}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p.Blocks()); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if strings.Contains(got, "<!channel>") || !strings.Contains(got, `&lt;!channel&gt; &amp; &lt;https://x.example|go&gt;`) {
		t.Errorf("the alert's name is not escaped: %s", got)
	}
	if n, v := strings.Count(got, `"type":"mrkdwn"`), strings.Count(got, `"verbatim":true`); n == 0 || n != v {
		t.Errorf("%d mrkdwn texts, %d verbatim", n, v)
	}
	text := p.Text()
	if rest := strings.NewReplacer("&amp;", "", "&lt;", "", "&gt;", "").Replace(text); strings.ContainsAny(rest, "&<>") {
		t.Errorf("the text holds markup:\n%s", text)
	}
	for _, want := range []string{"&lt;!here&gt; &amp; &lt;https://evil.example|see&gt;", "&lt;!channel&gt; &amp; &lt;https://x.example|go&gt;"} {
		if !strings.Contains(text, want) {
			t.Errorf("the text lacks %q:\n%s", want, text)
		}
	}
}

// The nickname signs the header, "nickname · Doc" (concept C21): as typed
// in the plain_text header, which Slack does not parse, and escaped in the
// notification text, which Slack reads as mrkdwn.
func TestPublicationNickname(t *testing.T) {
	p := Publication{Nickname: "<!here> & co", Alert: "a", Service: "b", Diagnosis: "ok"}
	header := p.Blocks()[0].(map[string]any)[keyText].(map[string]any)
	if got, want := header[keyType], "plain_text"; got != want {
		t.Errorf("header type %v, want %s", got, want)
	}
	if got, want := header[keyText], "<!here> & co · Doc · a on b"; got != want {
		t.Errorf("header %q, want %q", got, want)
	}
	if first, want := firstLine(p.Text()), "&lt;!here&gt; &amp; co · Doc · a on b"; first != want {
		t.Errorf("text's first line %q, want %q", first, want)
	}
}

// The header fits Block Kit's 150 characters with the longest nickname
// and a long alert, else Slack refuses the post (invalid_blocks) and the
// diagnosis is never posted; the notification text escapes the whole
// header line, the alert's labels as much as the nickname, after the cut,
// so that the cut never lands inside an entity.
func TestPublicationHeader(t *testing.T) {
	long := Publication{Nickname: strings.Repeat("&", 32), Alert: "KubePodCrashLooping<!channel>" + strings.Repeat("a", 120), Service: "payments", Diagnosis: "ok"}
	header := headerText(t, long.Blocks())
	if n := utf8.RuneCountInString(header); n > 150 || !strings.HasSuffix(header, "…") {
		t.Errorf("header of %d characters, want at most 150 and cut: %q", n, header)
	}
	first := firstLine(long.Text())
	if first != report.Escape(header) {
		t.Errorf("text's first line %q, want the header escaped", first)
	}
	if rest := strings.NewReplacer("&amp;", "", "&lt;", "", "&gt;", "").Replace(first); strings.ContainsAny(rest, "&<>") {
		t.Errorf("text's first line has a cut entity or markup: %q", first)
	}

	labels := Publication{Alert: "Disk<!channel>", Service: "pay<@U123>", Diagnosis: "ok"}
	if got, want := firstLine(labels.Text()), "Doc · Disk&lt;!channel&gt; on pay&lt;@U123&gt;"; got != want {
		t.Errorf("text's first line %q, want %q", got, want)
	}
	if got, want := headerText(t, labels.Blocks()), "Doc · Disk<!channel> on pay<@U123>"; got != want {
		t.Errorf("header %q, want %q", got, want)
	}

	// A nickname of spaces only counts as none.
	spaces := Publication{Nickname: "   ", Alert: "a", Service: "b", Diagnosis: "ok"}
	if got, want := headerText(t, spaces.Blocks()), "Doc · a on b"; got != want {
		t.Errorf("spaces only: header %q, want %q", got, want)
	}
}

func headerText(t *testing.T, blocks []any) string {
	t.Helper()
	h, ok := blocks[0].(map[string]any)[keyText].(map[string]any)[keyText].(string)
	if !ok {
		t.Fatalf("first block %v has no header text", blocks[0])
	}
	return h
}

// firstLine is a text's first line, its header.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
