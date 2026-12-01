// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kubeview

import "testing"

// The screens print what the cluster holds without its control characters.
func TestPrintable(t *testing.T) {
	if got := Printable("a\x1b]0;title\x07b\n\tc\r"); got != "a]0;titleb\n\tc" {
		t.Errorf("Printable: %q", got)
	}
}
