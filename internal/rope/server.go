// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package rope is the operator's endpoint of the Rope (spec 16 §5): the
// A2A server a team's assistant reaches through the Rope Gateway, which
// checked its Bib (ADR 0026). It checks the caller again from the headers
// the gateway set, refuses what a lead-climber call may not carry, masks
// and filters the question, writes the TakeCareConversation record, and
// returns the task the Guide's runner fills. The record is the source of
// truth: any replica serves a call, the leader's runner runs it.
package rope

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
)

// Prefix is the Rope's path on the gateway and on the operator: the
// route keeps it (spec 16 §11), /rope/<guide>/.
const Prefix = "/rope/"

// CardPath is the agent card's path below a Guide's prefix (A2A 1.0).
const CardPath = ".well-known/agent-card.json"

// answerName is the Guide's first skill and the name of its one artifact.
const answerName = "answer"

// The HTTP refusals the operator writes itself (spec 16 §5.4): the
// gateway's own words, so that a caller reads the same refusal whoever
// refused, and nothing about the Guide.
const (
	bodyForbidden = "authorization failed"
	bodyNotFound  = "not found"
)

// maxBody bounds a request: a question is at most 4 KiB, its JSON-RPC
// envelope a few hundred bytes.
const maxBody = 64 << 10

// DefaultPoll is how often a send reads its record while it waits.
const DefaultPoll = 500 * time.Millisecond

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// Server is the Rope's endpoint, one http.Handler for every Guide.
type Server struct {
	// Reader reads the Guides, the approved list, the Ranger and the
	// conversations (the manager's cache); Writer creates and updates the
	// conversations. APIReader reads a conversation outside the cache, which
	// may be late: before a message is refused or a conversation is not
	// found, and under a turn's lock.
	Reader    client.Reader
	APIReader client.Reader
	Writer    client.Client
	Namespace string
	// Host is the Rope's public host, for the card's interface URL.
	Host    string
	Metrics *Metrics
	Tracer  trace.Tracer
	// Poll is DefaultPoll when zero; Now is time.Now when nil.
	Poll time.Duration
	Now  func() time.Time
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) tracer() trace.Tracer {
	if s.Tracer != nil {
		return s.Tracer
	}
	return noop.NewTracerProvider().Tracer("")
}

// ServeHTTP routes /rope/<guide>/ (JSON-RPC, POST) and its agent card
// (GET), after the caller check; everything else is not found.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, Prefix), "/")
	card := rest == CardPath && r.Method == http.MethodGet
	rpc := rest == "" && r.Method == http.MethodPost
	if !strings.HasPrefix(r.URL.Path, Prefix) || !ok || (!card && !rpc) || len(name) > v1alpha1.MaxGuideName || !dnsLabel.MatchString(name) {
		http.Error(w, bodyNotFound, http.StatusNotFound)
		return
	}
	ctx := r.Context()
	g, caller, ok := s.check(ctx, name, r.Header)
	if !ok {
		// An unknown Guide and an unknown caller read the same refusal:
		// the caller learns nothing of the Guide (spec 16 §5.3).
		http.Error(w, bodyForbidden, http.StatusForbidden)
		return
	}
	if card {
		s.serveCard(ctx, w, g)
		return
	}
	c := &call{guide: g, caller: caller}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	rw := &refusing{ResponseWriter: w, call: c}
	a2asrv.NewJSONRPCHandler(&handler{s: s}).ServeHTTP(rw, r.WithContext(context.WithValue(ctx, callKey{}, c)))
}

// check is the operator's caller check (spec 16 §5.1): the issuer and the
// subject the gateway set from the token, one value each, must be an
// entry of the approved list that this Guide serves: an Assistant its
// spec.rope.callers names (lead climber), or a Person its spec.rope.people
// names (full mode). The entry's kind comes from the list, never from
// what the client sends.
func (s *Server) check(ctx context.Context, name string, h http.Header) (*v1alpha1.TakeCareGuide, bib.Caller, bool) {
	var g v1alpha1.TakeCareGuide
	if err := s.Reader.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: name}, &g); err != nil {
		if !apierrors.IsNotFound(err) {
			log.FromContext(ctx).Error(err, "read the Guide of a Rope call", "guide", name)
		}
		return nil, bib.Caller{}, false
	}
	if !g.DeletionTimestamp.IsZero() {
		return nil, bib.Caller{}, false
	}
	iss, sub := h.Values(bib.HeaderCallerIssuer), h.Values(bib.HeaderCallerSubject)
	refused := func() (*v1alpha1.TakeCareGuide, bib.Caller, bool) {
		s.Metrics.Refuse(g.Name, RefusedCallerCheck)
		return nil, bib.Caller{}, false
	}
	if len(iss) != 1 || len(sub) != 1 || iss[0] == "" || sub[0] == "" {
		return refused()
	}
	callers, err := s.callers(ctx, &g)
	if err != nil {
		log.FromContext(ctx).Error(err, "read the approved list", "guide", g.Name)
		return refused()
	}
	i := slices.IndexFunc(callers, func(c bib.Caller) bool { return c.Issuer.Issuer == iss[0] && c.Subject == sub[0] })
	if i < 0 {
		return refused()
	}
	return &g, callers[i], true
}

// serveCard writes the Guide's agent card (spec 16 §5.3): its name, one
// skill per thing its level does, no streaming, and the issuers its
// callers use as openIdConnect schemes. It is served after the caller
// check, like the calls.
func (s *Server) serveCard(ctx context.Context, w http.ResponseWriter, g *v1alpha1.TakeCareGuide) {
	name := g.Spec.DisplayName.Byline("Guide " + g.Name)
	skills := []a2a.AgentSkill{{ID: answerName, Name: answerName, Description: "Answers a question on the infrastructure in the Guide's ground, from what its tools read, with the sources.", Tags: []string{"read-only"}}}
	if g.Status.Level == v1alpha1.LevelPractitioner || g.Status.Level == v1alpha1.LevelExpert {
		skills = append(skills, a2a.AgentSkill{ID: "walk-runbook", Name: "walk-runbook", Description: "Returns a runbook's steps in their order, each with what to check before the next; the team executes every step.", Tags: []string{"read-only"}})
	}
	description := "Answers the teams' questions on their infrastructure and guides them through their runbooks, read-only."
	switch {
	case len(g.Spec.Rope.Callers) > 0 && len(g.Spec.Rope.People) > 0:
		description += " One turn per call for a team's assistant; a conversation, turn after turn, for a person."
	case len(g.Spec.Rope.People) > 0:
		description += " A conversation, turn after turn: the contextId the first turn returns names it."
	default:
		description += " One turn per call."
	}
	card := a2a.AgentCard{
		Name:                 name,
		Description:          description,
		Version:              strconv.FormatInt(g.Generation, 10),
		SupportedInterfaces:  []*a2a.AgentInterface{a2a.NewAgentInterface("https://"+s.Host+Prefix+g.Name+"/", a2a.TransportProtocolJSONRPC)},
		Capabilities:         a2a.AgentCapabilities{},
		DefaultInputModes:    []string{"text/plain"},
		DefaultOutputModes:   []string{"text/plain", "application/json"},
		Skills:               skills,
		SecuritySchemes:      a2a.NamedSecuritySchemes{},
		SecurityRequirements: a2a.SecurityRequirementsOptions{},
	}
	callers, err := s.callers(ctx, g)
	if err != nil {
		log.FromContext(ctx).Error(err, "read the approved list", "guide", g.Name)
	}
	for _, i := range issuers(callers) {
		scheme := a2a.SecuritySchemeName("oidc-" + i.Name)
		card.SecuritySchemes[scheme] = a2a.OpenIDConnectSecurityScheme{OpenIDConnectURL: i.DiscoveryURL}
		card.SecurityRequirements = append(card.SecurityRequirements, a2a.SecurityRequirements{scheme: {}})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(&card)
}

// callers are the Guide's assistants and persons resolved in the
// approved list: the gateway's own caller rule (one Require), read again
// (spec 16 §5.1).
// No list: none.
func (s *Server) callers(ctx context.Context, g *v1alpha1.TakeCareGuide) ([]bib.Caller, error) {
	var list v1alpha1.TakeCareApprovedList
	if err := s.Reader.Get(ctx, client.ObjectKey{Name: bib.ListName}, &list); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get the approved list: %w", err)
	}
	wants := make([]bib.Want, 0, len(g.Spec.Rope.Callers)+len(g.Spec.Rope.People))
	for _, n := range g.Spec.Rope.Callers {
		wants = append(wants, bib.Want{Name: n, Kind: v1alpha1.CallerAssistant})
	}
	for _, n := range g.Spec.Rope.People {
		wants = append(wants, bib.Want{Name: n, Kind: v1alpha1.CallerPerson})
	}
	callers, _ := bib.Resolve(&list, wants)
	return callers, nil
}

// issuers are the issuers the Guide's callers use, by name.
func issuers(callers []bib.Caller) []v1alpha1.ApprovedIssuer {
	var out []v1alpha1.ApprovedIssuer
	for _, c := range callers {
		if !slices.ContainsFunc(out, func(i v1alpha1.ApprovedIssuer) bool { return i.Name == c.Issuer.Name }) {
			out = append(out, c.Issuer)
		}
	}
	slices.SortFunc(out, func(a, b v1alpha1.ApprovedIssuer) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// call is one checked request: its Guide and its caller, and whether the
// Guide's queue refused it (HTTP 429).
type call struct {
	guide   *v1alpha1.TakeCareGuide
	caller  bib.Caller
	tooMany bool
}

type callKey struct{}

func callOf(ctx context.Context) *call {
	c, _ := ctx.Value(callKey{}).(*call)
	return c
}

// retryAfter is the Retry-After of a full queue, in seconds.
const retryAfter = "10"

// refusing turns the JSON-RPC answer of a call the queue refused into an
// HTTP 429 with Retry-After (spec 16 §5.4); a2a-go's handler always
// writes 200.
type refusing struct {
	http.ResponseWriter
	call    *call
	written bool
}

func (r *refusing) WriteHeader(code int) {
	if !r.written {
		r.written = true
		if r.call.tooMany {
			r.Header().Set("Retry-After", retryAfter)
			code = http.StatusTooManyRequests
		}
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *refusing) Write(b []byte) (int, error) {
	if !r.written {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(b)
}
