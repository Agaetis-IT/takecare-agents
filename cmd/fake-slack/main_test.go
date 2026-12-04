// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

// The Rope stub's TLS needs both its certificate and its key: one alone
// is refused before anything listens.
func TestRopeTLSFlagsGoTogether(t *testing.T) {
	for _, flag := range []string{"--rope-tls-cert=/tls/tls.crt", "--rope-tls-key=/tls/tls.key"} {
		err := run([]string{"--rope-jwks-file=/jwks/jwks.json", "--listen=127.0.0.1:0", flag})
		if err == nil || !strings.Contains(err.Error(), "go together") {
			t.Errorf("%s alone: %v", flag, err)
		}
	}
}
