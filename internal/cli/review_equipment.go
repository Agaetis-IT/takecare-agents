// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment/listfile"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
)

// defaultEquipmentFile is where a customer's repository keeps the
// equipment list, by convention (spec 18 §3.1).
const defaultEquipmentFile = "base-camp/equipment.yaml"

// equipmentToolsets is the key of a survey's equipment ConfigMap that
// holds the tool sets seen, not a proposal.
const equipmentToolsets = "toolsets"

// readEquipment reads a survey's equipment proposals (spec 18 §6.1): the
// full set from its equipment ConfigMap, over those its status holds;
// when the ConfigMap cannot be read, the status's, with how many were not
// read. They come sorted by kind, name and action.
func (a *app) readEquipment(ctx context.Context, r getLister, s *v1alpha1.TakeCareSurvey) ([]*v1alpha1.EquipmentProposal, int, error) {
	eq := s.Status.EquipmentProposals
	if eq == nil {
		return nil, 0, nil
	}
	byID := map[string]*v1alpha1.EquipmentProposal{}
	for i := range eq.Items {
		byID[eq.Items[i].ID] = &eq.Items[i]
	}
	if eq.ConfigMap != "" {
		var cm corev1.ConfigMap
		if err := r.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: eq.ConfigMap}, &cm); err != nil {
			_, _ = fmt.Fprintf(a.stderr, "takecare: review: could not read the ConfigMap %s, working on the equipment proposals the status holds: %v\n", eq.ConfigMap, err)
		}
		for _, id := range slices.Sorted(maps.Keys(cm.Data)) {
			if id == equipmentToolsets {
				continue
			}
			var p v1alpha1.EquipmentProposal
			if err := yaml.UnmarshalStrict([]byte(cm.Data[id]), &p); err != nil {
				return nil, 0, fmt.Errorf("the ConfigMap %s: equipment proposal %s: %w", eq.ConfigMap, id, err)
			}
			if p.ID != id {
				return nil, 0, fmt.Errorf("the ConfigMap %s: the key %s holds the equipment proposal %s", eq.ConfigMap, id, p.ID)
			}
			byID[id] = &p
		}
	}
	notRead := max(int(eq.Counts.Total)-len(byID), 0)
	if notRead > 0 {
		_, _ = fmt.Fprintf(a.stderr, "takecare: review: %d of the survey's %d equipment proposals were not read\n", notRead, eq.Counts.Total)
	}
	props := slices.Collect(maps.Values(byID))
	slices.SortFunc(props, func(x, y *v1alpha1.EquipmentProposal) int {
		return cmp.Or(cmp.Compare(x.Kind, y.Kind), cmp.Compare(x.Name, y.Name), cmp.Compare(x.Action, y.Action))
	})
	return props, notRead, nil
}

// entryFull says whether an equipment proposal cannot be accepted: an
// Update whose entry holds four digests in use (spec 18 §6.1).
func entryFull(p *v1alpha1.EquipmentProposal) bool {
	return p.Action == v1alpha1.ProposalUpdate && p.Entry == ""
}

// equipmentDigest identifies an equipment proposal's content: the same id
// with another entry is a new decision to make.
func equipmentDigest(p *v1alpha1.EquipmentProposal) string {
	sum := sha256.Sum256([]byte("equipment\x00" + string(p.Action) + "\x00" + string(p.Kind) + "\x00" + p.Name + "\x00" + p.Entry))
	return hex.EncodeToString(sum[:])[:16]
}

// readEquipmentFile reads the equipment file; nil when it does not exist
// yet, review then writes a new one.
func readEquipmentFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the file the person names
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the equipment file: %w", err)
	}
	return raw, nil
}

// equipmentResult applies the accepted equipment proposals to the file,
// in memory, and checks the result as validate --equipment does: the
// faults, and nothing to write, when it does not validate.
func equipmentResult(ctx context.Context, raw []byte, accepted []*v1alpha1.EquipmentProposal) ([]byte, []string, error) {
	f, err := listfile.Parse(raw)
	if err != nil {
		return nil, []string{err.Error()}, nil
	}
	for _, p := range accepted {
		if err := f.Apply(*p); err != nil {
			return nil, []string{err.Error()}, nil
		}
	}
	out, err := f.Bytes()
	if err != nil {
		return nil, nil, err
	}
	faults, err := listfile.Check(ctx, out)
	if err != nil || len(faults) > 0 {
		return nil, faults, err
	}
	return out, nil, nil
}

// askEquipment shows one screen per equipment proposal, after the Map's,
// and reads the person's choice. An entryFull Update is shown, and may
// only be skipped or left for later.
func (a *app) askEquipment(ctx context.Context, in *bufio.Scanner, shown []*v1alpha1.EquipmentProposal, raw []byte, path string, choices map[string]string) error {
	for i, p := range shown {
		d := "the entry holds four digests, all in use: free one in the file first; this proposal cannot be accepted\n"
		if !entryFull(p) {
			after, faults, err := equipmentResult(ctx, raw, []*v1alpha1.EquipmentProposal{p})
			switch {
			case err != nil:
				return err
			case len(faults) > 0:
				d = "applied alone, the file would not validate: " + strings.Join(faults, "; ") + "\n"
			default:
				if d, err = diff(map[string][]byte{path: raw}, map[string][]byte{path: after}); err != nil {
					return err
				}
			}
		}
		_, _ = fmt.Fprintf(a.stdout, "Equipment proposal %d of %d: %s\n  action    %s\n  kind      %s\n  name      %s\n  evidence  %s\n\n%s\n",
			i+1, len(shown), kubeview.Printable(p.ID), p.Action, p.Kind, kubeview.Printable(p.Name),
			kubeview.Printable(cmp.Or(strings.Join(p.Evidence, ", "), "none")), kubeview.Printable(d))
		for {
			if entryFull(p) {
				_, _ = fmt.Fprint(a.stdout, "[s] skip  [l] later  [q] stop, the rest later: ")
			} else {
				_, _ = fmt.Fprint(a.stdout, "[a] accept  [s] skip  [l] later  [q] stop, the rest later: ")
			}
			if !in.Scan() {
				return in.Err()
			}
			answer := strings.TrimSpace(in.Text())
			if c, ok := map[string]string{"a": decidedAccepted, "s": decidedSkipped}[answer]; ok && (c == decidedSkipped || !entryFull(p)) {
				choices[p.ID] = c
			} else if answer == "q" {
				return nil
			} else if answer != "l" {
				continue
			}
			_, _ = fmt.Fprintln(a.stdout)
			break
		}
	}
	return nil
}
