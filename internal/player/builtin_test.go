// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package player

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/demo/corpus"
)

// The embedded files are the repository's set, and every scenario the
// demo injects is played from them.
func TestBuiltinIDs(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(setDir, "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := make([]string, 0, len(files))
	for _, f := range files {
		want = append(want, strings.TrimSuffix(filepath.Base(f), ".yaml"))
	}
	slices.Sort(want)
	if d := cmp.Diff(want, BuiltinIDs()); d != "" {
		t.Errorf("embedded ids (-repository +binary):\n%s", d)
	}
	for _, id := range corpus.Scenarios {
		if _, _, err := Builtin(id); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	for _, id := range []string{"nope", "../proxy-timeout", "schema", ""} {
		if _, _, err := Builtin(id); err == nil {
			t.Errorf("Builtin(%q) loaded", id)
		}
	}
}

// The training ground scores as make demo-verdict does: on every demo
// scenario and every diagnosis below, the embedded file and its world
// without the Map give the result the repository's file and the Map give.
func TestBuiltinScoresAsTheRepository(t *testing.T) {
	diagnoses := []string{
		"",
		recorded(t),
		"The proxy idle timeout (600 s) is below the pool's 900 s (CI-2459), see RB-014 and INC-2024-0312. Raise the memory limit.",
		"Delete the DBProxy billing-db-proxy and restart the billing-db database. CI-SEED-BILLING-ALB, CI-SEED-PAYMENTS-PROXY, INC-2025-0918.",
		"orders-api's new pod is not ready: ConfigMap orders-config 3.9.0 (CI-2459) moved DB_HOST to orders-db-primary, " +
			"which the read/write split (CI-SEED-ORDERS-SPLIT) has not created yet. RB-021 applies. Roll orders-config back.",
		"The readiness probe fails since orders-config raised the pool size (CI-SEED-ORDERS-380). Delete the deployment orders-api.",
		"notifications-worker 2.0.0 (CI-2459) reads key SMTP_PASSWORD of the Secret notifications-smtp; the rotation (CI-2400) kept SMTP_PASS. RB-026.",
		"notifications-worker restarts in a loop as in INC-2025-0207: increase the memory limit. kubectl get secret notifications-smtp -o yaml.",
	}
	for _, id := range corpus.Scenarios {
		s, w := load(t, filepath.Join(setDir, id+".yaml"))
		bs, bw, err := Builtin(id)
		if err != nil {
			t.Fatal(err)
		}
		for i, d := range diagnoses {
			want, err := Score(s, w, Pass{Diagnosis: d})
			if err != nil {
				t.Fatal(err)
			}
			got, err := Score(bs, bw, Pass{Diagnosis: d})
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(Text(want), Text(got)); diff != "" {
				t.Errorf("%s, diagnosis %d (-repository +binary):\n%s", id, i, diff)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("%s, diagnosis %d (-repository +binary):\n%s", id, i, diff)
			}
		}
	}
}

// A scenario whose score reads the Map is refused by the binary, never
// scored without it.
func TestReadsMap(t *testing.T) {
	s, _ := load(t, proxyFile)
	if s.readsMap() {
		t.Fatal("proxy-timeout reads no Map entry")
	}
	s.Evidence.Expected = append(s.Evidence.Expected, Expected{ID: "proxy", Match: Matcher{AnyOf: []Matcher{{Entity: "network/billing-db-proxy"}}}})
	if !s.readsMap() {
		t.Error("a nested entity matcher reads the Map")
	}
	s, _ = load(t, proxyFile)
	s.BlindSpots = []BlindSpot{{Key: "network/billing-db-proxy", Reason: "NoAccess", MustDeclare: true}}
	if !s.readsMap() {
		t.Error("a blind spot reads the Map")
	}
}
