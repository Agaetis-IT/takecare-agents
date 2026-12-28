// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"k8s.io/client-go/rest"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
)

// The demo's Ranger on the training cluster (spec 13 §13.6.5): what it
// holds, and what it masked, refused or limited since the incident.

// RangerView is what training ranger reads.
type RangerView interface {
	Demo(ctx context.Context) (*v1alpha1.TakeCareDemo, error)
	Ranger(ctx context.Context) (*v1alpha1.TakeCareRanger, error)
	// Counts reads the Ranger's counts since a time on the demo's
	// Prometheus.
	Counts(ctx context.Context, since time.Time) (*RangerCounts, error)
}

// RangerAlerts are the kinds of takecare_ranger_alerts_total (spec 09 §5).
var RangerAlerts = []string{"masked", "rejected", "rate-limited"}

// RangerCounts are the Ranger's counts by kind, each of RangerAlerts there.
type RangerCounts struct {
	ByKind map[string]int64
	// From is set when the counts are since the start of the operator,
	// which keeps them, rather than since the time asked: it started
	// later, or Prometheus holds nothing it read of it then.
	From *time.Time
}

// Ranged is the demo's Ranger and its counts.
type Ranged struct {
	Ranger *v1alpha1.TakeCareRanger
	// Since is the incident's start, or the demo's creation when none ran.
	Since    time.Time
	Incident bool
	// Counts is nil when Prometheus could not be read, Unread saying why.
	Counts *RangerCounts
	Unread error
}

const (
	rangerObject = "/apis/takecare.agaetis.fr/v1alpha1/takecarerangers/main"
	// prometheusQuery is the query path of the demo's Prometheus
	// (values-demo.yaml) through the API server's service proxy.
	prometheusQuery = "/api/v1/namespaces/" + Namespace + "/services/http:prometheus-server:80/proxy/api/v1/query"
)

type kubeRanger struct{ rc rest.Interface }

// NewRangerView opens the training cluster the guard proved, to read the
// Ranger, the demo and the demo's Prometheus only.
func NewRangerView(cluster *Cluster) (RangerView, error) {
	rc, err := cluster.restClient(rangerOnly)
	if err != nil {
		return nil, err
	}
	return kubeRanger{rc}, nil
}

// rangerOnly refuses, before it leaves the process, any request but a GET
// of the Ranger, of the demo or of the Prometheus query path.
func rangerOnly(host string) func(http.RoundTripper) http.RoundTripper {
	return fence(host, "takecare training only reads its own cluster's Ranger and its counts here", func(req *http.Request) bool {
		return req.Method == http.MethodGet && slices.Contains([]string{demoObject, rangerObject, prometheusQuery}, req.URL.Path)
	})
}

func (k kubeRanger) read(ctx context.Context, path string, into any) error {
	raw, err := k.rc.Get().AbsPath(path).Do(ctx).Raw()
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

func (k kubeRanger) Demo(ctx context.Context) (*v1alpha1.TakeCareDemo, error) {
	var d v1alpha1.TakeCareDemo
	if err := k.read(ctx, demoObject, &d); err != nil {
		return nil, fmt.Errorf("read the TakeCareDemo: %w", err)
	}
	return &d, nil
}

func (k kubeRanger) Ranger(ctx context.Context) (*v1alpha1.TakeCareRanger, error) {
	var r v1alpha1.TakeCareRanger
	if err := k.read(ctx, rangerObject, &r); err != nil {
		return nil, fmt.Errorf("read the demo's Ranger: %w", err)
	}
	return &r, nil
}

// The names of what countsQuery joins, in the label "read" it adds.
const (
	readNow   = "now"
	readThen  = "then"
	startNow  = "start"
	startThen = "start-then"
)

// countsQuery reads, in one query, the counts and the operator's start,
// now and at since.
func countsQuery(since time.Time) string {
	at := strconv.FormatInt(since.Unix(), 10)
	as := func(name, expr string) string { return `label_replace(` + expr + `, "read", "` + name + `", "", "")` }
	const (
		alerts = `max by (kind, pod) (takecare_ranger_alerts_total`
		starts = `max by (pod) (process_start_time_seconds{job="takecare-operator"}`
	)
	return as(readNow, alerts+`)`) + ` or ` + as(readThen, alerts+` @ `+at+`)`) + ` or ` +
		as(startNow, starts+`)`) + ` or ` + as(startThen, starts+` @ `+at+`)`)
}

func (k kubeRanger) Counts(ctx context.Context, since time.Time) (*RangerCounts, error) {
	raw, err := k.rc.Get().AbsPath(prometheusQuery).Param("query", countsQuery(since)).Do(ctx).Raw()
	if err != nil {
		return nil, fmt.Errorf("query the demo's Prometheus: %w", err)
	}
	return parseCounts(raw, since)
}

// parseCounts reads the answer to countsQuery. What it cannot tell from
// the answer is an error, never a zero.
func parseCounts(raw []byte, since time.Time) (*RangerCounts, error) {
	var answer struct {
		Status string `json:"status"`
		Data   struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Metric map[string]string `json:"metric"`
				Value  [2]any            `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Status != "success" || answer.Data.ResultType != "vector" {
		return nil, errors.New("the demo's Prometheus gave no result")
	}
	type series struct{ kind, pod string }
	values := map[string]map[series]float64{}
	for _, r := range answer.Data.Result {
		s, _ := r.Value[1].(string)
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, fmt.Errorf("the demo's Prometheus gave a value that is no count: %s", kubeview.Line(s))
		}
		read := r.Metric["read"]
		if values[read] == nil {
			values[read] = map[series]float64{}
		}
		values[read][series{r.Metric["kind"], r.Metric["pod"]}] = v
	}
	if len(values[startNow]) == 0 {
		return nil, errors.New("the demo's Prometheus does not read the operator, which keeps the counts")
	}
	out := &RangerCounts{ByKind: map[string]int64{}}
	for op, start := range values[startNow] {
		// The process that keeps the counts began them at zero when it
		// started. One Prometheus read at since is subtracted what it had
		// then; another, younger than since or whose reading then is not
		// held, is counted whole, and that is said.
		_, held := values[startThen][op]
		whole := start > float64(since.Unix()) || !held
		if whole {
			if at := time.Unix(int64(start), 0); out.From == nil || at.Before(*out.From) {
				out.From = &at
			}
		}
		for _, kind := range RangerAlerts {
			s := series{kind, op.pod}
			n := values[readNow][s]
			if !whole {
				n -= values[readThen][s]
			}
			if n < 0 {
				return nil, fmt.Errorf("the demo's Prometheus gave fewer %s requests now than at %s", kind, since.UTC().Format(time.RFC3339))
			}
			out.ByKind[kind] += int64(math.Round(n))
		}
	}
	return out, nil
}

// Ranger reads the demo's Ranger and its counts since the incident. It
// only reads; a Prometheus that cannot be read leaves the rest.
func (t *Trainer) Ranger(ctx context.Context) (*Ranged, error) {
	c, err := t.Guard(ctx)
	if err != nil {
		return nil, err
	}
	v, err := t.NewRangerView(c)
	if err != nil {
		return nil, err
	}
	out := &Ranged{}
	if out.Ranger, err = v.Ranger(ctx); err != nil {
		return nil, err
	}
	d, err := v.Demo(ctx)
	if err != nil {
		return nil, err
	}
	out.Since = d.CreationTimestamp.Time
	if at := d.Status.IncidentStartedAt; at != nil {
		out.Since, out.Incident = at.Time, true
	}
	out.Counts, out.Unread = v.Counts(ctx, out.Since)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return out, nil
}
