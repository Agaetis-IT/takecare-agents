// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Command equipmentdigests writes config/equipment/digests.yaml (spec 18
// §7.3): the instruction sets' digests of the version being built, from
// the roles' exported sets (make generate), and, with -addons, the
// add-ons' tool-set digests from a live discovery (make
// equipment-digests): the TakeCareConnectors of the e2e's cluster as
// `kubectl get takecareconnectors -o json` prints them. Without -addons,
// the add-ons' digests already in the file are kept.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment/roleset"
)

const header = `# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The digests of the version being built (spec 18 §7.3, ADR 0029). Generated:
# do not edit. The instruction sets' digests are written by make generate
# from the roles' exported sets; the add-ons' tool-set digests by
# make equipment-digests, from a live discovery on the e2e's cluster.
#
# The add-ons' digests hold for the demo profile only: the takecare chart's
# values-demo.yaml with nothing else set, the profile the e2e installs and
# proves. Any other profile, or an add-on whose values changed, has digests
# of its own: take them from its connectors' status.toolsDigest.
`

// File is the digests file.
type File struct {
	Instructions map[v1alpha1.EquipmentRole]string `json:"instructions"`
	Addons       map[string]string                 `json:"addons"`
}

func main() {
	path := flag.String("file", "config/equipment/digests.yaml", "the digests file")
	addons := flag.String("addons", "", "a TakeCareConnectorList as JSON, - for stdin: rewrite the add-ons' digests")
	flag.Parse()
	if err := run(*path, *addons); err != nil {
		fmt.Fprintln(os.Stderr, "equipmentdigests:", err)
		os.Exit(1)
	}
}

func run(path, addons string) error {
	var f File
	b, err := os.ReadFile(path) //nolint:gosec // the repository's own file, named by the Makefile
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := yaml.Unmarshal(b, &f); err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
	}
	f.Instructions = roleset.Digests()
	if addons != "" {
		if f.Addons, err = liveAddons(addons); err != nil {
			return err
		}
	}
	return os.WriteFile(path, render(f), 0o644) //nolint:gosec // a file of the repository
}

// liveAddons reads each add-on connector's tool-set digest. A connector
// with no digest, or two connectors of one add-on with two digests, fail:
// the file must hold what the e2e proves.
func liveAddons(src string) (map[string]string, error) {
	var b []byte
	var err error
	if src == "-" {
		b, err = io.ReadAll(os.Stdin)
	} else {
		b, err = os.ReadFile(src) //nolint:gosec // a path the person running make names
	}
	if err != nil {
		return nil, err
	}
	var list v1alpha1.TakeCareConnectorList
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("read the connectors: %w", err)
	}
	out := map[string]string{}
	for _, c := range list.Items {
		addon := c.Spec.MCP.Addon
		switch {
		case addon == "":
			continue
		case c.Status.ToolsDigest == "":
			return nil, fmt.Errorf("connector %s (add-on %s) has no tool-set digest: wait for its discovery, or see its ToolsPinned condition", c.Name, addon)
		case out[addon] != "" && out[addon] != c.Status.ToolsDigest:
			return nil, fmt.Errorf("the add-on %s has two digests: %s and %s", addon, out[addon], c.Status.ToolsDigest)
		}
		out[addon] = c.Status.ToolsDigest
	}
	if len(out) == 0 {
		return nil, errors.New("no add-on connector: is the e2e's cluster up?")
	}
	return out, nil
}

// render writes the file with its keys sorted, the roles in the list's
// order.
func render(f File) []byte {
	var buf bytes.Buffer
	buf.WriteString(header)
	buf.WriteString("instructions:\n")
	for _, s := range roleset.Sets() {
		fmt.Fprintf(&buf, "  %s: %s\n", s.Role, f.Instructions[s.Role])
	}
	if len(f.Addons) == 0 {
		buf.WriteString("addons: {}\n")
		return buf.Bytes()
	}
	buf.WriteString("addons:\n")
	names := make([]string, 0, len(f.Addons))
	for n := range f.Addons {
		names = append(names, n)
	}
	slices.SortFunc(names, strings.Compare)
	for _, n := range names {
		fmt.Fprintf(&buf, "  %s: %s\n", n, f.Addons[n])
	}
	return buf.Bytes()
}
