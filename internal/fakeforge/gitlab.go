// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakeforge

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// gitlab serves GitLab's REST API v4 below /api/v4, the calls of the
// propose server only (spec 12 §6.1, §6.3.2): the project, its default
// branch and a branch, a file and a tree of the default branch's head, the
// merge requests, and the commit creating a branch. A project is named by
// its URL-encoded path, so the path is read escaped.
func (s *Server) gitlab(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4/projects/")
	id, rest, _ := strings.Cut(rest, "/")
	project, err := url.PathUnescape(id)
	if err != nil {
		s.unknown(w, r, GitLab)
		return
	}
	if rest != "" {
		rest = "/" + rest
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.repo(w, GitLab, project, r.Header.Get("PRIVATE-TOKEN"))
	if st == nil {
		return
	}
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodGet && rest == "":
		writeJSON(w, http.StatusOK, map[string]any{"id": 1, "path_with_namespace": st.Path, "default_branch": Branch, "ci_config_path": ""})
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/repository/branches/"):
		b, _ := url.PathUnescape(strings.TrimPrefix(rest, "/repository/branches/"))
		switch {
		case b == Branch:
			writeJSON(w, http.StatusOK, map[string]any{
				kName: Branch, "default": true, kProtected: st.Protected,
				"developers_can_push": !st.Protected, "developers_can_merge": !st.Protected, "can_push": !st.Protected,
				kCommit: map[string]any{"id": s.head.String()},
			})
		case st.branches[b]:
			writeJSON(w, http.StatusOK, map[string]any{kName: b, kProtected: false})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{kMessage: "404 Branch Not Found"})
		}
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/repository/files/") && strings.HasSuffix(rest, "/raw"):
		p, _ := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(rest, "/repository/files/"), "/raw"))
		content, ok := s.file(p)
		switch {
		case q.Get("ref") != s.head.String() && q.Get("ref") != Branch:
			writeJSON(w, http.StatusNotFound, map[string]any{kMessage: "404 Commit Not Found"})
		case !ok:
			writeJSON(w, http.StatusNotFound, map[string]any{kMessage: "404 File Not Found"})
		default:
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write(content) //nolint:gosec // G705: a demo file served as text/plain, as GitLab's raw endpoint does
		}
	case r.Method == http.MethodGet && rest == "/repository/tree":
		s.gitlabTree(w, q)
	case r.Method == http.MethodGet && rest == "/merge_requests":
		out := []map[string]any{}
		if q.Get("state") == "opened" {
			for _, p := range st.openOn(q.Get("source_branch")) {
				out = append(out, map[string]any{"iid": p.number, "web_url": p.url, "description": p.body, "source_branch": p.branch, "title": p.title, kDraft: p.draft})
			}
		}
		writeJSON(w, http.StatusOK, out)
	case r.Method == http.MethodPost:
		s.gitlabWrite(w, r, st, rest)
	default:
		s.unknown(w, r, GitLab)
	}
}

// gitlabTree lists a directory of the head's tree, page by page as GitLab
// does: per_page entries (20 by default, 100 at most), X-Next-Page set
// while more remain, 404 for a path that is not a directory.
func (s *Server) gitlabTree(w http.ResponseWriter, q url.Values) {
	if q.Get("ref") != s.head.String() && q.Get("ref") != Branch {
		writeJSON(w, http.StatusNotFound, map[string]any{kMessage: "404 Tree Not Found"})
		return
	}
	entries, found, err := s.list(q.Get("path"), q.Get("recursive") == "true")
	if err != nil || !found {
		writeJSON(w, http.StatusNotFound, map[string]any{kMessage: "404 Tree Not Found"})
		return
	}
	per, _ := strconv.Atoi(q.Get("per_page"))
	per = min(max(per, 0), 100)
	if per == 0 {
		per = 20
	}
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(page, 1)
	from := min((page-1)*per, len(entries))
	to := min(from+per, len(entries))
	if to < len(entries) {
		w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
	}
	out := make([]map[string]any, 0, to-from)
	for _, e := range entries[from:to] {
		out = append(out, map[string]any{"id": e.sha, kName: e.name, "type": e.kind, "path": e.path, "mode": e.mode})
	}
	writeJSON(w, http.StatusOK, out)
}

// gitlabWrite serves the commit that creates a branch and the merge
// request. A commit with force, on an existing branch or from another
// start than the head is refused, as is a merge request not marked a draft
// by its title (the server's only way).
func (s *Server) gitlabWrite(w http.ResponseWriter, r *http.Request, st *state, rest string) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxWrite))
	var body map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &body) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{kMessage: "400 Bad request"})
		return
	}
	str := func(k string) string {
		var v string
		_ = json.Unmarshal(body[k], &v)
		return v
	}
	switch rest {
	case "/repository/commits":
		var actions []struct {
			Path string `json:"file_path"`
		}
		_ = json.Unmarshal(body["actions"], &actions)
		paths := make([]string, 0, len(actions))
		for _, a := range actions {
			paths = append(paths, a.Path)
		}
		b := str("branch")
		_, force := body["force"]
		switch {
		case force:
			s.cfg.Log.Warn("refused forced commit", "forge", GitLab, "repository", st.Path, "branch", b)
			writeJSON(w, http.StatusBadRequest, map[string]any{kMessage: "force is refused"})
		case st.branches[b]:
			writeJSON(w, http.StatusBadRequest, map[string]any{kMessage: "A branch called '" + b + "' already exists."})
		case str("start_sha") != s.head.String():
			writeJSON(w, http.StatusBadRequest, map[string]any{kMessage: "start_sha is not the default branch's head"})
		default:
			s.writeBranch(st, b, paths)
			writeJSON(w, http.StatusCreated, map[string]any{"id": fakeSHA(raw)})
		}
	case "/merge_requests":
		b, title := str("source_branch"), str("title")
		switch {
		case !st.branches[b] || b == Branch || str("target_branch") != Branch:
			writeJSON(w, http.StatusBadRequest, map[string]any{kMessage: "400 Bad request"})
		case len(st.openOn(b)) > 0:
			writeJSON(w, http.StatusConflict, map[string]any{kMessage: []string{"Another open merge request already exists for this source branch"}})
		default:
			draft := strings.HasPrefix(strings.ToLower(title), "draft:")
			p := s.open(st, b, title, str("description"), draft, len(st.changed[b]))
			writeJSON(w, http.StatusCreated, map[string]any{"iid": p.number, "web_url": p.url, kDraft: p.draft, "work_in_progress": p.draft})
		}
	default:
		s.unknown(w, r, GitLab)
	}
}
