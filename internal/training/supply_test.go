// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/internal/fakeforge"
)

// The registry's anonymous token dance, as ghcr.io does it: a 401 with a
// Bearer challenge, a token from the realm, the digest in a header.
func TestResolver(t *testing.T) {
	const digest = "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	var srv *httptest.Server
	realm := ""
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if r.URL.Query().Get("scope") != "repository:agaetis-it/takecare-agents-operator:pull" || r.URL.Query().Get("service") != "ghcr.io" {
				http.Error(w, "bad scope", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"token":"anon"}`))
		case "/v2/agaetis-it/takecare-agents-operator/manifests/0.6.0":
			if r.Method != http.MethodHead || !strings.Contains(r.Header.Get("Accept"), "application/vnd.oci.image.index.v1+json") {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			if r.Header.Get("Authorization") != "Bearer anon" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+realm+`",service="ghcr.io",scope="repository:agaetis-it/takecare-agents-operator:pull"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Docker-Content-Digest", digest)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	r := &Resolver{Client: srv.Client(), Base: srv.URL}

	realm = srv.URL + "/token"
	if got, err := r.Digest(t.Context(), imageRepo("operator"), "0.6.0"); err != nil || got != digest {
		t.Errorf("Digest = %q, %v", got, err)
	}
	if _, err := r.Digest(t.Context(), imageRepo("operator"), "0.0.9"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("an absent tag: %v", err)
	}
	realm = "https://elsewhere.example/token"
	if _, err := r.Digest(t.Context(), imageRepo("operator"), "0.6.0"); err == nil || !strings.Contains(err.Error(), "is not on") {
		t.Errorf("a realm on another host: %v", err)
	}
}

// The copies of the pins and names this package keeps must equal their
// sources: hack/versions.env, the fake forge's repositories, the images
// the release workflow signs, and the values hack/demo.sh sets.
func TestCopiesMatchTheirSources(t *testing.T) {
	env := map[string]string{}
	f, err := os.Open(filepath.Join("..", "..", "hack", "versions.env"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok && !strings.HasPrefix(k, "#") {
			env[k] = v
		}
	}
	for k, got := range map[string]string{"K3S_IMAGE": K3sImage, "K3D_VERSION": TestedK3D, "HELM_VERSION": TestedHelm, "IMAGE_REGISTRY": Registry} {
		if env[k] != got {
			t.Errorf("%s: versions.env says %q, the package %q", k, env[k], got)
		}
	}
	// The floors do not follow the pins, and never pass them.
	for floor, tested := range map[string]string{MinK3D: TestedK3D, MinHelm: TestedHelm} {
		if !atLeast(tested, floor) || major(tested) != major(floor) {
			t.Errorf("the floor %s is past the version tested, %s, or on another line", floor, tested)
		}
	}
	if major(env["COSIGN_VERSION"]) != CosignMajor {
		t.Errorf("COSIGN_VERSION %s is not cosign v%d", env["COSIGN_VERSION"], CosignMajor)
	}

	keys := make([]string, 0, len(fakeforge.Repositories))
	for _, r := range fakeforge.Repositories {
		keys = append(keys, r.TokenKey)
	}
	if !slices.Equal(keys, ForgeTokenKeys) {
		t.Errorf("fake forge token keys %q, the package %q", keys, ForgeTokenKeys)
	}

	release, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	demo, err := os.ReadFile(filepath.Join("..", "..", "hack", "demo.sh"))
	if err != nil {
		t.Fatal(err)
	}
	signed := regexp.MustCompile(`for image in ([a-z -]+); do\n\s+ref=`).FindSubmatch(release)
	if signed == nil {
		t.Fatal("no list of signed images in release.yaml")
	}
	for _, im := range images {
		if !slices.Contains(strings.Fields(string(signed[1])), im.name) {
			t.Errorf("the release does not sign %s", im.name)
		}
		for _, key := range im.values {
			if !strings.Contains(string(demo), `"`+key+"=${tag}") {
				t.Errorf("hack/demo.sh does not set %s", key)
			}
		}
	}
	if !strings.Contains(string(demo), `--set "image.tag=${tag}"`) || !strings.Contains(string(demo), `--set demo.enabled=true`) {
		t.Error("hack/demo.sh's takecare-crds values changed")
	}
	if !strings.Contains(string(demo), "global.caBundle.configMapName=${DEMO_CA}") || !strings.Contains(string(demo), "DEMO_CA="+DemoCA) {
		t.Error("hack/demo.sh's CA ConfigMap changed")
	}
}
