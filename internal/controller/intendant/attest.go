// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/discovery"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// maxBibDrift bounds status.inventory.bibDrift; bibDrifts counts them all.
const maxBibDrift = 50

// bibRole is a role whose agents carry a Bib: its resource's kind, and
// the prefix of its Agent's name, which a role names with its prefix and
// its own name.
type bibRole struct{ kind, agentPrefix string }

// bibRoles are the roles whose agents carry a Bib, by the value of their
// agents' role label.
var bibRoles = map[string]bibRole{
	"doc":    {v1alpha1.KindTakeCareDoc, v1alpha1.DocAgentPrefix},
	"kine":   {v1alpha1.KindTakeCareKine, v1alpha1.KineAgentPrefix},
	"mecano": {v1alpha1.KindTakeCareMecano, v1alpha1.MecanoAgentPrefix},
	"guide":  {v1alpha1.KindTakeCareGuide, v1alpha1.GuideAgentPrefix},
	Kind:     {v1alpha1.KindTakeCareIntendant, v1alpha1.IntendantAgentPrefix},
	"coach":  {v1alpha1.KindTakeCareCoach, v1alpha1.CoachAgentPrefix},
}

// operatorCalls are the roles all of whose MCP routes the operator calls
// itself, with its own token (ADR 0030, decision 5). The Coach is not one:
// it calls some of them only (coachagent.OperatorRoutes).
var operatorCalls = map[string]bool{"mecano": true, Kind: true}

// ownAgent is a TakeCare agent as the attestation reads it.
type ownAgent struct {
	name, role, owner, ownerNS string
	sidecar                    bool
}

// attestation is what the survey attests of TakeCare's own agents: each
// agent's subject and state, and the drift lines.
type attestation struct {
	subjects map[string]string
	states   map[string]v1alpha1.BibState
	drift    []v1alpha1.BibDrift
}

// cached reads what a survey takes from the operator's cache: TakeCare's
// own items of the inventory, and the attestation of their Bib against
// the platform's Gateway.
func (w *Runner) cached(ctx context.Context, in *v1alpha1.TakeCareIntendant, p *v1alpha1.TakeCarePlatform) ([]discovery.Item, attestation, error) {
	own, err := w.ownItems(ctx, in)
	if err != nil {
		return nil, attestation{}, err
	}
	gateway := ""
	if p.Spec.Gateway.GatewayRef != nil {
		gateway = p.Spec.Gateway.GatewayRef.Name
	}
	attested, err := w.attest(ctx, in, gateway)
	return own, attested, err
}

// attest is the Intendant's attestation of the Bib (spec 16 §17.1, ADR
// 0030, decision 6), from the operator's cache only: the engine
// namespace's Agents that a role owns, their role's routes and the
// policies of the operator namespace. It writes nothing and reads no pods:
// the sidecar is attested on the Agent. A drift is a line, never a repair.
// gateway names the platform's Gateway, whose policies concern every
// route.
func (w *Runner) attest(ctx context.Context, in *v1alpha1.TakeCareIntendant, gateway string) (attestation, error) {
	out := attestation{subjects: map[string]string{}, states: map[string]v1alpha1.BibState{}}
	if w.Bib == nil || w.EngineNamespace == "" {
		return out, nil
	}
	agents, err := w.ownAgents(ctx, in.Namespace)
	if err != nil {
		return out, err
	}
	policies, err := w.listPolicies(ctx, in.Namespace)
	if err != nil {
		return out, err
	}
	keys := w.Bib.Keys()
	drift := map[v1alpha1.BibDrift]bool{}
	// A policy on the Gateway or a listener concerns every agent: none of
	// them is in force while it stands.
	everyAgent := foreign(policies, nil, gateway)
	for _, f := range everyAgent {
		drift[f] = true
	}
	for _, a := range agents {
		lines, pendingOnly, err := w.attestAgent(ctx, a, policies, keys)
		if err != nil {
			return out, err
		}
		out.subjects[a.name] = bib.Subject(w.EngineNamespace, a.name)
		pending := false
		if pendingOnly && a.sidecar {
			if pending, err = w.bibPending(ctx, a); err != nil {
				return out, err
			}
		}
		switch {
		case pending:
			out.states[a.name] = v1alpha1.BibPending
			continue // a policy not yet applied is the role's BibPending, not a drift
		case len(lines) == 0 && len(everyAgent) == 0 && keys.Known():
			out.states[a.name] = v1alpha1.BibInForce
		default:
			out.states[a.name] = v1alpha1.BibMissing
		}
		for _, l := range lines {
			drift[l] = true
		}
	}
	for d := range drift {
		out.drift = append(out.drift, d)
	}
	slices.SortFunc(out.drift, func(x, y v1alpha1.BibDrift) int {
		return cmp.Or(cmp.Compare(x.Agent, y.Agent), cmp.Compare(x.Reason, y.Reason), cmp.Compare(x.Ref, y.Ref))
	})
	return out, nil
}

// apply writes the attestation into the inventory: the subject and the
// state on each listed TakeCare agent, the count and the first
// maxBibDrift drift lines.
func (a attestation) apply(inv *v1alpha1.Inventory, engineNamespace string) {
	for i := range inv.Items {
		it := &inv.Items[i]
		if it.Kind != discovery.ItemAgent || it.Namespace != engineNamespace {
			continue
		}
		if s, ok := a.subjects[it.Name]; ok && len(s) <= maxSubject {
			it.Subject, it.Bib = s, a.states[it.Name]
		}
	}
	inv.BibDrifts = int32(len(a.drift)) //nolint:gosec // bounded by the cluster's objects
	inv.BibDrift = a.drift[:min(len(a.drift), maxBibDrift)]
	if len(inv.BibDrift) == 0 {
		inv.BibDrift = nil
	}
}

// maxSubject is status.inventory.items[].subject's bound in the API.
const maxSubject = 339

// ownAgents are the engine namespace's Agents that a role of namespace
// owns, with whether each carries the Bib sidecar with the pinned image.
// An engine object is trusted as a role's only when its name and owner
// namespace match: its owner namespace is namespace, and its name is the
// role's agent prefix and the owner's name. Any other Agent is not
// attested.
func (w *Runner) ownAgents(ctx context.Context, namespace string) ([]ownAgent, error) {
	var out []ownAgent
	for _, gvk := range w.AgentKinds {
		if gvk.Kind != discovery.ItemAgent {
			continue
		}
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		if err := w.Client.List(ctx, list, client.InNamespace(w.EngineNamespace)); err != nil {
			return nil, fmt.Errorf("list the engine's %s: %w", gvk.Kind, err)
		}
		for i := range list.Items {
			o := &list.Items[i]
			l := o.GetLabels()
			role := l[v1alpha1.LabelRole]
			r, ok := bibRoles[role]
			if !ok || l[ownerLabel] == "" || namespace == "" || l[ownerNSLabel] != namespace ||
				o.GetName() != r.agentPrefix+l[ownerLabel] {
				continue
			}
			// The name and the labels are written by the same hand: the
			// agent is a role's only once that role is read in namespace.
			switch exists, err := w.roleExists(ctx, r.kind, namespace, l[ownerLabel]); {
			case err != nil:
				return nil, err
			case !exists:
				continue
			}
			out = append(out, ownAgent{name: o.GetName(), role: l[v1alpha1.LabelRole], owner: l[ownerLabel], ownerNS: l[ownerNSLabel], sidecar: w.hasSidecar(o)})
		}
	}
	slices.SortFunc(out, func(x, y ownAgent) int { return cmp.Compare(x.name, y.name) })
	return out, nil
}

// roleExists says whether a role of kind named name exists in namespace;
// a name no role may bear is no role, without a read.
func (w *Runner) roleExists(ctx context.Context, kind, namespace, name string) (bool, error) {
	if len(validation.IsDNS1123Subdomain(name)) > 0 {
		return false, nil
	}
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: v1alpha1.GroupVersion.Group, Version: v1alpha1.GroupVersion.Version, Kind: kind})
	switch err := w.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, u); {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("get the %s %s of an engine agent: %w", kind, name, err)
	}
	return true, nil
}

// The labels that name a role agent's owner (OwnerLabels of each role).
const (
	ownerLabel   = "takecare.agaetis.fr/owner"
	ownerNSLabel = "takecare.agaetis.fr/owner-ns"
)

// hasSidecar says whether an Agent carries the Bib sidecar: a container
// named bib.SidecarName among spec.declarative.deployment.extraContainers
// (kagent v0.10.7), with the pinned image.
func (w *Runner) hasSidecar(o *unstructured.Unstructured) bool {
	cs, _, _ := unstructured.NestedSlice(o.Object, "spec", "declarative", "deployment", "extraContainers")
	for _, c := range cs {
		m, _ := c.(map[string]any)
		if m["name"] == bib.SidecarName && m["image"] == w.Bib.Sidecar.Image && w.Bib.Sidecar.Image != "" {
			return true
		}
	}
	return false
}

func (w *Runner) listPolicies(ctx context.Context, namespace string) ([]unstructured.Unstructured, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(bib.PolicyGVK.GroupVersion().WithKind(bib.PolicyGVK.Kind + "List"))
	if err := w.Client.List(ctx, list, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list the gateway's policies: %w", err)
	}
	return list.Items, nil
}

// attestAgent reads one agent's Bib: the sidecar, each model and MCP route
// of its role with its policy, and the other policies on those routes and
// their backends. pendingOnly is set when every line is a policy not yet
// applied or not yet accepted, which the role's BibPending explains.
func (w *Runner) attestAgent(ctx context.Context, a ownAgent, policies []unstructured.Unstructured, keys bib.Keys) ([]v1alpha1.BibDrift, bool, error) {
	var lines []v1alpha1.BibDrift
	pendingOnly := true
	if !a.sidecar {
		lines = append(lines, v1alpha1.BibDrift{Reason: v1alpha1.BibDriftNoSidecar, Agent: a.name, Ref: "Agent/" + a.name})
		pendingOnly = false
	}
	rs, err := w.roleRoutes(ctx, a)
	if err != nil {
		return nil, false, err
	}
	byName := map[string]*unstructured.Unstructured{}
	for i := range policies {
		byName[policies[i].GetName()] = &policies[i]
	}
	agent := bib.Subject(w.EngineNamespace, a.name)
	var beside map[string]bool // the Coach's MCP routes that admit the operator besides
	alone := ""                // and the one that admits it alone
	if a.role == coachagent.Kind {
		var c v1alpha1.TakeCareCoach
		if err := w.Client.Get(ctx, client.ObjectKey{Namespace: a.ownerNS, Name: a.owner}, &c); err != nil {
			return nil, false, fmt.Errorf("get the Coach %s of an engine agent: %w", a.owner, err)
		}
		beside, alone = coachagent.OperatorRoutes(&c)
	}
	for _, r := range rs {
		ref := "AgentgatewayPolicy/" + r.name + bib.PolicySuffix
		p := byName[r.name+bib.PolicySuffix]
		if p == nil {
			lines = append(lines, v1alpha1.BibDrift{Reason: v1alpha1.BibDriftNoPolicy, Agent: a.name, Ref: "HTTPRoute/" + r.name})
			continue
		}
		if verdict, rejected := roleagent.Verdict(p); verdict != "" {
			if rejected {
				pendingOnly = false
			}
			lines = append(lines, v1alpha1.BibDrift{Reason: v1alpha1.BibDriftNotAccepted, Agent: a.name, Ref: ref})
			continue
		}
		if !keys.Known() {
			continue // no issuer to compare: the platform's BibReady says why
		}
		subjects := make([]string, 0, 2)
		switch {
		case r.a2a, r.mcp && r.name == alone:
			// The A2A route admits the operator alone: its runs and the
			// Doc's card probe (lot B3). So does the Coach's metrics route,
			// its collector's.
			subjects = append(subjects, w.Bib.Operator)
		case r.mcp && (operatorCalls[a.role] || beside[r.name]) && w.Bib.Operator != "":
			subjects = append(subjects, agent, w.Bib.Operator)
		default:
			subjects = append(subjects, agent)
		}
		if reason := compare(p, keys.Issuer, subjects); reason != "" {
			lines = append(lines, v1alpha1.BibDrift{Reason: reason, Agent: a.name, Ref: ref})
			pendingOnly = false
		}
	}
	for _, f := range foreign(policies, rs, "") {
		f.Agent = a.name
		lines = append(lines, f)
		pendingOnly = false
	}
	return lines, pendingOnly && len(lines) > 0, nil
}

// roleRoute is one model, MCP or A2A route of a role, and the backends it
// leads to.
type roleRoute struct {
	name     string
	mcp, a2a bool
	backends []string
	labels   map[string]string
}

// roleRoutes are the model, MCP and A2A routes of an agent's role, by the
// role's label on them.
func (w *Runner) roleRoutes(ctx context.Context, a ownAgent) ([]roleRoute, error) {
	key := a.role + "." + a.owner
	if len(validation.IsValidLabelValue(key)) > 0 {
		// No route bears a label no label may hold.
		return nil, nil
	}
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(routes.HTTPRouteGVK.GroupVersion().WithKind(routes.HTTPRouteGVK.Kind + "List"))
	if err := w.Client.List(ctx, list, client.InNamespace(a.ownerNS), client.MatchingLabels{routes.RoleLabel: key}); err != nil {
		return nil, fmt.Errorf("list the routes of %s %s: %w", a.role, a.owner, err)
	}
	prefix := routes.NamePrefix(routes.Role{Kind: a.role, Name: a.owner})
	var out []roleRoute
	for _, r := range list.Items {
		rest, ok := strings.CutPrefix(r.GetName(), prefix)
		if !ok {
			continue
		}
		var rr roleRoute
		switch {
		case strings.HasPrefix(rest, "model-"):
		case strings.HasPrefix(rest, "mcp-"):
			rr.mcp = true
		case rest == "a2a":
			rr.a2a = true
		default:
			continue
		}
		rr.name, rr.labels = r.GetName(), r.GetLabels()
		rules, _, _ := unstructured.NestedSlice(r.Object, "spec", "rules")
		for _, rule := range rules {
			refs, _, _ := unstructured.NestedSlice(rule.(map[string]any), "backendRefs")
			for _, b := range refs {
				if n, _ := b.(map[string]any)["name"].(string); n != "" {
					rr.backends = append(rr.backends, n)
				}
			}
		}
		out = append(out, rr)
	}
	slices.SortFunc(out, func(x, y roleRoute) int { return cmp.Compare(x.name, y.name) })
	return out, nil
}

// compare says how a Bib policy differs from the one the role declares:
// IssuerMismatch when its provider or its rule names another issuer,
// SubjectMismatch when its rule admits other subjects than expected.
func compare(p *unstructured.Unstructured, issuer string, subjects []string) v1alpha1.BibDriftReason {
	providers, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "jwtAuthentication", "providers")
	if len(providers) != 1 {
		return v1alpha1.BibDriftIssuer
	}
	if iss, _ := providers[0].(map[string]any)["issuer"].(string); iss != issuer {
		return v1alpha1.BibDriftIssuer
	}
	exprs, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	want := bib.AgentExpression(issuer, subjects)
	if len(exprs) == 1 && exprs[0] == want {
		return ""
	}
	issuerPrefix := strings.SplitAfter(bib.AgentExpression(issuer, nil), "&& ")[0]
	if len(exprs) != 1 || !strings.HasPrefix(exprs[0], issuerPrefix) {
		return v1alpha1.BibDriftIssuer
	}
	return v1alpha1.BibDriftSubject
}

// foreign are the drift lines of the policies that are not the Bib's own
// and weaken it (ADR 0030, decision 6): on a role route (rs), a JWT block,
// which replaces the Bib's provider, an Allow, or inheritance Override
// with an authorization; on a route's backend, an Allow or an Override.
// With gateway set, the same on the platform's Gateway, a listener of it
// or a ListenerSet, which concern every route. TakeCare renders none of
// these: its own policies Require.
func foreign(policies []unstructured.Unstructured, rs []roleRoute, gateway string) []v1alpha1.BibDrift {
	var out []v1alpha1.BibDrift
	for i := range policies {
		p := &policies[i]
		if strings.HasSuffix(p.GetName(), bib.PolicySuffix) && targetsOnlyOwnRoute(p) {
			continue // a Bib policy, read by attestAgent
		}
		onRoute, onBackend := false, false
		for _, t := range targets(p) {
			switch {
			case gateway != "" && t.kind == "Gateway" && t.matches(gateway, nil):
				onRoute = true
			case gateway != "" && t.kind == "ListenerSet":
				onRoute = true
			case gateway == "" && t.kind == "HTTPRoute":
				for _, r := range rs {
					if t.matches(r.name, r.labels) {
						onRoute = true
					}
				}
			case gateway == "" && (t.kind == "AgentgatewayBackend" || t.kind == "Service"):
				for _, r := range rs {
					for _, b := range r.backends {
						if t.matches(b, nil) {
							onBackend = true
						}
					}
				}
			}
		}
		if !onRoute && !onBackend {
			continue
		}
		ref := "AgentgatewayPolicy/" + p.GetName()
		if _, jwt, _ := unstructured.NestedMap(p.Object, "spec", "traffic", "jwtAuthentication"); jwt && onRoute {
			out = append(out, v1alpha1.BibDrift{Reason: v1alpha1.BibDriftForeignJWT, Ref: ref})
		}
		authz, hasAuthz, _ := unstructured.NestedMap(p.Object, "spec", "traffic", "authorization")
		if action, _ := authz["action"].(string); hasAuthz && action == "Allow" {
			out = append(out, v1alpha1.BibDrift{Reason: v1alpha1.BibDriftForeignAllow, Ref: ref})
		}
		if inh, _, _ := unstructured.NestedString(p.Object, "spec", "strategy", "inheritance"); hasAuthz && inh == "Override" {
			out = append(out, v1alpha1.BibDrift{Reason: v1alpha1.BibDriftOverrideLock, Ref: ref})
		}
	}
	return out
}

// targetsOnlyOwnRoute says whether a policy named <route>-bib targets
// that route alone: the Bib's own shape.
func targetsOnlyOwnRoute(p *unstructured.Unstructured) bool {
	ts := targets(p)
	return len(ts) == 1 && ts[0].kind == "HTTPRoute" && ts[0].name+bib.PolicySuffix == p.GetName()
}

// target is one targetRef, or one targetSelector by its labels.
type target struct {
	kind, name string
	selector   map[string]string
}

func (t target) matches(name string, labels map[string]string) bool {
	if t.selector == nil {
		return t.name == name
	}
	if labels == nil {
		return false
	}
	return selectorMatches(t.selector, labels)
}

func selectorMatches(sel, labels map[string]string) bool {
	for k, v := range sel {
		if labels[k] != v {
			return false
		}
	}
	return len(sel) > 0
}

// targets are a policy's targetRefs and targetSelectors (agentgateway
// v1.7.0, AgentgatewayPolicySpec).
func targets(p *unstructured.Unstructured) []target {
	refs, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetRefs")
	sels, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetSelectors")
	out := make([]target, 0, len(refs)+len(sels))
	for _, r := range refs {
		m, _ := r.(map[string]any)
		kind, _ := m["kind"].(string)
		name, _ := m["name"].(string)
		out = append(out, target{kind: kind, name: name})
	}
	for _, s := range sels {
		m, _ := s.(map[string]any)
		kind, _ := m["kind"].(string)
		labels, _, _ := unstructured.NestedStringMap(m, "matchLabels")
		out = append(out, target{kind: kind, selector: labels})
	}
	return out
}

// bibPending says whether the agent's role reports its EngineReady with
// the reason BibPending: its policies wait for the agent's roll.
func (w *Runner) bibPending(ctx context.Context, a ownAgent) (bool, error) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: v1alpha1.GroupVersion.Group, Version: v1alpha1.GroupVersion.Version, Kind: bibRoles[a.role].kind})
	if err := w.Client.Get(ctx, client.ObjectKey{Namespace: a.ownerNS, Name: a.owner}, u); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	raw, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	var conds []metav1.Condition
	for _, c := range raw {
		m, _ := c.(map[string]any)
		t, _ := m["type"].(string)
		s, _ := m["status"].(string)
		r, _ := m["reason"].(string)
		conds = append(conds, metav1.Condition{Type: t, Status: metav1.ConditionStatus(s), Reason: r})
	}
	c := meta.FindStatusCondition(conds, v1alpha1.ConditionEngineReady)
	return c != nil && c.Reason == v1alpha1.ReasonBibPending, nil
}
