// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build guardcorpus

package collect_test

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// tsdb is what a Prometheus scraped once a minute would hold: samples by
// time, sent by remote write, the one way in that carries staleness markers.
type tsdb struct{ at map[int64][]sample }

type sample struct {
	labels map[string]string
	value  float64
}

// stale is the value that ends a series the target no longer exposes
// (Prometheus, model/value.StaleNaN).
var stale = math.Float64frombits(0x7ff0000000000002)

const scrape = time.Minute

// series is one series scraped from from to to, both included. When it ends
// it is marked stale, as a scraped one is, unless the exporter writes its
// own timestamps, as cAdvisor does.
func (d *tsdb) series(name string, labels map[string]string, from, to time.Time, value func(time.Time) float64) {
	if from.After(to) {
		return
	}
	all := map[string]string{"__name__": name}
	maps.Copy(all, labels)
	for t := from; !t.After(to); t = t.Add(scrape) {
		d.at[t.UnixMilli()] = append(d.at[t.UnixMilli()], sample{all, value(t)})
	}
	if end := to.Add(scrape); !strings.HasPrefix(name, "container_") {
		d.at[end.UnixMilli()] = append(d.at[end.UnixMilli()], sample{all, stale})
	}
}

func constant(v float64) func(time.Time) float64 { return func(time.Time) float64 { return v } }

// field writes a protobuf field of bytes.
func field(b *bytes.Buffer, n int, content []byte) {
	b.Write(binary.AppendUvarint(nil, uint64(n)<<3|2)) //nolint:gosec // a field number
	b.Write(binary.AppendUvarint(nil, uint64(len(content))))
	b.Write(content)
}

// writeRequest is a remote write 1.0 request in snappy's block format, as
// literals only.
func writeRequest(ms int64, samples []sample) []byte {
	var req bytes.Buffer
	for _, s := range samples {
		var series bytes.Buffer
		names := make([]string, 0, len(s.labels))
		for k := range s.labels {
			names = append(names, k)
		}
		slices.Sort(names)
		for _, k := range names {
			var label bytes.Buffer
			field(&label, 1, []byte(k))
			field(&label, 2, []byte(s.labels[k]))
			field(&series, 1, label.Bytes())
		}
		point := binary.LittleEndian.AppendUint64([]byte{1<<3 | 1}, math.Float64bits(s.value))
		point = binary.AppendUvarint(append(point, 2<<3), uint64(ms)) //nolint:gosec // after 1970
		field(&series, 2, point)
		field(&req, 1, series.Bytes())
	}
	out := binary.AppendUvarint(nil, uint64(req.Len())) //nolint:gosec // a length
	for chunk := range slices.Chunk(req.Bytes(), 1<<16) {
		out = append(out, 61<<2)
		out = binary.LittleEndian.AppendUint16(out, uint16(len(chunk)-1)) //nolint:gosec // at most 65,535
		out = append(out, chunk...)
	}
	return out
}

func (d *tsdb) send(t *testing.T, url string) {
	t.Helper()
	times := make([]int64, 0, len(d.at))
	for ms := range d.at {
		times = append(times, ms)
	}
	slices.Sort(times)
	for _, ms := range times {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/api/v1/write", bytes.NewReader(writeRequest(ms, d.at[ms])))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-protobuf")
		req.Header.Set("Content-Encoding", "snappy")
		req.Header.Set("X-Prometheus-Remote-Write-Version", "0.1.0")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode/100 != 2 {
			t.Fatalf("remote write at %d: %s: %s", ms, res.Status, body)
		}
	}
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput() //nolint:gosec // the test's own containers
	if err != nil {
		t.Fatalf("docker %s: %v: %s", args[0], err, out)
	}
	return strings.TrimSpace(string(out))
}

// startContainer runs an image until the test ends and returns where its port
// answers on this machine, once it does at ready.
func startContainer(t *testing.T, port, ready string, args ...string) string {
	t.Helper()
	id := docker(t, append([]string{"run", "-d", "-p", "127.0.0.1::" + port}, args...)...)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", id).Run() }) //nolint:gosec // as above
	url := "http://" + docker(t, "port", id, port+"/tcp")
	for range 100 {
		res, err := http.Get(url + ready) //nolint:gosec,noctx // the test's own container
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return url
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("%s never answered on %s: %s", args, ready, docker(t, "logs", id))
	return ""
}

// ask sends a query of the catalog as the operator does: its own client,
// the endpoint of a Coach whose scope is the namespace, the pinned add-on.
type ask func(t *testing.T, id collect.QueryID, ns string, window time.Duration, at time.Time) mcp.Result

// startMetrics loads the samples in the Prometheus of the pinned chart and
// puts the pinned add-on in front of it. The chart pins its image by its
// own version, so versions.env names none: PROMETHEUS_IMAGE does.
func startMetrics(t *testing.T, d *tsdb) ask {
	t.Helper()
	image := os.Getenv("PROMETHEUS_IMAGE")
	if image == "" {
		t.Fatal("PROMETHEUS_IMAGE is not set: the image of the chart PROMETHEUS_CHART_VERSION pins")
	}
	versions, err := os.ReadFile("../../../hack/versions.env")
	if err != nil {
		t.Fatal(err)
	}
	addon := regexp.MustCompile(`(?m)^MCP_PROMETHEUS_IMAGE=(\S+)$`).FindSubmatch(versions)
	if addon == nil {
		t.Fatal("MCP_PROMETHEUS_IMAGE is not in hack/versions.env")
	}
	network := docker(t, "network", "create", fmt.Sprintf("coach-queries-%d", time.Now().UnixNano()))
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", network).Run() }) //nolint:gosec // as above
	prometheus := startContainer(t, "9090", "/-/ready", "--network", network, "--network-alias", "prometheus", image,
		"--config.file=/etc/prometheus/prometheus.yml", "--storage.tsdb.path=/prometheus", "--storage.tsdb.retention.time=10y",
		// One block for all the samples: a head written this fast would be cut
		// under the next ones.
		"--storage.tsdb.min-block-duration=30d", "--storage.tsdb.max-block-duration=30d", "--web.enable-remote-write-receiver")
	d.send(t, prometheus)
	server := startContainer(t, "8080", "/readyz", "--network", network, "-e", "PROMETHEUS_URL=http://prometheus:9090", string(addon[1]),
		"serve", "--transport=streamable-http", "--http-addr=:8080", "--http-endpoint=/mcp", "--tenancy-mode=none")
	client := &mcp.Client{HTTP: &http.Client{Timeout: 60 * time.Second}}
	return func(t *testing.T, id collect.QueryID, ns string, window time.Duration, at time.Time) mcp.Result {
		t.Helper()
		ep := metricsEndpoint(scopeRule(t, cmp.Or(ns, shop)))
		ep.URL = server + "/mcp"
		args, err := collect.QueryArgs(id, ns, window, at)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Call(t.Context(), ep, collect.QueryTool, args)
		if err != nil {
			t.Fatalf("%s on %q: %v", id, ns, err)
		}
		return res
	}
}

// row is one row of an answer, as the add-on writes a vector: a series that
// keeps its name has it before the braces, or alone without other labels.
var row = regexp.MustCompile(`(?m)^(?:Result: )?([a-z_]*)(?:\{(.*)\})? => (\S+) @\[\d+\]$`)

// rows are an answer's values by their labels, in short: no name of a label,
// nor what every row of the namespace shares.
func rows(t *testing.T, text string) map[string]float64 {
	t.Helper()
	out := map[string]float64{}
	for _, m := range row.FindAllStringSubmatch(text, -1) {
		var key []string
		if m[1] != "" {
			key = append(key, strings.TrimPrefix(m[1], "cluster_autoscaler_"))
		}
		for _, l := range regexp.MustCompile(`(\w+)="([^"]*)"`).FindAllStringSubmatch(m[2], -1) {
			if l[1] != labelNamespace && l[1] != jobName {
				key = append(key, l[2])
			}
		}
		v, err := strconv.ParseFloat(m[3], 64)
		if err != nil {
			t.Fatal(err)
		}
		out[strings.Join(key, " ")] = v
	}
	if n := strings.Count(text, " => "); n != len(out) {
		t.Errorf("%d rows of %d read: %.300s", len(out), n, text)
	}
	return out
}

// shown is what the queries give on the objects one, two, or one and then
// another kube-state-metrics show: the same.
const shown = `
Q-CPU: Deployment api = 0.5
Q-CPUC: app Deployment api = 0.5
Q-MEM: app Deployment api = 104857600
Q-REP: Deployment api = 1
Q-REP: StatefulSet db = 1
Q-THR: app Deployment api = 0
Q-OOM: app Deployment api = 1
Q-REQ: app Deployment cpu api = 0.25
Q-REQ: app Deployment memory api = 268435456
Q-LIM: app Deployment cpu api = 1
Q-LIM: app Deployment memory api = 536870912
Q-QUO: pods team = 0.9`

// measured is what each query gives on the samples of dataset, worked out by
// hand: a query, a row as rows names it, its value; or no row at all.
var measured = map[string]string{
	// web's four pods of the rollout, 2 x 0.5 + 2 x 0.8: the row of the pod
	// itself, at 9 cores, is in none. api's memory is the one before it was
	// killed. The quotas of zero, used or not, are not numbers.
	shop: `
Q-CPU: Deployment web = 2.6
Q-CPU: Deployment api = 0.5
Q-CPU: StatefulSet db = 0.6
Q-CPUC: app Deployment web = 0.8
Q-CPUC: app Deployment api = 0.4
Q-CPUC: proxy Deployment api = 0.1
Q-CPUC: db StatefulSet db = 0.2
Q-MEM: app Deployment web = 314572800
Q-MEM: app Deployment api = 419430400
Q-MEM: proxy Deployment api = 52428800
Q-MEM: db StatefulSet db = 1073741824
Q-REP: Deployment web = 4
Q-REP: Deployment api = 1
Q-REP: Deployment blank = 1
Q-REP: StatefulSet db = 3
Q-THR: app Deployment web = 0
Q-THR: app Deployment api = 0
Q-THR: db StatefulSet db = 0.4
Q-OOM: app Deployment web = 0
Q-OOM: app Deployment api = 1
Q-OOM: proxy Deployment api = 0
Q-OOM: app Deployment blank = 0
Q-OOM: db StatefulSet db = 0
Q-REQ: app Deployment cpu web = 0.75
Q-REQ: app Deployment memory web = 268435456
Q-REQ: app Deployment cpu api = 0.25
Q-REQ: app Deployment memory api = 268435456
Q-REQ: proxy Deployment cpu api = 0.1
Q-REQ: proxy Deployment memory api = 268435456
Q-REQ: app Deployment cpu blank = 0.1
Q-REQ: app Deployment memory blank = 268435456
Q-REQ: db StatefulSet cpu db = 1
Q-REQ: db StatefulSet memory db = 268435456
Q-LIM: app Deployment cpu web = 1
Q-LIM: app Deployment memory web = 536870912
Q-LIM: app Deployment cpu api = 0.5
Q-LIM: app Deployment memory api = 536870912
Q-LIM: db StatefulSet cpu db = 2
Q-LIM: db StatefulSet memory db = 536870912
Q-HPA: web = 7
Q-QUO: requests.cpu team = 0.95
Q-QUO: limits.cpu team = +Inf
Q-QUO: pods team = NaN
Q-PEND: StatefulSet db = 7`,
	nsTwin: shown + `
Q-HPA: api = 8
Q-PEND: StatefulSet db = 8`,
	nsPair: shown + `
Q-HPA: api = 8
Q-PEND: StatefulSet db = 8`,
	// No instance saw the fifth of the eight minutes, nor the restart in it.
	nsHeir: shown + `
Q-HPA: api = 7
Q-PEND: StatefulSet db = 7`,
	nsTwice: `
Q-CPU: Deployment api = 0.5
Q-CPUC: app Deployment api = 0.5
Q-MEM: app Deployment api = 104857600
Q-THR: app Deployment api = 0.2`,
	// Not older, before, start nor wrong, nor swap, whose pod killed for its
	// memory is another one than the pod that restarted. Why untold restarted
	// is not known, and whether mute did.
	nsKills: `
Q-OOM: app Deployment first = 1
Q-OOM: app Deployment last = 1
Q-OOM: app Deployment again = 1
Q-OOM: app Deployment mixed = 1
Q-OOM: app Deployment told = 1
Q-OOM: db StatefulSet db = 1
Q-OOM: app Deployment untold = 0.5
Q-OOM: app Deployment older = 0
Q-OOM: app Deployment before = 0
Q-OOM: app Deployment start = 0
Q-OOM: app Deployment wrong = 0
Q-OOM: db StatefulSet swap = 0`,
	// A quarter of the window reads as the whole of it.
	nsLate: `
Q-CPU: Deployment api = 0.5
Q-REP: Deployment api = 1
Q-DATA:  = 62`,
	nsEmpty: `
Q-CPU: none
Q-REP: none
Q-DATA: none`,
	// Two instances show node-c and the api of nsPair, on node-a. The
	// finished Job's 3 cores are not on node-a, and node-b has the 0.5, 0.3
	// and 0.25 cores of mesh, 256 MiB each, without its init container. No
	// ghost is in a row.
	"": `
Q-NALLOC: node-a cpu = 4
Q-NALLOC: node-a memory = 17179869184
Q-NALLOC: node-a pods = 110
Q-NALLOC: node-b cpu = 8
Q-NALLOC: node-b memory = 17179869184
Q-NALLOC: node-b pods = 110
Q-NALLOC: node-c cpu = 4
Q-NREQ: node-a cpu = 11.95
Q-NREQ: node-a memory = 283736276992
Q-NREQ: node-b cpu = 5.55
Q-NREQ: node-b memory = 2147483648
Q-NPODS: false node-a = 8
Q-NPODS: true node-a = 1
Q-NPODS: false node-b = 7
Q-NTAINT: node-a = 0
Q-NTAINT: node-b = 1
Q-NTAINT: node-c = 1
Q-NTAINT: node-d = 1
Q-NCIDR: node-a 10.42.0.0/24 = 1
Q-NCIDR: node-b = 1
Q-NCIDR: node-c fd00:0:0:1::/64 = 1
Q-CAS: cpu_limits_cores minimum = 0
Q-CAS: cpu_limits_cores maximum = 320000
Q-CAS: cluster_cpu_current_cores = 16
Q-CAS: memory_limits_bytes minimum = 0
Q-CAS: memory_limits_bytes maximum = 6.4e15
Q-CAS: cluster_memory_current_bytes = 51539607552
Q-CAS: max_nodes_count = 10
Q-CAS: nodes_count ready = 3
Q-CAS: nodes_count unready = 0
Q-CAS: node_group_max_count pool-1 = 10
Q-CAS: node_group_target_count pool-1 = 3`,
}

// table reads one of measured's.
func table(t *testing.T, text string) map[collect.QueryID]map[string]float64 {
	t.Helper()
	out := map[collect.QueryID]map[string]float64{}
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		id, rest, _ := strings.Cut(line, ": ")
		q := collect.QueryID(id)
		if out[q] == nil {
			out[q] = map[string]float64{}
		}
		if rest == "none" {
			continue
		}
		key, value, _ := strings.Cut(rest, " = ")
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			t.Fatal(err)
		}
		out[q][key] = v
	}
	return out
}

// TestCoachQueriesOnPrometheus runs the catalog through the pinned add-on on
// a real Prometheus and checks the numbers (make guard-corpus; needs
// Docker), then the answers the parser's tests read, which -update records.
func TestCoachQueriesOnPrometheus(t *testing.T) {
	send := startMetrics(t, dataset())
	near := cmpopts.EquateApprox(0, 1e-9)
	for ns, text := range measured {
		for id, want := range table(t, text) {
			res := send(t, id, ns, 2*time.Hour, windowEnd)
			if diff := gocmp.Diff(want, rows(t, res.Text), near, cmpopts.EquateNaNs()); res.IsError || diff != "" {
				t.Errorf("%s on %q (-want +got):\n%s", id, ns, diff)
			}
		}
	}

	// Other windows: the hour before, which holds what ended as the first one
	// opens; seven days, at the other resolution; and one minute, two after a
	// restart, where the rate is that of both containers: 2 minutes of 5 of
	// the ended one, and half a scrape more, and 2 of the next.
	killed := func(untold string, names ...string) string {
		out := "Q-OOM: app Deployment untold = " + untold
		for _, name := range []string{"app Deployment first", "app Deployment last", "app Deployment again", "app Deployment mixed", "app Deployment told",
			"app Deployment older", "app Deployment before", "app Deployment start", "app Deployment wrong", "db StatefulSet db", "db StatefulSet swap"} {
			value := "0"
			if slices.Contains(names, name[strings.LastIndex(name, " ")+1:]) {
				value = "1"
			}
			out += "\nQ-OOM: " + name + " = " + value
		}
		return out
	}
	for _, tc := range []struct {
		ns, want string
		window   time.Duration
		at       time.Time
	}{
		{nsKills, killed("0", "swap", "older", "before", "start", "again"), time.Hour, windowStart},
		{nsKills, killed("0.5", "swap", "older", "before", "start", "again", "first", "last", "mixed", "told", "db"), 7 * 24 * time.Hour, windowEnd},
		{nsPair, "Q-CPU: Deployment api = 0.45", time.Minute, minute(62)},
	} {
		for id, want := range table(t, tc.want) {
			res := send(t, id, tc.ns, tc.window, tc.at)
			if diff := gocmp.Diff(want, rows(t, res.Text), near); diff != "" {
				t.Errorf("%s on %s over %s (-want +got):\n%s", id, tc.ns, tc.window, diff)
			}
		}
	}

	// Past the limit nothing says that rows are missing; past the add-on's
	// own bound, a notice does.
	many := send(t, collect.QueryMemory, nsMany, 2*time.Hour, windowEnd)
	if n := len(rows(t, many.Text)); n != 500 || many.IsError || strings.Contains(many.Text, "TRUNCATED") || strings.Contains(strings.ToLower(many.Text), "warning") {
		t.Errorf("600 containers: %d rows, error %t", n, many.IsError)
	}
	long := send(t, collect.QueryMemory, nsLong, 2*time.Hour, windowEnd)
	if !strings.Contains(long.Text, "\n\n⚠️  RESULT TRUNCATED") || long.IsError {
		t.Errorf("a long answer: %.200s", long.Text[max(0, len(long.Text)-900):])
	}

	_, end, _ := strings.Cut(long.Text, "\n\n")
	recorded := map[string]string{"long's end": "\n\n" + end}
	for _, ns := range []string{shop, nsTwin, nsPair, nsHeir, nsLate, nsEmpty} {
		for _, id := range catalog {
			if !clusterWide(id) {
				recorded[ns+" "+string(id)] = sortedRows(send(t, id, ns, 2*time.Hour, windowEnd).Text)
			}
		}
	}
	raw, err := yaml.Marshal(recorded)
	if err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "mcp-prometheus-0.17.0/answers.yaml", raw)
}

// sortedRows puts an answer's rows in order: Prometheus gives them in none.
func sortedRows(text string) string {
	head, body, _ := strings.Cut(text, "\nResult: ")
	lines := strings.Split(body, "\n")
	slices.Sort(lines)
	return head + "\nResult: " + strings.Join(lines, "\n")
}
