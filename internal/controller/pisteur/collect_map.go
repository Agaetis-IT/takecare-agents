// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sync/errgroup"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/controller/connector"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

// sourceKubernetes is a Map source's kind (spec 08 §3).
const sourceKubernetes = "kubernetes"

var errMap = errors.New("the Map could not be read")

// readEntities reads the Map through connectors.map, at today's date: its
// list of keys, then each entry, and maps each kubernetes source an entry
// names to its key, the first key by name when several entries name it. A
// Map it cannot read leaves every finding's entity empty and says so
// (MapNotRead), never an error of the sweep.
func (r *Reconciler) readEntities(ctx context.Context, p *v1alpha1.TakeCarePisteur, inv *pisteur.Inventory) error {
	name := p.Spec.Connectors.Map
	if name == "" {
		return nil
	}
	var c v1alpha1.TakeCareConnector
	switch err := r.Get(ctx, client.ObjectKey{Namespace: r.OperatorNamespace, Name: name}, &c); {
	case apierrors.IsNotFound(err):
		inv.MapNotRead = true
		return nil
	case err != nil:
		return fmt.Errorf("get connector %s: %w", name, err)
	}
	ep, err := connector.MapEndpoint(ctx, r.Client, &c)
	if err != nil || r.Caller == nil {
		inv.MapNotRead = true
		return nil
	}
	entities, skipped, err := r.mapEntities(ctx, ep)
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("read the Map: %w", ctx.Err())
	case err != nil:
		inv.MapNotRead = true
		return nil
	}
	inv.Entities, inv.MapKeysSkipped = entities, skipped
	return nil
}

// mapEntities also counts the keys it left out: a key that is no
// v1alpha1.EntityKey would make the API server refuse the whole status, so
// it is never read nor kept.
func (r *Reconciler) mapEntities(ctx context.Context, ep mcp.Endpoint) (map[string]v1alpha1.EntityKey, int, error) {
	date := r.now().UTC().Format(time.DateOnly)
	var list struct {
		Revision string `json:"revision"`
		Entries  []struct {
			Key string `json:"key"`
		} `json:"entries"`
	}
	if err := r.mapCall(ctx, ep, map[string]any{"date": date}, &list); err != nil {
		return nil, 0, err
	}
	if len(list.Entries) > maxMapEntries {
		return nil, 0, fmt.Errorf("%w: more than %d entries", errMap, maxMapEntries)
	}
	skipped := 0
	sources := make([][]string, len(list.Entries))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(getConcurrency)
	for i, it := range list.Entries {
		if !v1alpha1.EntityKey(it.Key).Valid() {
			skipped++
			continue
		}
		g.Go(func() error {
			var e struct {
				Revision string              `json:"revision"`
				Sources  []map[string]string `json:"sources"`
			}
			if err := r.mapCall(gctx, ep, map[string]any{"key": it.Key, "date": date}, &e); err != nil {
				return err
			}
			if e.Revision != list.Revision {
				return fmt.Errorf("%w: the Map changed while it was read", errMap)
			}
			for _, s := range e.Sources {
				if ref := s[sourceKubernetes]; ref != "" {
					sources[i] = append(sources[i], ref)
				}
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, 0, err
	}
	out := map[string]v1alpha1.EntityKey{}
	for i, it := range list.Entries {
		for _, ref := range sources[i] {
			if cur, ok := out[ref]; !ok || it.Key < string(cur) {
				out[ref] = v1alpha1.EntityKey(it.Key)
			}
		}
	}
	return out, skipped, nil
}

// mapCall calls map_at and decodes its JSON answer.
func (r *Reconciler) mapCall(ctx context.Context, ep mcp.Endpoint, args map[string]any, out any) error {
	res, err := r.Caller.Call(ctx, ep, mcp.MapListTool, args)
	switch {
	case err != nil:
		return err
	case res.IsError:
		return errMap
	}
	if err := json.Unmarshal([]byte(res.Text), out); err != nil {
		return fmt.Errorf("%w: %w", errMap, err)
	}
	return nil
}
