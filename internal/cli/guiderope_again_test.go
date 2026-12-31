// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	ropesrv "github.com/agaetis-it/takecare-agents/internal/rope"
)

const (
	againNS     = "takecare-system"
	againIssuer = "https://idp.example.test"
	againAnswer = "Restart api, then workers."
)

// droppingRope is the Rope's real endpoint behind TLS, which serves each
// send, writes its turn's answer in the record as the runner does, and
// fails the first drops sends as how says.
type droppingRope struct {
	t     *testing.T
	c     client.Client
	next  http.Handler
	drops int
	how   string
	ids   []string
	proto int
}

// How a droppingRope fails a send it served.
const (
	dropNoAnswer = "no answer"
	dropCut      = "an answer cut"
	dropCutOpen  = "an answer of no given length cut"
	dropReset    = "a connection reset during the answer"
	dropEmpty    = "an empty answer of no given length"
	drop502      = "the gateway without the Rope, HTTP 502"
	drop503      = "the gateway without the Rope, HTTP 503"
	drop504      = "the gateway without the Rope, HTTP 504"
	wholeButBad  = "a whole answer that is not JSON-RPC"
)

// gatewayStatus is the status of an answer the gateway gives itself.
var gatewayStatus = map[string]int{
	drop502: http.StatusBadGateway, drop503: http.StatusServiceUnavailable, drop504: http.StatusGatewayTimeout,
}

// connKey is a request's TCP connection in its context.
type connKey struct{}

// fail answers a send as d.how says, half the answer at most.
func (d *droppingRope) fail(w http.ResponseWriter, r *http.Request, answer []byte) {
	half := answer[:len(answer)/2]
	w.Header().Set("Content-Type", "application/json")
	flush := func() { _ = http.NewResponseController(w).Flush() }
	switch d.how {
	case drop502, drop503, drop504:
		http.Error(w, "upstream connect error", gatewayStatus[d.how])
		return
	case dropEmpty:
		flush()
		return
	case wholeButBad:
		w.Header().Set("Content-Length", strconv.Itoa(len(half)))
		_, _ = w.Write(half)
		return
	case dropCut:
		w.Header().Set("Content-Length", "4096")
		_, _ = w.Write(half)
		flush()
	case dropCutOpen:
		_, _ = w.Write(half)
		flush()
	case dropReset:
		_, _ = w.Write(half)
		flush()
		c := r.Context().Value(connKey{}).(*net.TCPConn)
		_ = c.SetLinger(0) // the close is then a reset
		_ = c.Close()
	}
	panic(http.ErrAbortHandler) // net/http drops the connection, or the stream
}

func (d *droppingRope) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		Method string `json:"method"`
		Params struct {
			Message struct {
				ID string `json:"messageId"`
			} `json:"message"`
		} `json:"params"`
	}
	_ = json.Unmarshal(body, &req)
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	r.Header.Set(bib.HeaderCallerIssuer, againIssuer)
	r.Header.Set(bib.HeaderCallerSubject, "alice-subject")
	rec := httptest.NewRecorder()
	d.next.ServeHTTP(rec, r)
	if req.Method == methodSend {
		d.ids, d.proto = append(d.ids, req.Params.Message.ID), r.ProtoMajor
		d.answer(r.Context())
		if len(d.ids) <= d.drops {
			d.fail(w, r, rec.Body.Bytes())
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

// answer ends every queued turn, as the runner does.
func (d *droppingRope) answer(ctx context.Context) {
	for _, c := range d.records(ctx) {
		if c.Status.Phase != v1alpha1.RunQueued {
			continue
		}
		before := c.DeepCopy()
		c.Status.Phase, c.Status.CompletedAt, c.Status.Outcome = v1alpha1.RunCompleted, new(metav1.Now()), v1alpha1.TurnAnswered
		last := &c.Status.Turns[len(c.Status.Turns)-1]
		last.Answer, last.Outcome = againAnswer, v1alpha1.TurnAnswered
		if err := d.c.Status().Patch(ctx, &c, client.MergeFrom(before)); err != nil {
			d.t.Error(err)
		}
	}
}

func (d *droppingRope) records(ctx context.Context) []v1alpha1.TakeCareConversation {
	var list v1alpha1.TakeCareConversationList
	if err := d.c.List(ctx, &list); err != nil {
		d.t.Error(err)
	}
	return list.Items
}

func startDroppingRope(t *testing.T, drops int, how string, http2 bool) (*stubRope, *droppingRope) {
	t.Helper()
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	g := &v1alpha1.TakeCareGuide{Name: stubGuide, Namespace: againNS}
	g.Spec.Rope = v1alpha1.GuideRope{People: []string{"alice"}, Concurrency: 1}
	list := &v1alpha1.TakeCareApprovedList{Name: bib.ListName, Spec: v1alpha1.TakeCareApprovedListSpec{
		Issuers: []v1alpha1.ApprovedIssuer{{
			Name: "corp-idp", Issuer: againIssuer, JWKSURL: againIssuer + "/certs",
			DiscoveryURL: againIssuer + "/.well-known/openid-configuration", Audience: "takecare-rope",
		}},
		Callers: []v1alpha1.ApprovedCaller{{Name: "alice", Kind: v1alpha1.CallerPerson, Issuer: "corp-idp", Subject: "alice-subject"}},
	}}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(g, list).WithStatusSubresource(&v1alpha1.TakeCareConversation{}).Build()
	m, err := ropesrv.NewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	d := &droppingRope{t: t, c: c, drops: drops, how: how, next: &ropesrv.Server{Reader: c, APIReader: c, Writer: c, Namespace: againNS, Metrics: m}}
	srv := httptest.NewUnstartedServer(d)
	srv.EnableHTTP2 = http2
	srv.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, connKey{}, c.(*tls.Conn).NetConn())
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return &stubRope{srv: srv}, d
}

// The connection drops after the Rope served a question, or the gateway
// answers in its place: the command sends the same message once more, with
// the same id, and prints the answer the record already holds, one turn in
// all, in a first question as in a next one, over HTTP/1.1 and HTTP/2. It
// sends no third time, and none after a whole answer (spec 16 §6.4).
func TestGuideSendsOnceMoreWhenDropped(t *testing.T) {
	type try struct {
		how   string
		drops int
		code  int
		sends int
	}
	tries := []try{
		{dropNoAnswer, 1, ExitOK, 2}, {dropCut, 1, ExitOK, 2}, {dropCutOpen, 1, ExitOK, 2},
		{dropReset, 1, ExitOK, 2}, {dropEmpty, 1, ExitOK, 2}, {drop502, 1, ExitOK, 2},
		{drop503, 1, ExitOK, 2}, {drop504, 1, ExitOK, 2},
		{dropNoAnswer, 2, ExitError, 2}, {wholeButBad, 1, ExitError, 1},
	}
	for i := range 2 * len(tries) {
		tc, proto := tries[i/2], 1+i%2
		t.Run(fmt.Sprintf("HTTP %d, %s, %d times", proto, tc.how, tc.drops), func(t *testing.T) {
			token := testJWT(time.Now().Add(time.Hour))
			guideEnv(t, token)
			s, d := startDroppingRope(t, tc.drops, tc.how, proto == 2)
			ask := func(turns int, extra ...string) {
				t.Helper()
				d.ids = nil
				a, out, errOut := guideApp(strings.NewReader(""), false)
				code := a.run(t.Context(), s.args(t, append([]string{flagAsk, "how do I restart?"}, extra...)...))
				if code != tc.code || strings.Contains(out.String(), againAnswer) != (code == ExitOK) {
					t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.code, out, errOut)
				}
				if len(d.ids) != tc.sends || d.ids[0] == "" || len(slices.Compact(slices.Clone(d.ids))) != 1 || d.proto != proto {
					t.Errorf("message ids sent %q over HTTP %d, want one id %d times", d.ids, d.proto, tc.sends)
				}
				if got := d.records(t.Context()); len(got) != 1 || len(got[0].Status.Turns) != turns {
					t.Errorf("records %+v, want one with %d turns", got, turns)
				}
				noToken(t, token, out.String(), errOut.String())
			}
			ask(1)
			ask(2, "--continue", d.records(t.Context())[0].Name)
		})
	}
}
