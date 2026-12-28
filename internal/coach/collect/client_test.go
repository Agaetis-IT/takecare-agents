// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

// planted is what no result, error or log may hold.
const planted = "planted-value"

// serve runs an MCP server that answers from the objects, but for the
// tools' own answers given, and returns the input that reads it through
// the operator's client.
func serve(t *testing.T, objects string, own func(tool string, args map[string]any) (string, bool), tools ...string) collect.Input {
	t.Helper()
	parsed, err := collecttest.Objects([]byte(objects))
	if err != nil {
		t.Fatal(err)
	}
	replay, err := collecttest.NewReplay(parsed, nil)
	if err != nil {
		t.Fatal(err)
	}
	specs := make([]mcptest.ToolSpec, 0, len(tools))
	for _, tool := range tools {
		specs = append(specs, mcptest.ToolSpec{Name: tool, ReadOnly: true, Handle: func(args map[string]any) (string, any, bool) {
			if text, ok := own(tool, args); ok {
				return text, nil, true
			}
			res, err := replay.Call(context.Background(), collecttest.Endpoint(conn, []string{shop}), tool, args)
			if err != nil {
				return err.Error(), nil, true
			}
			if res.Structured == nil {
				return res.Text, nil, res.IsError
			}
			return res.Text, res.Structured, res.IsError
		}})
	}
	in := input(shop)
	in.Clusters[0].Endpoint.URL = mcptest.Start(t, specs...).URL
	return in
}

func nothing(string, map[string]any) (string, bool) { return "", false }

// The operator's own client carries the review: the same result as the
// replay's.
func TestThroughTheClient(t *testing.T) {
	objects := workload("api", bare) + workload("web", requested) + hpa("api", "api", cpuTarget, healthy) +
		pdb("api", "api", "maxUnavailable: 0") + ceiling + vpa("v", "", "", recommended)
	got, err := collect.Collect(t.Context(), &mcp.Client{HTTP: &http.Client{Timeout: 10 * time.Second}}, serve(t, objects, nothing, list, get))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(review(t, input(shop), objects), got); diff != "" {
		t.Errorf("through the client (-replay +client):\n%s", diff)
	}
	if len(got.Findings) == 0 {
		t.Error("the review found nothing: the comparison proves nothing")
	}
}

func TestClientFailures(t *testing.T) {
	objects := workload("api", requested) + pdb("api", "api", onePDB)
	t.Run("a tool the server lacks", func(t *testing.T) {
		got, err := collect.Collect(t.Context(), &mcp.Client{HTTP: &http.Client{Timeout: 10 * time.Second}}, serve(t, objects, nothing, list))
		if err != nil {
			t.Fatal(err)
		}
		expect(t, "blind spots", blind(got), []string{
			"ConnectorNotReady kubernetes:shop/Deployment/api: " + allObject,
			"ConnectorNotReady kubernetes:shop/PodDisruptionBudget/api: [D-ZERO D-NONE D-OVER]"})
	})
	t.Run("a call that times out", func(t *testing.T) {
		release := make(chan struct{})
		in := serve(t, objects, func(_ string, args map[string]any) (string, bool) {
			if args["kind"] == pdbKind {
				<-release
			}
			return "", false
		}, list, get)
		defer close(release)
		got, err := collect.Collect(t.Context(), &mcp.Client{HTTP: &http.Client{Timeout: time.Second}}, in)
		if err != nil {
			t.Fatal(err)
		}
		expect(t, "blind spots", blind(got), []string{"AnswerCut kubernetes:shop/PodDisruptionBudget: [D-ZERO D-NONE D-OVER]"})
	})
}

// What an object or a server says beyond the kept fields appears nowhere:
// an environment value, an annotation, an error's text.
func TestNothingLeaks(t *testing.T) {
	api := workload("api", "containers: [{name: app, env: [{name: MODE, value: "+planted+"}], args: ["+planted+"]}]")
	api = strings.Replace(api, "metadata: {name: api,", "metadata: {annotations: {note: "+planted+"},  name: api,", 1)
	web := strings.ReplaceAll(api, "{name: app, env", "{name: '"+planted+"!', env")
	web = strings.ReplaceAll(strings.ReplaceAll(web, "name: api,", "name: web,"), "app: api", "app: web")
	objects := api + web + hpa("api", "api", cpuTarget, healthy) + pdb("gone", "api", onePDB)
	in := serve(t, objects, func(tool string, args map[string]any) (string, bool) {
		return "failed: " + planted, args["kind"] == rangeK || tool == get && args["kind"] == pdbKind
	}, list, get)

	var logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(before)
	ctx := logr.NewContext(t.Context(), funcr.New(func(prefix, args string) { logs.WriteString(prefix + args) }, funcr.Options{Verbosity: 10}))
	got, err := collect.Collect(ctx, &mcp.Client{HTTP: &http.Client{Timeout: 10 * time.Second}}, in)
	if err != nil {
		t.Fatal(err)
	}
	// Each planted value was read: the review went through what holds it.
	expect(t, "blind spots", blind(got), []string{
		"AnswerUnknown kubernetes:shop/Deployment/web: " + allObject,
		"AnswerUnknown kubernetes:shop/LimitRange: [H-REQ R-LIM V-MAX]",
		"AnswerUnknown kubernetes:shop/PodDisruptionBudget/gone: [D-ZERO D-NONE D-OVER]"})
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for where, text := range map[string]string{"the result": string(raw), "a log": logs.String()} {
		if strings.Contains(text, planted) {
			t.Errorf("%s holds the planted value: %s", where, text)
		}
	}
}

// ending ends the review with an error that carries the server's text.
type ending struct{ cancel context.CancelFunc }

func (e ending) Call(context.Context, mcp.Endpoint, string, map[string]any) (mcp.Result, error) {
	e.cancel()
	return mcp.Result{Text: planted}, fmt.Errorf("server said %s", planted)
}

func TestErrorHoldsNoAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	_, err := collect.Collect(ctx, ending{cancel}, input(shop))
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), planted) {
		t.Errorf("Collect = %v", err)
	}
}
