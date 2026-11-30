// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package takecaredoc

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// A person's pause on the role (ADR 0023): its Paused condition, its
// status.pause and its events through a pause, ignored values and an end;
// the operator, under its own Roles, never writes the annotation.
func TestPauseCycle(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.doc(t, "paused", nil)
	testenv.PauseCycle(t, f.c, f.clock, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareDoc), client.ObjectKey{Namespace: ns, Name: "paused"})
}
