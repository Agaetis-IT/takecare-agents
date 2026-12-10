// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The issuer's discovery documents, served by the API server to every
// ServiceAccount through the default ClusterRoleBinding
// system:service-account-issuer-discovery (Kubernetes, "Configure Service
// Accounts for Pods", service account issuer discovery).
const (
	DiscoveryPath = "/.well-known/openid-configuration"
	JWKSPath      = "/openid/v1/jwks"
)

// ReadInterval is how often the keys are read again: a rotated signing key
// is kept within one read (ADR 0030, decision 4).
const ReadInterval = 5 * time.Minute

// Fetcher GETs a path of the API server with the operator's own identity.
type Fetcher func(ctx context.Context, path string) ([]byte, error)

// HTTPFetcher GETs paths of the API server at host with c, the client of
// the operator's own rest configuration (its ServiceAccount's token). A
// status other than 200 is an error that names the status only: the body
// is never quoted.
func HTTPFetcher(c *http.Client, host string) Fetcher {
	return func(ctx context.Context, path string) ([]byte, error) {
		u, err := url.JoinPath(host, path)
		if err != nil {
			return nil, fmt.Errorf("build the URL: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("build the request: %w", err)
		}
		resp, err := c.Do(req)
		if err != nil {
			return nil, errors.New("the API server could not be reached")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4*MaxInlineJWKS))
		if err != nil {
			return nil, errors.New("the answer could not be read")
		}
		return body, nil
	}
}

// State is what the reader knows: the keys last read whole, and the last
// read's outcome.
type State struct {
	Keys Keys
	// ReadAt is when Keys were read; zero before the first good read.
	ReadAt time.Time
	// Err is the last read's failure, nil when it succeeded; Document
	// names what could not be read.
	Err      error
	Document string
}

// Condition is BibReady as the platform reports it: whether the keys of
// the last read are rendered, and if not why.
func (s State) Condition() (ready bool, reason, message string) {
	switch {
	case s.Err == nil && s.Keys.Issuer != "":
		return true, v1alpha1.ReasonBibReady, fmt.Sprintf("issuer %s and its keys read at %s", s.Keys.Issuer, s.ReadAt.UTC().Format(time.RFC3339))
	case s.Keys.Issuer == "" && s.Err == nil:
		return false, v1alpha1.ReasonIssuerUnknown, "the issuer's discovery documents have not been read yet: every Bib policy refuses all calls"
	case s.Keys.Issuer == "":
		return false, v1alpha1.ReasonIssuerUnknown, fmt.Sprintf("%s could not be read (%v): no issuer is known, every Bib policy refuses all calls", s.Document, s.Err)
	}
	return false, v1alpha1.ReasonDiscoveryUnreadable, fmt.Sprintf("%s could not be read (%v): the keys read at %s are kept", s.Document, s.Err, s.ReadAt.UTC().Format(time.RFC3339))
}

// Reader reads the cluster's issuer and its keys at start and every
// ReadInterval, keeps the last good ones, and wakes its subscribers when
// the keys or the outcome change. It is a manager Runnable on the leader,
// with the controllers that render from it.
type Reader struct {
	Fetch    Fetcher
	Interval time.Duration
	// Now is replaceable in tests.
	Now func() time.Time

	mu    sync.Mutex
	state State
	subs  []chan event.TypedGenericEvent[struct{}]
	once  sync.Once
}

func (r *Reader) init() {
	r.once.Do(func() {
		if r.Now == nil {
			r.Now = time.Now
		}
		if r.Interval == 0 {
			r.Interval = ReadInterval
		}
	})
}

// State returns what the reader knows now.
func (r *Reader) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

// Keys are the keys to render: the last read whole, even after a failed
// read; none before the first.
func (r *Reader) Keys() Keys { return r.State().Keys }

// Subscribe returns a channel woken on each change, for a controller's
// source. Subscribe before Start.
func (r *Reader) Subscribe() <-chan event.TypedGenericEvent[struct{}] {
	ch := make(chan event.TypedGenericEvent[struct{}], 1)
	r.mu.Lock()
	r.subs = append(r.subs, ch)
	r.mu.Unlock()
	return ch
}

// Start implements manager.Runnable.
func (r *Reader) Start(ctx context.Context) error {
	r.init()
	ticker := time.NewTicker(r.Interval)
	defer ticker.Stop()
	for {
		r.Read(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// NeedLeaderElection keeps the reader on the leader, with the controllers.
func (r *Reader) NeedLeaderElection() bool { return true }

// Read reads both documents once and records the outcome.
func (r *Reader) Read(ctx context.Context) {
	r.init()
	keys, doc, err := read(ctx, r.Fetch)
	r.mu.Lock()
	prev := r.state
	next := State{Keys: prev.Keys, ReadAt: prev.ReadAt, Err: err, Document: doc}
	if err == nil {
		next.Keys, next.ReadAt = keys, r.Now()
	}
	r.state = next
	changed := prev.Keys != next.Keys || (prev.Err == nil) != (next.Err == nil) || prev.Document != next.Document
	subs := r.subs
	r.mu.Unlock()
	if !changed {
		return
	}
	if err != nil {
		// The error names a path and a status, never a key or a token.
		log.FromContext(ctx).Info("the Bib's issuer could not be read", "document", doc, "error", err.Error())
	} else {
		log.FromContext(ctx).Info("the Bib's issuer and keys read", "issuer", keys.Issuer)
	}
	for _, ch := range subs {
		select {
		case ch <- event.TypedGenericEvent[struct{}]{}:
		default:
		}
	}
}

// read reads the issuer and its keys; on failure, doc names the document.
func read(ctx context.Context, fetch Fetcher) (Keys, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := fetch(ctx, DiscoveryPath)
	if err != nil {
		return Keys{}, DiscoveryPath, err
	}
	var disc struct {
		Issuer string `json:"issuer"`
	}
	if err := json.Unmarshal(raw, &disc); err != nil {
		return Keys{}, DiscoveryPath, errors.New("not a JSON document")
	}
	if u, err := url.Parse(disc.Issuer); err != nil || u.Scheme != "https" || u.Host == "" {
		return Keys{}, DiscoveryPath, errors.New("its issuer is not an https URL")
	}
	raw, err = fetch(ctx, JWKSPath)
	if err != nil {
		return Keys{}, JWKSPath, err
	}
	jwks, err := compactJWKS(raw)
	if err != nil {
		return Keys{}, JWKSPath, err
	}
	return Keys{Issuer: disc.Issuer, JWKS: jwks}, "", nil
}

// compactJWKS checks a key set (a keys list, each with a kty) and returns
// it as compact JSON, within the bound the gateway's CRD sets.
func compactJWKS(raw []byte) (string, error) {
	var set struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return "", errors.New("not a JSON key set")
	}
	if len(set.Keys) == 0 {
		return "", errors.New("the key set holds no key")
	}
	for _, k := range set.Keys {
		if _, ok := k["kty"].(string); !ok {
			return "", errors.New("a key of the set has no kty")
		}
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return "", errors.New("not a JSON key set")
	}
	if buf.Len() > MaxInlineJWKS {
		return "", fmt.Errorf("the key set is %d bytes, past the gateway's %d", buf.Len(), MaxInlineJWKS)
	}
	return buf.String(), nil
}
