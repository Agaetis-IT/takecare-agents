// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	flagSetJSON      = "--set-json"
	quotedFalse      = `="false"`
	isNull           = "=null"
	readNodes        = "addons.kubernetes.readNodes"
	clusterReadNodes = "cluster.readNodes"
	notBoolean       = " must be true or false, without quotes"
)

// renderError renders the chart with the values and returns what Helm
// says when it refuses them, empty when it renders.
func renderError(t *testing.T, chart string, args ...string) string {
	t.Helper()
	cmd := helmTemplate(t, chart, releaseNamespace, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return err.Error() + "\n" + stderr.String()
	}
	return ""
}

// chartBase is what each chart needs to render.
func chartBase(chart string, extra ...string) []string {
	if chart == clusterChart {
		return append(slices.Clone(clusterSets), extra...)
	}
	return append(profileArgs(profileDemo), extra...)
}

// The subcharts' conditions have no safe absence:
// Helm leaves on a subchart whose condition is null, kagent-tools with
// every right on the cluster. Any value but true and false is refused,
// null and a missing parent map included.
func TestConditionsNeedABoolean(t *testing.T) {
	for chart, paths := range map[string][]string{
		releaseName: {
			"demo.enabled", "agentgateway.enabled", "kagent.enabled",
			"kagent.kagent-tools.enabled", "kagent.kmcp.enabled",
		},
	} {
		for _, p := range paths {
			parent := strings.TrimSuffix(p, ".enabled")
			for _, set := range []string{p + isNull, p + quotedFalse, p + `="true"`, p + `=""`, p + "=0", p + "=1", p + "={}", p + "=[true]", parent + isNull} {
				t.Run(chart+"/"+set, func(t *testing.T) {
					t.Parallel()
					got := renderError(t, chart, chartBase(chart, flagSetJSON, set)...)
					// Without the map, a deeper template of ours may stop first,
					// on the same value.
					nilMap := set == parent+isNull && strings.Contains(got, "<.Values."+p+">")
					if !strings.Contains(got, p+notBoolean) && !nilMap {
						t.Errorf("not refused by its name: %q", got)
					}
				})
			}
		}
	}
}

// An opt-in only our templates read is a boolean too, and its absence is
// off, as on an upgrade that reuses the values of a release that had no
// such opt-in.
func TestOptInsAreBooleans(t *testing.T) {
	for chart, paths := range map[string][]string{
		clusterChart: {clusterReadNodes, "cluster.readNodePools", "cluster.readRBAC"},
		releaseName: {
			readNodes, "addons.kubernetes.readNodePools", "addons.kubernetes.readRBAC",
		},
	} {
		for i, p := range paths {
			values := []string{quotedFalse}
			if i == 0 {
				values = append(values, `="true"`, `=""`, "=1", "=0", "={}", "=[true]")
			}
			for _, v := range values {
				t.Run(chart+"/"+p+v, func(t *testing.T) {
					t.Parallel()
					if got := renderError(t, chart, chartBase(chart, flagSetJSON, p+v)...); !strings.Contains(got, p+notBoolean) {
						t.Errorf("not refused by its name: %q", got)
					}
				})
			}
		}
	}
	for _, c := range []struct{ chart, path, absent string }{
		{clusterChart, clusterReadNodes, clusterReadNodes},
		{releaseName, readNodes, readNodes},
		{releaseName, "addons.history.enabled", "addons.history"},
		{releaseName, "addons.codePropose.enabled", "addons.codePropose"},
	} {
		t.Run(c.chart+"/"+c.absent+" absent is off", func(t *testing.T) {
			t.Parallel()
			names := func(set string) []string {
				return objectNames(render(t, c.chart, chartBase(c.chart, flagSetJSON, set)...))
			}
			if diff := cmp.Diff(names(c.path+"=false"), names(c.absent+isNull)); diff != "" {
				t.Errorf("objects (-false +absent):\n%s", diff)
			}
		})
	}
}
