// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// AGT-02 (spec 17 §5, ADR 0030, decision 9): a TakeCare agent's identity
// is its Bib, each route of its role with its own policy, on the cluster's
// issuer and the subjects the route admits; a customer's agent has one
// only through the Ranger's Identity Marker, which TakeCare does not render
// yet.
func TestAGT02(t *testing.T) {
	type evidence struct {
		Ref    v1alpha1.ObjectReference
		Field  string
		Reason v1alpha1.FindingReason
	}
	routeOf := func(inv *Inventory, kind string) *RoleRoute {
		rs := inv.RoleRoutes[docRole().Key()]
		for i := range rs {
			if rs[i].Kind == kind {
				return &rs[i]
			}
		}
		t.Fatalf("no %s route", kind)
		return nil
	}
	policyRef := func(inv *Inventory, kind string) v1alpha1.ObjectReference {
		return v1alpha1.ObjectReference{Group: policyGK.group, Kind: policyGK.kind, Namespace: opNS, Name: routeOf(inv, kind).Bib.Name}
	}
	customer := func(inv *Inventory) {
		inv.Agents = append(inv.Agents, Agent{Ref: agentRef("shop", "helper")})
	}
	docRef := healthy().Agents[0].Ref
	const authorization, jwtAuthentication = "spec.traffic.authorization", "spec.traffic.jwtAuthentication"
	for _, tc := range []struct {
		name   string
		mutate func(*Inventory)
		want   func(*Inventory) []evidence
	}{
		{"a customer's agent, the Ranger without an Identity Marker", customer, func(*Inventory) []evidence {
			return []evidence{{rangerRef, "spec", v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"a customer's agent, no Ranger", func(inv *Inventory) { customer(inv); inv.Ranger = nil }, func(*Inventory) []evidence {
			return []evidence{{rangerRef, "", v1alpha1.ReasonRangerAbsent}}
		}},
		{"a role with no route read", func(inv *Inventory) { delete(inv.RoleRoutes, docRole().Key()) }, func(*Inventory) []evidence {
			return []evidence{{docRef, "metadata.labels", v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"a route without its policy", func(inv *Inventory) { routeOf(inv, RouteModel).Bib = nil }, func(inv *Inventory) []evidence {
			return []evidence{{routeRef(opNS, routeOf(inv, RouteModel).Name), "spec.rules", v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"a policy the gateway refused", func(inv *Inventory) { routeOf(inv, RouteMCP).Bib.Verdict = "refused" }, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteMCP), "status.ancestors", v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"another issuer", func(inv *Inventory) { routeOf(inv, RouteModel).Bib.Issuers = []string{"https://other"} }, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteModel), jwtAuthentication, v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"a policy retargeted to another route", func(inv *Inventory) {
			routeOf(inv, RouteModel).Bib.Targets = []string{routeOf(inv, RouteMCP).Name}
		}, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteModel), "spec.targetRefs", v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"a policy with a second target", func(inv *Inventory) {
			p := routeOf(inv, RouteMCP).Bib
			p.Targets = append(p.Targets, "Gateway/agentgateway-proxy")
		}, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteMCP), "spec.targetRefs", v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"a JWT mode that is not Strict", func(inv *Inventory) { routeOf(inv, RouteA2A).Bib.Mode = "Optional" }, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteA2A), jwtAuthentication, v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"another audience", func(inv *Inventory) {
			routeOf(inv, RouteModel).Bib.Audiences = []string{"https://kubernetes.default.svc"}
		}, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteModel), jwtAuthentication, v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"no audience", func(inv *Inventory) { routeOf(inv, RouteMCP).Bib.Audiences = nil }, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteMCP), jwtAuthentication, v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"the agent on its A2A route", func(inv *Inventory) {
			routeOf(inv, RouteA2A).Bib.Expressions = []string{bib.AgentExpression(bibIssuer, []string{operatorSubject, bib.Subject(engNS, docAgent)})}
		}, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteA2A), authorization, v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"the operator on the Doc's MCP route", func(inv *Inventory) {
			routeOf(inv, RouteMCP).Bib.Expressions = []string{bib.AgentExpression(bibIssuer, []string{operatorSubject, bib.Subject(engNS, docAgent)})}
		}, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteMCP), authorization, v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"a rule that is not the operator's (no Require)", func(inv *Inventory) { routeOf(inv, RouteModel).Bib.Expressions = nil }, func(inv *Inventory) []evidence {
			return []evidence{{policyRef(inv, RouteModel), authorization, v1alpha1.ReasonNoIdentityMarker}}
		}},
		{"the issuer not read: verdicts alone", func(inv *Inventory) {
			inv.BibIssuer = ""
			routeOf(inv, RouteModel).Bib.Issuers = nil
			routeOf(inv, RouteModel).Bib.Expressions = []string{"false"}
		}, func(*Inventory) []evidence { return nil }},
		{"the Mécano's MCP route admits the operator besides", func(inv *Inventory) {
			mecano := &Role{Kind: "mecano", Name: "m", Namespace: opNS, Level: v1alpha1.LevelApprentice}
			r := routes.Role{Kind: mecano.Kind, Name: mecano.Name, Namespace: opNS}
			agent := bib.Subject(engNS, "takecare-mecano-m")
			inv.Agents = append(inv.Agents, Agent{Ref: agentRef(engNS, "takecare-mecano-m"), Role: mecano})
			inv.RoleRoutes[mecano.Key()] = []RoleRoute{{
				Name: routes.MCPRouteName(r, "cluster"), Kind: RouteMCP,
				Bib: &BibPolicy{
					Name: routes.MCPRouteName(r, "cluster") + routes.BibSuffix, Targets: []string{routes.MCPRouteName(r, "cluster")},
					Mode: strictMode, Audiences: []string{bib.Audience}, Issuers: []string{bibIssuer},
					Expressions: []string{bib.AgentExpression(bibIssuer, []string{agent, operatorSubject})},
				},
			}}
		}, func(*Inventory) []evidence { return nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := healthy()
			tc.mutate(inv)
			var got []evidence
			for _, f := range Sweep(inv, nil).Findings {
				if f.Check != v1alpha1.CheckAGT02 {
					continue
				}
				if f.Severity != v1alpha1.SeverityHigh {
					t.Errorf("severity %s, want High", f.Severity)
				}
				for _, e := range f.Evidence {
					got = append(got, evidence{e.Ref, e.Field, e.Reason})
				}
			}
			if diff := cmp.Diff(tc.want(inv), got); diff != "" {
				t.Errorf("AGT-02 evidence (-want +got):\n%s", diff)
			}
		})
	}
}

// The Coach's MCP routes do not all admit the same callers: the operator
// beside the agent on a cluster connector's, alone on the metrics one, and
// not at all on the others.
func TestAGT02Coach(t *testing.T) {
	const cluster, metrics, theMap = "role-coach-1-c-mcp-10-kubernetes", "role-coach-1-c-mcp-10-prometheus", "role-coach-1-c-mcp-3-map"
	agent := bib.Subject(engNS, "takecare-coach-c")
	inForce := map[string][]string{cluster: {agent, operatorSubject}, metrics: {operatorSubject}, theMap: {agent}}
	for _, tc := range []struct {
		name, route string // the route whose policy differs, none for ""
		subjects    []string
	}{
		{"in force", "", nil},
		{"the operator missing on the cluster route", cluster, []string{agent}},
		{"the agent on the metrics route", metrics, []string{agent, operatorSubject}},
		{"the operator on the map's route", theMap, []string{agent, operatorSubject}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := healthy()
			role := &Role{Kind: "coach", Name: "c", Namespace: opNS, Level: v1alpha1.LevelApprentice, Beside: map[string]bool{cluster: true}, Alone: metrics}
			inv.Agents = append(inv.Agents, Agent{Ref: agentRef(engNS, "takecare-coach-c"), Role: role})
			rs := make([]RoleRoute, 0, len(inForce))
			for _, name := range []string{cluster, metrics, theMap} {
				subjects := inForce[name]
				if name == tc.route {
					subjects = tc.subjects
				}
				rs = append(rs, RoleRoute{Name: name, Kind: RouteMCP, Bib: &BibPolicy{
					Name: name + routes.BibSuffix, Targets: []string{name}, Mode: strictMode,
					Audiences: []string{bib.Audience}, Issuers: []string{bibIssuer}, Expressions: []string{bib.AgentExpression(bibIssuer, subjects)},
				}})
			}
			inv.RoleRoutes[role.Key()] = rs
			var got, want []string
			if tc.route != "" {
				want = []string{tc.route + routes.BibSuffix}
			}
			for _, f := range Sweep(inv, nil).Findings {
				for _, e := range f.Evidence {
					if f.Check == v1alpha1.CheckAGT02 {
						got = append(got, e.Ref.Name)
					}
				}
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("AGT-02 policies (-want +got):\n%s", diff)
			}
		})
	}
}

// agentRef is a kagent Agent in namespace.
func agentRef(namespace, name string) v1alpha1.ObjectReference {
	ref := healthy().Agents[0].Ref
	ref.Namespace, ref.Name = namespace, name
	return ref
}

// The Doc's model on the path of 0.8, without the namespace, is still the
// platform's until 1.0.0-rc.1: an agent on its previous render is not
// flagged while the operator renders it again.
func TestLegacyModelPathKept(t *testing.T) {
	inv := healthy()
	setModelBase(inv, gatewayURL+"/roles/doc.doc/models/default/v1")
	if res := Sweep(inv, nil); len(res.Findings) != 0 {
		t.Fatalf("findings with the model path of 0.8: %+v", summarize(res.Findings))
	}
}
