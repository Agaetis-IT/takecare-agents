// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A text another server wrote reaches a condition on one line, without
// control sequences, and bounded.
func TestExternal(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"control sequences dropped", "dial \x1b[2Jfailed\u009b0m\r\nnext line", "dial [2Jfailed0m  next line"},
		{"plain text untouched", `Post "https://mcp.example/mcp": connection refused`, `Post "https://mcp.example/mcp": connection refused`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := external(tc.in); got != tc.want {
				t.Errorf("external(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
	long := external(strings.Repeat("é", maxExternal))
	if len(long) > maxExternal+len("…") || !utf8.ValidString(long) || !strings.HasSuffix(long, "…") {
		t.Errorf("a long text: %d bytes, valid %v, %q…", len(long), utf8.ValidString(long), long[:16])
	}
}
