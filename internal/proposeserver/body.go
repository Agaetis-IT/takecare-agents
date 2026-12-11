// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package proposeserver

import (
	"strings"
	"unicode"
)

// A pull request's text is the server's (spec 12 §6.2 item 7, §6.5): the
// model's words never render as a live link, an image, HTML or a mention.

// prTitle is the title the commit and the pull request carry: an @ is
// replaced by the full-width at sign (U+FF20), which mentions no one, and < and
// > are dropped.
func prTitle(title string) string {
	return titleReplacer.Replace(title)
}

// fullWidthAt is U+FF20, spelled by its number so that the source holds
// no look-alike character.
var fullWidthAt = string(rune(0xff20))

var titleReplacer = strings.NewReplacer("@", fullWidthAt, "<", "", ">", "")

// prBody is the pull request's description: a fixed header naming the
// repository, the branch and the files, the model's text verbatim in a
// fenced code block, then the footer, outside the fence. GitHub and GitLab
// render no HTML, no image and no link, and process no mention and no
// GitLab quick action, inside a code block.
func prBody(repository, branch string, files []File, text string) string {
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	list := strings.Join(paths, "\n")
	var b strings.Builder
	// The repository and the branch match the server's patterns: no
	// backtick, so an inline code span holds them.
	b.WriteString("The TakeCare Mécano proposes this change to `" + repository + "`, on the branch `" + branch + "`.\n\n")
	b.WriteString("Files changed:\n\n")
	writeFenced(&b, list)
	b.WriteString("\nThe Mécano's description, as it wrote it:\n\n")
	writeFenced(&b, text)
	b.WriteString("\n---\n" + Footer)
	return b.String()
}

// writeFenced writes text in a fenced code block whose fence is longer
// than any run of backticks in it, so that no line of text closes it
// (CommonMark, "Fenced code blocks").
func writeFenced(b *strings.Builder, text string) {
	fence := strings.Repeat("`", max(3, longestRun(text, '`')+1))
	b.WriteString(fence + "text\n")
	if text != "" {
		b.WriteString(text)
		if !strings.HasSuffix(text, "\n") {
			b.WriteString("\n")
		}
	}
	b.WriteString(fence + "\n")
}

// slashLine reports whether a line of text starts with a slash, after
// optional white space. The fence already keeps a quick action from
// running on a forge that parses CommonMark; a forge that finds its quick
// actions with a line pattern would still see this line, so the body is
// refused instead.
func slashLine(text string) bool {
	for line := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "/") {
			return true
		}
	}
	return false
}

// longestRun is the length of the longest run of c in s.
func longestRun(s string, c byte) int {
	longest, run := 0, 0
	for i := range len(s) {
		if s[i] != c {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return longest
}
