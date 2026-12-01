// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kubeview

import (
	"strings"
	"unicode"
)

// Printable drops the control characters, line breaks and tabs aside, of
// a text the cluster holds, before a terminal prints it: model text and
// names never reach the terminal raw.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
