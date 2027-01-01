// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kubeview

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Printable drops, before a terminal prints a text the cluster holds, its
// control characters (C0 and C1), line breaks and tabs aside, and its
// format characters (Unicode category Cf: the bidirectional overrides and
// isolates, zero-width characters, soft hyphens), which can make a
// terminal show another text than the one held: model text and names
// never reach the terminal raw.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

// doubleQuotes are the double quotes and what reads as one: the curly, low
// and reversed ones, the ornaments, the primes, the full-width one.
var doubleQuotes = strings.NewReplacer(`"`, "'", "“", "'", "”", "'", "„", "'", "‟", "'", "❝", "'", "❞", "'", "❠", "'",
	"〝", "'", "〞", "'", "〟", "'", "＂", "'", "″", "'", "‶", "'", "ʺ", "'", "ˮ", "'")

// Unquoted makes a text's double quotes single ones: shown in double
// quotes, it cannot seem to close them.
func Unquoted(s string) string { return doubleQuotes.Replace(s) }

// Line is Printable for a text shown on one line, a table cell or a field
// after a label: each run of its spaces, line breaks and tabs becomes one
// space, so that a value cannot draw a row or a column of its own, nor push
// the rest of itself to the next line of the screen.
func Line(s string) string {
	spaced := false
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r): // the line and paragraph separators too
			if spaced {
				return -1
			}
			spaced = true
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		spaced = false
		return r
	}, s)
}

// HeldBack says, beside a peak's verdict, on how many workloads the baseline
// was held back: the need projected from it is then a lower bound (spec 19
// §3.2). Empty when there is none.
func HeldBack(st *v1alpha1.TakeCarePeakReviewStatus, peak v1alpha1.PeakName) string {
	n := 0
	for _, note := range st.Notes {
		if note.Reason == v1alpha1.NoteBaselineSaturated && note.Peak == peak {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	count := fmt.Sprintf("%d workload", n)
	if n > 1 {
		count += "s"
	}
	if st.Counts != nil && st.Counts.NotesOmitted > 0 {
		count = "at least " + count
	}
	return fmt.Sprintf(" (lower bound: %s on %s)", v1alpha1.NoteBaselineSaturated, count)
}
