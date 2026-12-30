// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
// drops the connection instead of answering the first drops sends: before
// any byte of the answer, or after half of it when cut is set.
type droppingRope struct {
	t     *testing.T
	c     client.Client
	next  http.Handler
	drops int
	cut   bool
	ids   []string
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
	if req.Method == "SendMessage" {
		d.ids = append(d.ids, req.Params.Message.ID)
		d.answer(r.Context())
		if len(d.ids) <= d.drops {
			if d.cut {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Length", "4096")
				_, _ = w.Write(rec.Body.Bytes()[:rec.Body.Len()/2])
			}
			panic(http.ErrAbortHandler) // net/http drops the connection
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

func startDroppingRope(t *testing.T, drops int, cut bool) (*stubRope, *droppingRope) {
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
	d := &droppingRope{t: t, c: c, drops: drops, cut: cut, next: &ropesrv.Server{Reader: c, Writer: c, Namespace: againNS, Metrics: m}}
	srv := httptest.NewTLSServer(d)
	t.Cleanup(srv.Close)
	return &stubRope{srv: srv}, d
}

// The connection drops after the Rope served a question: the command
// sends the same message once more, with the same id, and prints the
// answer the record already holds, one turn in all, in a first question
// as in a next one. It sends no third time (spec 16 §6.4).
func TestGuideSendsOnceMoreWhenDropped(t *testing.T) {
	for _, tc := range []struct {
		name  string
		drops int
		cut   bool
		code  int
		sends int
	}{
		{"no answer", 1, false, ExitOK, 2},
		{"an answer cut", 1, true, ExitOK, 2},
		{"dropped twice", 2, false, ExitError, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := testJWT(time.Now().Add(time.Hour))
			guideEnv(t, token)
			s, d := startDroppingRope(t, tc.drops, tc.cut)
			ask := func(turns int, extra ...string) {
				t.Helper()
				d.ids = nil
				a, out, errOut := guideApp(strings.NewReader(""), false)
				code := a.run(t.Context(), s.args(t, append([]string{flagAsk, "how do I restart?"}, extra...)...))
				if code != tc.code || strings.Contains(out.String(), againAnswer) != (code == ExitOK) {
					t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.code, out, errOut)
				}
				if len(d.ids) != tc.sends || d.ids[0] == "" || d.ids[0] != d.ids[1] {
					t.Errorf("message ids sent %q, want one id %d times", d.ids, tc.sends)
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
