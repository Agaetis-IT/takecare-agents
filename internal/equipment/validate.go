// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Bounds of the list (spec 18 §3.1), as the CRD sets them.
const (
	maxServers      = 64
	maxInstructions = 16
	maxDigests      = 4
)

var (
	dnsLabel  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	digestRe  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	imageRe   = regexp.MustCompile(`^[^\s@]+@sha256:[0-9a-f]{64}$`)
	serverURL = regexp.MustCompile(`^(https://[^\s/?#@]+(/[^\s?#]*)?|http://[^\s/?#@:]+\.svc(\.cluster\.local)?(:[0-9]{1,5})?(/[^\s?#]*)?)$`)
	roles     = []v1alpha1.EquipmentRole{v1alpha1.EquipmentRoleDoc, v1alpha1.EquipmentRoleKine, v1alpha1.EquipmentRoleMecano, v1alpha1.EquipmentRoleGuide, v1alpha1.EquipmentRoleIntendant, v1alpha1.EquipmentRoleCoach}
)

// Validate reads the list again with the CRD's rules and those the CRD
// cannot express (a url listed twice once normalised), whatever the API
// server checked when it was stored. The error names the first rule broken
// and its entry.
func Validate(l *v1alpha1.TakeCareEquipmentList) error {
	if l.Name != "main" {
		return fmt.Errorf("the equipment list is named main, not %s", l.Name)
	}
	s := l.Spec
	switch s.Enforcement {
	case "", v1alpha1.EnforcementAudit, v1alpha1.EnforcementEnforce:
	default:
		return fmt.Errorf("enforcement %s is neither Audit nor Enforce", s.Enforcement)
	}
	if len(s.MCPServers) > maxServers {
		return fmt.Errorf("%d MCP servers listed, at most %d", len(s.MCPServers), maxServers)
	}
	if len(s.Instructions) > maxInstructions {
		return fmt.Errorf("%d instruction entries, at most %d", len(s.Instructions), maxInstructions)
	}
	names, addons, urls := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, e := range s.MCPServers {
		if err := validateServer(e, names, addons, urls); err != nil {
			return fmt.Errorf("mcpServers %s: %w", e.Name, err)
		}
	}
	seen := map[v1alpha1.EquipmentRole]bool{}
	for _, e := range s.Instructions {
		switch {
		case !slices.Contains(roles, e.Role):
			return fmt.Errorf("instructions %s: not a role kind of the list", e.Role)
		case seen[e.Role]:
			return fmt.Errorf("instructions %s: the role is listed twice", e.Role)
		}
		seen[e.Role] = true
		if err := validateDigests(e.Digests); err != nil {
			return fmt.Errorf("instructions %s: %w", e.Role, err)
		}
	}
	return nil
}

func validateServer(e v1alpha1.EquipmentMCPServer, names, addons, urls map[string]bool) error {
	switch {
	case !dnsLabel.MatchString(e.Name) || len(e.Name) > 63:
		return fmt.Errorf("the name is not a DNS label")
	case names[e.Name]:
		return fmt.Errorf("the name is listed twice")
	case (e.Addon == "") == (e.URL == ""):
		return fmt.Errorf("set exactly one of addon and url")
	case e.Image != "" && !imageRe.MatchString(e.Image):
		return fmt.Errorf("the image does not end in @sha256: and 64 hex characters")
	}
	names[e.Name] = true
	if e.Addon != "" {
		if !dnsLabel.MatchString(e.Addon) || len(e.Addon) > 63 {
			return fmt.Errorf("the addon is not a DNS label")
		}
		if addons[e.Addon] {
			return fmt.Errorf("the addon %s is listed twice", e.Addon)
		}
		addons[e.Addon] = true
	} else {
		if !serverURL.MatchString(e.URL) {
			return fmt.Errorf("the url is neither https nor http to a .svc host, or carries a query, a fragment or credentials")
		}
		norm, err := NormalizeURL(e.URL)
		if err != nil {
			return err
		}
		if urls[norm] {
			return fmt.Errorf("the url %s is listed twice", norm)
		}
		urls[norm] = true
	}
	return validateDigests(e.ToolsDigests)
}

func validateDigests(digests []v1alpha1.EquipmentDigest) error {
	if len(digests) == 0 || len(digests) > maxDigests {
		return fmt.Errorf("%d digests, 1 to %d", len(digests), maxDigests)
	}
	for i, d := range digests {
		if !digestRe.MatchString(string(d)) {
			return fmt.Errorf("digest %d is not sha256: and 64 lower-case hex characters", i+1)
		}
		if slices.Contains(digests[:i], d) {
			return fmt.Errorf("the digest %s is listed twice", d)
		}
	}
	return nil
}
