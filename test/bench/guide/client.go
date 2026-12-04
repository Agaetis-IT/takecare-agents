// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

// The bench's A2A client on the Rope (spec 16 §5.3): JSON-RPC through
// a2a-go's client, as takecare guide's (internal/cli/guiderope.go), with a
// token of the test issuer made for each request, as a team's assistant
// calls. A lead-climber call: one message, no taskId, no contextId.
const (
	requestTimeout = 150 * time.Second
	// limitWait is the pause after a 429 without Retry-After.
	limitWait = 15 * time.Second
	maxPhrase = 512
)

// poll is the pause between two reads of a task still running: the reads
// count against the caller's limit at the gateway. A variable for the
// tests.
var poll = 10 * time.Second

// refusal is an HTTP refusal before the Rope's endpoint.
type refusal struct {
	status     int
	phrase     string
	retryAfter time.Duration
}

func (e *refusal) Error() string {
	return fmt.Sprintf("the Rope refused the call (HTTP %d): %s", e.status, e.phrase)
}

// transport adds a fresh token to each request and reads the gateway's
// and the operator's refusals.
type transport struct {
	token func() (string, error)
	next  http.RoundTripper
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	tok, err := t.token()
	if err != nil {
		return nil, err
	}
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+tok)
	resp, err := t.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxPhrase))
		_ = resp.Body.Close()
		phrase, _, _ := strings.Cut(strings.TrimSpace(string(body)), "\n")
		e := &refusal{status: resp.StatusCode, phrase: phrase}
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
			e.retryAfter = time.Duration(s) * time.Second
		}
		return nil, e
	}
	return resp, nil
}

// newClient builds the client of the Guide's endpoint. connect, when
// given, is the address every connection goes to (the bench's
// port-forward to the Rope Gateway), the TLS name and the Host header
// staying the endpoint's.
func newClient(ctx context.Context, endpoint, caFile, connect string, token func() (string, error)) (*a2aclient.Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("the endpoint %q is not an https URL", endpoint)
	}
	pem, err := os.ReadFile(caFile) //nolint:gosec // the bench's own CA
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s holds no PEM certificate", caFile)
	}
	base := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true}
	if connect != "" {
		var d net.Dialer
		base.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, connect)
		}
	}
	hc := &http.Client{
		Transport: &transport{token: token, next: base},
		Timeout:   requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("the Rope answered with a redirect: refused")
		},
	}
	return a2aclient.NewFromEndpoints(ctx,
		[]*a2a.AgentInterface{{URL: endpoint, ProtocolBinding: a2a.TransportProtocolJSONRPC, ProtocolVersion: a2a.Version}},
		a2aclient.WithJSONRPCTransport(hc))
}

// ask sends one question and reads its task until it ends, waiting out
// the caller's limit when the gateway answers 429 (a send retried with
// the same message id finds its record again, spec 16 §5.3).
func ask(ctx context.Context, c *a2aclient.Client, question string, limit time.Duration) (Turn, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := time.Now()
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(question))
	none := 0
	var task *a2a.Task
	for task == nil {
		res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg, Config: &a2a.SendMessageConfig{HistoryLength: &none}})
		if err != nil {
			if waitLimit(ctx, err) {
				continue
			}
			return Turn{}, err
		}
		t, ok := res.(*a2a.Task)
		if !ok || t.ID == "" {
			return Turn{}, fmt.Errorf("the Rope answered %T, not a task", res)
		}
		task = t
	}
	for !task.Status.State.Terminal() && task.Status.State != a2a.TaskStateInputRequired {
		select {
		case <-ctx.Done():
			return Turn{}, ctx.Err()
		case <-time.After(poll):
		}
		t, err := c.GetTask(ctx, &a2a.GetTaskRequest{ID: task.ID, HistoryLength: &none})
		if err != nil {
			if waitLimit(ctx, err) {
				continue
			}
			return Turn{}, err
		}
		task = t
	}
	turn := read(task)
	turn.Duration = time.Since(start).Round(time.Second).Seconds()
	return turn, nil
}

// waitLimit waits out a 429 and says whether to try again.
func waitLimit(ctx context.Context, err error) bool {
	var r *refusal
	if !errors.As(err, &r) || r.status != http.StatusTooManyRequests {
		return false
	}
	d := r.retryAfter
	if d == 0 {
		d = limitWait
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// data is the artifact's data part (spec 16 §5.4).
type data struct {
	Conversation string   `json:"conversation"`
	Level        string   `json:"level"`
	Outcome      string   `json:"outcome"`
	Turn         int      `json:"turn"`
	Sources      []Source `json:"sources"`
	Runbook      *Step    `json:"runbook"`
	BlindSpots   []any    `json:"blindSpots"`
}

// read turns a task that stopped into a Turn.
func read(t *a2a.Task) Turn {
	turn := Turn{State: string(t.Status.State), Conversation: t.ContextID, Sources: []Source{}}
	var text []string
	for _, art := range t.Artifacts {
		for _, p := range art.Parts {
			if s := p.Text(); s != "" {
				text = append(text, s)
			}
			if v := p.Data(); v != nil {
				var d data
				if raw, err := json.Marshal(v); err == nil && json.Unmarshal(raw, &d) == nil {
					if d.Conversation != "" {
						turn.Conversation = d.Conversation
					}
					turn.Level, turn.Outcome, turn.Number, turn.Runbook, turn.BlindSpots = d.Level, d.Outcome, d.Turn, d.Runbook, len(d.BlindSpots)
					turn.Sources = append(turn.Sources, d.Sources...)
				}
			}
		}
	}
	turn.Answer = strings.Join(text, "\n")
	if t.Status.State != a2a.TaskStateCompleted && t.Status.Message != nil {
		for _, p := range t.Status.Message.Parts {
			if s := p.Text(); s != "" {
				turn.Phrase = s
				break
			}
		}
	}
	return turn
}
