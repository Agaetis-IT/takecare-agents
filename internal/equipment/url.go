// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"errors"
	"net/url"
	"strings"
)

// NormalizeURL is the form in which a connector's URL and an entry's are
// compared, as exact strings (spec 18 §5.2): the scheme and the host lower
// case, the scheme's default port dropped (:443 for https, :80 for http),
// one trailing "/" of the path dropped. Nothing else: the path keeps its
// case, and no name is resolved.
func NormalizeURL(raw string) (string, error) {
	// The errors never repeat the URL: a connector's may carry
	// credentials, which no entry may, so that it matches none.
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("the url does not parse")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "https" && scheme != "http") || u.Host == "" {
		return "", errors.New("the url is not an http or https URL with a host")
	}
	if u.User != nil {
		return "", errors.New("a url with credentials is never listed")
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	path := u.EscapedPath()
	path = strings.TrimSuffix(path, "/")
	out := scheme + "://" + host + path
	if u.RawQuery != "" || u.ForceQuery {
		out += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		out += "#" + u.EscapedFragment()
	}
	return out, nil
}
