// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakeforge

import (
	"bytes"
	"io"
	"net/http"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/revlist"
)

// maxUploadRequest bounds a fetch request's body: the wants and haves of
// a repository with one branch.
const maxUploadRequest = 64 << 10

// infoRefs advertises the default branch for git-upload-pack, the read
// service of Git's smart HTTP protocol; git-receive-pack, the push, is
// refused: the repository is read-only.
func (s *Server) infoRefs(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("service") != "git-upload-pack" {
		s.cfg.Log.Warn("refused Git service", "service", r.URL.Query().Get("service"))
		http.Error(w, "only git-upload-pack is served: the repository is read-only", http.StatusForbidden)
		return
	}
	ar := packp.NewAdvRefs()
	ar.Prefix = [][]byte{[]byte("# service=git-upload-pack"), pktline.Flush}
	for _, c := range []struct {
		c capability.Capability
		v []string
	}{
		{capability.Agent, []string{"takecare-fake-forge"}},
		{capability.OFSDelta, nil},
		{capability.Shallow, nil},
		{capability.SymRef, []string{"HEAD:" + plumbing.NewBranchReferenceName(Branch).String()}},
	} {
		if err := ar.Capabilities.Set(c.c, c.v...); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	head := s.head
	ar.Head = &head
	ar.References[plumbing.NewBranchReferenceName(Branch).String()] = s.head
	var buf bytes.Buffer
	if err := ar.Encode(&buf); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(buf.Bytes())
}

// uploadPack answers a fetch with every object the wanted commits reach.
// The repository has one commit and no parent, so a depth-1 clone (the
// code server's) is the whole repository: the answer says the head is
// shallow, as a real server would for a depth-1 clone, and the haves are
// ignored.
func (s *Server) uploadPack(w http.ResponseWriter, r *http.Request) {
	req := packp.NewUploadPackRequest()
	if err := req.UploadRequest.Decode(io.LimitReader(r.Body, maxUploadRequest)); err != nil {
		http.Error(w, "bad upload-pack request: "+err.Error(), http.StatusBadRequest)
		return
	}
	for _, h := range req.Wants {
		if h != s.head {
			http.Error(w, "want "+h.String()+": not our ref", http.StatusBadRequest)
			return
		}
	}
	objects, err := revlist.Objects(s.store, req.Wants, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var pack bytes.Buffer
	if _, err := packfile.NewEncoder(&pack, s.store, false).Encode(objects, 10); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resp := packp.NewUploadPackResponseWithPackfile(req, io.NopCloser(&pack))
	if !req.Depth.IsZero() {
		resp.ShallowUpdate.Shallows = []plumbing.Hash{s.head}
	}
	var out bytes.Buffer
	if err := resp.Encode(&out); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(out.Bytes())
}
