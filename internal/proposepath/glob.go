// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package proposepath turns a repository's allowed paths into one anchored
// RE2 expression, the same text for the propose server (Go regexp) and the
// propose route's rule (CEL matches), so the two layers cannot read a glob
// differently.
package proposepath

import (
	"regexp"
	"strings"
)

// Regexp is the anchored expression a path must match: one alternative
// per glob. Paths are compared as given (Git paths are case-sensitive);
// the built-in refusals are case-insensitive on their own.
func Regexp(globs []string) string {
	alts := make([]string, 0, len(globs))
	for _, g := range globs {
		alts = append(alts, glob(g))
	}
	return "^(?:" + strings.Join(alts, "|") + ")$"
}

// glob: `**` as a whole segment is zero or more segments, `*` is any run
// of characters but `/` within one segment; everything else is literal.
func glob(g string) string {
	segs := strings.Split(g, "/")
	var b strings.Builder
	for i, s := range segs {
		last := i == len(segs)-1
		if s == "**" {
			if last {
				b.WriteString(`[^/]+(?:/[^/]+)*`) // one or more segments: a file
			} else {
				b.WriteString(`(?:[^/]+/)*`)
			}
			continue
		}
		parts := strings.Split(s, "*")
		for j, p := range parts {
			if j > 0 {
				b.WriteString(`[^/]*`)
			}
			b.WriteString(regexp.QuoteMeta(p))
		}
		if !last {
			b.WriteString("/")
		}
	}
	return b.String()
}
