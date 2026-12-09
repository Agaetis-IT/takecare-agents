// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

func digest(c byte) string { return DigestPrefix + strings.Repeat(string(c), 64) }

const (
	runbooksURL = "https://runbooks.shop.example.internal/mcp"
	connKube    = "kubernetes"
	connBooks   = "runbooks"
	connSlack   = "slack"
	connTickets = "tickets"
)

// Spec 18 §5.2 and §7.1: host case, default port and one trailing slash
// match; a path in another case, another port, or an IP for a name do not.
func TestNormalizeURL(t *testing.T) {
	same := []string{
		"HTTPS://Runbooks.Shop.Example.Internal/mcp", "https://runbooks.shop.example.internal:443/mcp",
		"https://runbooks.shop.example.internal/mcp/",
	}
	want, err := NormalizeURL(runbooksURL)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range same {
		if got, err := NormalizeURL(u); err != nil || got != want {
			t.Errorf("NormalizeURL(%s) = %s, %v; want %s", u, got, err, want)
		}
	}
	for _, u := range []string{
		"https://runbooks.shop.example.internal/MCP", "https://runbooks.shop.example.internal:8443/mcp",
		"https://10.0.0.7/mcp", "http://runbooks.shop.example.internal/mcp", "https://runbooks.shop.example.internal/mcp//",
	} {
		if got, err := NormalizeURL(u); err == nil && got == want {
			t.Errorf("NormalizeURL(%s) matches %s", u, want)
		}
	}
	if got, _ := NormalizeURL("http://mcp.tools.svc:80/"); got != "http://mcp.tools.svc" {
		t.Errorf("http default port and slash: %s", got)
	}
	if _, err := NormalizeURL("https://user:pw@runbooks.shop.example.internal/mcp"); err == nil || strings.Contains(err.Error(), "pw") {
		t.Errorf("a url with credentials: %v", err)
	}
}

// list is spec 18 §3.1's example.
func list(enforcement v1alpha1.EquipmentEnforcement) *v1alpha1.TakeCareEquipmentList {
	l := &v1alpha1.TakeCareEquipmentList{
		Spec: v1alpha1.TakeCareEquipmentListSpec{
			Enforcement: enforcement,
			MCPServers: []v1alpha1.EquipmentMCPServer{
				{Name: connKube, Addon: connKube, ToolsDigests: []v1alpha1.EquipmentDigest{v1alpha1.EquipmentDigest(digest('a'))}},
				{Name: "shop-runbooks", URL: runbooksURL, ToolsDigests: []v1alpha1.EquipmentDigest{v1alpha1.EquipmentDigest(digest('b'))},
					Image: "registry.example.com/runbooks-mcp@" + digest('7')},
			},
			Instructions: []v1alpha1.EquipmentInstructions{{Role: v1alpha1.EquipmentRoleDoc, Digests: []v1alpha1.EquipmentDigest{v1alpha1.EquipmentDigest(digest('c'))}}},
		},
	}
	l.Name = "main"
	return l
}

// Spec 18 §3.1 and §7.1: the operator's own reading of the rules.
func TestValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*v1alpha1.TakeCareEquipmentList)
		want   string
	}{
		{"spec 18's list", func(*v1alpha1.TakeCareEquipmentList) {}, ""},
		{"an empty list", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec = v1alpha1.TakeCareEquipmentListSpec{} }, ""},
		{"another name", func(l *v1alpha1.TakeCareEquipmentList) { l.Name = "second" }, "named main"},
		{"another enforcement", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.Enforcement = "Off" }, "neither Audit nor Enforce"},
		{"addon and url", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[0].URL = runbooksURL }, "exactly one of addon and url"},
		{"neither", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[0].Addon = "" }, "exactly one of addon and url"},
		{"a name twice", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[1].Name = connKube }, "name is listed twice"},
		{"an addon twice", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].URL, l.Spec.MCPServers[1].Addon = "", connKube
		}, "addon kubernetes is listed twice"},
		{"a url twice once normalised", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[0].Addon, l.Spec.MCPServers[0].URL = "", "https://Runbooks.Shop.example.internal:443/mcp/"
		}, "is listed twice"},
		{"http outside the cluster", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].URL = "http://runbooks.shop.example.internal/mcp"
		}, "neither https nor http to a .svc host"},
		{"http to a .svc host", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].URL = "http://runbooks.tools.svc.cluster.local:8080/mcp"
		}, ""},
		{"a url with a query", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.MCPServers[1].URL = runbooksURL + "?a=1" }, "query"},
		{"a url with credentials", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].URL = "https://u:p@runbooks.shop.example.internal/mcp"
		}, "credentials"},
		{"a malformed digest", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[0].ToolsDigests[0] = v1alpha1.EquipmentDigest(strings.ToUpper(digest('a')))
		}, "64 lower-case hex"},
		{"five digests", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[0].ToolsDigests = []v1alpha1.EquipmentDigest{"sha256:1", "sha256:2", "sha256:3", "sha256:4", "sha256:5"}
		}, "5 digests, 1 to 4"},
		{"a digest twice", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[0].ToolsDigests = append(l.Spec.MCPServers[0].ToolsDigests, l.Spec.MCPServers[0].ToolsDigests[0])
		}, "listed twice"},
		{"an image by tag", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.MCPServers[1].Image = "registry.example.com/runbooks-mcp:1.2"
		}, "@sha256:"},
		{"a role twice", func(l *v1alpha1.TakeCareEquipmentList) {
			l.Spec.Instructions = append(l.Spec.Instructions, l.Spec.Instructions[0])
		}, "the role is listed twice"},
		{"an unknown role", func(l *v1alpha1.TakeCareEquipmentList) { l.Spec.Instructions[0].Role = "Ranger" }, "not a role kind"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := list(v1alpha1.EnforcementAudit)
			tc.mutate(l)
			err := Validate(l)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("err %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func connector(name string, mcp v1alpha1.MCPSpec, toolsDigest string, conds ...metav1.Condition) *v1alpha1.TakeCareConnector {
	c := &v1alpha1.TakeCareConnector{}
	c.Name = name
	c.Spec.MCP, c.Spec.Types = mcp, []v1alpha1.ConnectorType{v1alpha1.ConnectorKnowledge}
	c.Status.ToolsDigest, c.Status.Conditions = toolsDigest, conds
	return c
}

// Spec 18 §5.2 and §7.1: every reason, the report connector never left
// out, Audit reporting what Enforce leaves out.
func TestResolve(t *testing.T) {
	vary := metav1.Condition{Type: v1alpha1.ConditionToolsPinned, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonToolsVary}
	dup := metav1.Condition{Type: v1alpha1.ConditionToolsPinned, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonDuplicateToolName}
	report := connector(connSlack, v1alpha1.MCPSpec{Addon: connSlack}, digest('e'))
	report.Spec.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}
	tests := []struct {
		name         string
		c            *v1alpha1.TakeCareConnector
		instructions string
		want         []Refusal
	}{
		{"an add-on pinned", connector(connKube, v1alpha1.MCPSpec{Addon: connKube}, digest('a')), digest('c'), nil},
		{"a url pinned, written another way", connector(connBooks, v1alpha1.MCPSpec{URL: "https://Runbooks.shop.example.internal:443/mcp/"}, digest('b')), digest('c'), nil},
		{"NotListed", connector(connTickets, v1alpha1.MCPSpec{Addon: connTickets}, digest('a')), digest('c'),
			[]Refusal{{Piece: v1alpha1.PieceMCPServer, Connector: connTickets, Reason: v1alpha1.ReasonNotListed}}},
		{"NotListed: a path in another case", connector(connBooks, v1alpha1.MCPSpec{URL: "https://runbooks.shop.example.internal/MCP"}, digest('b')), digest('c'),
			[]Refusal{{Piece: v1alpha1.PieceMCPServer, Connector: connBooks, Reason: v1alpha1.ReasonNotListed}}},
		{"DigestNotListed names both", connector(connKube, v1alpha1.MCPSpec{Addon: connKube}, digest('d')), digest('c'),
			[]Refusal{{Piece: v1alpha1.PieceMCPServer, Connector: connKube, Reason: v1alpha1.ReasonDigestNotListed, Detail: "server " + digest('d') + ", listed " + digest('a')}}},
		{"NotDiscovered", connector(connKube, v1alpha1.MCPSpec{Addon: connKube}, ""), digest('c'),
			[]Refusal{{Piece: v1alpha1.PieceMCPServer, Connector: connKube, Reason: v1alpha1.ReasonNotDiscovered}}},
		{"NotPinnable: two sessions differ", connector(connKube, v1alpha1.MCPSpec{Addon: connKube}, "", vary), digest('c'),
			[]Refusal{{Piece: v1alpha1.PieceMCPServer, Connector: connKube, Reason: v1alpha1.ReasonNotPinnable, Detail: v1alpha1.ReasonToolsVary}}},
		{"NotPinnable: a name twice", connector(connKube, v1alpha1.MCPSpec{Addon: connKube}, "", dup), digest('c'),
			[]Refusal{{Piece: v1alpha1.PieceMCPServer, Connector: connKube, Reason: v1alpha1.ReasonNotPinnable, Detail: v1alpha1.ReasonDuplicateToolName}}},
		{"InstructionsNotListed", connector(connKube, v1alpha1.MCPSpec{Addon: connKube}, digest('a')), digest('f'),
			[]Refusal{{Piece: v1alpha1.PieceInstructions, Reason: v1alpha1.ReasonInstructionsNotListed, Detail: "needs " + digest('f')}}},
		{"a report connector is kept", report, digest('c'),
			[]Refusal{{Piece: v1alpha1.PieceMCPServer, Connector: connSlack, Reason: v1alpha1.ReasonNotListed, Kept: true}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []v1alpha1.EquipmentEnforcement{v1alpha1.EnforcementAudit, v1alpha1.EnforcementEnforce} {
				res := List{List: list(mode)}.Resolve(v1alpha1.EquipmentRoleDoc, tc.instructions, []*v1alpha1.TakeCareConnector{tc.c})
				if diff := cmp.Diff(tc.want, res.Refusals); diff != "" {
					t.Errorf("%s: refusals (-want +got):\n%s", mode, diff)
				}
				enforced := mode == v1alpha1.EnforcementEnforce
				wantOut := enforced && len(tc.want) > 0 && tc.want[0].Piece == v1alpha1.PieceMCPServer && !tc.want[0].Kept
				if got := res.LeftOut(tc.c.Name); got != wantOut {
					t.Errorf("%s: LeftOut = %v, want %v", mode, got, wantOut)
				}
				wantHeld := enforced && len(tc.want) > 0 && tc.want[0].Piece == v1alpha1.PieceInstructions
				if got := res.InstructionsLeftOut(); got != wantHeld {
					t.Errorf("%s: InstructionsLeftOut = %v, want %v", mode, got, wantHeld)
				}
			}
		})
	}
}

// Without a list nothing is refused (spec 18 §8); a list without
// enforcement is Audit (§5.4).
func TestResolveWithoutAList(t *testing.T) {
	c := connector(connTickets, v1alpha1.MCPSpec{Addon: connTickets}, "")
	res := List{}.Resolve(v1alpha1.EquipmentRoleDoc, digest('f'), []*v1alpha1.TakeCareConnector{c})
	if res.Listed || len(res.Refusals) != 0 || res.LeftOut(connTickets) || res.InstructionsLeftOut() {
		t.Errorf("without a list: %+v", res)
	}
	res = List{List: list("")}.Resolve(v1alpha1.EquipmentRoleDoc, digest('f'), []*v1alpha1.TakeCareConnector{c})
	if res.Enforcement != v1alpha1.EnforcementAudit || res.LeftOut(connTickets) || len(res.Refusals) != 2 {
		t.Errorf("a list with no enforcement: %+v", res)
	}
}

// The Equipped condition's message reads back, cut at 1,024 characters
// with how many more, the report connector never in it.
func TestMessage(t *testing.T) {
	refusals := []Refusal{
		{Piece: v1alpha1.PieceInstructions, Reason: v1alpha1.ReasonInstructionsNotListed, Detail: "needs " + digest('f')},
		{Piece: v1alpha1.PieceMCPServer, Connector: connKube, Reason: v1alpha1.ReasonDigestNotListed, Detail: "server " + digest('d') + ", listed " + digest('a')},
		{Piece: v1alpha1.PieceMCPServer, Connector: connSlack, Reason: v1alpha1.ReasonNotListed, Kept: true},
	}
	msg := Message(refusals)
	got, more, err := ParseMessage(msg)
	if err != nil {
		t.Fatal(err)
	}
	want := []Refused{
		{Piece: v1alpha1.PieceInstructions, Reason: v1alpha1.ReasonInstructionsNotListed},
		{Piece: v1alpha1.PieceMCPServer, Connector: connKube, Reason: v1alpha1.ReasonDigestNotListed},
	}
	if diff := cmp.Diff(want, got); diff != "" || more != 0 {
		t.Errorf("%q read back (-want +got), more %d:\n%s", msg, more, diff)
	}
	many := make([]Refusal, 0, 40)
	for i := range 40 {
		many = append(many, Refusal{Piece: v1alpha1.PieceMCPServer, Connector: strings.Repeat("c", 30) + string(rune('a'+i%26)), Reason: v1alpha1.ReasonNotListed})
	}
	msg = Message(many)
	if len(msg) > MaxMessage {
		t.Errorf("message of %d characters, over %d", len(msg), MaxMessage)
	}
	got, more, err = ParseMessage(msg)
	if err != nil || len(got)+more != len(many) || more == 0 {
		t.Errorf("cut message reads %d pieces and %d more (%v), want %d in all", len(got), more, err, len(many))
	}
	if got, more, _ := ParseMessage("something else: entirely; mcpServer x: Unknown"); len(got) != 0 || more != 0 {
		t.Errorf("an unknown message reads %v, %d", got, more)
	}
}
