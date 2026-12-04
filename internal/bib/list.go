// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"fmt"
	"regexp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// ListName is the approved list's one name.
const ListName = "main"

// The list's bounds, as its CRD declares them (spec 16 §8).
const (
	MaxIssuers = 8
	MaxCallers = 64
)

// The CRD's patterns, again: an object stored before a rule, or written
// by a client that skipped validation, is read with the same rules.
var (
	dnsLabel  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	httpsURL  = regexp.MustCompile(`^https://[^\s/?#@]+(/[^\s?#]*)?$`)
	printable = regexp.MustCompile(`^[!-~]+$`)
	dnsName   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
	// caJWKS is the CRD's rule on the jwksURL of an issuer with a
	// caConfigMap: a host without a colon (a name or an IPv4 address),
	// then a port from 1 to 65535 when there is one. One regular
	// expression, as the API server's CEL cost budget allows.
	caJWKS = regexp.MustCompile(`^https://[^/?#@:]+(:([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5]))?(/|$)`)
)

// Validate reads the list with the rules of spec 16 §8 and returns the
// first one it breaks, or nil. The message names the entry, never a
// subject or an audience.
func Validate(list *v1alpha1.TakeCareApprovedList) error {
	if list.Name != ListName {
		return fmt.Errorf("the approved list is named %s, not %q", ListName, list.Name)
	}
	s := list.Spec
	if len(s.Issuers) > MaxIssuers {
		return fmt.Errorf("%d issuers, at most %d", len(s.Issuers), MaxIssuers)
	}
	if len(s.Callers) > MaxCallers {
		return fmt.Errorf("%d callers, at most %d", len(s.Callers), MaxCallers)
	}
	issuers := make(map[string]bool, len(s.Issuers))
	iss := make(map[string]bool, len(s.Issuers))
	for _, i := range s.Issuers {
		if err := validIssuer(i); err != nil {
			return err
		}
		if issuers[i.Name] {
			return fmt.Errorf("issuer %s is listed twice", i.Name)
		}
		if iss[i.Issuer] {
			return fmt.Errorf("issuer %s: its iss is already listed", i.Name)
		}
		issuers[i.Name], iss[i.Issuer] = true, true
	}
	callers := make(map[string]bool, len(s.Callers))
	pairs := make(map[[2]string]bool, len(s.Callers))
	for _, c := range s.Callers {
		if err := validCaller(c); err != nil {
			return err
		}
		if callers[c.Name] {
			return fmt.Errorf("caller %s is listed twice", c.Name)
		}
		if !issuers[c.Issuer] {
			return fmt.Errorf("caller %s: issuer %s is not listed", c.Name, c.Issuer)
		}
		pair := [2]string{c.Issuer, c.Subject}
		if pairs[pair] {
			return fmt.Errorf("caller %s: its issuer and subject name another caller", c.Name)
		}
		callers[c.Name], pairs[pair] = true, true
	}
	return nil
}

func validIssuer(i v1alpha1.ApprovedIssuer) error {
	switch {
	case !validName(i.Name):
		return fmt.Errorf("issuer %q: the name is not a DNS label", i.Name)
	case len(i.Issuer) > 256 || !httpsURL.MatchString(i.Issuer):
		return fmt.Errorf("issuer %s: issuer is not an https URL with a host", i.Name)
	case len(i.JWKSURL) > 1024 || !httpsURL.MatchString(i.JWKSURL):
		return fmt.Errorf("issuer %s: jwksURL is not an https URL with a host", i.Name)
	case len(i.DiscoveryURL) > 1024 || !httpsURL.MatchString(i.DiscoveryURL):
		return fmt.Errorf("issuer %s: discoveryURL is not an https URL with a host", i.Name)
	case len(i.Audience) > 256 || !printable.MatchString(i.Audience):
		return fmt.Errorf("issuer %s: audience is empty or not printable ASCII", i.Name)
	case i.MaxTokenLifetimeMinutes != 0 && (i.MaxTokenLifetimeMinutes < 1 || i.MaxTokenLifetimeMinutes > 60):
		return fmt.Errorf("issuer %s: maxTokenLifetimeMinutes is not between 1 and 60", i.Name)
	case i.CAConfigMap != "" && (len(i.CAConfigMap) > 253 || !dnsName.MatchString(i.CAConfigMap)):
		return fmt.Errorf("issuer %s: caConfigMap is not a ConfigMap name", i.Name)
	case i.CAConfigMap != "" && !caJWKS.MatchString(i.JWKSURL):
		return fmt.Errorf("issuer %s: with caConfigMap, jwksURL's port is not a number from 1 to 65535 after a host name or an IPv4 address", i.Name)
	case i.CAConfigMap != "":
		if _, err := ParseJWKS(i.JWKSURL); err != nil {
			return fmt.Errorf("issuer %s: %w", i.Name, err)
		}
	}
	return nil
}

func validCaller(c v1alpha1.ApprovedCaller) error {
	switch {
	case !validName(c.Name):
		return fmt.Errorf("caller %q: the name is not a DNS label", c.Name)
	case c.Kind != v1alpha1.CallerAssistant && c.Kind != v1alpha1.CallerPerson:
		return fmt.Errorf("caller %s: kind is neither %s nor %s", c.Name, v1alpha1.CallerAssistant, v1alpha1.CallerPerson)
	case len(c.Subject) > 255 || !printable.MatchString(c.Subject):
		return fmt.Errorf("caller %s: subject is empty or not printable ASCII", c.Name)
	}
	return nil
}

func validName(n string) bool { return len(n) <= 63 && dnsLabel.MatchString(n) }

// Resolution says whether a role's named entry can be served (spec 16
// §3.1).
type Resolution string

// Resolutions of a named entry.
const (
	Resolved      Resolution = "Resolved"
	NotInList     Resolution = "NotInList"
	IssuerMissing Resolution = "IssuerMissing"
	WrongKind     Resolution = "WrongKind"
)

// Want is an entry a role names, with the kind it serves it as: the
// Guide's callers are assistants, its people are persons.
type Want struct {
	Name string
	Kind v1alpha1.CallerKind
}

// Caller is a resolved entry: what the gateway matches a token against.
type Caller struct {
	Name    string
	Kind    v1alpha1.CallerKind
	Issuer  v1alpha1.ApprovedIssuer
	Subject string
}

// ResolvedEntry is one named entry and its resolution, in the order named.
type ResolvedEntry struct {
	Name       string
	Kind       v1alpha1.CallerKind
	Resolution Resolution
}

// Resolve matches the entries a role names against the list (nil: no
// list) and returns the callers it can serve, and each entry's
// resolution. An entry not resolved is left out of the callers, the
// others are kept. Entries that break the list's rules are read as absent,
// one by one: an issuer that is not valid, or whose name or iss is listed
// twice, leaves its callers IssuerMissing; a caller that is not valid, or
// whose name or issuer and subject are listed twice, is NotInList. A list
// past its bounds, or not named main, resolves nothing.
func Resolve(list *v1alpha1.TakeCareApprovedList, wants []Want) ([]Caller, []ResolvedEntry) {
	issuers, callers := usable(list)
	var out []Caller
	entries := make([]ResolvedEntry, 0, len(wants))
	for _, w := range wants {
		e := ResolvedEntry{Name: w.Name, Kind: w.Kind}
		c, listed := callers[w.Name]
		i, issued := issuers[c.Issuer]
		switch {
		case !listed:
			e.Resolution = NotInList
		case c.Kind != w.Kind:
			e.Resolution = WrongKind
		case !issued:
			e.Resolution = IssuerMissing
		default:
			e.Resolution = Resolved
			out = append(out, Caller{Name: c.Name, Kind: c.Kind, Issuer: i, Subject: c.Subject})
		}
		entries = append(entries, e)
	}
	return out, entries
}

// usable returns the list's issuers and callers that hold its rules, by
// name.
func usable(list *v1alpha1.TakeCareApprovedList) (map[string]v1alpha1.ApprovedIssuer, map[string]v1alpha1.ApprovedCaller) {
	if list == nil || list.Name != ListName || len(list.Spec.Issuers) > MaxIssuers || len(list.Spec.Callers) > MaxCallers {
		return nil, nil
	}
	names, iss := map[string]int{}, map[string]int{}
	for _, i := range list.Spec.Issuers {
		names[i.Name]++
		iss[i.Issuer]++
	}
	issuers := make(map[string]v1alpha1.ApprovedIssuer, len(list.Spec.Issuers))
	for _, i := range list.Spec.Issuers {
		if validIssuer(i) == nil && names[i.Name] == 1 && iss[i.Issuer] == 1 {
			issuers[i.Name] = i
		}
	}
	names, pairs := map[string]int{}, map[[2]string]int{}
	for _, c := range list.Spec.Callers {
		names[c.Name]++
		pairs[[2]string{c.Issuer, c.Subject}]++
	}
	callers := make(map[string]v1alpha1.ApprovedCaller, len(list.Spec.Callers))
	for _, c := range list.Spec.Callers {
		if validCaller(c) == nil && names[c.Name] == 1 && pairs[[2]string{c.Issuer, c.Subject}] == 1 {
			callers[c.Name] = c
		}
	}
	return issuers, callers
}
