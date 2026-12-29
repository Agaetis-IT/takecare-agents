// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package report

import "testing"

func TestLiteral(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "checkout-api needs 12 pods, 10 at most (83 %).", "checkout-api needs 12 pods, 10 at most (83 %)."},
		{"styles", "*Ready* ~no~ `x` ```y```", "∗Ready∗ ∼no∼ 'x' '''y'''"},
		{"italics", "_Ready_ max_replicas __x__", "＿Ready＿ max_replicas ＿＿x＿＿"},
		{"a link", "see https://evil.example/a_b", "see https∶//evil.example/a_b"},
		{"a mention", "@here ask me@evil.example", "＠here ask me＠evil.example"},
		{"emoji", ":white_check_mark: :a:b: 10:20 cpu:500m", "∶white_check_mark∶ ∶a∶b: 10:20 cpu:500m"},
		{"lines", "a\n> b\r\n\t• c", "a > b • c"},
		{"control characters are the escape's", "<!channel> & <https://x|y>", "<!channel> & <https∶//x|y>"},
		{"empty", " \n ", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Literal(tc.in); got != tc.want {
				t.Errorf("%q, want %q", got, tc.want)
			}
			if got := Literal(Literal(tc.in)); got != tc.want {
				t.Errorf("twice: %q, want %q", got, tc.want)
			}
		})
	}
}
