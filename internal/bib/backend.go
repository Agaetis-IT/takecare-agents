// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"cmp"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// BackendGVK is the kind of the backend through which the gateway fetches
// the keys of an issuer behind a private CA.
var BackendGVK = schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayBackend"}

// CAKey is the key of an issuer's caConfigMap that holds the CA bundle:
// agentgateway's default, rendered explicitly.
const CAKey = "ca.crt"

// httpsPort is the port of a jwksURL that names none.
const httpsPort = 443

// JWKSTarget is an issuer's jwksURL as a backend sees it: the host and
// port the gateway connects to, and the path it asks for there.
type JWKSTarget struct {
	Host string
	Port int64
	Path string
}

// ParseJWKS splits a jwksURL into its host, its port (443 when it names
// none) and its path ("/" when it has none), the path kept as written:
// agentgateway joins it to the backend's address as it is (remotehttp at
// v1.7.0, which only trims its leading slash).
func ParseJWKS(raw string) (JWKSTarget, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return JWKSTarget{}, errors.New("jwksURL is not an https URL with a host")
	}
	port := int64(httpsPort)
	if p := u.Port(); p != "" {
		n, err := strconv.ParseInt(p, 10, 32)
		if err != nil || n < 1 || n > 65535 {
			return JWKSTarget{}, errors.New("jwksURL's port is not a number from 1 to 65535")
		}
		port = n
	}
	rest := strings.TrimPrefix(raw, "https://")
	path := "/"
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		path = rest[i:]
	}
	return JWKSTarget{Host: u.Hostname(), Port: port, Path: path}, nil
}

// BackendName names the backend of an issuer's keys on a route's Bib.
func BackendName(route, issuer string) string { return route + PolicySuffix + "-" + issuer }

// Backends are the backends of the route's Bib: one per issuer the callers
// use that names a caConfigMap, by issuer name, in the policy's namespace,
// so that the policy's backendRef needs no namespace and no ReferenceGrant
// (agentgateway's LocalCACertificateRef is same-namespace too: the
// ConfigMap is read in this namespace). Each connects to the jwksURL's host
// and port with TLS verified by the issuer's CA alone; nothing turns the
// verification off, and the host is checked against the certificate as
// agentgateway does by default. An issuer without a caConfigMap has none:
// its keys are fetched by URL, against the system's trusted roots.
func Backends(namespace, route string, callers []Caller) []*unstructured.Unstructured {
	var out []*unstructured.Unstructured
	for _, i := range issuers(callers) {
		t, ok := privateCA(i)
		if !ok {
			continue
		}
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(BackendGVK)
		u.SetNamespace(namespace)
		u.SetName(BackendName(route, i.Name))
		u.Object["spec"] = map[string]any{
			"static": map[string]any{"host": t.Host, keyPort: t.Port},
			"policies": map[string]any{"tls": map[string]any{
				"caCertificateRefs": []any{map[string]any{keyKind: "ConfigMap", keyName: i.CAConfigMap, keyKey: CAKey}},
			}},
		}
		out = append(out, u)
	}
	return out
}

// privateCA is the issuer's JWKS target when it names a caConfigMap. An
// issuer the list's rules let through always parses (validIssuer); one
// that does not is read as having no backend, and its provider is left
// out of the policy, which then refuses its tokens.
func privateCA(i v1alpha1.ApprovedIssuer) (JWKSTarget, bool) {
	if i.CAConfigMap == "" {
		return JWKSTarget{}, false
	}
	t, err := ParseJWKS(i.JWKSURL)
	return t, err == nil
}

// issuers are the distinct issuers the callers use, by name.
func issuers(callers []Caller) []v1alpha1.ApprovedIssuer {
	var out []v1alpha1.ApprovedIssuer
	seen := map[string]bool{}
	byName := slices.SortedFunc(slices.Values(callers), func(a, b Caller) int { return cmp.Compare(a.Issuer.Name, b.Issuer.Name) })
	for _, c := range byName {
		if !seen[c.Issuer.Name] {
			seen[c.Issuer.Name] = true
			out = append(out, c.Issuer)
		}
	}
	return out
}
