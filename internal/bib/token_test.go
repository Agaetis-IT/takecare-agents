// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The token is read at each request, never kept: the kubelet swaps the
// projected file through its ..data symlink, and the next request carries
// the new token.
func TestTokenSourceReadsAtEachRequest(t *testing.T) {
	dir := t.TempDir()
	write := func(gen, token string) {
		t.Helper()
		data := filepath.Join(dir, gen)
		if err := os.Mkdir(data, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(data, "token"), []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		tmp := filepath.Join(dir, "..data_tmp")
		if err := os.Symlink(gen, tmp); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(dir, "..data")); err != nil {
			t.Fatal(err)
		}
	}
	write("gen1", "first")
	if err := os.Symlink(filepath.Join("..data", "token"), filepath.Join(dir, "token")); err != nil {
		t.Fatal(err)
	}
	s := TokenSource{Path: filepath.Join(dir, "token")}
	req, _ := http.NewRequest(http.MethodPost, "http://gateway/mcp", nil)
	got, err := s.Authorize(req)
	if err != nil || got.Header.Get("Authorization") != "Bearer first" {
		t.Fatalf("first request: %v, %q", err, got.Header.Get("Authorization"))
	}
	if req.Header.Get("Authorization") != "" {
		t.Error("the caller's request was changed: Authorize must clone it")
	}
	write("gen2", "second")
	if got, err = s.Authorize(req); err != nil || got.Header.Get("Authorization") != "Bearer second" {
		t.Fatalf("after the rotation: %v, %q", err, got.Header.Get("Authorization"))
	}
}

// A token that cannot be read fails the request, and the error names the
// path only, never the file's content.
func TestTokenSourceRefuses(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(dir, "dir")
	if err := os.Mkdir(unreadable, 0o700); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "http://gateway/mcp", nil)
	for name, path := range map[string]string{"missing": filepath.Join(dir, "missing"), "empty": empty, "a directory": unreadable} {
		t.Run(name, func(t *testing.T) {
			got, err := TokenSource{Path: path}.Authorize(req)
			if err == nil || got != nil {
				t.Fatalf("Authorize = %v, %v; want an error and no request", got, err)
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error %q does not name the path", err)
			}
		})
	}
	if _, err := (TokenSource{Path: empty}).Authorize(req); !errors.Is(err, ErrNoToken) {
		t.Errorf("empty file: %v, want ErrNoToken", err)
	}
}

// The operator's token is the agents': the same audience, lifetime and
// file, mounted in its own pod by the chart (test/chart holds the chart).
func TestTokenPathIsTheVolumes(t *testing.T) {
	v := Volume()
	p := v.Projected.Sources[0].ServiceAccountToken
	if filepath.Base(TokenPath) != p.Path || p.Audience != Audience || *p.ExpirationSeconds != TokenSeconds {
		t.Errorf("the token volume %+v does not match TokenPath %s", p, TokenPath)
	}
}
