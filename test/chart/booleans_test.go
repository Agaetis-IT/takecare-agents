// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	sigsyaml "sigs.k8s.io/yaml"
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

// The subcharts' conditions and the NetworkPolicies have no safe absence:
// Helm leaves on a subchart whose condition is null, kagent-tools with
// every right on the cluster. Any value but true and false is refused,
// null and a missing parent map included.
func TestConditionsNeedABoolean(t *testing.T) {
	for chart, paths := range map[string][]string{
		clusterChart: {"networkPolicies.enabled"},
		releaseName: {
			"demo.enabled", "agentgateway.enabled", "kagent.enabled",
			"kagent.kagent-tools.enabled", "kagent.kmcp.enabled", "networkPolicies.enabled",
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
			readNodes, "addons.kubernetes.readNodePools", "addons.kubernetes.readRBAC", "addons.map.demo",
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

// notGuarded are the switches the guard leaves out, each with its reason.
var notGuarded = map[string]string{
	"dashboards.enabled":                      "ConfigMaps of dashboards: no right, server, credential or exposure",
	"operator.metrics.serviceMonitor.enabled": "a ServiceMonitor: no right, server, credential or exposure",
	"kagent.otel.tracing.enabled":             "where the engine sends its spans: no right, server, credential or exposure",
}

// refusedElsewhere are the paths whose quoted value a deeper template,
// which Helm renders before the guard, refuses first, with its words.
var refusedElsewhere = map[string]string{
	"addons.reportSlack.enabled":           "takecare/templates/addons/report.yaml",
	"kagent.substrate.enabled":             "Unset substrate.enabled",
	"kagent.oauth2-proxy.redis-ha.enabled": "oauth2-proxy.redis.enabled",
}

// refused says whether the error is the guard's on that path, or the one
// refusedElsewhere expects of a quoted value.
func refused(got, p, value string) bool {
	other, ok := refusedElsewhere[p]
	return strings.Contains(got, p+notBoolean) || ok && value == quotedFalse && strings.Contains(got, other)
}

// conditions lists every dependency condition of a chart's Chart.yaml and,
// below it, of the pinned subcharts', by the path a customer sets, each
// with the conditions of the charts above it.
func conditions(t *testing.T, chart string) map[string][]string {
	t.Helper()
	read := func(raw []byte) map[string][]string {
		var c struct {
			Dependencies []struct{ Name, Condition string } `json:"dependencies"`
		}
		if err := sigsyaml.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		out := map[string][]string{}
		for _, d := range c.Dependencies {
			for p := range strings.SplitSeq(d.Condition, ",") {
				out[d.Name] = append(out[d.Name], strings.TrimSpace(p))
			}
		}
		return out
	}
	dir := filepath.Join(repoRoot, "charts", chart)
	files := map[string][]byte{}                              // each chart's Chart.yaml, by its path of names
	raw, err := os.ReadFile(filepath.Join(dir, "Chart.yaml")) //nolint:gosec // the repository's own file
	if err != nil {
		t.Fatal(err)
	}
	files[""] = raw
	archives, err := filepath.Glob(filepath.Join(dir, "charts", "*.tgz"))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range archives {
		data, err := os.ReadFile(a) //nolint:gosec // the pinned archives
		if err != nil {
			t.Fatal(err)
		}
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		for r := tar.NewReader(gz); ; {
			h, err := r.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if path.Base(h.Name) != "Chart.yaml" {
				continue
			}
			raw, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			files[strings.ReplaceAll(path.Dir(h.Name), "/charts/", ".")] = raw
		}
	}
	out := map[string][]string{}
	for name, raw := range files {
		var above []string
		prefix := ""
		if name != "" {
			prefix = name + "."
			at := files[""]
			parent := ""
			for part := range strings.SplitSeq(name, ".") {
				for _, c := range read(at)[part] {
					above = append(above, parent+c)
				}
				parent += part + "."
				at = files[strings.TrimSuffix(parent, ".")]
			}
		}
		for _, cs := range read(raw) {
			for _, c := range cs {
				out[prefix+c] = above
			}
		}
	}
	return out
}

var (
	aliasOf  = regexp.MustCompile(`\$(\w+) := \$?\.Values((?:\.[\w-]+)+)`)
	withOf   = regexp.MustCompile(`\{\{-? *with \$?\.Values((?:\.[\w-]+)+)`)
	switchOf = regexp.MustCompile(`(?:^|[\s(])(\$\w*)?((?:\.[\w-]+)*)\.enabled\b`)
)

// switches lists every value named "enabled" a chart's own templates read,
// through a variable or a `with` too; one it cannot trace fails the test.
func switches(t *testing.T, chart string) []string {
	t.Helper()
	found := map[string]bool{}
	err := filepath.WalkDir(filepath.Join(repoRoot, "charts", chart, "templates"), func(file string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(file) //nolint:gosec // the repository's own templates
		if err != nil {
			return err
		}
		alias, with := map[string]string{}, ""
		for i, line := range strings.Split(string(raw), "\n") {
			for _, m := range aliasOf.FindAllStringSubmatch(line, -1) {
				alias["$"+m[1]] = m[2]
			}
			if m := withOf.FindStringSubmatch(line); m != nil {
				with = m[1]
			}
			for _, m := range switchOf.FindAllStringSubmatch(line, -1) {
				at, ok := strings.CutPrefix(m[2], ".Values")
				switch {
				case ok:
				case alias[m[1]] != "":
					at = alias[m[1]] + m[2]
				case m[1] == "" && m[2] == "" && with != "":
					at = with
				default:
					t.Errorf("%s:%d: cannot tell which value %q is", file, i+1, m[0])
					continue
				}
				found[strings.TrimPrefix(at, ".")+".enabled"] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(found))
}

// Every condition of the charts and of their pinned subcharts, and every
// switch our templates read, is held to a boolean or named in notGuarded:
// a new add-on or a new subchart fails here until it is. takecare-crds is
// left out: its conditions install CRDs only.
func TestEverySwitchIsGuarded(t *testing.T) {
	seen := map[string]bool{}
	for chart, least := range map[string][2]int{clusterChart: {0, 1}, releaseName: {20, 18}} {
		conds, reads := conditions(t, chart), switches(t, chart)
		if len(conds) < least[0] || len(reads) < least[1] {
			t.Fatalf("%s: %d conditions and %d switches read: this test reads nothing", chart, len(conds), len(reads))
		}
		for c, above := range conds {
			args := chartBase(chart)
			for _, a := range above {
				args = append(args, flagSetJSON, a+"=true")
			}
			for _, v := range []string{isNull, quotedFalse} {
				t.Run(chart+"/"+c+v, func(t *testing.T) {
					t.Parallel()
					got := renderError(t, chart, append(slices.Clone(args), flagSetJSON, c+v)...)
					// A subchart's own schema may refuse it first.
					_, inSubchart, _ := strings.Cut(c, ".")
					schema := "at '/" + strings.ReplaceAll(inSubchart, ".", "/") + "'"
					if !refused(got, c, v) && !strings.Contains(got, schema) {
						t.Errorf("a condition the guard does not hold to a boolean: %q", got)
					}
				})
			}
		}
		for _, s := range reads {
			if _, ok := conds[s]; ok {
				continue
			}
			seen[s] = true
			t.Run(chart+"/"+s, func(t *testing.T) {
				t.Parallel()
				guarded := refused(renderError(t, chart, chartBase(chart, flagSetJSON, s+quotedFalse)...), s, quotedFalse)
				if _, out := notGuarded[s]; guarded == out {
					t.Errorf("guarded %t, listed in notGuarded %t", guarded, out)
				}
			})
		}
	}
	for s := range notGuarded {
		if !seen[s] {
			t.Errorf("notGuarded names %s, which no template reads", s)
		}
	}
}

// Without a namespace, kagent's chart gives its controller ClusterRoles
// (ADR 0007) and agentgateway's binds its deployer rights cluster-wide
// (ADR 0038): each list is never empty while its chart is installed.
func TestSubchartsKeepToTheirNamespaces(t *testing.T) {
	for list, condition := range map[string]string{
		"kagent.rbac.namespaces":              "kagent.enabled",
		"agentgateway.rbac.gatewayNamespaces": "agentgateway.enabled",
	} {
		for _, v := range []string{isNull, "=[]", `=""`} {
			t.Run(list+v, func(t *testing.T) {
				t.Parallel()
				if got := renderError(t, releaseName, chartBase(releaseName, flagSetJSON, list+v)...); !strings.Contains(got, list+" must list at least one namespace") {
					t.Errorf("not refused: %q", got)
				}
			})
		}
		t.Run(list+" without its chart", func(t *testing.T) {
			t.Parallel()
			if got := renderError(t, releaseName, chartBase(releaseName, flagSetJSON, condition+"=false", flagSetJSON, list+"=[]")...); got != "" {
				t.Errorf("the list does not matter: %s", got)
			}
		})
	}
}

// A protection that is on by default does not go when its value is
// emptied: only a written boolean turns it off.
func TestProtectionsNeedABoolean(t *testing.T) {
	for _, p := range []string{
		"networkPolicies.engineAgentsEgress.enabled", "ranger.create",
		"kagent.podSecurityContext.runAsNonRoot", "kagent.securityContext.readOnlyRootFilesystem",
		"kagent.securityContext.allowPrivilegeEscalation",
	} {
		for _, v := range []string{isNull, quotedFalse} {
			t.Run(p+v, func(t *testing.T) {
				t.Parallel()
				if got := renderError(t, releaseName, chartBase(releaseName, flagSetJSON, p+v)...); !strings.Contains(got, p+notBoolean) {
					t.Errorf("not refused by its name: %q", got)
				}
			})
		}
		t.Run(p+"=false", func(t *testing.T) {
			t.Parallel()
			if got := renderError(t, releaseName, chartBase(releaseName, flagSetJSON, p+"=false")...); got != "" {
				t.Errorf("a written false is the customer's choice: %s", got)
			}
		})
	}
}
