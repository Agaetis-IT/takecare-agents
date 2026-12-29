// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package report

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	// lookalikes replace what Slack reads as markup, a mention or a link
	// (docs.slack.dev, formatting message text) by a character that reads
	// the same. A bare URL becomes a link even where parsing is off.
	lookalikes = strings.NewReplacer("*", "∗", "`", "'", "~", "∼", "@", "＠", "://", "∶//")
	// emojiCode is a name between colons, which Slack shows as a picture.
	emojiCode = regexp.MustCompile(`:([\pL\pN_+'-]+):`)
)

// Literal makes a text that TakeCare did not write read as it was written,
// on one line, in mrkdwn and in plain text alike: no style, no link, no
// mention, no emoji. It does not escape &, < and >, which a plain text
// shows as they are: Escape does, on the whole line.
func Literal(s string) string {
	s = emojiCode.ReplaceAllString(lookalikes.Replace(strings.Join(strings.Fields(s), " ")), "∶$1∶")
	// Slack's italics open and close at a word's edge: snake_case stays.
	r := []rune(s)
	inWord := func(i int) bool {
		return i >= 0 && i < len(r) && (unicode.IsLetter(r[i]) || unicode.IsNumber(r[i]))
	}
	out := make([]rune, len(r))
	for i, c := range r {
		if c == '_' && (!inWord(i-1) || !inWord(i+1)) {
			c = '＿'
		}
		out[i] = c
	}
	return string(out)
}
