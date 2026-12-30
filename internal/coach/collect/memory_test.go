// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// body is what every object of a kind is: how many there are, and the two
// copies an answer holds of one, as escaped text and as its spec.
type body struct {
	objects    int
	text, spec string
}

// heavy is an MCP server of large workloads, by kind. It keeps one answer
// for each kind, and writes it for each object.
type heavy struct {
	kinds  map[string]body
	stream bool
	gets   atomic.Int64
	// resumed counts the streams asked for again where they stopped.
	resumed atomic.Int64
}

const (
	statefulSetKind = "StatefulSet"
	// entries are as many as an object of etcd's 1.5 MiB holds.
	entries = 150_000
	// mostEntries are as many as the client's 8 MiB let through.
	mostEntries = 240_000
)

// environment are objects of many environment entries, the shortest there
// are: what decodes to the most memory.
func environment(objects, entries int) body {
	return body{objects: objects, text: strings.Repeat(`        - name: a\n`, entries),
		spec: `{"replicas":0,"template":{"spec":{"containers":[{"name":"app","env":[` + strings.Repeat(`{"name":"a"},`, entries-1) + `{"name":"a"}]}]}}}`}
}

// labeled are objects of many labels, which a workload keeps.
func labeled(objects, labels int) body {
	var text, spec strings.Builder
	for i := range labels {
		fmt.Fprintf(&text, `        l%d: \"\"\n`, i)
		fmt.Fprintf(&spec, `"l%d":"",`, i)
	}
	return body{objects: objects, text: text.String(),
		spec: `{"replicas":0,"template":{"metadata":{"labels":{` + strings.TrimSuffix(spec.String(), ",") + `}},"spec":{"containers":[{"name":"app"}]}}}`}
}

func newHeavy(objects, entries int) *heavy {
	return &heavy{kinds: map[string]body{deploy: environment(objects, entries)}}
}

func (h *heavy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var call struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string            `json:"protocolVersion"`
			Arguments       map[string]string `json:"arguments"`
		} `json:"params"`
	}
	switch err := json.NewDecoder(r.Body).Decode(&call); {
	case r.Method != http.MethodPost:
		if r.Header.Get("Last-Event-ID") != "" {
			h.resumed.Add(1)
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	case err != nil || len(call.ID) == 0:
		w.WriteHeader(http.StatusAccepted)
		return
	}
	write := func(parts ...string) {
		for _, p := range parts {
			if _, err := io.WriteString(w, p); err != nil {
				return
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	end := "}"
	if h.stream {
		w.Header().Set("Content-Type", "text/event-stream")
		// The first event is empty: it only says where to resume.
		write("id: 1_0\ndata: \n\nevent: message\nid: 1_1\ndata: ")
		end = "}\n\n"
	}
	write(`{"jsonrpc":"2.0","id":`, string(call.ID), `,"result":`)
	defer write(end)
	args := call.Params.Arguments
	kind := args["kind"]
	b := h.kinds[kind]
	switch {
	case call.Method != toolsCall:
		write(`{"protocolVersion":"`, call.Params.ProtocolVersion, `","capabilities":{"tools":{}},"serverInfo":{"name":"heavy","version":"1"}}`)
	case args["name"] != "":
		h.gets.Add(1)
		write(`{"content":[{"type":"text","text":"`, b.text, `"}],"structuredContent":{"apiVersion":"apps/v1","kind":"`, kind,
			`","metadata":{"namespace":"shop","name":"`, args["name"], `"},"spec":`, b.spec, `}}`)
	case b.objects == 0:
		write(`{"content":[{"type":"text","text":""}]}`)
	default:
		items := make([]string, 0, b.objects)
		for i := range b.objects {
			items = append(items, fmt.Sprintf(`{"apiVersion":"apps/v1","kind":%q,"Namespace":"shop","Name":"api-%04d"}`, kind, i))
		}
		write(`{"content":[{"type":"text","text":"t"}],"structuredContent":{"items":[`, strings.Join(items, ","), `]}}`)
	}
}

// through reviews what the server holds, through the operator's client.
func through(t *testing.T, h *heavy) collect.Result {
	t.Helper()
	return over(t, h, http.DefaultTransport)
}

func over(t *testing.T, h *heavy, transport http.RoundTripper) collect.Result {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	in := input(shop)
	in.Clusters[0].Endpoint.URL = srv.URL
	res, err := collect.Collect(t.Context(), &mcp.Client{HTTP: &http.Client{Timeout: 30 * time.Second, Transport: transport}}, in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// highest is how far the heap goes above what it held before f.
func highest(f func()) uint64 {
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	base, top := m.HeapAlloc, m.HeapAlloc
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	for {
		select {
		case <-done:
			return top - base
		case <-time.After(3 * time.Millisecond):
			runtime.ReadMemStats(&m)
			top = max(top, m.HeapAlloc)
		}
	}
}

func byReason(res collect.Result) map[v1alpha1.PeakBlindSpotReason]int {
	out := map[v1alpha1.PeakBlindSpotReason]int{}
	for _, b := range res.BlindSpots {
		if b.Ref != "" && b.Peak == "" {
			out[b.Reason]++
		}
	}
	return out
}

// One review keeps to a share of the operator's 512 MiB, whatever the
// objects hold: large answers are read one at a time, no more of them once
// the review has read its 64 MiB, and no long list of an object is kept.
func TestMemory(t *testing.T) {
	// The highest readings are about 250 MiB, on one processor. With many
	// labels kept, or large answers read together, they pass 330.
	const ceiling = 300 << 20
	for _, tc := range []struct {
		name  string
		kinds map[string]body
		gets  int64
		blind map[v1alpha1.PeakBlindSpotReason]int
	}{
		// Each is asked for twice: beside others, then alone.
		{"8 large", map[string]body{deploy: environment(8, entries)}, 16, map[v1alpha1.PeakBlindSpotReason]int{}},
		// 64 MiB hold 13 answers of 4.7 MiB; the 14th passes them. Of the
		// 100, only the 64 called together were asked for before it.
		{"100 large", map[string]body{deploy: environment(100, entries)}, 64 + 14, map[v1alpha1.PeakBlindSpotReason]int{v1alpha1.PeakBlindAnswerCut: 87}},
		// The most one review holds. 64 MiB hold 8 of these answers.
		{"20 of the largest", map[string]body{deploy: environment(20, mostEntries)}, 20 + 9, map[v1alpha1.PeakBlindSpotReason]int{v1alpha1.PeakBlindAnswerCut: 12}},
		// Those with many labels are read together, then two alone, the
		// second past the 64 MiB. One blind spot stands for all the first.
		{"many labels", map[string]body{deploy: labeled(280, 6500), statefulSetKind: environment(2, mostEntries)}, 280 + 2 + 2,
			map[v1alpha1.PeakBlindSpotReason]int{v1alpha1.PeakBlindAnswerUnknown: 1, v1alpha1.PeakBlindAnswerCut: 1}},
	} {
		h := &heavy{kinds: tc.kinds}
		var res collect.Result
		top := highest(func() { res = through(t, h) })
		t.Logf("%s: %d MiB, %d gets, %v", tc.name, top>>20, h.gets.Load(), byReason(res))
		if top > ceiling {
			t.Errorf("%s: the heap went up by %d MiB, want at most %d", tc.name, top>>20, ceiling>>20)
		}
		// The first pass may be ended before the server counts it.
		if n := h.gets.Load(); n > tc.gets {
			t.Errorf("%s: %d gets, want at most %d", tc.name, n, tc.gets)
		}
		if diff := cmp.Diff(tc.blind, byReason(res)); diff != "" {
			t.Errorf("%s: blind spots (-want +got):\n%s", tc.name, diff)
		}
	}
}

// A large answer is read as well from an event stream, whose first reading
// is ended, never resumed.
func TestLargeStream(t *testing.T) {
	h := newHeavy(1, entries/5)
	h.stream = true
	if got := blind(through(t, h)); got != nil || h.resumed.Load() != 0 {
		t.Errorf("resumed %d times, blind spots %v", h.resumed.Load(), got)
	}
}

// Small objects are each asked for once.
func TestSmallOnce(t *testing.T) {
	h := newHeavy(100, 10)
	if got := blind(through(t, h)); got != nil || h.gets.Load() != 100 {
		t.Errorf("%d gets, blind spots %v", h.gets.Load(), got)
	}
}

// weighed counts the bytes read of each response, at most 32 KiB at a time:
// what one read takes past a limit does not depend on the network's buffers.
type weighed struct {
	mu     sync.Mutex
	bodies []*weighedBody
}

type weighedBody struct {
	io.ReadCloser
	read atomic.Int64
}

func (b *weighedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p[:min(len(p), 32<<10)])
	b.read.Add(int64(n))
	return n, err
}

func (w *weighed) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		b := &weighedBody{ReadCloser: res.Body}
		res.Body = b
		w.mu.Lock()
		w.bodies = append(w.bodies, b)
		w.mu.Unlock()
	}
	return res, err
}

// Answers read alone are not read past what is left of the 64 MiB, and one
// the client refuses for its size was read all the same: it counts, so that a
// scope of such objects ends too.
func TestReadAlone(t *testing.T) {
	const (
		budget = 64 << 20
		// together is above what one of the calls that run at once reads, and
		// slack what one read may take past a limit.
		together, slack = 1 << 20, 1 << 18
	)
	for _, tc := range []struct {
		name               string
		entries, kept, all int
	}{
		// 58.6 MiB in eight answers, then what is left of the ninth.
		{"answers the client reads", mostEntries, 8, 9},
		// 8 MiB of each, and the last is not read whole either.
		{"answers it refuses", 2 * entries, 0, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const objects = 20
			w := &weighed{}
			want := map[v1alpha1.PeakBlindSpotReason]int{v1alpha1.PeakBlindAnswerCut: objects - tc.kept}
			if diff := cmp.Diff(want, byReason(over(t, newHeavy(objects, tc.entries), w))); diff != "" {
				t.Errorf("blind spots (-want +got):\n%s", diff)
			}
			alone, sum := 0, int64(0)
			for _, b := range w.bodies {
				if n := b.read.Load(); n > together {
					alone, sum = alone+1, sum+n
				}
			}
			if alone != tc.all || sum > budget+slack || sum < budget-slack {
				t.Errorf("%d answers read alone, %d bytes; want %d, and %d bytes", alone, sum, tc.all, budget)
			}
		})
	}
}

type refusing struct{}

func (refusing) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("not this client")
}

// An endpoint's own HTTP client, a remote cluster's certificate, is the
// one used.
func TestEndpointClient(t *testing.T) {
	in := serve(t, workload("api", requested), nothing, list, get)
	in.Clusters[0].Endpoint.HTTP = &http.Client{Timeout: 10 * time.Second}
	// The operator's own may be none.
	for _, own := range []*http.Client{{Transport: refusing{}}, nil} {
		got, err := collect.Collect(t.Context(), &mcp.Client{HTTP: own}, in)
		if err != nil {
			t.Fatal(err)
		}
		expect(t, "findings", findings(got), []string{noPDB})
	}
}
