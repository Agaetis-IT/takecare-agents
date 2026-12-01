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
