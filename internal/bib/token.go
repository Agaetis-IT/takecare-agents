// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
)

// TokenSource is the operator's own Bib (ADR 0030, decision 5): its
// projected ServiceAccount token, of the audience Audience, mounted at
// Path (TokenPath in the operator's pod, from the chart). It reads the
// file at each request and keeps nothing: the kubelet replaces the token
// past 80% of its lifetime, and the next request reads the new one. The
// token only ever lives in a local variable and in the header of the
// request it is set on; a read error names the path, never the content.
type TokenSource struct {
	Path string
}

// ErrNoToken is returned when the token file is empty.
var ErrNoToken = errors.New("the token file is empty")

// Authorize returns a copy of req carrying the operator's token as its
// bearer. It fails, and nothing is sent, when the token cannot be read
// or is empty: never a call without the token on a route that wants it.
func (s TokenSource) Authorize(req *http.Request) (*http.Request, error) {
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		if pathErr, ok := errors.AsType[*os.PathError](err); ok {
			err = pathErr.Err
		}
		return nil, fmt.Errorf("read the operator's Bib token at %s: %w", s.Path, err)
	}
	token := bytes.TrimSpace(raw)
	if len(token) == 0 {
		return nil, fmt.Errorf("read the operator's Bib token at %s: %w", s.Path, ErrNoToken)
	}
	out := req.Clone(req.Context())
	out.Header.Set("Authorization", "Bearer "+string(token))
	return out, nil
}
