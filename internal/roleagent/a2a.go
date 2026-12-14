// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleagent

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// A2ARoute is the role's A2A route, which its runs and its agent-card
// checks take (ADR 0009): the route A2ABib reads the Bib policy of.
func A2ARoute(role routes.Role) types.NamespacedName {
	return types.NamespacedName{Namespace: role.Namespace, Name: routes.A2ARouteName(role)}
}

// Authorizer sets the operator's own token on a copy of a request
// (bib.TokenSource).
type Authorizer interface {
	Authorize(req *http.Request) (*http.Request, error)
}

// A2ABib is the operator's own Bib on the roles' A2A routes, which admit
// the operator alone (ADR 0030, decision 5; spec 16 §17.1, lot B3): one
// for the operator, shared by every role's runs and the Doc's agent-card
// probe.
//
// A request carries the token once the route's Bib policy is applied and
// accepted by the gateway at its generation (InForce), read from the
// operator's cache at each request. Before, it goes without the token:
// kagent 0.10.6 forwards an incoming Authorization header to the agent's
// pod, and only the gateway's Strict JWT check removes it first.
//
// Between the gateway enforcing a new policy and the cache seeing it
// accepted, a request without the token gets 401: the JWT check runs
// before any backend, so nothing reached kagent. Such a request is sent
// again once, with the token, when the route's Bib policy exists. A
// request created by a redirect never carries the token.
//
// The resend assumes that every 401 to a request without the token is the
// gateway's: it holds with kagent 0.10.6's default UnsecureAuthenticator,
// which never answers 401. Were kagent run with an authenticator that
// answers 401 itself (its ProxyAuthenticator, for one), a route whose Bib
// policy exists but is not yet enforced would let the resend carry the
// operator's token through kagent to the agent's pod. Before the engine's
// authenticator becomes configurable, the resend must first check that
// the 401 is the gateway's.
type A2ABib struct {
	Reader client.Reader
	Token  Authorizer
}

// Transport wraps next for the calls on one A2A route.
func (b *A2ABib) Transport(next http.RoundTripper, route types.NamespacedName) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return &a2aTransport{bib: b, next: next, route: route}
}

type a2aTransport struct {
	bib   *A2ABib
	next  http.RoundTripper
	route types.NamespacedName
}

func (t *a2aTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Response != nil {
		// A redirect: the token goes to the route's own address only.
		return t.next.RoundTrip(req)
	}
	ctx := req.Context()
	on, err := InForce(ctx, t.bib.Reader, t.route.Namespace, t.route.Name)
	if err != nil {
		closeBody(req)
		return nil, fmt.Errorf("read the Bib policy of %s: %w", t.route, err)
	}
	if on {
		return t.authorized(req)
	}
	resp, err := t.next.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	again, ok, err := t.retry(ctx, req)
	if err != nil || !ok {
		// Not the switch to the route's Bib: the 401 is the answer.
		return resp, nil //nolint:nilerr // the first answer stands
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return t.authorized(again)
}

// retry is the request sent again after a 401: only when the route's Bib
// policy exists, so that the gateway may enforce it before the cache
// sees it accepted, and when the request's body can be read again.
func (t *a2aTransport) retry(ctx context.Context, req *http.Request) (*http.Request, bool, error) {
	current, err := read(ctx, t.bib.Reader, t.route.Namespace, t.route.Name+bib.PolicySuffix)
	if err != nil || current == nil {
		return nil, false, err
	}
	again := req.Clone(ctx)
	if req.Body == nil || req.Body == http.NoBody {
		return again, true, nil
	}
	if req.GetBody == nil {
		return nil, false, nil
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, false, err
	}
	again.Body = body
	return again, true, nil
}

// authorized sends the request with the operator's token; a token that
// cannot be read sends nothing.
func (t *a2aTransport) authorized(req *http.Request) (*http.Response, error) {
	out, err := t.bib.Token.Authorize(req)
	if err != nil {
		closeBody(req)
		return nil, err
	}
	return t.next.RoundTrip(out)
}

// closeBody closes a request's body: RoundTrip closes it, even on error.
func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}
