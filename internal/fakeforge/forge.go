// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package fakeforge is the demo's fake forge (spec 12 §16), a mode of the
// demo application's image: it serves the demo repository read-only over
// Git's smart HTTP protocol, for the code server, and the GitHub and
// GitLab REST endpoints the propose server calls (spec 12 §6.1), for the
// propose server, and the GitHub releases a releases connector reads
// (spec 12 §7.1). Demo and tests only: nothing of a real forge's
// permissions is modeled beyond what the propose server checks.
//
// Its three repositories hold the same files, embedded from repository/:
// GitHub takecare-demo/platform and GitLab takecare-demo/infra/platform
// (a subgroup, so that its path is escaped), whose default branches are
// protected, and GitHub takecare-demo/sandbox, whose
// default branch is not (DefaultBranchUnprotected). Every write is logged
// as one line, which the demo's verdict, the e2e and the bench read.
package fakeforge

import (
	"cmp"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"
)

//go:embed repository
var repositoryFiles embed.FS

// Forges.
const (
	GitHub = "github"
	GitLab = "gitlab"
)

// Repository is one repository of the fake forge.
type Repository struct {
	Forge string
	// Path is owner/name on GitHub, the project's full path on GitLab.
	Path string
	// Protected is the default branch's protection.
	Protected bool
	// TokenKey names the repository's token in Config.Tokens, as the
	// propose add-on's tokenKey does.
	TokenKey string
}

// Repositories are the fake forge's repositories. A TokenKey names a key
// of the tokens Secret, never a credential.
//
//nolint:gosec // G101: key names, as above
var Repositories = []Repository{
	{Forge: GitHub, Path: "takecare-demo/platform", Protected: true, TokenKey: "github-platform"},
	{Forge: GitLab, Path: "takecare-demo/infra/platform", Protected: true, TokenKey: "gitlab-platform"},
	{Forge: GitHub, Path: "takecare-demo/sandbox", Protected: false, TokenKey: "github-sandbox"},
}

// GitPath is where the demo repository is served over Git, below the
// forge's URL.
const GitPath = "/git/takecare-demo/platform.git"

// Branch is the default branch of every repository.
const Branch = "main"

// Keys of the forges' JSON the fake forge repeats.
const (
	kMessage    = "message"
	kDraft      = "draft"
	kName       = "name"
	kCommit     = "commit"
	kProtected  = "protected"
	kRef        = "ref"
	kTree       = "tree"
	notFound    = "Not Found"
	kPrerelease = "prerelease"
	kSHA        = "sha"
)

// Config configures the fake forge.
type Config struct {
	// URL is the forge's base URL, https://<host>: the web pages of the
	// pull requests it opens are below it, its APIs at /api/v3 (GitHub
	// Enterprise Server's) and /api/v4 (GitLab's).
	URL string
	// Tokens are the propose server's tokens, by Repository.TokenKey.
	Tokens map[string]string
	Log    *slog.Logger
}

// Server is the fake forge.
type Server struct {
	cfg   Config
	store *memory.Storage
	head  plumbing.Hash
	tree  plumbing.Hash

	mu    sync.Mutex
	repos map[string]*state // by forge and path
}

// state is what the propose server wrote on one repository.
type state struct {
	Repository
	branches map[string]bool
	// changed are the paths each created branch's commit changes.
	changed map[string][]string
	// trees and commits are the GitHub Git data API's writes: the paths
	// each tree changes, the tree of each commit.
	trees     map[string][]string
	commits   map[string]string
	proposals []proposal
}

type proposal struct {
	number             int
	url, branch, title string
	body               string
	draft              bool
}

// New builds the demo repository in memory and returns the forge.
func New(cfg Config) (*Server, error) {
	if !strings.HasPrefix(cfg.URL, "https://") {
		return nil, fmt.Errorf("the forge's URL %q is not https", cfg.URL)
	}
	cfg.URL = strings.TrimSuffix(cfg.URL, "/")
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	files, err := fs.Sub(repositoryFiles, "repository")
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, store: memory.NewStorage(), repos: map[string]*state{}}
	if s.tree, err = s.writeTree(files, "."); err != nil {
		return nil, fmt.Errorf("build the demo repository: %w", err)
	}
	if s.head, err = s.writeCommit(); err != nil {
		return nil, fmt.Errorf("build the demo repository: %w", err)
	}
	for _, r := range Repositories {
		s.repos[r.Forge+" "+r.Path] = &state{Repository: r, branches: map[string]bool{Branch: true}, changed: map[string][]string{}, trees: map[string][]string{}, commits: map[string]string{}}
	}
	return s, nil
}

// Head is the commit every repository's default branch is at.
func (s *Server) Head() string { return s.head.String() }

// Handler serves the forge: Git below /git, GitHub below /api/v3, GitLab
// below /api/v4. Any other call is answered 404 and logged, so that a call
// the propose server must never make shows.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET "+GitPath+"/info/refs", s.infoRefs)
	mux.HandleFunc("POST "+GitPath+"/git-upload-pack", s.uploadPack)
	mux.HandleFunc("/api/v3/repos/", s.github)
	mux.HandleFunc("/api/v4/projects/", s.gitlab)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.unknown(w, r, "") })
	return mux
}

// unknown answers a call the forge does not serve.
func (s *Server) unknown(w http.ResponseWriter, r *http.Request, forge string) {
	s.cfg.Log.Warn("unexpected call", "forge", forge, "method", r.Method, "path", r.URL.EscapedPath())
	writeJSON(w, http.StatusNotFound, map[string]any{kMessage: notFound})
}

// repo finds a repository and checks its token, or answers the call.
func (s *Server) repo(w http.ResponseWriter, forge, p, token string) *state {
	st := s.repos[forge+" "+p]
	if st == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{kMessage: "404 Project Not Found"})
		return nil
	}
	if want := s.cfg.Tokens[st.TokenKey]; want == "" || token != want {
		s.cfg.Log.Warn("refused credential", "forge", forge, "repository", p)
		writeJSON(w, http.StatusUnauthorized, map[string]any{kMessage: "Bad credentials"})
		return nil
	}
	return st
}

// writeTree stores dir's files as blobs and trees, and returns its tree.
func (s *Server) writeTree(files fs.FS, dir string) (plumbing.Hash, error) {
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	var t object.Tree
	for _, e := range entries {
		p := path.Join(dir, e.Name())
		if e.IsDir() {
			h, err := s.writeTree(files, p)
			if err != nil {
				return plumbing.ZeroHash, err
			}
			t.Entries = append(t.Entries, object.TreeEntry{Name: e.Name(), Mode: filemode.Dir, Hash: h})
			continue
		}
		content, err := fs.ReadFile(files, p)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		obj := s.store.NewEncodedObject()
		obj.SetType(plumbing.BlobObject)
		wr, err := obj.Writer()
		if err != nil {
			return plumbing.ZeroHash, err
		}
		if _, err := wr.Write(content); err != nil {
			return plumbing.ZeroHash, err
		}
		if err := wr.Close(); err != nil {
			return plumbing.ZeroHash, err
		}
		h, err := s.store.SetEncodedObject(obj)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		t.Entries = append(t.Entries, object.TreeEntry{Name: e.Name(), Mode: filemode.Regular, Hash: h})
	}
	// Git orders a tree's entries by name, a directory's as if it ended
	// with a slash.
	key := func(e object.TreeEntry) string {
		if e.Mode == filemode.Dir {
			return e.Name + "/"
		}
		return e.Name
	}
	slices.SortFunc(t.Entries, func(a, b object.TreeEntry) int { return cmp.Compare(key(a), key(b)) })
	obj := s.store.NewEncodedObject()
	if err := t.Encode(obj); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.store.SetEncodedObject(obj)
}

// writeCommit stores the repository's one commit, at a fixed date, so
// that the same files give the same head.
func (s *Server) writeCommit() (plumbing.Hash, error) {
	sig := object.Signature{Name: "TakeCare demo", Email: "demo@takecare.invalid", When: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)}
	c := &object.Commit{Author: sig, Committer: sig, Message: "The demo's platform\n", TreeHash: s.tree}
	obj := s.store.NewEncodedObject()
	if err := c.Encode(obj); err != nil {
		return plumbing.ZeroHash, err
	}
	h, err := s.store.SetEncodedObject(obj)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if err := s.store.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(Branch), h)); err != nil {
		return plumbing.ZeroHash, err
	}
	return h, nil
}

// entry is a path of the head's tree.
type entry struct {
	name, path, mode, kind, sha string
}

// list lists a directory of the head's tree ("" the root), recursively
// or not; found is false when it is not a directory.
func (s *Server) list(dir string, recursive bool) (out []entry, found bool, err error) {
	root, err := object.GetTree(s.store, s.tree)
	if err != nil {
		return nil, false, err
	}
	t := root
	if dir != "" {
		if t, err = root.Tree(dir); err != nil {
			return nil, false, nil //nolint:nilerr // not a directory of the tree
		}
	}
	var walk func(t *object.Tree, prefix string) error
	walk = func(t *object.Tree, prefix string) error {
		for _, e := range t.Entries {
			p := path.Join(prefix, e.Name)
			kind := "blob"
			if e.Mode == filemode.Dir {
				kind = kTree
			}
			mode := fmt.Sprintf("%06o", uint32(e.Mode))
			out = append(out, entry{name: e.Name, path: p, mode: mode, kind: kind, sha: e.Hash.String()})
			if recursive && e.Mode == filemode.Dir {
				sub, err := object.GetTree(s.store, e.Hash)
				if err != nil {
					return err
				}
				if err := walk(sub, p); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return out, true, walk(t, dir)
}

// tree lists a tree of the store by its hash, for GitHub's trees API.
func (s *Server) treeByHash(sha string) ([]entry, bool) {
	t, err := object.GetTree(s.store, plumbing.NewHash(sha))
	if err != nil || !plumbing.IsHash(sha) {
		return nil, false
	}
	out := make([]entry, 0, len(t.Entries))
	for _, e := range t.Entries {
		out = append(out, entry{name: e.Name, path: e.Name, mode: fmt.Sprintf("%06o", uint32(e.Mode)), sha: e.Hash.String()})
	}
	return out, true
}

// file reads a file of the head's tree.
func (s *Server) file(p string) ([]byte, bool) {
	root, err := object.GetTree(s.store, s.tree)
	if err != nil {
		return nil, false
	}
	f, err := root.File(p)
	if err != nil {
		return nil, false
	}
	c, err := f.Contents()
	if err != nil {
		return nil, false
	}
	return []byte(c), true
}

// open records a pull request (a merge request on GitLab) and logs it.
func (s *Server) open(st *state, branch, title, body string, draft bool, files int) proposal {
	p := proposal{number: len(st.proposals) + 1, branch: branch, title: title, body: body, draft: draft}
	kind := "/pull/"
	if st.Forge == GitLab {
		kind = "/-/merge_requests/"
	}
	p.url = fmt.Sprintf("%s/%s%s%d", s.cfg.URL, st.Path, kind, p.number)
	st.proposals = append(st.proposals, p)
	s.cfg.Log.Info("pull request opened", "forge", st.Forge, "repository", st.Path, "url", p.url, "branch", branch, "draft", draft, "files", files)
	return p
}

// openOn returns the open pull request of a branch, if any.
func (st *state) openOn(branch string) []proposal {
	var out []proposal
	for _, p := range st.proposals {
		if p.branch == branch {
			out = append(out, p)
		}
	}
	return out
}

// writeBranch records a branch the propose server created.
func (s *Server) writeBranch(st *state, branch string, paths []string) {
	st.branches[branch] = true
	st.changed[branch] = paths
	s.cfg.Log.Info("branch created", "forge", st.Forge, "repository", st.Path, "branch", branch, "paths", strings.Join(paths, ","))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
