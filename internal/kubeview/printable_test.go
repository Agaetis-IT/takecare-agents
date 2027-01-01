// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kubeview

import (
	"slices"
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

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

// No character that reads as a double quote is left, and nothing else
// changes.
func TestUnquoted(t *testing.T) {
	const quotes = "\"“”„‟❝❞❠〝〞〟＂″‶ʺˮ"
	for _, q := range quotes {
		if got := Unquoted("a" + string(q) + "b"); got != "a'b" {
			t.Errorf("%U: %q", q, got)
		}
	}
	if plain := "l'été « 10 % » – 日本"; Unquoted(plain) != plain {
		t.Errorf("%q", Unquoted(plain))
	}
}

// A one-line field keeps one line: a value cannot forge a row or a cell.
func TestLine(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"line breaks and tabs become spaces", "a\nb\r\nc\td\u2028e\u0085f\u2029g", "a b c d e f g"},
		{"a run of spaces is one, whatever hides in it", "a" + strings.Repeat(" ", 200) + "\x1b \u200b\u00a0\u3000Verdict forged", "a Verdict forged"},
		{"color, hyperlink and clipboard sequences", "\x1b[31mred\x1b[0m \x1b]8;;https://x.example\x1b\\link\x1b]8;;\x1b\\ \x1b]52;c;aGk=\x07", "[31mred[0m ]8;;https://x.example\\link]8;;\\ ]52;c;aGk="},
		{"C1 introducer and bidi override", "a\u009b2Jb \u202Eevil", "a2Jb evil"},
		{"plain text untouched", "Ready True (Available): é → ü", "Ready True (Available): é → ü"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Line(tc.in); got != tc.want {
				t.Errorf("Line(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// A verdict says on how many workloads of its peak the baseline was held
// back, in a few words whatever their number (spec 19 §3.2).
func TestHeldBack(t *testing.T) {
	note := func(peak v1alpha1.PeakName, why v1alpha1.PeakNoteReason, n int) []v1alpha1.PeakNote {
		return slices.Repeat([]v1alpha1.PeakNote{{Peak: peak, Reason: why}}, n)
	}
	for _, tc := range []struct {
		name    string
		notes   []v1alpha1.PeakNote
		omitted int32
		want    string
	}{
		{"none", nil, 0, ""},
		{"another peak's, another note", slices.Concat(note("spring", v1alpha1.NoteBaselineSaturated, 2), note("winter", v1alpha1.NoteProjectionByReplicas, 1)), 0, ""},
		{"one", note("winter", v1alpha1.NoteBaselineSaturated, 1), 0, " (lower bound: BaselineSaturated on 1 workload)"},
		{"as many as a review lists", note("winter", v1alpha1.NoteBaselineSaturated, 100), 7, " (lower bound: BaselineSaturated on at least 100 workloads)"},
	} {
		st := v1alpha1.TakeCarePeakReviewStatus{Notes: tc.notes, Counts: &v1alpha1.PeakReviewCounts{NotesOmitted: tc.omitted}}
		if got := HeldBack(&st, "winter"); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
