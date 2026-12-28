// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"testing"

	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
)

func TestCollectAcceptance(t *testing.T) {
	collecttest.RunAll(t, "testdata/cases")
}
