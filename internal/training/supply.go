// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// What the release workflow publishes and signs (docs/release.md).
const (
	// Registry holds the released images and, under charts/, the charts.
	Registry = "ghcr.io/agaetis-it"
	// Issuer is GitHub's OIDC issuer, which certifies the release job.
	Issuer = "https://token.actions.githubusercontent.com"
	// identityPrefix, followed by the tag, is the release workflow's
	// identity in the signing certificate.
	identityPrefix = "https://github.com/Agaetis-IT/takecare-agents/.github/workflows/release.yaml@refs/tags/"
)

// releaseVersion is a release's version: v<major>.<minor>.<patch>, with an
// optional rc. A pseudo-version (go install of a commit), "(devel)" or
// "unknown" is a dev build, which has no signed images.
var releaseVersion = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$`)

// ErrDevBuild stops a training command of a build without a release
// version: there is nothing signed to install.
var ErrDevBuild = errors.New("this takecare is a dev build, without a release version: it has no signed images and charts to install. Use a released takecare, or make demo-up from the repository")

// Identity is the signing identity of the release of version (v-prefixed).
func Identity(version string) string { return identityPrefix + version }

// image is one released image the demo profile runs, with the chart
// values that take its tag.
type image struct {
	name   string
	values []string
}

// images are the released images the demo profile installs: the values
// hack/demo.sh sets to the same tag (the CRD chart's hook job runs the
// operator's image too).
var images = []image{
	{"operator", []string{"operator.image.tag"}},
	{"mcp-report-slack", []string{"addons.report.image.tag"}},
	{"mcp-corpus", []string{"addons.demoCorpus.image.tag"}},
	{"mcp-map", []string{"addons.map.image.tag"}},
	{"mcp-history", []string{"addons.history.image.tag"}},
	{"mcp-code", []string{"addons.code.image.tag", "addons.codePropose.image.tag"}},
	{"demo-app", []string{"demo.app.image.tag"}},
}

// charts are installed in this order.
var charts = []string{"takecare-crds", "takecare"}

// supply is what up installs, every digest verified.
type supply struct {
	images map[string]string // image name → digest
	charts map[string]string // chart → digest
	trees  map[string]string // chart → treeDigest of its pulled copy
}

// ref of an image or a chart in the registry.
func imageRepo(name string) string { return Registry + "/takecare-agents-" + name }
func chartRepo(name string) string { return Registry + "/charts/" + name }

// verifySupply resolves the digest of every image and chart at the CLI's
// version and checks its signature against the release's identity at
// exactly that tag. One that does not verify, or fewer verified than
// expected, stops before anything is installed.
func (t *Trainer) verifySupply(ctx context.Context) (*supply, error) {
	tag := strings.TrimPrefix(t.Version, "v")
	s := &supply{images: map[string]string{}, charts: map[string]string{}, trees: map[string]string{}}
	verified := 0
	check := func(repo string) (string, error) {
		digest, err := t.Resolve(ctx, repo, tag)
		if err != nil {
			return "", fmt.Errorf("resolve %s:%s: %w", repo, tag, err)
		}
		if err := t.cosignVerify(ctx, repo+"@"+digest, digest); err != nil {
			return "", err
		}
		verified++
		_, _ = fmt.Fprintf(t.Out, "  verified %s:%s (%s)\n", repo, tag, digest)
		return digest, nil
	}
	_, _ = fmt.Fprintf(t.Out, "checking the signatures of %s's images and charts (%s)\n", t.Version, Identity(t.Version))
	for _, im := range images {
		d, err := check(imageRepo(im.name))
		if err != nil {
			return nil, err
		}
		s.images[im.name] = d
	}
	for _, c := range charts {
		d, err := check(chartRepo(c))
		if err != nil {
			return nil, err
		}
		s.charts[c] = d
	}
	if want := len(images) + len(charts); verified != want {
		return nil, fmt.Errorf("verified %d signatures, want %d: nothing installed", verified, want)
	}
	return s, nil
}

// cosignVerify checks ref's keyless signature. cosign prints the verified
// payloads on stdout as a JSON array: an empty one, or one naming another
// digest, is a check that verified nothing.
func (t *Trainer) cosignVerify(ctx context.Context, ref, digest string) error {
	out, err := t.cosign(ctx, "verify",
		"--certificate-identity", Identity(t.Version), "--certificate-oidc-issuer", Issuer, ref)
	if err != nil {
		return fmt.Errorf("the signature of %s does not verify against %s: %w", ref, Identity(t.Version), err)
	}
	var payloads []struct {
		Critical struct {
			Image struct {
				Digest string `json:"docker-manifest-digest"`
			} `json:"image"`
		} `json:"critical"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &payloads); err != nil || len(payloads) == 0 {
		return fmt.Errorf("cosign verified nothing for %s", ref)
	}
	// Every payload names exactly the digest being verified: an empty or
	// missing one is a signature over nothing known.
	for _, p := range payloads {
		if d := p.Critical.Image.Digest; d != digest {
			return fmt.Errorf("cosign verified %q for %s, not %s: nothing installed", d, ref, digest)
		}
	}
	return nil
}

// pullCharts pulls each verified chart into the state directory, fresh,
// and checks that Helm pulled the very digest that verified.
func (t *Trainer) pullCharts(ctx context.Context, cluster *Cluster, s *supply) (string, error) {
	dir := filepath.Join(t.dir(), "charts")
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tag := strings.TrimPrefix(t.Version, "v")
	for _, c := range charts {
		stdout, stderr, err := cluster.helm(ctx, "pull", "oci://"+chartRepo(c), "--version", tag, "--untar", "--untardir", dir)
		if err != nil {
			return "", fmt.Errorf("pull the chart %s %s: %w", c, tag, err)
		}
		// Helm prints the digest on stdout or stderr, by version: both
		// are read.
		m := helmDigest.FindSubmatch(append(stdout, stderr...))
		if m == nil || string(m[1]) != s.charts[c] {
			return "", fmt.Errorf("helm pulled the chart %s at another digest than the one verified (%s): nothing installed", c, s.charts[c])
		}
		if s.trees[c], err = treeDigest(filepath.Join(dir, c)); err != nil {
			return "", fmt.Errorf("read the pulled chart %s: %w", c, err)
		}
	}
	return dir, nil
}

// treeDigest is a digest of the paths and contents of a pulled chart: the
// one taken right after the pull is compared just before the install.
func treeDigest(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p) //nolint:gosec // G304: the chart helm has just pulled
		_, _ = fmt.Fprintf(h, "%q %x\n", p, sha256.Sum256(b))
		return err
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

// helmDigest is the line helm pull prints for an OCI chart.
var helmDigest = regexp.MustCompile(`(?m)^Digest: (sha256:[0-9a-f]{64})\s*$`)

// digestPattern is an OCI digest the command accepts.
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Resolver reads the digest a tag points at from an OCI registry's
// distribution API, anonymously, as a public pull does.
type Resolver struct {
	Client *http.Client
	// Base is the registry's URL, https://ghcr.io unless a test changes it.
	Base string
}

// NewResolver returns a Resolver on ghcr.io, with the environment's proxy.
func NewResolver() *Resolver {
	return &Resolver{
		Client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}},
		Base:   "https://ghcr.io",
	}
}

// manifestTypes are the manifests a release tag points at: an image index
// (both architectures) or a chart's OCI manifest.
var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

// Digest returns the digest of repo (host/path, the host ignored) at tag.
func (r *Resolver) Digest(ctx context.Context, repo, tag string) (string, error) {
	_, path, ok := strings.Cut(repo, "/")
	if !ok {
		return "", fmt.Errorf("not a repository: %q", repo)
	}
	u := r.Base + "/v2/" + path + "/manifests/" + url.PathEscape(tag)
	resp, err := r.head(ctx, u, "")
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		token, err := r.token(ctx, resp.Header.Get("WWW-Authenticate"))
		if err != nil {
			return "", err
		}
		if resp, err = r.head(ctx, u, token); err != nil {
			return "", err
		}
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the registry answered %s", resp.Status)
	}
	d := resp.Header.Get("Docker-Content-Digest")
	if !digestPattern.MatchString(d) {
		return "", fmt.Errorf("the registry gave no sha256 digest (%q)", d)
	}
	return d, nil
}

func (r *Resolver) head(ctx context.Context, u, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", manifestTypes)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return nil, err
	}
	_ = resp.Body.Close()
	return resp, nil
}

// challenge reads the realm, service and scope of a Bearer challenge.
var challenge = regexp.MustCompile(`(realm|service|scope)="([^"]*)"`)

// token gets an anonymous pull token from the challenge's realm, which
// must be on the registry's own host.
func (r *Resolver) token(ctx context.Context, header string) (string, error) {
	if !strings.HasPrefix(header, "Bearer ") {
		return "", fmt.Errorf("the registry asks for an authentication this command does not do (%q)", header)
	}
	params := map[string]string{}
	for _, m := range challenge.FindAllStringSubmatch(header, -1) {
		params[m[1]] = m[2]
	}
	realm, err := url.Parse(params["realm"])
	if err != nil {
		return "", fmt.Errorf("the registry's token realm: %w", err)
	}
	base, _ := url.Parse(r.Base)
	if realm.Scheme != base.Scheme || realm.Host != base.Host {
		return "", fmt.Errorf("the registry's token realm %q is not on %s", params["realm"], base.Host)
	}
	q := realm.Query()
	for _, k := range []string{"service", "scope"} {
		if params[k] != "" {
			q.Set(k, params[k])
		}
	}
	realm.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the registry refused an anonymous token: %s", resp.Status)
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", fmt.Errorf("read the registry's token: %w", err)
	}
	if body.Token != "" {
		return body.Token, nil
	}
	if body.AccessToken != "" {
		return body.AccessToken, nil
	}
	return "", errors.New("the registry gave an empty token")
}
