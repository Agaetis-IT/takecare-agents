// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// Metrics is the metrics connector bound to the Coach, once this review's
// canaries have proven its route (spec 19 §11).
type Metrics struct {
	Endpoint mcp.Endpoint
	// NotReady: the connector is bound but not Ready. It is not called.
	NotReady bool
}

const (
	// settle is how long after its end a window is read: the last scrapes
	// and the 5-minute rates over them are in by then.
	settle = 5 * time.Minute
	// maxSlices is how many parts of a window are each asked for samples,
	// so that one held in part is not read as whole; leastSlice is the
	// shortest part, several scrapes long.
	maxSlices  = 6
	leastSlice = 10 * time.Minute
	// maxQueries bounds the queries of one review: four peaks over 64
	// namespaces, at the most one namespace takes over a window, and the
	// nodes'.
	maxQueries = 4*64*(2*maxSlices+9) + 5
	// maxFailures is how many calls may give no answer, each up to
	// callTimeout, before the review stops asking, and maxFailuresEach how
	// many of them one namespace counts for before it is asked no more.
	maxFailures     = 32
	maxFailuresEach = 8
	// maxKept is how many findings, changes, blind spots and notes a review
	// may hold when it asks for one more namespace: about 50 MiB of the
	// operator's.
	maxKept = 50_000
)

// window is a time span as the queries read it: it ends on a multiple of
// their resolution, since they are evaluated at such multiples.
type window struct{ from, to time.Time }

// aligned is the smallest such window that holds the span, but for its
// first minutes when it would then pass the 7 days a query may read.
func aligned(from, to time.Time) window {
	at := func(step time.Duration) window {
		w := window{from.UTC().Truncate(step), to.UTC().Truncate(step)}
		if w.to.Before(to) {
			w.to = w.to.Add(step)
		}
		return w
	}
	w := at(time.Minute)
	if w.length() > fineWindow {
		w = at(coarseStep)
	}
	if w.length() > maxWindow {
		w.from = w.to.Add(-maxWindow)
	}
	return w
}

func (w window) length() time.Duration { return w.to.Sub(w.from) }

func (w window) String() string {
	return w.from.Format(time.RFC3339) + "/" + w.to.Format(time.RFC3339)
}

// slices are the window's parts, one after the other.
func (w window) slices() []window {
	n := min(max(int(w.length()/leastSlice), 1), maxSlices)
	out := make([]window, n)
	from := w.from
	for i := range out {
		to := w.from.Add(w.length() * time.Duration(i+1) / time.Duration(n)).Truncate(time.Minute)
		out[i], from = window{from, to}, to
	}
	return out
}

// lasted is how long a count of steps lasted. What n steps saw lasted from
// n-1 to n+1 of them: it is taken as n.
func (w window) lasted(steps float64) time.Duration {
	step := resolution(w.length())
	return time.Duration(min(steps, float64(maxWindow/step))) * step
}

// question is one query of a review and what it gave: why is empty when it
// was read.
type question struct {
	id     QueryID
	in     window
	values answer
	why    v1alpha1.PeakBlindSpotReason
	// silent: the call ended without the server's answer, or with its own
	// timeout.
	silent bool
}

// meters asks the review's queries.
type meters struct {
	caller   Caller
	endpoint mcp.Endpoint
	// asked and silent count the queries so far, and those without an
	// answer; last is why the last of these had none.
	asked, silent int
	last          v1alpha1.PeakBlindSpotReason
	// mute are the namespaces', each counted up to maxFailuresEach.
	mute map[string]failures
	// tally counts the queries by id, in the order they are first asked.
	tally []Asked
}

// count adds a question to the tally, once it was asked.
func (m *meters) count(q *question) {
	i := slices.IndexFunc(m.tally, func(a Asked) bool { return a.ID == q.id })
	if i < 0 {
		i, m.tally = len(m.tally), append(m.tally, Asked{ID: q.id})
	}
	m.tally[i].Asked++
	if q.why == "" {
		m.tally[i].Answered++
	}
}

// failures are the queries of a namespace without an answer, and why the
// last of them had none.
type failures struct {
	n    int
	last v1alpha1.PeakBlindSpotReason
}

// spent says why n more queries on a namespace would pass the review's
// bounds, if so, when it has kept so many findings, blind spots and notes.
// It looks at counts, never at the clock: the same answers give the same
// result.
func (m *meters) spent(namespace string, n, kept int) v1alpha1.PeakBlindSpotReason {
	switch {
	case m.silent >= maxFailures:
		return m.last
	case m.mute[namespace].n >= maxFailuresEach:
		return m.mute[namespace].last
	case m.asked+n > maxQueries, kept >= maxKept:
		return v1alpha1.PeakBlindAnswerCut
	}
	return ""
}

// run asks the questions on a namespace, some at once. An error only when
// ctx ended.
func (m *meters) run(ctx context.Context, namespace string, questions []*question) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(readConcurrency)
	for _, q := range questions {
		g.Go(func() error { return m.ask(gctx, namespace, q) })
	}
	if err := g.Wait(); err != nil {
		return err
	}
	m.asked += len(questions)
	for _, q := range questions {
		m.count(q)
		if !q.silent {
			continue
		}
		own := m.mute[namespace]
		if m.last, own.last = q.why, q.why; own.n < maxFailuresEach {
			own.n++
			m.silent++
		}
		if m.mute == nil {
			m.mute = map[string]failures{}
		}
		m.mute[namespace] = own
	}
	return nil
}

func (m *meters) ask(ctx context.Context, namespace string, q *question) error {
	args, err := QueryArgs(q.id, namespace, q.in.length(), q.in.to)
	if err != nil {
		q.why = v1alpha1.PeakBlindAnswerUnknown
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	ep, size := m.endpoint, &meter{limit: maxTogether, end: cancel}
	if c, ok := m.caller.(*mcp.Client); ok {
		ep = size.endpoint(c, ep)
	}
	res, err := m.caller.Call(cctx, ep, QueryTool, args)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case size.over():
		q.why = v1alpha1.PeakBlindAnswerCut
	case err != nil:
		q.why, q.silent = v1alpha1.PeakBlindConnectorNotReady, true
		if cctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			q.why = v1alpha1.PeakBlindAnswerCut
		}
	case res.IsError:
		q.why = v1alpha1.PeakBlindAnswerUnknown
		// Prometheus' own bounds, in the add-on's error text.
		if slices.ContainsFunc([]string{"timed out", "deadline exceeded", "too many samples"}, func(s string) bool { return strings.Contains(res.Text, s) }) {
			q.why, q.silent = v1alpha1.PeakBlindAnswerCut, true
		}
	default:
		q.values, err = parseAnswer(res, q.id, namespace, q.in.to)
		switch {
		case errors.Is(err, errPart):
			q.why = v1alpha1.PeakBlindAnswerCut
		case err != nil:
			q.why = v1alpha1.PeakBlindAnswerUnknown
		case q.id == QuerySamples:
			maps.DeleteFunc(q.values, func(_ series, n float64) bool { return n <= 0 })
		}
	}
	return nil
}

// usage is what one namespace used over one window.
type usage struct {
	span
	// answers are those read; a query without one here is a blind spot.
	answers map[QueryID]answer
	// whole says that every part of the window has samples.
	whole bool
	// partly are the workloads that show no use in a part of the window
	// that has samples: started since, scaled to zero, or not scraped.
	partly map[series]bool
}

func (u *usage) read(id QueryID) bool { return u.answers[id] != nil }

// reading is what the review asks of a window: a baseline or a past peak.
type reading struct {
	// empty is why a window without samples says nothing.
	empty v1alpha1.PeakBlindSpotReason
	// feeds are the checks each query feeds, in the order they are asked.
	feeds []feed
}

type feed struct {
	id     QueryID
	checks []v1alpha1.PeakCheck
}

// all are every check the reading feeds.
func (r reading) all() []v1alpha1.PeakCheck {
	var out []v1alpha1.PeakCheck
	for _, f := range r.feeds {
		out = append(out, f.checks...)
	}
	return out
}

// usage reads a namespace over a window: first whether it has samples in
// each part, then the workloads' use by part, which also shows a part
// cAdvisor misses, and the rest over the whole. Nil when nothing of it can
// be used. Whatever is not read is declared at each of the peaks.
func (m *meters) usage(ctx context.Context, rv *review, r reading, namespace string, s span) (*usage, error) {
	in := s.in
	blind := func(why v1alpha1.PeakBlindSpotReason, what string, checks []v1alpha1.PeakCheck) {
		for _, p := range s.peaks {
			rv.blindSeries(p, why, namespace, what, checks)
		}
	}
	parts := in.slices()
	if why := m.spent(namespace, 2*len(parts)+len(r.feeds)-1, len(rv.hits)+len(rv.unseen)+len(rv.notes)+rv.raised); why != "" {
		blind(why, in.String(), r.all())
		return nil, nil
	}
	samples := make([]*question, len(parts))
	for i, p := range parts {
		samples[i] = &question{id: QuerySamples, in: p}
	}
	if err := m.run(ctx, namespace, samples); err != nil {
		return nil, err
	}
	held, failed := 0, false
	for _, q := range samples {
		if q.why != "" {
			blind(q.why, string(q.id), r.all())
			failed = true
		}
		if len(q.values) > 0 {
			held++
		}
	}
	u := &usage{span: s, whole: held == len(parts), answers: map[QueryID]answer{}, partly: map[series]bool{}}
	if !failed && held < len(parts) {
		blind(r.empty, in.String(), r.all())
	}
	if failed || held == 0 {
		return nil, nil
	}

	var asked []*question
	for _, f := range r.feeds {
		if f.id != QueryCPU {
			asked = append(asked, &question{id: f.id, in: in})
			continue
		}
		for _, p := range parts {
			asked = append(asked, &question{id: QueryCPU, in: p})
		}
	}
	if err := m.run(ctx, namespace, asked); err != nil {
		return nil, err
	}
	for _, f := range r.feeds {
		all := slices.DeleteFunc(slices.Clone(asked), func(q *question) bool { return q.id != f.id })
		if i := slices.IndexFunc(all, func(q *question) bool { return q.why != "" }); i >= 0 {
			blind(all[i].why, string(f.id), f.checks)
			continue
		}
		u.answers[f.id] = highest(all)
		if f.id != QueryCPU {
			continue
		}
		for s := range u.answers[QueryCPU] {
			u.partly[s] = slices.ContainsFunc(all, func(q *question) bool {
				part := slices.Index(parts, q.in)
				return len(samples[part].values) > 0 && !q.values.has(s)
			})
		}
	}
	return u, nil
}

// highest is the highest value of each series in the answers.
func highest(all []*question) answer {
	out := answer{}
	for _, q := range all {
		for s, v := range q.values {
			if had, ok := out[s]; !ok || v > had {
				out[s] = v
			}
		}
	}
	return out
}

// span is a window and the peaks it tells of.
type span struct {
	in    window
	peaks []v1alpha1.PeakName
}

// spans are the windows to read of the peaks to come, or of the past ones,
// each once: two peaks may have one baseline. A window that ends less than
// settle before the review, or after it, is not read: its last samples are
// not there. Nor is one longer than a query reads.
func (rv *review) spans(r reading, now time.Time, future bool) []span {
	var out []span
	for _, p := range rv.peaks {
		if slices.Contains(rv.future, p.Name) != future {
			continue
		}
		from, to := rv.windows[p.Name][0], rv.windows[p.Name][1]
		in := aligned(from, to)
		if to.Add(settle).After(now) || to.Sub(from) > maxWindow {
			rv.blindAt(p.Name, r.empty, rv.metrics+":"+in.String(), r.all())
			continue
		}
		i := slices.IndexFunc(out, func(s span) bool { return s.in == in })
		if i < 0 {
			i, out = len(out), append(out, span{in: in})
		}
		out[i].peaks = append(out[i].peaks, p.Name)
	}
	return out
}
