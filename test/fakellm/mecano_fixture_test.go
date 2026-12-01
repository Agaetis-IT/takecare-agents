// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakellm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mecano"
)

// toolPodsList is the kubernetes add-on's list of pods.
const toolPodsList = "pods_list"

// mecanoTools are the tools the demo Mécano's agent is offered in the
// e2e (charts/takecare/templates/demo/mecano.yaml, patched by
// hack/e2e.sh): the code connector's four, file_get listed in
// contentTools; the kubernetes connector's read tools that are not
// content (pods_log is; the add-on disables the node and project tools);
// ask_user, which kagent gives every agent; and, with repositories,
// propose_change.
var mecanoTools = []string{
	"file_get", "files_list", "manifests_index", "repositories_list",
	"events_list", "namespaces_list", "pods_get", toolPodsList, "pods_list_in_namespace", "pods_top", "resources_get", "resources_list",
	"ask_user",
}

// The hand-written e2e fixture of the Mécano's maintenances (spec 12
// §17): its fingerprints are the Mécano's calls at Practitioner with and
// without the propose route, the first call opens the plan on the three
// repositories, and both answers are read by the Mécano's own parser,
// the first keeping the GitHub and GitLab pull requests on the fake
// forge, the second the same findings with none. The fixture holds the
// model's side only: the propose_change results are the propose server's
// on the fake forge in the e2e, written here as it returns them, and a
// pull request the answer names that no result carries is dropped.
func TestMecanoMaintenanceFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "e2e", "mecano-maintenance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f Fixtures
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Source != "hand-written" || len(f.Exchanges) != 3 {
		t.Fatalf("source %q, %d exchanges: want hand-written, 3", f.Source, len(f.Exchanges))
	}
	req := func(propose bool, roles ...string) Fingerprint {
		r := Request{Model: "e2e-doc"}
		for _, role := range roles {
			m := Message{Role: role}
			if role == "assistant" {
				for range 3 {
					var c ToolCall
					c.Function.Name = mecano.ProposeTool
					m.ToolCalls = append(m.ToolCalls, c)
				}
			}
			r.Messages = append(r.Messages, m)
		}
		names := mecanoTools
		if propose {
			names = append(append([]string{}, names...), mecano.ProposeTool)
		}
		for _, n := range names {
			var tool Tool
			tool.Function.Name = n
			r.Tools = append(r.Tools, tool)
		}
		return Of(&r)
	}
	for i, want := range []Fingerprint{
		req(true, "system", "user"),
		req(true, "system", "user", "assistant", "tool", "tool", "tool"),
		req(false, "system", "user"),
	} {
		if got := f.Exchanges[i].Fingerprint.Key(); got != want.Key() {
			t.Errorf("exchange %d: fingerprint %s, want %s", i+1, got, want.Key())
		}
	}
	const forge, branch = "https://takecare-fake-forge.takecare-system.svc", "takecare/mecano/e2e-maintenance"
	facts := mecano.Facts{
		Inventory: v1alpha1.MaintenanceInventory{
			Components: []v1alpha1.InventoryComponent{{Key: "ghcr.io/agaetis-it/takecare-agents-demo-app", Live: "local-0123abcd", Declared: "0.5.0", Drift: v1alpha1.DriftVersion}},
			APIs:       []v1alpha1.DeprecatedAPIUse{{APIVersion: "autoscaling/v2beta2", Kind: "HorizontalPodAutoscaler", Namespace: "demo-apps", Name: "billing-api", RemovedIn: "1.26", Replacement: "autoscaling/v2"}},
		},
		Repositories: []v1alpha1.ProposeRepository{
			{Forge: "github", APIURL: forge + "/api/v3", Repository: "takecare-demo/platform"},
			{Forge: "gitlab", APIURL: forge + "/api/v4", Repository: "takecare-demo/infra/platform"},
			{Forge: "github", APIURL: forge + "/api/v3", Repository: "takecare-demo/sandbox"},
		},
		Branch: branch,
	}
	// What the propose server returns in the e2e for the first exchange's
	// three calls: the GitHub and GitLab pull requests on the fake forge,
	// and a refusal for the unprotected sandbox.
	github := forge + "/takecare-demo/platform/pull/1"
	gitlab := forge + "/takecare-demo/infra/platform/-/merge_requests/1"
	result := func(repo, url string) engine.ToolCall {
		return engine.ToolCall{Name: mecano.ProposeTool, Text: `{"repository":"` + repo + `","url":"` + url + `","branch":"` + branch + `"}`}
	}
	refused := engine.ToolCall{Name: mecano.ProposeTool, IsError: true, Text: "refused: takecare-demo/sandbox"}
	answer := func(i int) mecano.Answer {
		t.Helper()
		var resp struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(f.Exchanges[i].Response, &resp); err != nil {
			t.Fatal(err)
		}
		a, err := mecano.Parse(resp.Choices[0].Message.Content)
		if err != nil {
			t.Fatalf("exchange %d: %v", i+1, err)
		}
		return a
	}
	for _, tc := range []struct {
		name     string
		exchange int
		calls    []engine.ToolCall
		want     []string // the pull requests kept, by URL
		dropped  []string // the repositories dropped as not returned
	}{
		{"both returned", 1, []engine.ToolCall{result("takecare-demo/platform", github), result("takecare-demo/infra/platform", gitlab), refused}, []string{github, gitlab}, nil},
		{"one not returned", 1, []engine.ToolCall{result("takecare-demo/platform", github), refused}, []string{github}, []string{"takecare-demo/infra/platform"}},
		{"another number returned", 1, []engine.ToolCall{result("takecare-demo/platform", forge+"/takecare-demo/platform/pull/2"), result("takecare-demo/infra/platform", gitlab)}, []string{gitlab}, []string{"takecare-demo/platform"}},
		{"no propose route", 2, nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts := facts
			facts.Returned = mecano.ReturnedURLs(tc.calls, "")
			rec := mecano.Record(answer(tc.exchange), v1alpha1.LevelPractitioner, facts)
			if len(rec.Findings) != 2 || rec.Plan == nil || len(rec.Plan.Steps) != 2 {
				t.Fatalf("exchange %d: findings %+v, plan %+v; want 2 findings, 2 steps", tc.exchange+1, rec.Findings, rec.Plan)
			}
			var got []string
			for _, pr := range rec.Plan.PullRequests {
				got = append(got, pr.URL)
			}
			var dropped []string
			for _, b := range rec.BlindSpots {
				if b.Reason != mecano.UnreturnedPR {
					t.Errorf("exchange %d: blind spot %+v, want only %q ones", tc.exchange+1, b, mecano.UnreturnedPR)
				}
				dropped = append(dropped, b.Ref)
			}
			if !slices.Equal(got, tc.want) || !slices.Equal(dropped, tc.dropped) || int(rec.Counts.PullRequests) != len(tc.want) {
				t.Errorf("exchange %d: pull requests %v (count %d), dropped %v; want %v, dropped %v", tc.exchange+1, got, rec.Counts.PullRequests, dropped, tc.want, tc.dropped)
			}
		})
	}
}
