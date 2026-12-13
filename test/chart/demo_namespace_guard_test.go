// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"strings"
	"testing"
)

// The demo's app namespace is never the release namespace: there, the
// policy on the operator's Deployments would refuse the demo's workloads.
func TestDemoAppNamespaceIsNotTheRelease(t *testing.T) {
	out, err := helmTemplate(t, releaseName, releaseNamespace, append(profileArgs(profileDemo), flagSet, "demo.appNamespace="+releaseNamespace)...).CombinedOutput()
	if want := "demo.appNamespace must not be the release namespace"; err == nil || !strings.Contains(string(out), want) {
		t.Errorf("err %v, output does not say %q:\n%s", err, want, out)
	}
}
