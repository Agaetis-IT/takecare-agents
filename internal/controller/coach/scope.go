// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/controller/connector"
	"github.com/agaetis-it/takecare-agents/internal/coverage"
)

// earlier orders Coaches by creation time, then name, as the Docs are.
func earlier(a, b *v1alpha1.TakeCareCoach) bool {
	if c := a.CreationTimestamp.Compare(b.CreationTimestamp.Time); c != 0 {
		return c < 0
	}
	return a.Name < b.Name
}

// overlap finds the first earlier Coach whose scope overlaps c's (spec 19
// §3.1, ADR 0015 §5) and what they share. Every earlier Coach counts,
// whatever its own state: an overlap is a configuration error to fix.
func (r *Reconciler) overlap(ctx context.Context, c *v1alpha1.TakeCareCoach) (string, []string, error) {
	var list v1alpha1.TakeCareCoachList
	if err := r.List(ctx, &list, client.InNamespace(c.Namespace)); err != nil {
		return "", nil, fmt.Errorf("list Coaches: %w", err)
	}
	var others []*v1alpha1.TakeCareCoach
	for i := range list.Items {
		o := &list.Items[i]
		if o.Name != c.Name && o.DeletionTimestamp.IsZero() && earlier(o, c) {
			others = append(others, o)
		}
	}
	if len(others) == 0 {
		return "", nil, nil
	}
	slices.SortFunc(others, func(a, b *v1alpha1.TakeCareCoach) int {
		if earlier(a, b) {
			return -1
		}
		return 1
	})
	mine := r.scopeOf(ctx, c)
	for _, o := range others {
		if shared := sharedScope(mine, r.scopeOf(ctx, o)); len(shared) > 0 {
			return o.Name, shared, nil
		}
	}
	return "", nil, nil
}

// coachScope is what a Coach reviews: the workloads of its namespaces, or
// of its entities; and where its entities lie.
type coachScope struct {
	namespaces   []v1alpha1.Namespace
	entities     []v1alpha1.EntityKey
	entityPlaces map[v1alpha1.EntityKey][]coverage.Place
}

func (r *Reconciler) scopeOf(ctx context.Context, c *v1alpha1.TakeCareCoach) coachScope {
	return coachScope{namespaces: c.Spec.Scope.Namespaces, entities: c.Spec.Scope.Entities, entityPlaces: r.entityPlaces(ctx, c)}
}

// sharedScope lists what two scopes share, sorted: a namespace, an entity,
// or an entity of one in a namespace of the other.
func sharedScope(a, b coachScope) []string {
	var shared []string
	for _, ns := range a.namespaces {
		if slices.Contains(b.namespaces, ns) {
			shared = append(shared, "namespace "+string(ns))
		}
	}
	for _, e := range a.entities {
		if slices.Contains(b.entities, e) {
			shared = append(shared, "entity "+string(e))
		}
	}
	within := func(entities map[v1alpha1.EntityKey][]coverage.Place, namespaces []v1alpha1.Namespace) {
		for e, places := range entities {
			for _, p := range places {
				if slices.Contains(namespaces, p.Namespace) {
					shared = append(shared, fmt.Sprintf("entity %s in namespace %s", e, p.Namespace))
				}
			}
		}
	}
	within(a.entityPlaces, b.namespaces)
	within(b.entityPlaces, a.namespaces)
	slices.Sort(shared)
	return slices.Compact(shared)
}

// entityPlaces gives where a Coach's entities lie:
// environment/[<cluster>.]<ns> is that namespace; an entity with state on
// a ground counts only when the Coach binds a Map, which places it when
// its entry is validated. A Map that does not answer gives nothing more:
// an overlap is never guessed.
func (r *Reconciler) entityPlaces(ctx context.Context, c *v1alpha1.TakeCareCoach) map[v1alpha1.EntityKey][]coverage.Place {
	out := map[v1alpha1.EntityKey][]coverage.Place{}
	var ground []v1alpha1.EntityKey
	for _, e := range c.Spec.Scope.Entities {
		switch t, name := coverage.TypeName(e); {
		case t == "environment":
			out[e] = []coverage.Place{coverage.EnvironmentPlace(name)}
		case coverage.OnGround(t):
			ground = append(ground, e)
		}
	}
	name := c.Spec.Connectors.Map
	if len(ground) == 0 || name == "" || r.Lookup == nil {
		return out
	}
	conn, err := r.connector(ctx, c.Namespace, name)
	if err != nil || conn == nil {
		return out
	}
	ep, err := connector.MapEndpoint(ctx, r.Client, conn)
	if err != nil {
		return out
	}
	for _, e := range ground {
		entry, down := r.Lookup.Entry(ctx, ep, name, conn.Status.MapRevision, e)
		if down {
			return out
		}
		if entry.Found && entry.Validated {
			out[e] = append(out[e], entry.Places...)
		}
	}
	return out
}

func overlapMessage(other string, shared []string) string {
	return fmt.Sprintf("the scope overlaps the TakeCareCoach %s, which came first (%s): a workload is reviewed by one Coach, so this one runs nothing until the scopes are disjoint (ADR 0015 §5)", other, strings.Join(shared, ", "))
}
