// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package listfile

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
)

func dg(n int) string { return fmt.Sprintf("sha256:%064x", n) }

// commented is a list a team wrote, with its comments.
var commented = `# The base camp's equipment list, reviewed by the platform team.
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareEquipmentList
metadata:
  name: main
spec:
  enforcement: Enforce # switched after the Audit window
  mcpServers:
    # The add-on the chart ships.
    - name: kubernetes
      addon: kubernetes
      toolsDigests:
        - ` + dg(1) + `
    - name: gone
      addon: gone # retired in November
      toolsDigests: ["` + dg(2) + `", "` + dg(3) + `"]
  instructions:
    - role: Doc
      digests: ["` + dg(9) + `"]
`

func proposal(action v1alpha1.ProposalAction, kind v1alpha1.EquipmentKind, name, entry string) v1alpha1.EquipmentProposal {
	return v1alpha1.EquipmentProposal{ID: equipment.ProposalID(action, kind, name), Action: action, Kind: kind, Name: name, Entry: entry}
}

func apply(t *testing.T, raw string, ps ...v1alpha1.EquipmentProposal) string {
	t.Helper()
	f, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if err := f.Apply(p); err != nil {
			t.Fatalf("%s %s %s: %v", p.Action, p.Kind, p.Name, err)
		}
	}
	out, err := f.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func check(t *testing.T, raw string) []string {
	t.Helper()
	faults, err := Check(t.Context(), []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return faults
}

// Spec 18 §6.2: the accepted proposals written into a file a team wrote:
// its comments and its enforcement kept, the result valid.
func TestApplyKeepsComments(t *testing.T) {
	out := apply(t, commented,
		proposal(v1alpha1.ProposalUpdate, v1alpha1.EquipmentKindMcpServer, "kubernetes", "addon: kubernetes\nname: kubernetes\ntoolsDigests:\n- "+dg(1)+"\n- "+dg(4)+"\n"),
		proposal(v1alpha1.ProposalRemove, v1alpha1.EquipmentKindMcpServer, "gone", ""),
		proposal(v1alpha1.ProposalAdd, v1alpha1.EquipmentKindMcpServer, "shop", "name: shop\ntoolsDigests:\n- "+dg(5)+"\nurl: https://runbooks.shop.example.internal/mcp\n"),
		proposal(v1alpha1.ProposalRemove, v1alpha1.EquipmentKindInstructions, "Doc", "digests:\n- "+dg(9)+"\nrole: Doc\n"),
		proposal(v1alpha1.ProposalAdd, v1alpha1.EquipmentKindInstructions, "Intendant", "digests:\n- "+dg(8)+"\nrole: Intendant\n"),
	)
	for _, want := range []string{"# The base camp's equipment list", "# switched after the Audit window", "# The add-on the chart ships.",
		"enforcement: Enforce", dg(4), "- name: shop\n      url: https://runbooks.shop.example.internal/mcp\n      toolsDigests:", "role: Intendant"} {
		if !strings.Contains(out, want) {
			t.Errorf("the file lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "gone") || strings.Contains(out, dg(2)) {
		t.Errorf("the removed entry is still there:\n%s", out)
	}
	if faults := check(t, out); len(faults) > 0 {
		t.Errorf("the result does not validate: %v\n%s", faults, out)
	}
}

// A new file is the one list under Audit; an accepted proposal never sets
// enforcement.
func TestApplyNewFile(t *testing.T) {
	out := apply(t, "", proposal(v1alpha1.ProposalAdd, v1alpha1.EquipmentKindMcpServer, "kubernetes", "addon: kubernetes\nname: kubernetes\ntoolsDigests:\n- "+dg(1)+"\n"))
	want := "apiVersion: takecare.agaetis.fr/v1alpha1\nkind: TakeCareEquipmentList\nmetadata:\n  name: main\nspec:\n  enforcement: Audit\n" +
		"  mcpServers:\n    - name: kubernetes\n      addon: kubernetes\n      toolsDigests:\n        - " + dg(1) + "\n"
	if out != want {
		t.Errorf("new file:\n%s\nwant:\n%s", out, want)
	}
	if faults := check(t, out); len(faults) > 0 {
		t.Errorf("the new file does not validate: %v", faults)
	}
}

// An Update without an entry (entryFull) cannot be accepted, nor a change
// to an entry the file does not hold, nor an Add of one it does.
func TestApplyRefusals(t *testing.T) {
	f, err := Parse([]byte(commented))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Apply(proposal(v1alpha1.ProposalUpdate, v1alpha1.EquipmentKindMcpServer, "kubernetes", "")); !errors.Is(err, ErrEntryFull) {
		t.Errorf("entryFull: %v", err)
	}
	if err := f.Apply(proposal(v1alpha1.ProposalRemove, v1alpha1.EquipmentKindMcpServer, "absent", "")); err == nil {
		t.Errorf("a Remove of an absent entry was applied")
	}
	if err := f.Apply(proposal(v1alpha1.ProposalAdd, v1alpha1.EquipmentKindInstructions, "Doc", "role: Doc\ndigests: ["+dg(1)+"]\n")); err == nil {
		t.Errorf("an Add of a listed entry was applied")
	}
}

// Spec 18 §6.3, §7.1: the checks of validate --equipment, each stage: the
// schema, an unknown field, the CEL rules, the operator's own.
func TestCheck(t *testing.T) {
	server := func(fields string) string {
		return "apiVersion: takecare.agaetis.fr/v1alpha1\nkind: TakeCareEquipmentList\nmetadata:\n  name: main\nspec:\n  mcpServers:\n" + fields
	}
	ok := "  - {name: a, addon: a, toolsDigests: [\"" + dg(1) + "\"]}\n"
	cases := []struct{ name, raw, want string }{
		{"valid", server(ok), ""},
		{"another name than main (CEL)", strings.Replace(server(ok), "name: main", "name: other", 1), "the equipment list is named main"},
		{"addon and url together (CEL)", server("  - {name: a, addon: a, url: \"https://a.example/mcp\", toolsDigests: [\"" + dg(1) + "\"]}\n"), "set exactly one of addon and url"},
		{"an addon twice (CEL)", server(ok + "  - {name: b, addon: a, toolsDigests: [\"" + dg(2) + "\"]}\n"), "an addon is listed once"},
		{"a digest twice in its entry (CEL)", server("  - {name: a, addon: a, toolsDigests: [\"" + dg(1) + "\", \"" + dg(1) + "\"]}\n"), "a digest is listed once in its entry"},
		{"a malformed digest (schema)", server("  - {name: a, addon: a, toolsDigests: [\"sha256:ABC\"]}\n"), "toolsDigests[0]"},
		{"five digests (schema)", server("  - {name: a, addon: a, toolsDigests: [\"" + dg(1) + "\", \"" + dg(2) + "\", \"" + dg(3) + "\", \"" + dg(4) + "\", \"" + dg(5) + "\"]}\n"), "must have at most 4 items"},
		{"an http URL outside the cluster (schema)", server("  - {name: a, url: \"http://a.example.com/mcp\", toolsDigests: [\"" + dg(1) + "\"]}\n"), "spec.mcpServers[0].url"},
		{"an unknown field", server("  - {name: a, addon: a, version: 2, toolsDigests: [\"" + dg(1) + "\"]}\n"), "unknown field"},
		{"one URL twice once normalised (operator)", server("  - {name: a, url: \"https://A.example/mcp\", toolsDigests: [\"" + dg(1) + "\"]}\n  - {name: b, url: \"https://a.example:443/mcp/\", toolsDigests: [\"" + dg(2) + "\"]}\n"), "is listed twice"},
		{"another kind", strings.Replace(server(ok), "TakeCareEquipmentList", "TakeCareApprovedList", 1), "is not a TakeCareEquipmentList"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			faults := check(t, tc.raw)
			got := strings.Join(faults, "\n")
			switch {
			case tc.want == "" && len(faults) > 0:
				t.Errorf("faults on a valid file: %s", got)
			case tc.want != "" && !strings.Contains(got, tc.want):
				t.Errorf("faults %q, want one with %q", got, tc.want)
			}
		})
	}
}
