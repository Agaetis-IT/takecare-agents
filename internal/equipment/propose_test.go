// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

func dg(n int) string { return fmt.Sprintf("sha256:%064x", n) }

func eds(ns ...int) []v1alpha1.EquipmentDigest {
	out := make([]v1alpha1.EquipmentDigest, 0, len(ns))
	for _, n := range ns {
		out = append(out, v1alpha1.EquipmentDigest(dg(n)))
	}
	return out
}

// conn is a connector to an add-on, or to a URL when target has "://",
// whose tool set has digest n (none when 0) and the given tools.
func conn(name, target string, n int, tools ...v1alpha1.ToolStatus) v1alpha1.TakeCareConnector {
	c := v1alpha1.TakeCareConnector{Name: name, Namespace: "takecare-system"}
	if strings.Contains(target, "://") {
		c.Spec.MCP.URL = target
	} else {
		c.Spec.MCP.Addon = target
	}
	if n > 0 {
		c.Status.ToolsDigest = dg(n)
	}
	c.Status.Tools = tools
	return c
}

func tool(name string, n int) v1alpha1.ToolStatus {
	return v1alpha1.ToolStatus{Name: name, Class: v1alpha1.ToolRead, Source: v1alpha1.ToolSourceAnnotation, Digest: dg(n)}
}

func eqList(servers []v1alpha1.EquipmentMCPServer, instr ...v1alpha1.EquipmentInstructions) *v1alpha1.TakeCareEquipmentList {
	return &v1alpha1.TakeCareEquipmentList{Name: ListName,
		Spec: v1alpha1.TakeCareEquipmentListSpec{MCPServers: servers, Instructions: instr}}
}

// brief is a proposal as the tests compare it.
type brief struct {
	Action   v1alpha1.ProposalAction
	Kind     v1alpha1.EquipmentKind
	Name     string
	Entry    string
	Evidence []string
}

func briefs(t *testing.T, p Proposed) []brief {
	t.Helper()
	out := make([]brief, 0, len(p.Items))
	for _, it := range p.Items {
		if it.ID != ProposalID(it.Action, it.Kind, it.Name) || len(it.ID) != 16 {
			t.Errorf("%s %s %s: id %q is not the stable id", it.Action, it.Kind, it.Name, it.ID)
		}
		out = append(out, brief{it.Action, it.Kind, it.Name, it.Entry, it.Evidence})
	}
	return out
}

func entryYAML(t *testing.T, v any) string {
	t.Helper()
	raw, err := yaml.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

const (
	kMCP       = v1alpha1.EquipmentKindMcpServer
	instr      = v1alpha1.EquipmentKindInstructions
	add        = v1alpha1.ProposalAdd
	upd        = v1alpha1.ProposalUpdate
	rem        = v1alpha1.ProposalRemove
	shop       = "https://runbooks.shop.example.internal/mcp"
	kube       = "kubernetes"
	shopName   = "shop"
	gone       = "gone"
	goneKey    = "McpServer/gone"
	slack      = "report-slack"
	otherAddon = "other"
)

// Spec 18 §6.1 and §7.1: Add, Update by tool name, the full-entry rule,
// Remove after two surveys, stable ids, no proposal from an invalid list.
func TestPropose(t *testing.T) {
	doc := v1alpha1.EquipmentRoleDoc
	cases := []struct {
		name       string
		in         ProposalInput
		want       func(t *testing.T) []brief
		wantUnused []string
	}{{
		name: "no list: every server and role kind is an Add, report connectors too",
		in: ProposalInput{
			Connectors: []v1alpha1.TakeCareConnector{conn("runbooks", shop, 2), conn(kube, kube, 1), conn("report", slack, 3), conn("vary", "vary", 0)},
			Carried:    map[v1alpha1.EquipmentRole]string{doc: dg(9), v1alpha1.EquipmentRoleIntendant: dg(8)},
		},
		want: func(t *testing.T) []brief {
			return []brief{
				{add, instr, "Doc", entryYAML(t, v1alpha1.EquipmentInstructions{Role: doc, Digests: eds(9)}), []string{dg(9)}},
				{add, instr, "Intendant", entryYAML(t, v1alpha1.EquipmentInstructions{Role: v1alpha1.EquipmentRoleIntendant, Digests: eds(8)}), []string{dg(8)}},
				{add, kMCP, kube, entryYAML(t, v1alpha1.EquipmentMCPServer{Name: kube, Addon: kube, ToolsDigests: eds(1)}), []string{dg(1)}},
				{add, kMCP, slack, entryYAML(t, v1alpha1.EquipmentMCPServer{Name: slack, Addon: slack, ToolsDigests: eds(3)}), []string{dg(3)}},
				{add, kMCP, "runbooks", entryYAML(t, v1alpha1.EquipmentMCPServer{Name: "runbooks", URL: shop, ToolsDigests: eds(2)}), []string{dg(2)}},
			}
		},
	}, {
		name: "a changed server: Update by tool name, the old digest kept",
		in: ProposalInput{
			List:         eqList([]v1alpha1.EquipmentMCPServer{{Name: kube, Addon: kube, ToolsDigests: eds(1)}}),
			Connectors:   []v1alpha1.TakeCareConnector{conn(kube, kube, 2, tool("a", 10), tool("b", 12), tool("d", 13))},
			PrevToolsets: Toolsets{dg(1): {{"a", dg(10)}, {"b", dg(11)}, {"c", dg(14)}}},
		},
		want: func(t *testing.T) []brief {
			return []brief{{upd, kMCP, kube, entryYAML(t, v1alpha1.EquipmentMCPServer{Name: kube, Addon: kube, ToolsDigests: eds(1, 2)}),
				[]string{"new " + dg(2), "added tool d", "removed tool c", "changed tool b"}}}
		},
		wantUnused: []string{"McpServer/kubernetes/" + dg(1)},
	}, {
		name: "a full entry drops its oldest digest nothing uses",
		in: ProposalInput{
			List:       eqList([]v1alpha1.EquipmentMCPServer{{Name: shopName, URL: shop, ToolsDigests: eds(1, 2, 3, 4)}}),
			Connectors: []v1alpha1.TakeCareConnector{conn("a", shop, 2), conn("b", shop+"/", 5)},
		},
		want: func(t *testing.T) []brief {
			return []brief{{upd, kMCP, shopName, entryYAML(t, v1alpha1.EquipmentMCPServer{Name: shopName, URL: shop, ToolsDigests: eds(2, 3, 4, 5)}),
				[]string{"new " + dg(5), "drops " + dg(1)}}}
		},
		wantUnused: []string{"McpServer/shop/" + dg(1), "McpServer/shop/" + dg(3), "McpServer/shop/" + dg(4)},
	}, {
		name: "a full entry whose four digests are all in use: no entry, entryFull",
		in: ProposalInput{
			List: eqList([]v1alpha1.EquipmentMCPServer{{Name: shopName, URL: shop, ToolsDigests: eds(1, 2, 3, 4)}}),
			Connectors: []v1alpha1.TakeCareConnector{conn("a", shop, 1), conn("b", shop, 2), conn("c", shop, 3),
				conn("d", shop, 4), conn("e", shop, 5)},
		},
		want: func(*testing.T) []brief {
			return []brief{{upd, kMCP, shopName, "", []string{v1alpha1.EvidenceEntryFull, "new " + dg(5)}}}
		},
	}, {
		name: "unused once: recorded, not removed",
		in: ProposalInput{
			List:       eqList([]v1alpha1.EquipmentMCPServer{{Name: gone, Addon: gone, ToolsDigests: eds(1)}, {Name: kube, Addon: kube, ToolsDigests: eds(1, 2)}}),
			Connectors: []v1alpha1.TakeCareConnector{conn(kube, kube, 2)},
		},
		want:       func(*testing.T) []brief { return []brief{} },
		wantUnused: []string{goneKey, "McpServer/kubernetes/" + dg(1)},
	}, {
		name: "unused at two surveys: the entry and the digest removed",
		in: ProposalInput{
			List:       eqList([]v1alpha1.EquipmentMCPServer{{Name: gone, Addon: gone, ToolsDigests: eds(1)}, {Name: kube, Addon: kube, ToolsDigests: eds(1, 2)}}),
			Connectors: []v1alpha1.TakeCareConnector{conn(kube, kube, 2)},
			PrevUnused: []string{goneKey, "McpServer/kubernetes/" + dg(1)},
		},
		want: func(t *testing.T) []brief {
			return []brief{
				{rem, kMCP, gone, "", nil},
				{rem, kMCP, kube, entryYAML(t, v1alpha1.EquipmentMCPServer{Name: kube, Addon: kube, ToolsDigests: eds(2)}), []string{"drops " + dg(1)}},
			}
		},
		wantUnused: []string{goneKey, "McpServer/kubernetes/" + dg(1)},
	}, {
		name: "instructions: an Update for the digest carried, a Remove for a role kind gone",
		in: ProposalInput{
			List: eqList(nil,
				v1alpha1.EquipmentInstructions{Role: doc, Digests: eds(1, 2, 3, 4)},
				v1alpha1.EquipmentInstructions{Role: v1alpha1.EquipmentRoleGuide, Digests: eds(5)}),
			Carried:    map[v1alpha1.EquipmentRole]string{doc: dg(9)},
			PrevUnused: []string{"Instructions/Guide"},
		},
		want: func(t *testing.T) []brief {
			return []brief{
				{upd, instr, "Doc", entryYAML(t, v1alpha1.EquipmentInstructions{Role: doc, Digests: eds(2, 3, 4, 9)}), []string{"new " + dg(9), "drops " + dg(1)}},
				{rem, instr, "Guide", "", nil},
			}
		},
		wantUnused: []string{"Instructions/Doc/" + dg(1), "Instructions/Doc/" + dg(2), "Instructions/Doc/" + dg(3), "Instructions/Doc/" + dg(4), "Instructions/Guide"},
	}, {
		name: "a server not pinnable is never proposed",
		in: ProposalInput{Connectors: []v1alpha1.TakeCareConnector{func() v1alpha1.TakeCareConnector {
			c := conn("vary", "vary", 1)
			c.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionToolsPinned, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonToolsVary}}
			return c
		}()}},
		want: func(*testing.T) []brief { return []brief{} },
	}, {
		name: "a URL the list cannot hold is not proposed",
		in:   ProposalInput{Connectors: []v1alpha1.TakeCareConnector{conn("plain", "http://runbooks.example.com/mcp", 1)}},
		want: func(*testing.T) []brief { return []brief{} },
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Propose(tc.in)
			if got.Invalid != nil {
				t.Fatalf("invalid: %v", got.Invalid)
			}
			if diff := cmp.Diff(tc.want(t), briefs(t, got)); diff != "" {
				t.Errorf("proposals (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantUnused, got.Unused); diff != "" {
				t.Errorf("unused (-want +got):\n%s", diff)
			}
			// Every entry, applied to the list, keeps it valid.
			for _, it := range got.Items {
				if it.Entry == "" {
					continue
				}
				l := eqList(nil)
				if tc.in.List != nil {
					l = tc.in.List.DeepCopy()
				}
				applyEntry(t, l, it)
				if err := Validate(l); err != nil {
					t.Errorf("%s %s %s: the list with its entry does not validate: %v", it.Action, it.Kind, it.Name, err)
				}
			}
		})
	}
}

func applyEntry(t *testing.T, l *v1alpha1.TakeCareEquipmentList, it v1alpha1.EquipmentProposal) {
	t.Helper()
	if it.Kind == kMCP {
		var e v1alpha1.EquipmentMCPServer
		if err := yaml.UnmarshalStrict([]byte(it.Entry), &e); err != nil {
			t.Fatal(err)
		}
		for i := range l.Spec.MCPServers {
			if l.Spec.MCPServers[i].Name == e.Name {
				l.Spec.MCPServers[i] = e
				return
			}
		}
		l.Spec.MCPServers = append(l.Spec.MCPServers, e)
		return
	}
	var e v1alpha1.EquipmentInstructions
	if err := yaml.UnmarshalStrict([]byte(it.Entry), &e); err != nil {
		t.Fatal(err)
	}
	for i := range l.Spec.Instructions {
		if l.Spec.Instructions[i].Role == e.Role {
			l.Spec.Instructions[i] = e
			return
		}
	}
	l.Spec.Instructions = append(l.Spec.Instructions, e)
}

// Spec 18 §6.1, Q9 of the lot: a list that does not validate gives no
// proposal, and says why.
func TestProposeInvalidList(t *testing.T) {
	l := eqList([]v1alpha1.EquipmentMCPServer{{Name: kube, Addon: kube, ToolsDigests: eds(1)}, {Name: kube, Addon: otherAddon, ToolsDigests: eds(2)}})
	got := Propose(ProposalInput{List: l, Connectors: []v1alpha1.TakeCareConnector{conn("x", "x", 3)}, Carried: map[v1alpha1.EquipmentRole]string{v1alpha1.EquipmentRoleDoc: dg(9)}})
	if got.Invalid == nil || len(got.Items) != 0 || len(got.Unused) != 0 {
		t.Errorf("invalid list: got %v, %d proposals, %d unused; want an error and nothing", got.Invalid, len(got.Items), len(got.Unused))
	}
}

// Ids are stable across surveys and differ by action, kind and name.
func TestProposalID(t *testing.T) {
	a := ProposalID(add, kMCP, kube)
	if a != ProposalID(add, kMCP, kube) || a == ProposalID(upd, kMCP, kube) || a == ProposalID(add, instr, kube) || a == ProposalID(add, kMCP, otherAddon) {
		t.Errorf("ids are not stable and distinct")
	}
}

// The toolsets record: the sets pinned now, then the previous record's
// sets the list still holds, never past MaxToolsetTools tools.
func TestToolsets(t *testing.T) {
	in := ProposalInput{
		List:       eqList([]v1alpha1.EquipmentMCPServer{{Name: kube, Addon: kube, ToolsDigests: eds(1, 2)}}),
		Connectors: []v1alpha1.TakeCareConnector{conn(kube, kube, 2, tool("b", 11), tool("a", 10))},
		PrevToolsets: Toolsets{
			dg(1): {{"a", dg(10)}},
			dg(7): {{"z", dg(17)}}, // no longer listed: dropped
		},
	}
	want := Toolsets{dg(2): {{"a", dg(10)}, {"b", dg(11)}}, dg(1): {{"a", dg(10)}}}
	if diff := cmp.Diff(want, Propose(in).Toolsets); diff != "" {
		t.Errorf("toolsets (-want +got):\n%s", diff)
	}
	many := make([]v1alpha1.ToolStatus, 0, MaxToolsetTools+1)
	for i := range MaxToolsetTools + 1 {
		many = append(many, tool(fmt.Sprintf("t%03d", i), i+1))
	}
	if got := Propose(ProposalInput{Connectors: []v1alpha1.TakeCareConnector{conn(kube, kube, 2, many...)}}).Toolsets; len(got) != 0 {
		t.Errorf("a tool set past %d tools is recorded: %d sets", MaxToolsetTools, len(got))
	}
}

// A server chooses its tool names, and MCP only says they SHOULD keep
// within 128 characters: one of 300 is named by the digest of its name,
// in the evidence (each item within the API's 253 characters) and in the
// record, the same from one survey to the next, a record written before
// the bound included.
func TestProposeLongToolNames(t *testing.T) {
	long := func(c string) string { return strings.Repeat(c, 300) }
	in := ProposalInput{
		List: eqList([]v1alpha1.EquipmentMCPServer{{Name: kube, Addon: kube, ToolsDigests: eds(1)}}),
		Connectors: []v1alpha1.TakeCareConnector{conn(kube, kube, 2,
			tool(long("a"), 10), tool(long("b"), 12), tool("d", 13))},
		PrevToolsets: Toolsets{dg(1): {{long("b"), dg(11)}, {long("c"), dg(14)}}},
	}
	got := Propose(in)
	if len(got.Items) != 1 {
		t.Fatalf("proposals: %+v", got.Items)
	}
	ev := got.Items[0].Evidence
	want := []string{"new " + dg(2), "added tool d", "added tool " + toolName(long("a")),
		"removed tool " + toolName(long("c")), "changed tool " + toolName(long("b"))}
	slices.Sort(want[1:3])
	if diff := cmp.Diff(want, ev); diff != "" {
		t.Errorf("evidence (-want +got):\n%s", diff)
	}
	for _, e := range ev {
		if len(e) > maxEvidenceItem {
			t.Errorf("an evidence item of %d characters, past %d: %.40s...", len(e), maxEvidenceItem, e)
		}
	}
	if n := toolName(long("a")); len(n) > maxToolName || !strings.HasPrefix(n, longToolName+"sha256:") || n != toolName(long("a")) || n == toolName(long("b")) {
		t.Errorf("a long name is named %q", n)
	}
	for d, ts := range got.Toolsets {
		for _, tt := range ts {
			if len(tt.Name) > maxToolName {
				t.Errorf("the record of %s holds a name of %d characters", d, len(tt.Name))
			}
		}
	}
	// The next survey, from this record, sees the long names unchanged:
	// a new digest with the same tools names no tool.
	in.List.Spec.MCPServers[0].ToolsDigests = eds(1, 2)
	in.Connectors[0].Status.ToolsDigest = dg(3)
	in.PrevToolsets = got.Toolsets
	next := Propose(in)
	if len(next.Items) != 1 || !slices.Equal(next.Items[0].Evidence, []string{"new " + dg(3)}) {
		t.Errorf("the same tools again: %+v", next.Items)
	}
}

// An evidence item past the API's bound is cut on a whole character,
// with a marker, rather than fail the survey's status.
func TestBoundedEvidenceItem(t *testing.T) {
	got := bounded([]string{"short", strings.Repeat("é", 200)})
	if got[0] != "short" || len(got[1]) > maxEvidenceItem || !strings.HasSuffix(got[1], "...") || !utf8.ValidString(got[1]) {
		t.Errorf("bounded: %q (%d bytes)", got[1], len(got[1]))
	}
}
