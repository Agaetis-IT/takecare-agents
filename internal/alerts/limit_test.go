// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package alerts

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

func TestLimiterBurstAndRefill(t *testing.T) {
	l := &Limiter{Burst: 3, Refill: time.Minute, MaxBuckets: 8}
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	for i := range 3 {
		if ok, _ := l.Take("a", t0); !ok {
			t.Fatalf("take %d within the burst refused", i)
		}
	}
	ok, wait := l.Take("a", t0)
	if ok || wait != time.Minute {
		t.Fatalf("past the burst: ok %v, wait %v, want refused and 1m", ok, wait)
	}
	if ok, wait := l.Take("a", t0.Add(20*time.Second)); ok || wait != 40*time.Second {
		t.Errorf("a third of a refill later: ok %v, wait %v, want refused and 40s", ok, wait)
	}
	if ok, _ := l.Take("a", t0.Add(time.Minute)); !ok {
		t.Error("one refill later: refused")
	}
	if ok, _ := l.Take("a", t0.Add(time.Minute)); ok {
		t.Error("one refill earns one token, not two")
	}
	// Idle long enough, the bucket is full again, never more.
	for i := range 3 {
		if ok, _ := l.Take("a", t0.Add(time.Hour)); !ok {
			t.Fatalf("after an hour, take %d refused", i)
		}
	}
	if ok, _ := l.Take("a", t0.Add(time.Hour)); ok {
		t.Error("an idle hour earned more than the burst")
	}
}

func TestLimiterClustersAreApart(t *testing.T) {
	l := &Limiter{Burst: 2, Refill: time.Minute, MaxBuckets: 8}
	t0 := time.Now()
	for range 5 {
		l.Take("noisy", t0)
	}
	for i := range 2 {
		if ok, _ := l.Take("quiet", t0); !ok {
			t.Fatalf("quiet cluster, take %d refused after another spent its tokens", i)
		}
	}
}

func TestLimiterGive(t *testing.T) {
	l := &Limiter{Burst: 1, Refill: time.Hour, MaxBuckets: 8}
	t0 := time.Now()
	l.Take("a", t0)
	l.Give("a", t0)
	if ok, _ := l.Take("a", t0); !ok {
		t.Error("a token given back cannot be taken")
	}
	l.Give("a", t0)
	l.Give("a", t0)
	l.Take("a", t0)
	if ok, _ := l.Take("a", t0); ok {
		t.Error("giving back filled the bucket past its burst")
	}
}

func TestLimiterMemoryIsBounded(t *testing.T) {
	l := &Limiter{Burst: 1, Refill: time.Hour, MaxBuckets: 4}
	t0 := time.Now()
	// Four busy clusters fill the map; a fifth finds no idle bucket to
	// drop and shares the overflow bucket with every later one.
	for i := range 4 {
		l.Take(fmt.Sprint("busy-", i), t0)
	}
	if ok, _ := l.Take("fifth", t0); !ok {
		t.Fatal("the overflow bucket refused its first token")
	}
	if ok, _ := l.Take("sixth", t0); ok {
		t.Error("the sixth cluster did not share the overflow bucket")
	}
	if n := l.Len(); n != 4 {
		t.Errorf("%d buckets held, want 4", n)
	}
	// Once a busy cluster's bucket is full again, a new cluster takes
	// its place; the busy ones that still wait keep theirs.
	l2 := &Limiter{Burst: 1, Refill: time.Minute, MaxBuckets: 2}
	l2.Take("old", t0)
	l2.Take("recent", t0.Add(30*time.Second))
	if ok, _ := l2.Take("new", t0.Add(time.Minute)); !ok {
		t.Error("a new cluster could not replace an idle bucket")
	}
	if ok, _ := l2.Take("recent", t0.Add(time.Minute)); ok {
		t.Error("the waiting cluster's bucket was dropped and refilled")
	}
	if n := l2.Len(); n != 2 {
		t.Errorf("%d buckets held, want 2", n)
	}
}

// distinct is n firing alerts on n workloads: n incidents.
func distinct(prefix string, n int, at time.Time) []Alert {
	out := make([]Alert, 0, n)
	for i := range n {
		out = append(out, alert(alertNotReady, fmt.Sprintf("%s%014x", prefix, i), fmt.Sprintf("worker%c", 'a'+i), at, nil))
	}
	return out
}

func TestIntakeLimitPerCluster(t *testing.T) {
	f := start(t)
	f.clusterConnector(east, "east-alerts", eastToken)
	d := &v1alpha1.TakeCareDoc{Name: east, Namespace: ns}
	d.Spec.Scope.Namespaces = []v1alpha1.Namespace{appNS}
	d.Spec.Connectors.Cluster = []string{east}
	if err := f.c.Create(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Minute).Truncate(time.Second)

	resp := f.postResponse(token, distinct("aa", DefaultBurst+2, at)...)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" {
		t.Fatalf("past the burst: %d, Retry-After %q, want 429 and 60", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	if n := len(f.investigations()); n != DefaultBurst {
		t.Fatalf("%d investigations, want the burst %d", n, DefaultBurst)
	}
	if got := f.ignored(ReasonRateLimited); got != 2 {
		t.Errorf("rate_limited counted %v, want 2", got)
	}

	// The same alerts again cost nothing: they are duplicates, the
	// limited ones still limited.
	resp = f.postResponse(token, distinct("aa", DefaultBurst, at)...)
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("duplicates while limited: %d, want 202", resp.StatusCode)
	}

	// Another cluster keeps its own tokens.
	before := len(f.investigations())
	if code := f.post(eastToken, distinct("bb", 1, at)...); code != http.StatusAccepted || len(f.investigations()) != before+1 {
		t.Errorf("another cluster while the first is limited: %d, want 202 and one investigation", code)
	}

	// A minute later, one more.
	f.now = f.now.Add(time.Minute)
	if code := f.post(token, distinct("cc", 1, at)...); code != http.StatusAccepted {
		t.Errorf("after one refill: %d, want 202", code)
	}
}

func TestIntakeCapPerWebhook(t *testing.T) {
	f := start(t)
	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	// One incident's alerts fold whatever their number, so the cap, not
	// the limit, is what stops them.
	many := make([]Alert, 0, MaxAlertsPerWebhook+5)
	for i := range MaxAlertsPerWebhook + 5 {
		many = append(many, alert(alertNotReady, fmt.Sprintf("dd%014x", i), "workera", at, nil))
	}
	if code := f.post(token, many...); code != http.StatusAccepted {
		t.Fatalf("one incident's storm: %d, want 202", code)
	}
	if got := f.ignored(ReasonOverCap); got != 5 {
		t.Errorf("over_cap counted %v, want 5", got)
	}
	if n := len(f.investigations()); n != 1 {
		t.Errorf("%d investigations, want 1", n)
	}

	// A resolved alert past the cap still stamps its investigation:
	// Alertmanager sorts a group's alerts, so a dropped resolution would
	// be dropped again at every notification.
	resolved := many[0]
	resolved.Status = "resolved"
	if code := f.post(token, append(many, resolved)...); code != http.StatusAccepted {
		t.Fatalf("a resolution past the cap: %d, want 202", code)
	}
	if got := f.ignored(ReasonOverCap); got != 10 {
		t.Errorf("over_cap counted %v, want 10: the resolved alert is not one", got)
	}
	var inv v1alpha1.TakeCareInvestigation
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: InvestigationName("doc", many[0].Fingerprint, at)}, &inv); err != nil {
		t.Fatal(err)
	}
	if inv.Status.ResolvedAt == nil {
		t.Error("a resolved alert past the cap did not stamp resolvedAt")
	}
}
