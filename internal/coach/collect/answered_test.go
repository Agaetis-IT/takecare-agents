// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect/collecttest"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// full is an answer with as many rows as were asked for: nothing says
// whether more were left out.
func full(id collect.QueryID, row string) collecttest.Series {
	rows := make([]string, 500)
	for i := range rows {
		rows[i] = fmt.Sprintf(row, i)
	}
	return collecttest.Series{Query: id, Namespace: shop, Rows: rows}
}

// Whatever way a query fails, the checks it feeds are blind, no other one
// is, and nothing is found nor noted from what it did not say (spec 19 §4.2).
func TestQueryFailures(t *testing.T) {
	const box = "[P-THR P-MEM]"
	kinds := []struct {
		why v1alpha1.PeakBlindSpotReason
		how collecttest.Series
	}{
		{v1alpha1.PeakBlindAnswerCut, collecttest.Series{Fail: timeout}},
		{v1alpha1.PeakBlindConnectorNotReady, collecttest.Series{Fail: "unreachable"}},
		{v1alpha1.PeakBlindConnectorNotReady, collecttest.Series{Fail: "notAllowed"}},
		{v1alpha1.PeakBlindAnswerCut, collecttest.Series{Error: "query timed out in expression evaluation"}},
		{v1alpha1.PeakBlindAnswerCut, collecttest.Series{Error: "context deadline exceeded"}},
		{v1alpha1.PeakBlindAnswerCut, collecttest.Series{Error: "query processing would load too many samples into memory in query execution"}},
		{v1alpha1.PeakBlindAnswerUnknown, collecttest.Series{Error: "found duplicate series for the match group"}},
		{v1alpha1.PeakBlindAnswerCut, collecttest.Series{Text: collecttest.AnswerHead + "\n\nRESULT TRUNCATED: the result was too large"}},
		{v1alpha1.PeakBlindAnswerUnknown, collecttest.Series{Text: "Query executed successfully.\nResult Type: matrix\nResult: "}},
		{v1alpha1.PeakBlindAnswerUnknown, collecttest.Series{Text: "no answer at all"}},
	}
	for _, reading := range []struct {
		peak   v1alpha1.PeakName
		window string
		feeds  map[collect.QueryID]string
	}{
		{nextPeak, "2026-12-24", map[collect.QueryID]string{
			collect.QuerySamples: projected, collect.QueryCPU: projected, collect.QueryReplicas: projected, collect.QueryThrottled: projected,
			collect.QueryAtMaximum: projected, collect.QueryPending: projected, collect.QueryCPUByContainer: projected, collect.QueryMemory: held,
		}},
		{pastPeak, "2026-11-27", map[collect.QueryID]string{
			collect.QuerySamples: pastAll, collect.QueryAtMaximum: "[P-HPA]", collect.QueryQuotas: "[P-QUO]", collect.QueryReplicas: "[P-PEND]",
			collect.QueryPending: "[P-PEND]", collect.QueryThrottled: "[P-THR]", collect.QueryOOMKilled: "[P-OOM]", collect.QueryMemory: "[P-MEM]",
			collect.QueryLimits: box, collect.QueryRequests: box, collect.QueryCPU: box,
		}},
	} {
		for id, checks := range reading.feeds {
			for i, k := range kinds {
				t.Run(fmt.Sprintf("%s %s %d", reading.peak, id, i), func(t *testing.T) {
					in := loaded(t, 100)
					in.Peaks = []v1alpha1.PeakName{reading.peak}
					how := k.how
					how.Query, how.Namespace = id, shop
					res := reviewed(t, in, workload("api", limited)+pdb("api", "api", fine)+hpa("api", "api", cpuTarget, healthy), answers(how))
					expect(t, "blind spots", unmeasured(t, res), []string{fmt.Sprintf("%s prometheus:shop/%s: %s", k.why, id, checks)})
					expect(t, "findings", findings(res), nil)
					expect(t, "notes", slices.Concat(notes(res)), nil)
					for _, v := range res.Verdicts {
						if v.Verdict != v1alpha1.PeakUnknown {
							t.Errorf("verdict = %s", v.Verdict)
						}
					}
				})
			}
		}
	}

	t.Run("as many rows as asked for", func(t *testing.T) {
		in := loaded(t, 100)
		in.Peaks = []v1alpha1.PeakName{pastPeak}
		res := reviewed(t, in, "", answers(full(collect.QueryPending, "Deployment/w%03d 60")))
		expect(t, "blind spots", unmeasured(t, res), []string{"AnswerCut prometheus:shop/Q-PEND: [P-PEND]"})
		expect(t, "findings", findings(res), nil)
		// Each container has a row: a kill among so many is not read either.
		res = reviewed(t, in, "", answers(full(collect.QueryOOMKilled, "Deployment/w%03d/app 1")))
		expect(t, "blind spots", unmeasured(t, res), []string{"AnswerCut prometheus:shop/Q-OOM: [P-OOM]"})
		expect(t, "findings", findings(res), nil)
	})
	t.Run("the samples of one part of six are not known", func(t *testing.T) {
		late := during(collecttest.Series{Query: collect.QuerySamples, Namespace: shop, Fail: timeout}, "2026-12-24T19:30:00Z", "2026-12-24T22:00:00Z")
		// Nothing more is asked for: any other query would have no answer.
		res := reviewed(t, loaded(t, 300), workload("api", limitless)+pdb("api", "api", fine)+hpa("api", "api", cpuTarget, healthy), []collecttest.Series{late, is(collect.QuerySamples, "900")})
		expect(t, "blind spots", unmeasured(t, res), []string{"AnswerCut prometheus:shop/Q-DATA: " + projected})
	})
	t.Run("one part of six fails", func(t *testing.T) {
		late := during(collecttest.Series{Query: collect.QueryCPU, Namespace: shop, Fail: timeout}, "2026-12-24T19:30:00Z", "2026-12-24T22:00:00Z")
		res := reviewed(t, loaded(t, 300), workload("api", limitless)+pdb("api", "api", fine)+hpa("api", "api", cpuTarget, healthy), answers(late, is(collect.QueryCPU, apiRow+" 9")))
		expect(t, "blind spots", unmeasured(t, res), []string{"AnswerCut prometheus:shop/Q-CPU: " + projected})
		expect(t, "findings", findings(res), nil)
	})
}

// The tally counts each query asked, once, and those that had an answer;
// a review that asks none has none.
func TestQueriesCounted(t *testing.T) {
	in := loaded(t, 100)
	res := reviewed(t, in, workload("api", limitless)+pdb("api", "api", fine), answers(collecttest.Series{Query: collect.QueryCPU, Namespace: shop, Fail: timeout}))
	seen := map[collect.QueryID]bool{}
	for _, q := range res.Queries {
		want := q.Asked
		if q.ID == collect.QueryCPU {
			want = 0
		}
		if seen[q.ID] || q.Asked == 0 || q.Answered != want {
			t.Errorf("%s: asked %d, answered %d, want %d", q.ID, q.Asked, q.Answered, want)
		}
		seen[q.ID] = true
	}
	if !seen[collect.QueryCPU] || !seen[collect.QuerySamples] {
		t.Errorf("queries %+v", res.Queries)
	}
	in.Metrics = nil
	if res = reviewed(t, in, workload("api", limitless), nil); res.Queries != nil {
		t.Errorf("queries without metrics: %+v", res.Queries)
	}
}

// shuffled gives the rows of each vector in another order, and lets the
// calls end in another one.
type shuffled struct {
	collect.Caller
	seed uint64
	n    atomic.Uint64
}

func (s *shuffled) Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	r := rand.New(rand.NewPCG(s.seed, s.n.Add(1))) //nolint:gosec // an order, not a secret
	for range r.IntN(50) {
		runtime.Gosched()
	}
	res, err := s.Caller.Call(ctx, ep, tool, args)
	if rows, ok := strings.CutPrefix(res.Text, collecttest.AnswerHead); ok && tool == collect.QueryTool {
		lines := strings.Split(rows, "\n")
		r.Shuffle(len(lines), func(i, j int) { lines[i], lines[j] = lines[j], lines[i] })
		res.Text = collecttest.AnswerHead + strings.Join(lines, "\n")
	}
	return res, err
}

// The same cluster and the same answers give the same result, whatever the
// order of the rows and of the answers.
func TestAnyOrder(t *testing.T) {
	var objects strings.Builder
	const n = 12
	cpu, pending := make([]string, 0, n), make([]string, 0, n)
	throttled, memory, limits := make([]string, 0, 2*n), make([]string, 0, 2*n), make([]string, 0, 3*n)
	for i := range n {
		name := fmt.Sprintf("w%02d", i)
		objects.WriteString(workload(name, limited) + hpa(name, name, cpuTarget, healthy))
		on := "Deployment/" + name
		cpu = append(cpu, fmt.Sprintf("%s %d", on, i))
		pending = append(pending, fmt.Sprintf("%s %d", on, i))
		throttled = append(throttled, fmt.Sprintf("%s/app 0.%d", on, i), fmt.Sprintf("%s/proxy 0.5", on))
		memory = append(memory, on+"/app 500000000", on+"/proxy 500000000")
		limits = append(limits, on+"/app/memory 536870912", on+"/proxy/memory 536870912", on+"/app/cpu 1")
	}
	rows := func(id collect.QueryID, all []string) collecttest.Series { return is(id, strings.Join(all, ", ")) }
	series := answers(rows(collect.QueryCPU, cpu), rows(collect.QueryReplicas, cpu), rows(collect.QueryPending, pending), rows(collect.QueryThrottled, throttled),
		rows(collect.QueryMemory, memory), rows(collect.QueryLimits, append(limits, "StatefulSet/db/db/cpu 1", "StatefulSet/eb/eb/cpu 1")), is(collect.QueryQuotas, "team/pods 1, other/pods 1, team/limits.cpu 2"),
		is(collect.QueryAtMaximum, "w03 9, w01 8, w02 7"))
	parsed, err := collecttest.Objects([]byte(objects.String()))
	if err != nil {
		t.Fatal(err)
	}
	replay, err := collecttest.NewReplay(parsed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err = replay.With(series); err != nil {
		t.Fatal(err)
	}
	in := loaded(t, 300)
	in.Peaks = []v1alpha1.PeakName{nextPeak, pastPeak}
	first, err := collect.Collect(t.Context(), replay, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Findings) < 20 || len(first.Notes) == 0 || len(unmeasured(t, first)) < 2 {
		t.Fatalf("%d findings, %d notes, %d blind spots: too few to be put out of order", len(first.Findings), len(first.Notes), len(first.BlindSpots))
	}
	for seed := range uint64(20) {
		again, err := collect.Collect(t.Context(), &shuffled{Caller: replay, seed: seed}, in)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(first, again); diff != "" {
			t.Fatalf("order %d (-first +again):\n%s", seed, diff)
		}
	}
}

// fleet answers for many namespaces: n workloads each, seen by the series
// alone. It counts the queries.
type fleet struct {
	n int
	// all makes every container give in every way there is.
	all bool
	// fail is every call's error, said its failure, or those of the first
	// mute namespaces only.
	fail error
	said string
	mute int
	// stop ends the review at that query.
	stop  int64
	end   context.CancelFunc
	calls atomic.Int64
}

func (f *fleet) Call(ctx context.Context, _ mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error) {
	if tool != collect.QueryTool {
		return mcp.Result{Texts: 1}, nil
	}
	if n := f.calls.Add(1); f.stop > 0 && n >= f.stop {
		f.end()
		return mcp.Result{}, ctx.Err()
	}
	id, ns, _, at, err := collecttest.Asked(args)
	if err != nil {
		return mcp.Result{}, err
	}
	if f.mute == 0 || ns < fmt.Sprintf("ns-%02d", f.mute) {
		switch {
		case f.fail != nil:
			return mcp.Result{}, f.fail
		case f.said != "":
			return mcp.Result{Text: f.said, Texts: 1, IsError: true}, nil
		}
	}
	rows := make([]string, 0, f.n)
	for i := range f.n {
		on := fmt.Sprintf("Deployment/w%03d", i)
		switch id {
		case collect.QuerySamples:
			rows = []string{"900"}
		case collect.QueryAtMaximum:
			rows = append(rows, fmt.Sprintf("h%03d 0", i))
		case collect.QueryQuotas:
			rows = append(rows, fmt.Sprintf("q%03d/pods 0.1", i))
		case collect.QueryPending:
			if f.all {
				rows = append(rows, on+" 60")
			}
		case collect.QueryCPU, collect.QueryReplicas:
			rows = append(rows, on+" 1")
		case collect.QueryRequests, collect.QueryLimits:
			rows = append(rows, on+"/app/memory 100")
		default:
			value := "0"
			switch {
			case f.all && id == collect.QueryOOMKilled:
				value = "1"
			case f.all:
				value = "100"
			}
			rows = append(rows, on+"/app "+value)
		}
	}
	text, err := collecttest.Vector(id, ns, at, rows)
	return mcp.Result{Text: text, Texts: 1}, err
}

// widest is a review of four past peaks over 64 namespaces: the most the
// API admits.
func widest(t *testing.T) collect.Input {
	t.Helper()
	names := make([]string, 64)
	for i := range names {
		names[i] = fmt.Sprintf("ns-%02d", i)
	}
	in := proven(t, names...)
	in.Spec.Peaks = nil
	for i := range 4 {
		start := at("2026-11-02T07:00:00Z").AddDate(0, 0, 7*i)
		p := v1alpha1.Peak{Name: v1alpha1.PeakName(fmt.Sprintf("p%d", i)), LoadPercent: 100}
		p.Start.Time, p.End.Time = start, start.Add(15*time.Hour)
		in.Spec.Peaks = append(in.Spec.Peaks, p)
		in.Peaks = append(in.Peaks, p.Name)
	}
	return in
}

// The widest review fits its bound on queries, and is short on the
// operator's processor and memory, however much gave: past the bound on what
// it keeps, the namespaces left are blind, and no more are asked for.
func TestWidestReview(t *testing.T) {
	const (
		ceiling = 100 << 20
		// About twice what the widest takes today.
		perRow = 40
	)
	for _, tc := range []struct {
		name string
		all  bool
		// read are the namespaces read, all peaks together.
		read int
	}{
		{"nothing gave", false, 4 * 64},
		// 4 findings of 499 workloads each: the 26th passes 50,000.
		{"everything did", true, 26},
	} {
		f, in := &fleet{n: 499, all: tc.all}, widest(t)
		var res collect.Result
		var err error
		// What it allocates stands for its work: unlike the time it takes, it
		// is the same on a busy machine.
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		top := highest(func() { res, err = collect.Collect(t.Context(), f, in) })
		runtime.ReadMemStats(&after)
		if err != nil {
			t.Fatal(err)
		}
		each := (after.Mallocs - before.Mallocs) / uint64(tc.read*21*499) //nolint:gosec // a few thousand queries
		t.Logf("%s: %d queries of 499 rows, %d MiB, %d allocations a row", tc.name, f.calls.Load(), top>>20, each)
		if n := int(f.calls.Load()); n != tc.read*21 {
			t.Errorf("%s: %d queries, want %d", tc.name, n, tc.read*21)
		}
		cut := 0
		for _, b := range res.BlindSpots {
			if b.Reason == v1alpha1.PeakBlindAnswerCut && fmt.Sprint(b.Checks) == pastAll {
				cut++
			}
		}
		if cut += int(res.Counts.BlindSpotsOmitted); cut != 4*64-tc.read {
			t.Errorf("%s: %d namespaces blind, want %d", tc.name, cut, 4*64-tc.read)
		}
		if top > ceiling {
			t.Errorf("%s: the heap went up by %d MiB, want at most %d", tc.name, top>>20, ceiling>>20)
		}
		if each > perRow {
			t.Errorf("%s: %d allocations a row, want at most %d", tc.name, each, perRow)
		}
		admitted(t, res)
	}
}

// A server that gives no answer is not asked for ever, and each namespace
// left is a blind spot all the same.
func TestSilentServer(t *testing.T) {
	for name, tc := range map[string]struct {
		fail error
		said string
		why  v1alpha1.PeakBlindSpotReason
	}{
		"no answer in time":          {context.DeadlineExceeded, "", v1alpha1.PeakBlindAnswerCut},
		"no server":                  {errors.New("connection refused"), "", v1alpha1.PeakBlindConnectorNotReady},
		"the server's own time over": {nil, "query timed out in expression evaluation", v1alpha1.PeakBlindAnswerCut},
	} {
		t.Run(name, func(t *testing.T) {
			f, in := &fleet{n: 1, fail: tc.fail, said: tc.said}, widest(t)
			in.Peaks = in.Peaks[:1]
			res, err := collect.Collect(t.Context(), f, in)
			if err != nil {
				t.Fatal(err)
			}
			// Six a namespace: the sixth passes 32.
			if n := f.calls.Load(); n != 36 {
				t.Errorf("%d queries, want 36", n)
			}
			seen := 0
			for _, b := range res.BlindSpots {
				if b.Reason != tc.why {
					continue
				}
				seen++
				if fmt.Sprint(b.Checks) != pastAll {
					t.Errorf("%s: %v", b.Ref, b.Checks)
				}
			}
			if seen != 64 {
				t.Errorf("%d namespaces blind, want 64", seen)
			}
		})
	}
}

// Three namespaces that never answer do not end the reading of the others.
func TestSilentNamespaces(t *testing.T) {
	f := &fleet{n: 1, fail: context.DeadlineExceeded, mute: 3}
	res, err := collect.Collect(t.Context(), f, widest(t))
	if err != nil {
		t.Fatal(err)
	}
	// Six queries of each at a peak, the ninth failure in the second one;
	// 21 of each of the others, at the four.
	if n, want := int(f.calls.Load()), 3*12+61*4*21; n != want {
		t.Errorf("%d queries, want %d", n, want)
	}
	seen := 0
	for _, b := range res.BlindSpots {
		if b.Reason == v1alpha1.PeakBlindAnswerCut {
			seen++
			if !strings.Contains(b.Ref, ":ns-00/") && !strings.Contains(b.Ref, ":ns-01/") && !strings.Contains(b.Ref, ":ns-02/") {
				t.Errorf("%s is blind", b.Ref)
			}
		}
	}
	if seen != 3*4 {
		t.Errorf("%d windows blind, want 12", seen)
	}
}

// A review whose context ends says so, at whichever query, and gives no
// result.
func TestMetricsContextEnds(t *testing.T) {
	for _, stop := range []int64{1, 6, 7, 21, 22} {
		ctx, end := context.WithCancel(t.Context())
		res, err := collect.Collect(ctx, &fleet{n: 1, stop: stop, end: end}, widest(t))
		end()
		if !errors.Is(err, context.Canceled) || len(res.Peaks) > 0 {
			t.Errorf("at query %d: %v, %d peaks", stop, err, len(res.Peaks))
		}
	}
}
