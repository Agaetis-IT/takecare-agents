// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	sigsyaml "sigs.k8s.io/yaml"
)

const (
	crdsChart = "takecare-crds"
	// ownPrefix starts the name of every image TakeCare builds.
	ownPrefix = "takecare-agents-"
	// flagSetString sets a value as a string, digits and all.
	flagSetString = "--set-string"
)

// ownImage finds TakeCare's own images wherever a render names them: a
// container's image, or the operator's --demo-app-image argument.
var ownImage = regexp.MustCompile(`[A-Za-z0-9./-]*` + ownPrefix + `[a-z-]+:[^"\s\\]*`)

// ownImageNames are the keys of images.digests in a chart's values.yaml:
// the list hack/chart-digests.sh writes the release's digests from.
func ownImageNames(t *testing.T, chart string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "charts", chart, "values.yaml")) //nolint:gosec // the repository's own charts
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Images struct {
			Digests map[string]string `json:"digests"`
		} `json:"images"`
	}
	if err := sigsyaml.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(v.Images.Digests))
	for name, digest := range v.Images.Digests {
		if digest != "" {
			t.Errorf("%s: images.digests.%s is %q in the repository, want empty: only the release writes it", chart, name, digest)
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		t.Fatalf("%s has no key under images.digests: the release would write nothing", chart)
	}
	slices.Sort(names)
	return names
}

// fakeDigest is a digest made from an image's name, as the release's dry
// run makes its placeholders: each image has its own.
func fakeDigest(name string) string {
	sum := sha256.Sum256([]byte(name))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// digestSets sets every key of a chart's images.digests, as the release
// does before it packages the chart.
func digestSets(t *testing.T, chart string) []string {
	t.Helper()
	names := ownImageNames(t, chart)
	sets := make([]string, 0, 2*len(names))
	for _, name := range names {
		sets = append(sets, flagSetString, "images.digests."+name+"="+fakeDigest(name))
	}
	return sets
}

// ownImages are the own images a render names, each once.
func ownImages(objs []*unstructured.Unstructured) []string {
	seen := map[string]bool{}
	for _, o := range objs {
		for _, m := range ownImage.FindAllString(jsonOf(o.Object), -1) {
			seen[m] = true
		}
	}
	out := make([]string, 0, len(seen))
	for m := range seen {
		out = append(out, m)
	}
	slices.Sort(out)
	return out
}

// imageName is the repository's last element: takecare-agents-<image>.
func imageName(image string) string {
	rest := image[strings.Index(image, ownPrefix):]
	return rest[:strings.Index(rest, ":")]
}

// ownImageRenders are the renders that, together, name every own image of
// each chart: both profiles of takecare (the prod one with the add-ons it
// leaves off), the CRD chart's hook job and the workload cluster's front.
func ownImageRenders(t *testing.T) map[string][][]string {
	t.Helper()
	prod := len(prodArgs())
	return map[string][][]string{
		releaseName: {
			profileArgs(profileDemo),
			append(append(codeValues(t, ""), proposeValues(t, "")[prod:]...), releasesValues(t, "")[prod:]...),
		},
		crdsChart:    {{flagSet, "demo.enabled=true"}},
		clusterChart: {clusterSets},
	}
}

// The released charts name TakeCare's own images by digest (spec 17,
// SUP-01): the release writes each pushed image's digest into
// images.digests, and every own image a chart renders goes through the one
// helper that adds it. In the repository the digests are empty and the
// images are named by the chart's version alone.
func TestOwnImagesByDigest(t *testing.T) {
	version := chartAppVersion(t)
	for chart, renders := range ownImageRenders(t) {
		t.Run(chart, func(t *testing.T) {
			names := ownImageNames(t, chart)
			var plain, pinned []string
			for _, args := range renders {
				for _, image := range ownImages(render(t, chart, args...)) {
					name := imageName(image)
					plain = append(plain, name)
					// A chart naming an image the release's script does
					// not know would be published with that image by tag.
					if !slices.Contains(names, name) {
						t.Errorf("%s names %s, which is not a key of its images.digests: the release would write no digest for it", chart, image)
					}
					if want := "ghcr.io/agaetis-it/" + name + ":" + version; image != want {
						t.Errorf("with the repository's values: %s, want %s", image, want)
					}
				}
				for _, image := range ownImages(render(t, chart, append(slices.Clone(args), digestSets(t, chart)...)...)) {
					name := imageName(image)
					pinned = append(pinned, name)
					if want := "ghcr.io/agaetis-it/" + name + ":" + version + "@" + fakeDigest(name); image != want {
						t.Errorf("with the release's digests: %s, want %s", image, want)
					}
				}
			}
			// Every key is an image the chart runs, and the reverse: the
			// check above would pass on a render naming no own image.
			for label, got := range map[string][]string{"the repository's values": plain, "the release's digests": pinned} {
				slices.Sort(got)
				if diff := cmp.Diff(names, slices.Compact(got)); diff != "" {
					t.Errorf("own images rendered with %s against the keys of images.digests (-keys +rendered):\n%s", label, diff)
				}
			}
		})
	}
}

// A digest belongs to the image the release pushed under the chart's
// version. An image given another tag is named by that tag alone, never by
// another image's digest; a tag that carries its own digest, which takecare
// training up sets from the signature it verified, keeps it and gets no
// second one. A mirror takes the registry's place and keeps the digest.
func TestOwnImageDigestFollowsTheTag(t *testing.T) {
	version := chartAppVersion(t)
	own := fakeDigest("another build")
	tests := []struct {
		name  string
		chart string
		args  []string
		want  string
	}{
		{"takecare, a local tag", releaseName, []string{flagSet, "operator.image.tag=local-1a2b3c"},
			"ghcr.io/agaetis-it/takecare-agents-operator:local-1a2b3c"},
		{"takecare, a tag with its own digest", releaseName, []string{flagSetString, "addons.map.image.tag=" + version + "@" + own},
			"ghcr.io/agaetis-it/takecare-agents-mcp-map:" + version + "@" + own},
		{"takecare, the version given as the tag", releaseName, []string{flagSetString, "addons.history.image.tag=" + version},
			"ghcr.io/agaetis-it/takecare-agents-mcp-history:" + version + "@" + fakeDigest("takecare-agents-mcp-history")},
		{"takecare, a mirror with a path", releaseName, []string{flagSet, "global.imageRegistry=mirror.example/team"},
			"mirror.example/team/takecare-agents-mcp-corpus:" + version + "@" + fakeDigest("takecare-agents-mcp-corpus")},
		{"takecare-crds, a local tag", crdsChart, []string{flagSet, "image.tag=local-1a2b3c"},
			"ghcr.io/agaetis-it/takecare-agents-operator:local-1a2b3c"},
		{"takecare-crds, a tag with its own digest", crdsChart, []string{flagSetString, "image.tag=" + version + "@" + own},
			"ghcr.io/agaetis-it/takecare-agents-operator:" + version + "@" + own},
		{"takecare-cluster, a local tag", clusterChart, []string{flagSet, "front.image.tag=local-1a2b3c"},
			"ghcr.io/agaetis-it/takecare-agents-mcp-front:local-1a2b3c"},
		{"takecare-cluster, a mirror with a path", clusterChart, []string{flagSet, "global.imageRegistry=mirror.example/team"},
			"mirror.example/team/takecare-agents-mcp-front:" + version + "@" + fakeDigest("takecare-agents-mcp-front")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := slices.Clone(ownImageRenders(t)[tt.chart][0])
			args = append(append(args, digestSets(t, tt.chart)...), tt.args...)
			got := ownImages(render(t, tt.chart, args...))
			if !slices.Contains(got, tt.want) {
				t.Errorf("want %s among the own images, got %v", tt.want, got)
			}
			// Under a mirror, no own image keeps the registry it replaces
			// or repeats the mirror's path.
			if strings.HasPrefix(tt.want, "mirror.example/") {
				for _, image := range got {
					if !strings.HasPrefix(image, "mirror.example/team/"+ownPrefix) {
						t.Errorf("under the mirror: %s, want mirror.example/team/%s…", image, ownPrefix)
					}
				}
			}
		})
	}
}

// SUP-01 reads every container of an MCP server's pod (spec 17). With the
// release's digests, every add-on the prod profile can run, TakeCare's and
// the third parties' alike, names its image by digest.
func TestProdAddonsByDigestWithTheReleaseDigests(t *testing.T) {
	args := append(slices.Clone(ownImageRenders(t)[releaseName][1]), digestSets(t, releaseName)...)
	seen := 0
	for _, o := range ofKind(render(t, releaseName, args...), "Deployment") {
		if !strings.HasPrefix(o.GetName(), "takecare-addon-") {
			continue
		}
		for _, field := range []string{"containers", "initContainers"} {
			containers, _, _ := unstructured.NestedSlice(o.Object, "spec", "template", "spec", field)
			for _, c := range containers {
				image, _ := c.(map[string]any)["image"].(string)
				seen++
				if !strings.Contains(image, "@sha256:") {
					t.Errorf("%s names %q without a digest", o.GetName(), image)
				}
			}
		}
	}
	if seen < 7 {
		t.Fatalf("%d add-on containers read from the prod render: the check would pass on nothing", seen)
	}
}
