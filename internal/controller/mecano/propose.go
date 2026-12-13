// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/api/meta"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	mecanoagent "github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/proposepath"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// BranchPattern is the branch a proposal may name (spec 12 §6.2), as the
// propose server checks it: the gateway checks it again on the route.
const BranchPattern = `^takecare/mecano/[a-z0-9][a-z0-9-]{0,62}$`

// proposeArguments are the only arguments propose_change takes (spec 12
// §6.2, §6.4).
var proposeArguments = []string{"repository", "branch", "title", "body", "files"}

// ProposeCallRule is the gateway's rule on propose_change's arguments, on
// the propose route itself (spec 12 §6.4): a route-level authorization,
// the one place agentgateway v1.7.0 shows a call's arguments
// (mcp.tool.arguments is not set in MCP authorization). Only
// propose_change, no argument outside the five, a branch under
// takecare/mecano/, and a repository among the Mécano's
// maintenance.repositories on that connector whose every file is
// {path, content} with a path among that repository's paths. The
// expression per repository is proposepath.Regexp, the very text the
// propose server compiles. A repository without paths is never given: the
// caller leaves it out with a blind spot. A request without a tool
// (initialize, tools/list) has no mcp.tool and passes. A missing argument
// or one of the wrong type makes the expression an error, which the
// gateway answers with a refusal. repositories is never empty: without
// one, no route is rendered.
func ProposeCallRule(repositories []v1alpha1.ProposeRepository) string {
	quote := func(list []string) string {
		quoted := make([]string, len(list))
		for i, s := range list {
			quoted[i] = strconv.Quote(s)
		}
		return "[" + strings.Join(quoted, ", ") + "]"
	}
	per := make([]string, 0, len(repositories))
	for _, r := range repositories {
		per = append(per, `(mcp.tool.arguments.repository == `+strconv.Quote(r.Repository)+` && `+
			`mcp.tool.arguments.files.all(f, f.all(k, k in ["path", "content"]) && `+
			`f.path.matches(`+strconv.Quote(proposepath.Regexp(r.Paths))+`)))`)
	}
	return `!has(mcp.tool) || (mcp.tool.name == ` + strconv.Quote(mecanoagent.ProposeTool) + ` && ` +
		`mcp.tool.arguments.all(k, k in ` + quote(proposeArguments) + `) && ` +
		`mcp.tool.arguments.branch.matches(` + strconv.Quote(BranchPattern) + `) && ` +
		`(` + strings.Join(per, " || ") + `))`
}

// proposeRuleTooLarge says why a propose rule cannot be rendered, empty
// when it can: its route-level expression is one matchExpressions item,
// which the gateway's CRD caps at routes.MaxExpressionLength characters
// (the rule is ASCII: the API's patterns admit nothing else). Past it the
// API server would refuse the policy, so no propose route is rendered.
func proposeRuleTooLarge(connector, rule string) string {
	if n := utf8.RuneCountInString(routes.CallsExpression(rule)); n > routes.MaxExpressionLength {
		return fmt.Sprintf("the paths of the propose connector %s give a rule of %d characters, more than the gateway's %d", connector, n, routes.MaxExpressionLength)
	}
	return ""
}

// pullRequestsWithout is the end of a propose line: what a maintenance does
// while the propose route is not usable (spec 12 §2).
const pullRequestsWithout = "each plan is recorded and published without a pull request"

// propose binds the propose slot (spec 12 §6.4): at Practitioner and
// above only, with maintenance.repositories on that connector, each one
// the connector lists. The route carries the argument rule from the
// start; its allow-list admits propose_change, and the agent is given it,
// only once the gateway has Accepted and Attached that very rule, at the
// policy's current generation, and while the Mécano is not suspended:
// fail closed.
// Whatever keeps the route from proposing is a blind spot, never a
// refusal: the Mécano stays Ready and publishes its plans without a pull
// request. A propose connector the equipment list leaves out under Enforce
// gets no route (spec 18 §5.3).
func (r *Reconciler) propose(ctx context.Context, m *v1alpha1.TakeCareMecano, level v1alpha1.Level, role routes.Role, res equipment.Resolution, b *binding) error {
	names := m.Spec.Connectors.Propose
	if level == v1alpha1.LevelApprentice {
		return nil
	}
	if len(names) == 0 {
		b.unavailable = append(b.unavailable, "no propose connector: "+pullRequestsWithout)
		return nil
	}
	name := names[0]
	if why := res.LeftOutWhy(name); why != "" {
		b.unavailable = append(b.unavailable, why+": "+pullRequestsWithout)
		return nil
	}
	var wanted []string
	for _, repo := range m.Spec.Maintenance.Repositories {
		if repo.Connector == name {
			wanted = append(wanted, repo.Repository)
		}
	}
	if len(wanted) == 0 {
		b.unavailable = append(b.unavailable, fmt.Sprintf("maintenance.repositories names no repository of the propose connector %s: %s", name, pullRequestsWithout))
		return nil
	}
	if b.routed(name) {
		b.unavailable = append(b.unavailable, fmt.Sprintf("connector %s is bound as propose and in another slot: its route would carry read tools under the propose rule; %s", name, pullRequestsWithout))
		return nil
	}
	c, err := r.connector(ctx, m.Namespace, name)
	switch {
	case err != nil:
		return err
	case c == nil:
		b.unavailable = append(b.unavailable, fmt.Sprintf("propose connector %s does not exist: %s", name, pullRequestsWithout))
		return nil
	case !slices.Contains(c.Spec.Types, v1alpha1.ConnectorCode) || c.Spec.Propose == nil:
		b.unavailable = append(b.unavailable, fmt.Sprintf("connector %s is bound as propose but is not a propose add-on (type code with spec.propose): %s", name, pullRequestsWithout))
		return nil
	}
	var listed []v1alpha1.ProposeRepository
	var unlisted, pathless []string
	for _, repo := range wanted {
		i := slices.IndexFunc(c.Spec.Propose.Repositories, func(p v1alpha1.ProposeRepository) bool { return p.Repository == repo })
		switch {
		case i < 0:
			unlisted = append(unlisted, repo)
		case len(c.Spec.Propose.Repositories[i].Paths) == 0:
			pathless = append(pathless, repo)
		default:
			listed = append(listed, c.Spec.Propose.Repositories[i])
		}
	}
	if len(unlisted) > 0 {
		b.unavailable = append(b.unavailable, fmt.Sprintf("the propose connector %s does not list %s: no pull request there", name, strings.Join(unlisted, ", ")))
	}
	if len(pathless) > 0 {
		b.unavailable = append(b.unavailable, fmt.Sprintf("the propose connector %s lists no paths for %s: no pull request there", name, strings.Join(pathless, ", ")))
	}
	if len(listed) == 0 {
		return nil
	}
	slices.SortFunc(listed, func(a, b v1alpha1.ProposeRepository) int { return strings.Compare(a.Repository, b.Repository) })
	if !slices.Contains(roleagent.ProposeTools(c, level, roleagent.ProposeSlot), mecanoagent.ProposeTool) {
		b.unavailable = append(b.unavailable, fmt.Sprintf("the propose connector %s offers no %s classed propose: %s", name, mecanoagent.ProposeTool, pullRequestsWithout))
		return nil
	}
	// The verdict read is on the rule rendered now: a policy that still
	// carries the rule of other repositories, or a verdict on an older
	// generation, keeps the route closed until the gateway has read the
	// rule this reconcile renders.
	rule := ProposeCallRule(listed)
	if why := proposeRuleTooLarge(name, rule); why != "" {
		// No route: the one rendered before, if any, is pruned.
		b.unavailable = append(b.unavailable, why+": "+pullRequestsWithout)
		return nil
	}
	enforced, problem, err := routes.CallRuleEnforced(ctx, r.Client, role, name, rule)
	if err != nil {
		return err
	}
	var admitted []string
	switch {
	case m.Spec.Suspend:
		// Conservative: a suspended Mécano runs no maintenance, so its
		// write tool is not left open on the gateway meanwhile.
		b.unavailable = append(b.unavailable, "spec.suspend is set: the propose route admits nothing")
	case enforced:
		admitted = []string{mecanoagent.ProposeTool}
		b.agent[name] = admitted
	default:
		b.unavailable = append(b.unavailable, problem+": "+pullRequestsWithout+" until the gateway enforces it")
	}
	b.routes = append(b.routes, routes.MCP{Connector: name, Backend: "mcp-" + name, Tools: admitted, CallRule: rule})
	if !meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionReady) {
		b.unavailable = append(b.unavailable, fmt.Sprintf("propose connector %s is not Ready", name))
	}
	return nil
}
