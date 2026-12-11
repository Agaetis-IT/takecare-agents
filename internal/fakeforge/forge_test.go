// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakeforge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agaetis-it/takecare-agents/internal/codeserver"
	"github.com/agaetis-it/takecare-agents/internal/fakeforge"
	"github.com/agaetis-it/takecare-agents/internal/proposeserver"
)

// forge serves the fake forge over TLS and returns its URL, a CA file
// trusting it, and its log.
func forge(t *testing.T) (string, string, *bytes.Buffer, map[string]string) {
	t.Helper()
	tokens := map[string]string{}
	for _, r := range fakeforge.Repositories {
		// Assembled at run time: no secret-shaped literal in the history.
		tokens[r.TokenKey] = strings.Join([]string{"demo", r.TokenKey, "value"}, "-")
	}
	var log bytes.Buffer
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f, err := fakeforge.New(fakeforge.Config{URL: srv.URL, Tokens: tokens, Log: slog.New(slog.NewJSONHandler(&log, nil))})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = f.Handler()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv.URL, ca, &log, tokens
}

func connect(t *testing.T, h http.Handler) *sdk.ClientSession {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	s, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func call(t *testing.T, s *sdk.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res.Content[0].(*sdk.TextContent).Text, res.IsError
}

// The code server clones the demo repository over the forge's Git smart
// HTTP (a depth-1 clone, as in the cluster) and indexes what the bench's
// scenario needs: the removed apiVersion, the image Git declares and the
// chart past its line.
func TestCodeServerReadsTheDemoRepository(t *testing.T) {
	url, ca, _, _ := forge(t)
	s, err := codeserver.New(codeserver.Config{
		Repositories: []codeserver.Repository{{Name: "platform", URL: url + fakeforge.GitPath, Ref: fakeforge.Branch, PollInterval: time.Minute, CAFile: ca}},
		Logger:       slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = s.Run(ctx) }()
	session := connect(t, s.Handler())
	var text string
	for range 100 {
		var isErr bool
		if text, isErr = call(t, session, codeserver.ToolManifestsIndex, map[string]any{"repository": "platform"}); !isErr {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var ix codeserver.Index
	if err := json.Unmarshal([]byte(text), &ix); err != nil {
		t.Fatalf("manifests_index: %v: %s", err, text)
	}
	got := map[string]codeserver.Document{}
	for _, d := range ix.Documents {
		got[d.Path] = d
	}
	if d := got["apps/billing-api/hpa.yaml"]; d.APIVersion != "autoscaling/v2beta2" || d.Kind != "HorizontalPodAutoscaler" || d.Namespace != "demo-apps" {
		t.Errorf("hpa.yaml = %+v", d)
	}
	if d := got["apps/billing-api/deployment.yaml"]; len(d.Images) != 1 || d.Images[0] != "ghcr.io/agaetis-it/takecare-agents-demo-app:0.5.0" {
		t.Errorf("billing-api's images = %v", d.Images)
	}
	if d := got["platform/cert-manager.yaml"]; len(d.Charts) != 1 || d.Charts[0].Name != "cert-manager" || d.Charts[0].Version != "1.17.4" {
		t.Errorf("cert-manager's charts = %+v", d.Charts)
	}
	if len(ix.Documents) != 4 {
		t.Errorf("%d documents at %s, want 4", len(ix.Documents), ix.Revision)
	}
}

// The repository is read-only: the push service is refused.
func TestNoPush(t *testing.T) {
	url, ca, log, _ := forge(t)
	caPEM, err := os.ReadFile(ca) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	resp, err := clientTrusting(t, caPEM).Get(url + fakeforge.GitPath + "/info/refs?service=git-receive-pack")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(log.String(), "refused Git service") {
		t.Errorf("receive-pack: %d, log %s", resp.StatusCode, log)
	}
}

// The propose server, against the forge's three repositories (spec 12
// §17, the e2e's shape): a draft pull request on GitHub, a draft merge
// request on GitLab, both reused on a retry, and DefaultBranchUnprotected
// on the unprotected one, which gets no branch; no call outside those the
// forge serves.
func TestProposeServerOnTheForge(t *testing.T) {
	url, ca, log, tokens := forge(t)
	dir := t.TempDir()
	repos := make([]proposeserver.Repository, 0, len(fakeforge.Repositories))
	for _, r := range fakeforge.Repositories {
		p := filepath.Join(dir, r.TokenKey)
		if err := os.WriteFile(p, []byte(tokens[r.TokenKey]+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		api := url + "/api/v3"
		if r.Forge == fakeforge.GitLab {
			api = url + "/api/v4"
		}
		repos = append(repos, proposeserver.Repository{Forge: r.Forge, APIURL: api, Repository: r.Path, TokenFile: p, Paths: []string{"apps/**/*.yaml"}})
	}
	ps, err := proposeserver.New(proposeserver.Config{Repositories: repos, CAFile: ca, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	session := connect(t, ps.Handler())
	args := func(repo string) map[string]any {
		return map[string]any{
			"repository": repo, "branch": "takecare/mecano/demo-1", "title": "Move the HPA to autoscaling/v2", "body": "The plan.",
			"files": []map[string]any{{"path": "apps/billing-api/hpa.yaml", "content": "apiVersion: autoscaling/v2\n"}},
		}
	}
	for _, r := range []struct{ repo, want string }{
		{"takecare-demo/platform", url + "/takecare-demo/platform/pull/1"},
		{"takecare-demo/infra/platform", url + "/takecare-demo/infra/platform/-/merge_requests/1"},
	} {
		for i, reused := range []bool{false, true} {
			text, isErr := call(t, session, proposeserver.ToolProposeChange, args(r.repo))
			var res proposeserver.Result
			if isErr || json.Unmarshal([]byte(text), &res) != nil || res.URL != r.want || res.Reused != reused {
				t.Errorf("%s, call %d: %s (error %t), want %s reused=%t", r.repo, i+1, text, isErr, r.want, reused)
			}
		}
	}
	text, isErr := call(t, session, proposeserver.ToolProposeChange, args("takecare-demo/sandbox"))
	if !isErr || !strings.HasPrefix(text, proposeserver.CodeUnprotected+":") {
		t.Errorf("sandbox: %s (error %t), want %s", text, isErr, proposeserver.CodeUnprotected)
	}
	lines := log.String()
	for _, want := range []string{`"forge":"github","repository":"takecare-demo/platform"`, `"forge":"gitlab","repository":"takecare-demo/infra/platform"`} {
		if strings.Count(lines, `"msg":"pull request opened",`+want) != 1 {
			t.Errorf("want one pull request opened with %s in the log:\n%s", want, lines)
		}
	}
	for _, bad := range []string{`"draft":false`, "unexpected call", "refused credential", "takecare-demo/sandbox"} {
		if strings.Contains(lines, bad) {
			t.Errorf("the log holds %q:\n%s", bad, lines)
		}
	}
}

func clientTrusting(t *testing.T, ca []byte) *http.Client {
	t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	c := srv.Client()
	pool := c.Transport.(*http.Transport).TLSClientConfig.RootCAs
	if !pool.AppendCertsFromPEM(ca) {
		t.Fatal("bad CA")
	}
	return c
}

// A GitHub repository's releases are public, as on GitHub: the releases
// server reads them without a token; an unknown repository has none.
func TestPublicReleases(t *testing.T) {
	url, ca, _, _ := forge(t)
	caPEM, err := os.ReadFile(ca) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	c := clientTrusting(t, caPEM)
	for path, want := range map[string]int{"takecare-demo/platform": http.StatusOK, "takecare-demo/unknown": http.StatusNotFound} {
		resp, err := c.Get(url + "/api/v3/repos/" + path + "/releases")
		if err != nil {
			t.Fatal(err)
		}
		var got []map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&got)
		_ = resp.Body.Close()
		if resp.StatusCode != want || (want == http.StatusOK && len(got) != len(fakeforge.Releases)) {
			t.Errorf("%s: %d with %d releases, want %d", path, resp.StatusCode, len(got), want)
		}
	}
}
