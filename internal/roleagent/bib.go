// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleagent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Bib is the Bib of a role's agent (ADR 0030), the same for every role:
// the sidecar rendered into its pod and the policy on each of its routes.
type Bib struct {
	Sidecar bib.Sidecar
	// Keys are the cluster's issuer and keys as last read whole
	// (bib.Reader.Keys).
	Keys func() bib.Keys
	// Operator is the operator's own subject (bib.Subject of its namespace
	// and ServiceAccount), admitted on every route it calls itself: the
	// Intendant's and the Mécano's MCP routes (ADR 0030, decision 5).
	Operator string
}

// Render is the agent's sidecar, dialing the gateway of gatewayURL, and
// the base URL the agent reaches the gateway through: the sidecar's
// loopback address. A nil Bib renders no sidecar and keeps gatewayURL.
func (b *Bib) Render(gatewayURL string) (*engine.Sidecar, string, error) {
	if b == nil {
		return nil, gatewayURL, nil
	}
	upstream, err := bib.Upstream(gatewayURL)
	if err != nil {
		return nil, "", fmt.Errorf("render the Bib sidecar: %w", err)
	}
	return &engine.Sidecar{Container: b.Sidecar.Container(upstream), Volumes: []corev1.Volume{bib.Volume()}}, bib.LoopbackURL(), nil
}

// BibState is the Bib's state on a role's routes, for its readiness.
type BibState struct {
	// InForce is set when every route's policy is applied and accepted
	// whole by the gateway.
	InForce bool
	// Rejected is set when the gateway refuses one, or accepts it in part.
	Rejected bool
	Message  string
}

// Route is one of a role's routes and the subjects its Bib policy admits:
// the agent's, and the operator's on a route it calls itself (ADR 0030,
// decision 5).
type Route struct {
	Name     string
	Subjects []string
	// OperatorOnly marks a route only the operator calls, the role's A2A
	// route: its policy waits for no agent's roll and is applied at once.
	OperatorOnly bool
}

// A2A is the role's A2A route, which admits the operator alone in 1.0
// (ADR 0030, decision 5): its runs and its agent-card checks.
func (b *Bib) A2A(role routes.Role) Route {
	return Route{Name: routes.A2ARouteName(role), Subjects: []string{b.Operator}, OperatorOnly: true}
}

// Routes gives each named route the same subjects.
func Routes(names []string, subjects ...string) []Route {
	out := make([]Route, 0, len(names))
	for _, n := range names {
		out = append(out, Route{Name: n, Subjects: subjects})
	}
	return out
}

// Policies applies the Bib policy of each of the role's routes, with the
// current keys and the route's subjects (ADR 0030, decision 8): a route's
// policy is applied once the agent is Ready at the render that carries
// the sidecar (agentReady), which the sidecar's readiness probe makes a
// proof that it serves; once applied, it is applied again at every call,
// whatever the agent's readiness, and never withdrawn: only the route's
// removal (routes.Prune) removes it. Then it reads the gateway's verdict
// on each. Routes no agent calls, only the operator, pass agentReady true:
// there is no roll to wait for.
func (b *Bib) Policies(ctx context.Context, c client.Client, role routes.Role, rs []Route, agentReady bool) (BibState, error) {
	keys := b.Keys()
	pending := 0
	routeNames := make([]string, 0, len(rs))
	for _, r := range rs {
		routeNames = append(routeNames, r.Name)
	}
	for _, r := range rs {
		// An unknown subject (no operator subject in a test) is no subject:
		// never an empty string in the rule.
		subjects := slices.DeleteFunc(slices.Clone(r.Subjects), func(s string) bool { return s == "" })
		policy := bib.AgentPolicy(role.Namespace, r.Name, keys, subjects)
		current, err := read(ctx, c, role.Namespace, policy.GetName())
		if err != nil {
			return BibState{}, err
		}
		if current == nil && !agentReady && !r.OperatorOnly {
			pending++
			continue
		}
		if err := routes.ApplyBib(ctx, c, role, policy); err != nil {
			return BibState{}, err
		}
	}
	if pending > 0 {
		return BibState{Message: fmt.Sprintf("the Bib is not yet in force on %d of the agent's %d routes: they keep their path identity until the agent is Ready with its sidecar", pending, len(routeNames))}, nil
	}
	for _, route := range routeNames {
		name := route + bib.PolicySuffix
		current, err := read(ctx, c, role.Namespace, name)
		if err != nil {
			return BibState{}, err
		}
		if current == nil {
			return BibState{Message: fmt.Sprintf("the Bib policy %s is not in the cache yet", name)}, nil
		}
		if verdict, rejected := accepted(current); verdict != "" {
			return BibState{Rejected: rejected, Message: verdict}, nil
		}
	}
	if !keys.Known() {
		// Applied, and refusing every call until the keys are read.
		return BibState{Rejected: true, Message: "the Bib policies refuse every call: the cluster's issuer and keys are not known (see the platform's BibReady)"}, nil
	}
	return BibState{InForce: true, Message: fmt.Sprintf("the Bib is in force on the agent's %d routes", len(routeNames))}, nil
}

// InForce says whether a role's route has its Bib policy, accepted whole
// by the gateway at its generation: only then does the operator present
// its own token on it (ADR 0030, decision 5). Before, the route keeps its
// path identity and forwards a bearer to the server behind it, so the
// token is not sent.
func InForce(ctx context.Context, c client.Reader, namespace, route string) (bool, error) {
	current, err := read(ctx, c, namespace, route+bib.PolicySuffix)
	if err != nil || current == nil {
		return false, err
	}
	verdict, _ := accepted(current)
	return verdict == "", nil
}

// Verdict is the gateway's verdict on a Bib policy at its generation:
// empty when accepted whole; otherwise why not, and whether the gateway
// refused it (rejected) rather than not yet read it.
func Verdict(policy *unstructured.Unstructured) (message string, rejected bool) {
	return accepted(policy)
}

// CarryEngineReady merges the Bib's state into a role's EngineReady, as
// the engine and the agent's card set it (ready, reason): a Ready agent
// takes the Bib's state (SetEngineReady); an agent True for another
// reason (a held render) turns False on a refused policy.
func (s BibState) CarryEngineReady(ready bool, reason string, set func(condType string, ok bool, reason, message string)) {
	switch {
	case ready && reason == reasonReady:
		s.SetEngineReady(set)
	case s.Rejected && ready:
		set(v1alpha1.ConditionEngineReady, false, v1alpha1.ReasonBibRejected, s.Message)
	}
}

// SetEngineReady carries the Bib's state into a role's EngineReady, once
// the engine and the agent's card said Ready: True with BibPending while
// the Bib is not in force (the agent works, its routes keep their path
// identity), False with BibRejected when the gateway refuses a policy.
func (s BibState) SetEngineReady(set func(condType string, ok bool, reason, message string)) {
	switch {
	case s.InForce:
	case s.Rejected:
		set(v1alpha1.ConditionEngineReady, false, v1alpha1.ReasonBibRejected, s.Message)
	default:
		set(v1alpha1.ConditionEngineReady, true, v1alpha1.ReasonBibPending, s.Message)
	}
}

// reasonReady is every role's EngineReady reason for an agent the engine
// runs and whose card answers.
const reasonReady = "Ready"

func read(ctx context.Context, c client.Reader, namespace, name string) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(bib.PolicyGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, u); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get policy %s: %w", name, err)
	}
	return u, nil
}

// accepted reads the gateway's verdict on a policy at its generation:
// empty when an ancestor accepted it whole; otherwise why not, and whether
// the gateway refused it. Accepted True with the reason PartiallyValid
// means the gateway dropped a part it could not resolve, such as the JWT
// provider (agentgateway v1.7.0, PolicyConditionMap): a refusal here.
func accepted(u *unstructured.Unstructured) (string, bool) {
	items, _, _ := unstructured.NestedSlice(u.Object, "status", "ancestors")
	found := false
	for _, it := range items {
		m, _ := it.(map[string]any)
		conds, _, _ := unstructured.NestedSlice(m, "conditions")
		for _, c := range conds {
			cond, _ := c.(map[string]any)
			if cond["type"] != "Accepted" || !observed(cond, u.GetGeneration()) {
				continue
			}
			reason, _ := cond["reason"].(string)
			msg, _ := cond["message"].(string)
			if cond["status"] != "True" || reason == "PartiallyValid" {
				return fmt.Sprintf("the gateway refuses the Bib policy %s: %s %s", u.GetName(), printable(reason), printable(msg)), true
			}
			found = true
		}
	}
	if !found {
		return fmt.Sprintf("the gateway has not accepted the Bib policy %s yet", u.GetName()), false
	}
	return "", false
}

func observed(cond map[string]any, generation int64) bool {
	switch v := cond["observedGeneration"].(type) {
	case int64:
		return v == generation
	case float64:
		return int64(v) == generation
	}
	return false
}

// maxGatewayMessage bounds a message the gateway wrote, in runes.
const maxGatewayMessage = 256

// printable folds a message the gateway wrote onto one line, without
// control or format characters, and bounds it.
func printable(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			if unicode.IsSpace(r) {
				return ' '
			}
			return -1
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > maxGatewayMessage {
		s = string(r[:maxGatewayMessage]) + "..."
	}
	return s
}
