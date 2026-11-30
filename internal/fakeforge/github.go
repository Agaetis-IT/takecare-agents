// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakeforge

import (
	"crypto/sha1" //nolint:gosec // G505: names a fake Git object, as Git does; no security use
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// Releases are what every GitHub repository of the forge publishes, as
// GitHub's "List releases" answers: a pre-release, a final release and a
// draft, which a reader skips.
var Releases = []map[string]any{
	release("v0.6.1-rc.1", true, false, "2026-11-25T09:00:00Z"),
	release("v0.6.0", false, false, "2026-11-20T09:00:00Z"),
	release("v0.7.0", false, true, ""),
	release("v0.5.0", false, false, "2026-11-01T09:00:00Z"),
}

// release is one release as GitHub lists it; a draft has no publication
// date.
func release(tag string, prerelease, draft bool, published string) map[string]any {
	r := map[string]any{"tag_name": tag, kName: tag, kDraft: draft, kPrerelease: prerelease, "published_at": nil}
	if published != "" {
		r["published_at"] = published
	}
	return r
}

// maxWrite bounds a write's body: the propose server sends at most 256 KiB
// of files.
const maxWrite = 1 << 20

// github serves GitHub Enterprise Server's REST API below /api/v3, the
// calls of the propose server only (spec 12 §6.1): the repository, its
// default branch and rules, a branch's ref, the trees, the Git data
// writes, and the pull requests.
func (s *Server) github(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v3/repos/")
	owner, rest, _ := strings.Cut(rest, "/")
	name, rest, _ := strings.Cut(rest, "/")
	if rest != "" {
		rest = "/" + rest
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodGet && rest == "/releases" && s.repos[GitHub+" "+owner+"/"+name] != nil {
		// A repository's published releases are public on GitHub: the
		// releases server reads them without a token (spec 12 §7.1).
		writeJSON(w, http.StatusOK, Releases)
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	st := s.repo(w, GitHub, owner+"/"+name, token)
	if st == nil {
		return
	}
	switch {
	case r.Method == http.MethodGet && rest == "":
		writeJSON(w, http.StatusOK, map[string]any{"full_name": st.Path, "default_branch": Branch})
	case r.Method == http.MethodGet && rest == "/branches/"+Branch:
		writeJSON(w, http.StatusOK, map[string]any{
			kName: Branch, kProtected: st.Protected,
			kCommit: map[string]any{kSHA: s.head.String(), kCommit: map[string]any{kTree: map[string]any{kSHA: s.tree.String()}}},
		})
	case r.Method == http.MethodGet && rest == "/rules/branches/"+Branch:
		rules := []map[string]any{}
		if st.Protected {
			rules = append(rules, map[string]any{"type": "pull_request", "ruleset_id": 1})
		}
		writeJSON(w, http.StatusOK, rules)
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/git/ref/heads/"):
		b := strings.TrimPrefix(rest, "/git/ref/heads/")
		if !st.branches[b] {
			writeJSON(w, http.StatusNotFound, map[string]any{kMessage: notFound})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{kRef: "refs/heads/" + b})
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/git/trees/"):
		entries, ok := s.treeByHash(strings.TrimPrefix(rest, "/git/trees/"))
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{kMessage: notFound})
			return
		}
		tree := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			tree = append(tree, map[string]any{"path": e.path, "mode": e.mode, kSHA: e.sha})
		}
		writeJSON(w, http.StatusOK, map[string]any{kSHA: strings.TrimPrefix(rest, "/git/trees/"), kTree: tree, "truncated": false})
	case r.Method == http.MethodGet && rest == "/pulls":
		q := r.URL.Query()
		out := []map[string]any{}
		if q.Get("state") == "open" {
			if b, ok := strings.CutPrefix(q.Get("head"), owner+":"); ok {
				for _, p := range st.openOn(b) {
					out = append(out, map[string]any{"number": p.number, "html_url": p.url, "body": p.body, kDraft: p.draft, "head": map[string]any{kRef: p.branch}})
				}
			}
		}
		writeJSON(w, http.StatusOK, out)
	case r.Method == http.MethodPost:
		s.githubWrite(w, r, st, rest)
	default:
		s.unknown(w, r, GitHub)
	}
}

// githubWrite serves the Git data API's writes and the pull request.
func (s *Server) githubWrite(w http.ResponseWriter, r *http.Request, st *state, rest string) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxWrite))
	var body struct {
		BaseTree string `json:"base_tree"`
		Tree     any    `json:"tree"`
		Parents  []string
		Ref      string `json:"ref"`
		SHA      string `json:"sha"`
		Title    string `json:"title"`
		Body     string `json:"body"`
		Head     string `json:"head"`
		Base     string `json:"base"`
		Draft    *bool  `json:"draft"`
	}
	if err != nil || json.Unmarshal(raw, &body) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{kMessage: "Problems parsing JSON"})
		return
	}
	sha := fakeSHA(raw)
	switch rest {
	case "/git/trees":
		var tree struct {
			Tree []struct {
				Path string `json:"path"`
			} `json:"tree"`
		}
		_ = json.Unmarshal(raw, &tree)
		paths := make([]string, 0, len(tree.Tree))
		for _, e := range tree.Tree {
			paths = append(paths, e.Path)
		}
		if body.BaseTree != s.tree.String() {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{kMessage: "base_tree is not the default branch's tree"})
			return
		}
		st.trees[sha] = paths
		writeJSON(w, http.StatusCreated, map[string]any{kSHA: sha})
	case "/git/commits":
		t, _ := body.Tree.(string)
		if _, ok := st.trees[t]; !ok || len(body.Parents) != 1 || body.Parents[0] != s.head.String() {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{kMessage: "the tree or the parent is not known"})
			return
		}
		st.commits[sha] = t
		writeJSON(w, http.StatusCreated, map[string]any{kSHA: sha})
	case "/git/refs":
		b, ok := strings.CutPrefix(body.Ref, "refs/heads/")
		t, known := st.commits[body.SHA]
		switch {
		case !ok || !known:
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{kMessage: "Invalid request"})
		case st.branches[b]:
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{kMessage: "Reference already exists"})
		default:
			s.writeBranch(st, b, st.trees[t])
			writeJSON(w, http.StatusCreated, map[string]any{kRef: body.Ref, "object": map[string]any{kSHA: body.SHA}})
		}
	case "/pulls":
		switch {
		case !st.branches[body.Head] || body.Head == Branch || body.Base != Branch:
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{kMessage: "Validation Failed"})
		case len(st.openOn(body.Head)) > 0:
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{kMessage: "A pull request already exists for " + body.Head})
		default:
			draft := body.Draft != nil && *body.Draft
			p := s.open(st, body.Head, body.Title, body.Body, draft, len(st.changed[body.Head]))
			writeJSON(w, http.StatusCreated, map[string]any{"number": p.number, "html_url": p.url, kDraft: p.draft})
		}
	default:
		s.unknown(w, r, GitHub)
	}
}

// fakeSHA names a written object after its request, as Git names objects
// after their content.
func fakeSHA(raw []byte) string {
	sum := sha1.Sum(raw) //nolint:gosec // as above
	return hex.EncodeToString(sum[:])
}
