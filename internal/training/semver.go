// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"regexp"
	"strconv"
	"strings"
)

// semver is the first x.y.z of a tool's version output; gitVersion is
// cosign's line, under its banner.
var (
	semver     = regexp.MustCompile(`v?([0-9]+\.[0-9]+\.[0-9]+)`)
	gitVersion = regexp.MustCompile(`(?m)^GitVersion:\s*v?([0-9]+\.[0-9]+\.[0-9]+)`)
)

// findVersion reads the version in a tool's output.
func findVersion(out string) string {
	if m := gitVersion.FindStringSubmatch(out); m != nil {
		return "v" + m[1]
	}
	if m := semver.FindStringSubmatch(out); m != nil {
		return "v" + m[1]
	}
	return ""
}

// parts are the three numbers of vX.Y.Z.
func parts(v string) [3]int {
	var p [3]int
	for i, s := range strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3) {
		p[i], _ = strconv.Atoi(s)
	}
	return p
}

// atLeast reports whether got is min or later.
func atLeast(got, min string) bool {
	g, m := parts(got), parts(min)
	for i := range g {
		if g[i] != m[i] {
			return g[i] > m[i]
		}
	}
	return true
}

func major(v string) int { return parts(v)[0] }
