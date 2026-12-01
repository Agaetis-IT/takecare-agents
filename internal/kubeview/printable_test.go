// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kubeview

import "testing"

// The screens print what the cluster holds without its control and
// format characters.
func TestPrintable(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"C0, line breaks and tabs kept", "a\x1b]0;title\x07b\n\tc\r", "a]0;titleb\n\tc"},
		// U+009B is the C1 control sequence introducer, ESC [ in one rune.
		{"C1", "a\u009b31mb\u0085c\u0080\u009f", "a31mbc"},
		{"bidi override and isolates", "admin\u202Enimda\u202C \u2066x\u2069 \u200Fy\u200E", "adminnimda x y"},
		{"other format characters", "z\u200Bw\u00ADs\uFEFFb\u2060", "zwsb"},
		{"plain text untouched", "é → ü · 日本 🙂", "é → ü · 日本 🙂"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Printable(tc.in); got != tc.want {
				t.Errorf("Printable(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
