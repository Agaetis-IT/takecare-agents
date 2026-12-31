// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The A2A client of takecare guide on the Rope (spec 16 §5.3, §5.4, §6.2):
// JSON-RPC, A2A 1.0, through a2a-go's client. It reaches the Rope's
// address and no other: its transport refuses any other scheme or host and
// every redirect, and adds the person's token only there.
const (
	// ropeRequestTimeout bounds one call: a send blocks on the server for
	// at most the Guide's waitSeconds, 120 at most.
	ropeRequestTimeout = 150 * time.Second
	// ropePoll is the pause between two reads of a turn still running, and
	// before a dropped call is made once more.
	ropePoll = 2 * time.Second
	// ropeTurnLimit bounds how long the command waits for one turn: a
	// run's timeoutSeconds is 600 at most, plus the queue.
	ropeTurnLimit = 15 * time.Minute
	// maxPhrase bounds what is read of a refusal's body.
	maxPhrase = 512
)

// The turn outcomes the command prints (spec 16 §3.2, §6.3, §6.4).
const (
	outcomeAnswered = "Answered"
	outcomeAsked    = "Asked"
	outcomeRefused  = "Refused"
	outcomeFailed   = "Failed"
	outcomeEnded    = "Ended"
)

// ropeRefusal is an HTTP refusal before the Rope's endpoint: the gateway's
// 401, 403 or 429, or the operator's 429 when the Guide's queue is full.
// phrase is the response's own text, which the command prints through the
// printable filter.
type ropeRefusal struct {
	status     int
	phrase     string
	retryAfter string
}

func (e *ropeRefusal) Error() string {
	msg := fmt.Sprintf("the Rope refused the call (HTTP %d)", e.status)
	if e.phrase != "" {
		msg += ": " + e.phrase
	}
	if e.retryAfter != "" {
		msg += " (retry after " + e.retryAfter + ")"
	}
	return msg
}

// ropeDropped is a call that got no answer of the Rope, or a cut one: the
// connection could not be made, it dropped, or the gateway answered for a
// Rope it did not reach. The Rope may have served the call.
type ropeDropped struct{ err error }

func (e *ropeDropped) Error() string { return e.err.Error() }
func (e *ropeDropped) Unwrap() error { return e.err }

// ropeBody is an answer's body: a read that fails other than at its end is
// a dropped connection, and so is an end before any byte when the headers
// gave no length.
type ropeBody struct {
	io.ReadCloser
	empty bool // no byte read, and none announced
}

func (b *ropeBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.empty = b.empty && n == 0
	if err != nil && (b.empty || !errors.Is(err, io.EOF)) {
		err = &ropeDropped{err}
	}
	return n, err
}

// twice makes a call once more, and only once, when it was dropped and the
// person still waits after a pause, which lets a Rope that restarts come
// back: a read, or the same message (spec 16 §6.3). A person who stopped
// gets the cancellation, not the drop.
func twice[T any](ctx context.Context, pause time.Duration, call func() (T, error)) (T, error) {
	v, err := call()
	if _, dropped := errors.AsType[*ropeDropped](err); !dropped {
		return v, err
	}
	select {
	case <-ctx.Done():
	case <-time.After(pause):
	}
	if ctx.Err() != nil { // when both are ready too
		return v, ctx.Err()
	}
	return call()
}

// ropeTurnError is a turn's reads that failed, in the conversation that
// holds its answer.
type ropeTurnError struct {
	conversation string
	err          error
}

func (e *ropeTurnError) Error() string {
	return "conversation " + e.conversation + ": " + e.err.Error()
}
func (e *ropeTurnError) Unwrap() error { return e.err }

// ropeTransport pins every request to the Rope's scheme and host and adds
// the person's token to it, asked for before each request: a token that
// expires during a turn is fetched again before the next read of the turn
// (spec 16 §6.1).
type ropeTransport struct {
	host  string
	token func(context.Context) (string, error)
	next  http.RoundTripper
}

func (t *ropeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.Host != t.host {
		return nil, fmt.Errorf("takecare guide calls the Rope at https://%s only: %s://%s refused", t.host, req.URL.Scheme, req.URL.Host)
	}
	tok, err := t.token(req.Context())
	if err != nil {
		return nil, err
	}
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+tok)
	resp, err := t.next.RoundTrip(r)
	if _, untrusted := errors.AsType[*tls.CertificateVerificationError](err); untrusted {
		return nil, err
	}
	if err != nil {
		return nil, &ropeDropped{err}
	}
	switch resp.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		_ = resp.Body.Close()
		return nil, &ropeDropped{fmt.Errorf("the gateway answered HTTP %d", resp.StatusCode)}
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxPhrase))
		_ = resp.Body.Close()
		phrase, _, _ := strings.Cut(strings.TrimSpace(string(body)), "\n")
		return nil, &ropeRefusal{status: resp.StatusCode, phrase: phrase, retryAfter: resp.Header.Get("Retry-After")}
	}
	resp.Body = &ropeBody{ReadCloser: resp.Body, empty: resp.ContentLength < 0}
	return resp, nil
}

// ropeEndpoint is the Guide's endpoint on the Rope: /rope/<guide>/ on the
// Rope's address, unless the address already names it. It must be https.
func ropeEndpoint(address, guide string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("the Rope's address %q is not a URL", address)
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("the Rope's address %q is not https: the token is sent over TLS only", address)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the Rope's address %q holds a user, a query or a fragment", address)
	}
	suffix := "/rope/" + guide
	p := strings.TrimSuffix(u.Path, "/")
	if !strings.HasSuffix(p, suffix) {
		p += suffix
	}
	u.Path = p + "/"
	return u, nil
}

// ropeTLS verifies the Rope against the system's roots plus the bundle
// caFile names.
func ropeTLS(caFile string) (*tls.Config, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if caFile != "" {
		pem, err := os.ReadFile(caFile) // #nosec G304 -- the bundle the person names
		if err != nil {
			return nil, fmt.Errorf("--ca-file: %w", err)
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("--ca-file %s holds no PEM certificate", caFile)
		}
	}
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, nil
}

// rope is the A2A client of one Guide on the Rope.
type rope struct {
	endpoint *url.URL
	http     *http.Client
	client   *a2aclient.Client
	poll     time.Duration
}

// newRope builds the client. token returns the token of the call being
// made, fetched again when it expires soon.
func newRope(ctx context.Context, endpoint *url.URL, tlsConfig *tls.Config, token func(context.Context) (string, error), poll time.Duration) (*rope, error) {
	base := &http.Transport{TLSClientConfig: tlsConfig, Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true}
	hc := &http.Client{
		Transport: &ropeTransport{host: endpoint.Host, token: token, next: base},
		Timeout:   ropeRequestTimeout,
		// A redirect could take the token elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("the Rope answered with a redirect: refused")
		},
	}
	c, err := a2aclient.NewFromEndpoints(ctx,
		[]*a2a.AgentInterface{{URL: endpoint.String(), ProtocolBinding: a2a.TransportProtocolJSONRPC, ProtocolVersion: a2a.Version}},
		a2aclient.WithJSONRPCTransport(hc))
	if err != nil {
		return nil, fmt.Errorf("A2A client for the Rope: %w", err)
	}
	return &rope{endpoint: endpoint, http: hc, client: c, poll: poll}, nil
}

// card reads the Guide's agent card, behind the same Bib check as the
// calls: its name is the Guide's nickname (spec 16 §5.3).
func (r *rope) card(ctx context.Context) (*a2a.AgentCard, error) {
	return agentcard.NewResolver(r.http).Resolve(ctx, r.endpoint.String(), agentcard.WithPath(".well-known/agent-card.json"))
}

// turnResult is what one turn returned: the artifact of spec 16 §5.4, or
// the phrase of a turn that ended otherwise.
type turnResult struct {
	Conversation string
	Turn         int
	Outcome      string
	Text         string
	Sources      []ropeSource
	Runbook      *ropeRunbook
	BlindSpots   []v1alpha1.BlindSpot
	// EndCause is why an Ended conversation ended, one of the record's
	// Ended condition's reasons, or "" when the Rope gives none or one the
	// command does not know.
	EndCause string
}

// endCauses say in plain words why a conversation ended (spec 16 §6.3),
// keyed on the Ended condition's reasons the Rope gives as endCause.
var endCauses = map[string]string{
	v1alpha1.ReasonEndMaxTurns:   "it reached the Guide's limit of turns",
	v1alpha1.ReasonEndStoredSize: "its record reached its size limit",
	v1alpha1.ReasonEndIdle:       "it had no turn for the Guide's idle time",
	v1alpha1.ReasonEndGuideGone:  "its Guide was deleted",
}

// ropeSource is one source an answer cites.
type ropeSource struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// ropeRunbook is the runbook step a Practitioner's turn walked.
type ropeRunbook struct {
	Name string `json:"name"`
	Step int    `json:"step"`
	Of   int    `json:"of"`
}

// ropeData is the artifact's data part (spec 16 §5.4).
type ropeData struct {
	Conversation string               `json:"conversation"`
	Turn         int                  `json:"turn"`
	Outcome      string               `json:"outcome"`
	Sources      []ropeSource         `json:"sources"`
	Runbook      *ropeRunbook         `json:"runbook"`
	BlindSpots   []v1alpha1.BlindSpot `json:"blindSpots"`
	EndCause     string               `json:"endCause"`
}

// ask runs one turn: a message with the conversation's contextId (none for
// the first turn) and never a taskId, a send that blocks on the server up
// to the Guide's waitSeconds, then reads of the task until it ends. A send
// that got no answer, or a cut one, is sent once more, as the same message:
// the Rope gives a message it already has its own turn (spec 16 §6.3). A
// read cut the same way is made once more.
func (r *rope) ask(ctx context.Context, conversation, question string) (*turnResult, error) {
	ctx, cancel := context.WithTimeout(ctx, ropeTurnLimit)
	defer cancel()
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(question))
	msg.ContextID = conversation
	none := 0
	req := &a2a.SendMessageRequest{Message: msg, Config: &a2a.SendMessageConfig{HistoryLength: &none}}
	res, err := twice(ctx, r.poll, func() (a2a.SendMessageResult, error) { return r.client.SendMessage(ctx, req) })
	if err != nil {
		return nil, err
	}
	task, ok := res.(*a2a.Task)
	if !ok || task.ID == "" {
		return nil, fmt.Errorf("the Rope answered %T, not a task", res)
	}
	held, get := task.ContextID, &a2a.GetTaskRequest{ID: task.ID, HistoryLength: &none}
	for !turnEnded(task.Status.State) {
		select {
		case <-ctx.Done():
			return nil, &ropeTurnError{held, ctx.Err()}
		case <-time.After(r.poll):
		}
		if task, err = twice(ctx, r.poll, func() (*a2a.Task, error) { return r.client.GetTask(ctx, get) }); err != nil {
			return nil, &ropeTurnError{held, err}
		}
	}
	return result(task), nil
}

// turnEnded tells whether a turn's task stopped: a terminal state, or the
// agent's question back, which ends a full-mode turn (spec 16 §6.2).
func turnEnded(s a2a.TaskState) bool {
	return s.Terminal() || s == a2a.TaskStateInputRequired || s == a2a.TaskStateAuthRequired
}

// result reads a task that stopped. Its texts are returned as the Rope
// gave them: the caller prints them through the printable filter.
func result(t *a2a.Task) *turnResult {
	var d ropeData
	var text []string
	for _, art := range t.Artifacts {
		for _, p := range art.Parts {
			if s := p.Text(); s != "" {
				text = append(text, s)
			}
			if v := p.Data(); v != nil {
				if raw, err := json.Marshal(v); err == nil {
					_ = json.Unmarshal(raw, &d)
				}
			}
		}
	}
	r := &turnResult{Conversation: cmp.Or(d.Conversation, t.ContextID), Turn: d.Turn, Sources: d.Sources, Runbook: d.Runbook, BlindSpots: d.BlindSpots}
	if len(text) == 0 && t.Status.Message != nil {
		for _, p := range t.Status.Message.Parts {
			if s := p.Text(); s != "" {
				text = append(text, s)
			}
		}
	}
	r.Text = strings.Join(text, "\n")
	switch t.Status.State {
	case a2a.TaskStateCompleted:
		r.Outcome = outcomeAnswered
		if d.Outcome == outcomeRefused {
			r.Outcome = outcomeRefused
		}
	case a2a.TaskStateInputRequired:
		r.Outcome = outcomeAsked
	case a2a.TaskStateRejected:
		r.Outcome = outcomeRefused
		if d.Outcome == outcomeEnded {
			r.Outcome = outcomeEnded
			if _, known := endCauses[d.EndCause]; known {
				r.EndCause = d.EndCause
			}
		}
	default:
		r.Outcome = outcomeFailed
	}
	return r
}

// ropeError says why a call to the Rope failed: a refusal with its
// phrase, the server's own A2A error (an unknown conversation, a turn
// already running), or the Rope unreachable.
func ropeError(err error, endpoint *url.URL) string {
	if te, ok := errors.AsType[*ropeTurnError](err); ok {
		return ropeError(te.err, endpoint) + " (conversation " + te.conversation + ")"
	}
	var refusal *ropeRefusal
	var ae *a2a.Error
	var se *agentcard.ErrStatusNotOK
	switch {
	case errors.As(err, &refusal):
		return refusal.Error()
	case errors.As(err, &se):
		return fmt.Sprintf("the Rope answered HTTP %d for the Guide's card: is the Guide served at %s?", se.StatusCode, endpoint)
	case errors.As(err, &ae):
		return "the Rope refused the message: " + ae.Message
	case errors.Is(err, context.DeadlineExceeded):
		return "the turn did not end in time; its answer stays in the conversation's record"
	}
	return fmt.Sprintf("the Rope at %s cannot be reached: %v", endpoint, err)
}
