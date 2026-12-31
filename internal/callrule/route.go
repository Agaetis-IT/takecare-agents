// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package callrule is the argument rule of a route whose tool the operator
// alone calls: what the route's state is, from the gateway's status of the
// rule and from the canaries of the role's last run, and the lines that say
// it (spec 10 §8, spec 19 §11). It is shared by the roles that read a
// metrics connector; each keeps its own rule.
package callrule

import (
	"context"
	"fmt"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const (
	// NotEnforced is a run's line while the gateway does not enforce the
	// rule: the run does not call the tool then.
	NotEnforced = "the gateway does not enforce the argument rule on the metrics route"
	// LetThrough is its line when the gateway's status said the rule is
	// enforced but the gateway let the canary through.
	LetThrough = "the gateway let through a call its argument rule on the metrics route refuses"
	// NotChecked is its line when the canary got neither a refusal nor an
	// answer: the rule is unproven, never read as enforced.
	NotChecked = "the gateway's argument rule on the metrics route could not be checked"
	// CanaryClosed is its line when a canary passed the argument rule and
	// the route's tool list refused it: the rule is not enforced. It says
	// nothing of the role's own tool: no route lists the canary's.
	CanaryClosed = "the gateway's argument rule on the metrics route is not enforced; the route's tool list refused the canary"
)

// Record is what the canary of a role's last completed run left on a
// connector: the run, as a person reads it, and its line; the zero Record
// when it left none.
type Record struct {
	Run, Reason string
	// Proven says the rule refused the canary.
	Proven bool
}

// Problem says whether the line keeps the route closed.
func (r Record) Problem() bool {
	return r.Reason == LetThrough || r.Reason == NotChecked || r.Reason == CanaryClosed
}

// Route is whether the metrics route admits the tool by name, and what
// ConnectorsReady says about it.
type Route struct {
	Open    bool
	Problem string
	// Canary says the state comes from a run's canary (closed by one, or
	// reopened by a proof), the transitions a person should see; a route
	// closed by the status alone, as before the gateway accepts the rule,
	// is reported by the condition only.
	Canary bool
}

// State decides the metrics route (spec 10 §8), in one place: closed while
// the gateway's status refuses the rule, and from a run whose canary was
// not refused until a run's canary is refused again; open otherwise.
func State(statusOK bool, statusProblem string, last Record) Route {
	switch {
	case !statusOK:
		return Route{Problem: statusProblem}
	case last.Problem():
		return Route{Problem: fmt.Sprintf("%s: %s", last.Run, last.Reason), Canary: true}
	}
	return Route{Open: true, Canary: last.Proven}
}

// unproven is why a route that waits for its proof is closed.
const unproven = "the gateway's argument rule on the metrics route is not proven yet"

// ProvenState is State for a route that opens on a proof only: closed too
// until a run's canaries have been refused. Such a role records each
// proof, on an open route too.
func ProvenState(statusOK bool, statusProblem string, last Record) Route {
	if statusOK && !last.Problem() && !last.Proven {
		return Route{Problem: unproven}
	}
	return State(statusOK, statusProblem, last)
}

// Admits says whether a metrics route's MCP authorization admits exactly
// the tool, as the gateway has it now; found is false before the first
// rendering.
func Admits(ctx context.Context, c client.Reader, role routes.Role, connector, tool string) (admits, found bool, err error) {
	policy := &unstructured.Unstructured{}
	policy.SetGroupVersionKind(routes.PolicyGVK)
	err = c.Get(ctx, client.ObjectKey{Namespace: role.Namespace, Name: routes.MCPPolicyName(role, connector)}, policy)
	switch {
	case apierrors.IsNotFound(err):
		return false, false, nil
	case err != nil:
		return false, false, fmt.Errorf("get the tool list of %s: %w", connector, err)
	}
	exprs, _, _ := unstructured.NestedStringSlice(policy.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	return slices.Equal(exprs, []string{routes.Expression([]string{tool})}), true, nil
}
