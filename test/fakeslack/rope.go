// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakeslack

import (
	"net/http"
	"os"
)

// The caller headers the Rope Gateway sets from the token (internal/bib).
const (
	headerCallerIssuer  = "x-takecare-caller-issuer"
	headerCallerSubject = "x-takecare-caller-subject"
)

// Rope is the chart smoke's stand-in for both ends of the Rope Gateway
// (spec 16 §14): the test issuer's JWKS, which the gateway fetches, and the
// operator's Rope endpoint, which answers what reached it: the caller
// headers and whether a token did. Test only: it checks nothing.
type Rope struct {
	// JWKSFile holds the test issuer's JWKS, made at run time.
	JWKSFile string
}

// RopeSeen is what the stub answers on /rope/.
type RopeSeen struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	// Token says whether an Authorization header reached the backend: the
	// gateway removes the token before it.
	Token bool `json:"token"`
}

// Handler serves /jwks.json and /rope/.
func (r *Rope) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		data, err := os.ReadFile(r.JWKSFile)
		if err != nil {
			http.Error(w, "no JWKS", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
	mux.HandleFunc("/rope/", func(w http.ResponseWriter, req *http.Request) {
		answer(w, RopeSeen{
			Issuer:  req.Header.Get(headerCallerIssuer),
			Subject: req.Header.Get(headerCallerSubject),
			Token:   req.Header.Get("Authorization") != "",
		})
	})
	return mux
}
