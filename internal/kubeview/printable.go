// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kubeview

import (
	"strings"
	"unicode"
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

// Line is Printable for a text shown on one line, a table cell or a field
// after a label: its line breaks and tabs become spaces, so that a value
// cannot draw a row or a column of its own.
func Line(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == '\v' || r == '\f' || r == '\u0085' || r == ' ' || r == ' ':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
}
