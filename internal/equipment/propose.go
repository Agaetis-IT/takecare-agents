// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Bounds of the equipment proposals (spec 18 §6.1).
const (
	// MaxToolsetTools bounds the tools the toolsets record holds, over
	// every tool set it names.
	MaxToolsetTools = 256
	// MaxUnused bounds status.equipmentProposals.unused.
	MaxUnused   = 400
	maxEvidence = 20
	// maxEvidenceItem is the API's bound on one evidence item.
	maxEvidenceItem = 253
	// maxToolName bounds a tool's name in the toolsets record and in the
	// evidence: the length MCP says a tool name SHOULD keep within. A
	// longer name is recorded by its digest (longToolName).
	maxToolName = 128
)

// longToolName is the prefix of a tool name recorded by its digest.
const longToolName = "long-name-"

// toolName is how the toolsets record and the evidence name a tool: by
// its name, or, past maxToolName bytes, by the SHA-256 of its name. The
// digest, not a cut name: a cut can make two tools one, and a name over
// the bound must still compare equal from one survey to the next. Bytes,
// not characters, so that the bound also holds in characters.
func toolName(n string) string {
	if len(n) <= maxToolName {
		return n
	}
	sum := sha256.Sum256([]byte(n))
	return longToolName + "sha256:" + hex.EncodeToString(sum[:])
}

// Roles are the role kinds of the equipment list, in its order.
func Roles() []v1alpha1.EquipmentRole { return slices.Clone(roles) }

// ToolsetTool is one tool of a tool set, by name and digest: never its
// description or its schema.
type ToolsetTool struct {
	Name   string `json:"name"`
	Digest string `json:"digest,omitempty"`
}

// Toolsets are the tool sets a survey saw or still knows, by their
// digest: what the next survey compares a changed server with.
type Toolsets map[string][]ToolsetTool

// ProposalInput is what the equipment proposals are computed from: what
// the survey reads through the API reader, outside the operator's cache,
// and what the previous survey recorded.
type ProposalInput struct {
	// List is the equipment list; nil without one.
	List *v1alpha1.TakeCareEquipmentList
	// Connectors are the TakeCareConnectors of the Intendant's namespace.
	Connectors []v1alpha1.TakeCareConnector
	// Carried holds, for each role kind with a resource, the digest of
	// the instruction set this operator carries.
	Carried map[v1alpha1.EquipmentRole]string
	// PrevUnused and PrevToolsets are the previous survey's record.
	PrevUnused   []string
	PrevToolsets Toolsets
}

// Proposed is a survey's equipment proposals.
type Proposed struct {
	// Items is the full set, sorted by kind, name and action.
	Items []v1alpha1.EquipmentProposal
	// Unused are the list's entries and digests nothing uses now.
	Unused []string
	// Toolsets is the record for the next survey.
	Toolsets Toolsets
	// Invalid is why the list does not validate: no proposal then.
	Invalid error
}

// Counts counts the proposals by action.
func (p Proposed) Counts() v1alpha1.ProposalCounts {
	var c v1alpha1.ProposalCounts
	for _, it := range p.Items {
		switch it.Action {
		case v1alpha1.ProposalAdd:
			c.Add++
		case v1alpha1.ProposalUpdate:
			c.Update++
		case v1alpha1.ProposalRemove:
			c.Remove++
		}
		c.Total++
	}
	return c
}

// ProposalID is an equipment proposal's id, stable across surveys: 16 hex
// characters of the SHA-256 of "equipment", the action, the kind and the
// name, separated by NUL.
func ProposalID(action v1alpha1.ProposalAction, kind v1alpha1.EquipmentKind, name string) string {
	sum := sha256.Sum256([]byte("equipment\x00" + string(action) + "\x00" + string(kind) + "\x00" + name))
	return hex.EncodeToString(sum[:])[:16]
}

// UnusedKey names an entry, or one of its digests, nothing uses.
func UnusedKey(kind v1alpha1.EquipmentKind, name, digest string) string {
	if digest == "" {
		return string(kind) + "/" + name
	}
	return string(kind) + "/" + name + "/" + digest
}

// Propose computes the equipment proposals (spec 18 §6.1), operator code,
// no model:
//   - Add: a connector's server no entry names, with its digest; the
//     instruction set of a role kind with a resource and no entry;
//   - Update: an entry whose server's digest changed, or a role kind's
//     entry without the digest this operator carries; the new digest is
//     appended, and on a full entry the oldest digest nothing uses is
//     dropped; when all four are in use, no entry and entryFull;
//   - Remove: an entry, or a digest, nothing used at this survey and at
//     the previous one.
//
// A list that does not validate gives no proposal.
func Propose(in ProposalInput) Proposed {
	out := Proposed{Toolsets: toolsets(in)}
	if in.List != nil {
		if err := Validate(in.List); err != nil {
			out.Invalid = err
			return out
		}
	}
	prev := map[string]bool{}
	for _, k := range in.PrevUnused {
		prev[k] = true
	}
	p := proposer{in: in, prev: prev, out: &out, names: map[string]bool{}}
	p.servers()
	p.instructions()
	slices.SortFunc(out.Items, func(a, b v1alpha1.EquipmentProposal) int {
		return cmp.Or(strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.Name, b.Name), strings.Compare(string(a.Action), string(b.Action)))
	})
	slices.Sort(out.Unused)
	if len(out.Unused) > MaxUnused {
		out.Unused = out.Unused[:MaxUnused]
	}
	return out
}

type proposer struct {
	in    ProposalInput
	prev  map[string]bool
	out   *Proposed
	names map[string]bool
}

func (p *proposer) add(action v1alpha1.ProposalAction, kind v1alpha1.EquipmentKind, name string, entry any, evidence []string) {
	it := v1alpha1.EquipmentProposal{ID: ProposalID(action, kind, name), Action: action, Kind: kind, Name: name, Evidence: bounded(evidence)}
	if entry != nil {
		raw, err := yaml.Marshal(entry)
		if err != nil {
			return
		}
		it.Entry = string(raw)
	}
	p.out.Items = append(p.out.Items, it)
}

// bounded keeps evidence within the API's bounds, the rest counted. Every
// item is built within maxEvidenceItem already (toolName); one that is
// not is cut with a marker rather than fail the survey's status.
func bounded(ev []string) []string {
	if len(ev) > maxEvidence {
		ev = append(slices.Clone(ev[:maxEvidence-1]), "and "+strconv.Itoa(len(ev)-maxEvidence+1)+" more")
	}
	if !slices.ContainsFunc(ev, func(s string) bool { return len(s) > maxEvidenceItem }) {
		return ev
	}
	out := make([]string, 0, len(ev))
	for _, s := range ev {
		if len(s) > maxEvidenceItem {
			s = cut(s, maxEvidenceItem-len("..."))
		}
		out = append(out, s)
	}
	return out
}

// cut keeps the first n bytes of s, ending on a whole character, and the
// marker "...".
func cut(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// pinnable says whether a connector's tool set may be pinned: not when
// its two sessions differ or it names a tool twice (spec 18 §3.2).
func pinnable(c *v1alpha1.TakeCareConnector) bool {
	cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionToolsPinned)
	return cond == nil || cond.Status != "False" || cond.Reason != v1alpha1.ReasonToolsVary && cond.Reason != v1alpha1.ReasonDuplicateToolName
}

// listed is one MCP server entry and what the connectors make of it.
type listed struct {
	entry *v1alpha1.EquipmentMCPServer
	named bool
	used  map[v1alpha1.EquipmentDigest]bool
	newer []v1alpha1.EquipmentDigest
	tools map[v1alpha1.EquipmentDigest][]ToolsetTool
}

// unlisted is a server no entry names, with the connectors that call it.
type unlisted struct {
	key     string
	conn    *v1alpha1.TakeCareConnector
	digests []v1alpha1.EquipmentDigest
}

func (p *proposer) servers() {
	conns := slices.Clone(p.in.Connectors)
	slices.SortFunc(conns, func(a, b v1alpha1.TakeCareConnector) int { return strings.Compare(a.Name, b.Name) })
	var entries []*listed
	byName := map[string]*listed{}
	if p.in.List != nil {
		for i := range p.in.List.Spec.MCPServers {
			e := &p.in.List.Spec.MCPServers[i]
			l := &listed{entry: e, used: map[v1alpha1.EquipmentDigest]bool{}, tools: map[v1alpha1.EquipmentDigest][]ToolsetTool{}}
			entries, byName[e.Name] = append(entries, l), l
			p.names[e.Name] = true
		}
	}
	var fresh []*unlisted
	byKey := map[string]*unlisted{}
	for i := range conns {
		c := &conns[i]
		var e *v1alpha1.EquipmentMCPServer
		if p.in.List != nil {
			e = List{List: p.in.List}.entry(c.Spec.MCP)
		}
		d := v1alpha1.EquipmentDigest(c.Status.ToolsDigest)
		ok := pinnable(c) && d != ""
		if e != nil {
			l := byName[e.Name]
			l.named = true
			switch {
			case !ok:
			case slices.Contains(e.ToolsDigests, d):
				l.used[d] = true
			case !slices.Contains(l.newer, d):
				l.newer = append(l.newer, d)
				l.tools[d] = toolsOf(c)
			}
			continue
		}
		key, err := serverKey(c.Spec.MCP)
		if err != nil || !ok {
			continue
		}
		u := byKey[key]
		if u == nil {
			u = &unlisted{key: key, conn: c}
			byKey[key] = u
			fresh = append(fresh, u)
		}
		if !slices.Contains(u.digests, d) {
			u.digests = append(u.digests, d)
		}
	}
	for _, u := range fresh {
		p.addServer(u)
	}
	for _, l := range entries {
		p.server(l)
	}
}

// serverKey identifies the server a connector calls: its add-on, or its
// normalised URL.
func serverKey(m v1alpha1.MCPSpec) (string, error) {
	if m.Addon != "" {
		return "addon " + m.Addon, nil
	}
	u, err := NormalizeURL(m.URL)
	return "url " + u, err
}

// toolsOf is a connector's tool set as the record holds it: each tool by
// its bounded name (toolName) and its digest, sorted by name.
func toolsOf(c *v1alpha1.TakeCareConnector) []ToolsetTool {
	out := make([]ToolsetTool, 0, len(c.Status.Tools))
	for _, t := range c.Status.Tools {
		out = append(out, ToolsetTool{Name: t.Name, Digest: t.Digest})
	}
	return boundedTools(out)
}

// boundedTools names each tool by toolName, sorted by name: a record
// written before the bound, or edited by hand, reads back within it.
func boundedTools(ts []ToolsetTool) []ToolsetTool {
	out := make([]ToolsetTool, 0, len(ts))
	for _, t := range ts {
		out = append(out, ToolsetTool{Name: toolName(t.Name), Digest: t.Digest})
	}
	slices.SortFunc(out, func(a, b ToolsetTool) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// addServer proposes the entry of a server no entry names, when it is one
// the list can hold.
func (p *proposer) addServer(u *unlisted) {
	e := v1alpha1.EquipmentMCPServer{Name: p.entryName(u), Addon: u.conn.Spec.MCP.Addon}
	if e.Addon == "" {
		e.URL = u.conn.Spec.MCP.URL
	}
	slices.Sort(u.digests)
	e.ToolsDigests = u.digests[:min(len(u.digests), maxDigests)]
	if validateServer(e, map[string]bool{}, map[string]bool{}, map[string]bool{}) != nil {
		return // a URL the list cannot hold: the role says NotListed
	}
	p.names[e.Name] = true
	ev := make([]string, 0, len(e.ToolsDigests))
	for _, d := range e.ToolsDigests {
		ev = append(ev, string(d))
	}
	p.add(v1alpha1.ProposalAdd, v1alpha1.EquipmentKindMcpServer, e.Name, e, ev)
}

// entryName is a new entry's name: the add-on's, or the connector's when
// it is a DNS label, made unique in the list with a hash of the server.
func (p *proposer) entryName(u *unlisted) string {
	base := cmp.Or(u.conn.Spec.MCP.Addon, u.conn.Name)
	if !dnsLabel.MatchString(base) || len(base) > 63 {
		base = "server"
	}
	if !p.names[base] {
		return base
	}
	sum := sha256.Sum256([]byte(u.key))
	return strings.TrimSuffix(base[:min(len(base), 54)], "-") + "-" + hex.EncodeToString(sum[:])[:8]
}

// server proposes an entry's Update or Remove, and records what of it
// nothing uses.
func (p *proposer) server(l *listed) {
	e, kind := l.entry, v1alpha1.EquipmentKindMcpServer
	if !l.named {
		key := UnusedKey(kind, e.Name, "")
		p.out.Unused = append(p.out.Unused, key)
		if p.prev[key] {
			p.add(v1alpha1.ProposalRemove, kind, e.Name, nil, nil)
		}
		return
	}
	var unused []v1alpha1.EquipmentDigest
	for _, d := range e.ToolsDigests {
		if !l.used[d] {
			unused = append(unused, d)
			p.out.Unused = append(p.out.Unused, UnusedKey(kind, e.Name, string(d)))
		}
	}
	if len(l.newer) > 0 {
		digests, dropped, full := appendDigests(e.ToolsDigests, l.newer, l.used)
		ev := p.changes(e.ToolsDigests, l)
		ev = append(ev, dropsOf(dropped)...)
		if full {
			p.add(v1alpha1.ProposalUpdate, kind, e.Name, nil, append([]string{v1alpha1.EvidenceEntryFull}, ev...))
			return
		}
		next := *e
		next.ToolsDigests = digests
		p.add(v1alpha1.ProposalUpdate, kind, e.Name, next, ev)
		return
	}
	if drop := p.twice(kind, e.Name, unused); len(drop) > 0 && len(drop) < len(e.ToolsDigests) {
		next := *e
		next.ToolsDigests = slices.DeleteFunc(slices.Clone(e.ToolsDigests), func(d v1alpha1.EquipmentDigest) bool { return slices.Contains(drop, d) })
		p.add(v1alpha1.ProposalRemove, kind, e.Name, next, dropsOf(drop))
	}
}

// twice are the digests unused now that the previous survey found unused
// too.
func (p *proposer) twice(kind v1alpha1.EquipmentKind, name string, unused []v1alpha1.EquipmentDigest) []v1alpha1.EquipmentDigest {
	var out []v1alpha1.EquipmentDigest
	for _, d := range unused {
		if p.prev[UnusedKey(kind, name, string(d))] {
			out = append(out, d)
		}
	}
	return out
}

// appendDigests appends the new digests to an entry's; past four, it
// drops the oldest that nothing uses, first in the entry being oldest.
// full: the entry cannot take them, every digest left in use.
func appendDigests(have, newer []v1alpha1.EquipmentDigest, used map[v1alpha1.EquipmentDigest]bool) (digests, dropped []v1alpha1.EquipmentDigest, full bool) {
	digests = slices.Concat(have, newer)
	for len(digests) > maxDigests {
		i := slices.IndexFunc(digests, func(d v1alpha1.EquipmentDigest) bool { return !used[d] && !slices.Contains(newer, d) })
		if i < 0 {
			return nil, nil, true
		}
		dropped = append(dropped, digests[i])
		digests = slices.Delete(digests, i, i+1)
	}
	return digests, dropped, false
}

func dropsOf(ds []v1alpha1.EquipmentDigest) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, "drops "+string(d))
	}
	return out
}

// changes is the evidence of a server's Update: its new digests, then the
// tools added, removed and changed by name since the newest tool set of
// the entry the previous survey recorded.
func (p *proposer) changes(have []v1alpha1.EquipmentDigest, l *listed) []string {
	ev := make([]string, 0, len(l.newer))
	for _, d := range l.newer {
		ev = append(ev, "new "+string(d))
	}
	var before []ToolsetTool
	found := false
	for _, d := range slices.Backward(have) {
		if before, found = p.in.PrevToolsets[string(d)]; found {
			break
		}
	}
	after := l.tools[l.newer[0]]
	if !found || len(after) == 0 {
		return ev
	}
	was := map[string]string{}
	for _, t := range boundedTools(before) {
		was[t.Name] = t.Digest
	}
	now := map[string]string{}
	for _, t := range after {
		now[t.Name] = t.Digest
	}
	var added, removed, changed []string
	for _, n := range slices.Sorted(maps.Keys(now)) {
		d, ok := was[n]
		switch {
		case !ok:
			added = append(added, "added tool "+n)
		case d != now[n]:
			changed = append(changed, "changed tool "+n)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(was)) {
		if _, ok := now[n]; !ok {
			removed = append(removed, "removed tool "+n)
		}
	}
	return slices.Concat(ev, added, removed, changed)
}

// instructions proposes each role kind's instructions entry.
func (p *proposer) instructions() {
	kind := v1alpha1.EquipmentKindInstructions
	for _, r := range roles {
		carried, present := p.in.Carried[r]
		var e *v1alpha1.EquipmentInstructions
		if p.in.List != nil {
			if i := slices.IndexFunc(p.in.List.Spec.Instructions, func(x v1alpha1.EquipmentInstructions) bool { return x.Role == r }); i >= 0 {
				e = &p.in.List.Spec.Instructions[i]
			}
		}
		d := v1alpha1.EquipmentDigest(carried)
		switch {
		case e == nil && present && carried != "":
			p.add(v1alpha1.ProposalAdd, kind, string(r), v1alpha1.EquipmentInstructions{Role: r, Digests: []v1alpha1.EquipmentDigest{d}}, []string{carried})
			continue
		case e == nil:
			continue
		case !present:
			key := UnusedKey(kind, string(r), "")
			p.out.Unused = append(p.out.Unused, key)
			if p.prev[key] {
				p.add(v1alpha1.ProposalRemove, kind, string(r), nil, nil)
			}
			continue
		}
		used := map[v1alpha1.EquipmentDigest]bool{d: true}
		var unused []v1alpha1.EquipmentDigest
		for _, x := range e.Digests {
			if x != d {
				unused = append(unused, x)
				p.out.Unused = append(p.out.Unused, UnusedKey(kind, string(r), string(x)))
			}
		}
		if !slices.Contains(e.Digests, d) {
			digests, dropped, _ := appendDigests(e.Digests, []v1alpha1.EquipmentDigest{d}, used)
			p.add(v1alpha1.ProposalUpdate, kind, string(r), v1alpha1.EquipmentInstructions{Role: r, Digests: digests},
				append([]string{"new " + carried}, dropsOf(dropped)...))
			continue
		}
		if drop := p.twice(kind, string(r), unused); len(drop) > 0 {
			next := v1alpha1.EquipmentInstructions{Role: r, Digests: slices.DeleteFunc(slices.Clone(e.Digests), func(x v1alpha1.EquipmentDigest) bool { return slices.Contains(drop, x) })}
			p.add(v1alpha1.ProposalRemove, kind, string(r), next, dropsOf(drop))
		}
	}
}

// toolsets is the record for the next survey: the tool set of each
// connector pinned now, then the sets of the previous record whose digest
// the list still holds, within MaxToolsetTools tools.
func toolsets(in ProposalInput) Toolsets {
	cur := map[string][]ToolsetTool{}
	for i := range in.Connectors {
		c := &in.Connectors[i]
		if c.Status.ToolsDigest == "" || len(c.Status.Tools) == 0 || !pinnable(c) {
			continue
		}
		if _, ok := cur[c.Status.ToolsDigest]; !ok {
			cur[c.Status.ToolsDigest] = toolsOf(c)
		}
	}
	listedDigests := map[string]bool{}
	if in.List != nil {
		for _, e := range in.List.Spec.MCPServers {
			for _, d := range e.ToolsDigests {
				listedDigests[string(d)] = true
			}
		}
	}
	out, n := Toolsets{}, 0
	take := func(d string, tools []ToolsetTool) {
		if _, ok := out[d]; ok || n+len(tools) > MaxToolsetTools {
			return
		}
		out[d], n = tools, n+len(tools)
	}
	for _, d := range slices.Sorted(maps.Keys(cur)) {
		take(d, cur[d])
	}
	for _, d := range slices.Sorted(maps.Keys(in.PrevToolsets)) {
		if listedDigests[d] {
			take(d, boundedTools(in.PrevToolsets[d]))
		}
	}
	return out
}
