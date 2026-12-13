// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	ns         = "takecare-system"
	token      = "intake-test-token"
	appNS      = "demo-apps"
	billingAPI = "billing-api"
	sevLabel   = "severity"
)

type fixture struct {
	t       *testing.T
	c       client.Client
	cfg     *rest.Config
	srv     *httptest.Server
	metrics *Metrics
	now     time.Time
	// entities resolves an alert by name to a Map entry; absent is a miss.
	entities map[string]v1alpha1.EntityKey
}

// Resolve implements Resolver over f.entities.
func (f *fixture) Resolve(_ context.Context, a v1alpha1.AlertRecord) (v1alpha1.EntityKey, string) {
	if k, ok := f.entities[a.Name]; ok {
		return k, ResolvedHit
	}
	return "", ResolvedMiss
}

func start(t *testing.T) *fixture {
	t.Helper()
	cfg := testenv.Start(t)
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, obj := range []client.Object{
		&corev1.Namespace{Name: ns},
		&corev1.Secret{Name: TokenSecretName, Namespace: ns, StringData: map[string]string{TokenSecretKey: token}},
		&v1alpha1.TakeCareDoc{
			Name: "doc", Namespace: ns,
			Spec: v1alpha1.TakeCareDocSpec{
				RoleCommonSpec: v1alpha1.RoleCommonSpec{Level: v1alpha1.LevelPractitioner, Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{appNS}}},
				Alerts:         v1alpha1.AlertsSpec{Matchers: []v1alpha1.AlertMatcher{{Name: sevLabel, Value: "critical"}}},
			},
		},
	} {
		if err := c.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	metrics, err := NewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, c: c, cfg: cfg, metrics: metrics, now: time.Now()}
	f.srv = httptest.NewServer(&Handler{Client: c, Namespace: ns, Metrics: metrics, Resolver: f, Now: func() time.Time { return f.now }})
	t.Cleanup(f.srv.Close)
	return f
}

func alert(name, fp, pod string, startsAt time.Time, extra map[string]string) Alert {
	labels := map[string]string{labelAlertName: name, labelNamespace: appNS, sevLabel: "critical", labelPod: pod, labelService: "notifications-worker"}
	maps.Copy(labels, extra)
	return Alert{Status: "firing", Labels: labels, Annotations: map[string]string{"description": "x"}, StartsAt: startsAt, Fingerprint: fp}
}

func (f *fixture) post(auth string, alerts ...Alert) int {
	f.t.Helper()
	return f.postResponse(auth, alerts...).StatusCode
}

// postResponse posts and returns the response, its body closed.
func (f *fixture) postResponse(auth string, alerts ...Alert) *http.Response {
	f.t.Helper()
	body, _ := json.Marshal(Payload{Version: "4", Status: "firing", Alerts: alerts})
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL, bytes.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // test server
	if err != nil {
		f.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

func (f *fixture) investigations() []v1alpha1.TakeCareInvestigation {
	var list v1alpha1.TakeCareInvestigationList
	if err := f.c.List(context.Background(), &list, client.InNamespace(ns)); err != nil {
		f.t.Fatal(err)
	}
	return list.Items
}

func (f *fixture) ignored(reason string) float64 {
	return testutil.ToFloat64(f.metrics.Ignored.WithLabelValues(reason))
}

func TestIntake(t *testing.T) {
	f := start(t)
	t0 := time.Now().Add(-time.Minute).Truncate(time.Second)
	crash := alert("PodCrashLooping", "3fa29c1b07e4d2aa", "notifications-worker-5c7b9d8f4-q8zrt", t0, nil)

	steps := []struct {
		name string
		run  func(*testing.T, *fixture, time.Time, Alert)
	}{
		{"a missing or wrong token gets 401 and creates nothing", intakeStep0},
		{"a malformed payload gets 400", intakeStep1},
		{"a firing alert in scope creates one investigation, 202", intakeStep2},
		{"the same alert sent again is one investigation", intakeStep3},
		{"the same fingerprint with a new startsAt within the cooldown is skipped and counted", intakeStep4},
		{"another alert of the same incident is folded into the first investigation", intakeStep5},
		{"another workload is another incident", intakeStep6},
		{"out of scope, not matched, not firing: nothing, counted", intakeStep7},
		{"a silent alert is recorded as silent", intakeStep8},
		{"a resolved alert stamps resolvedAt", intakeStep9},
		{"after the cooldown, the same incident opens a new investigation", intakeStep10},
		{"a suspended Doc takes nothing", intakeStep11},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) { s.run(t, f, t0, crash) })
	}
}

// intakeStep0: a missing or wrong token gets 401 and creates nothing.
func intakeStep0(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	if code := f.post("", crash); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
	if code := f.post("wrong", crash); code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", code)
	}
	if n := len(f.investigations()); n != 0 {
		t.Errorf("%d investigations created", n)
	}
}

// intakeStep1: a malformed payload gets 400.
func intakeStep1(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL, strings.NewReader("{not json"))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // test server
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status %d", resp.StatusCode)
	}
}

// intakeStep2: a firing alert in scope creates one investigation, 202.
func intakeStep2(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	if code := f.post(token, crash); code != http.StatusAccepted {
		t.Fatalf("status %d", code)
	}
	items := f.investigations()
	if len(items) != 1 {
		t.Fatalf("%d investigations", len(items))
	}
	inv := items[0]
	if inv.Name != InvestigationName("doc", crash.Fingerprint, t0) || inv.Spec.Alert.Workload != "notifications-worker" || inv.Spec.Alert.Source != v1alpha1.SourceAlertmanager || inv.Spec.Level != v1alpha1.LevelPractitioner {
		t.Errorf("investigation = %s, %+v", inv.Name, inv.Spec.Alert)
	}
	if inv.Labels[LabelIncident] != IncidentKey(v1alpha1.AlertRecord{Namespace: appNS, Workload: notifWorker}) || inv.Labels[v1alpha1.LabelFingerprint] != "3fa29c1b07e4d2aa" {
		t.Errorf("labels = %v", inv.Labels)
	}
}

// intakeStep3: the same alert sent again is one investigation.
func intakeStep3(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	f.post(token, crash)
	if n := len(f.investigations()); n != 1 || f.ignored(ReasonDuplicate) < 1 {
		t.Errorf("%d investigations, duplicates %v", n, f.ignored(ReasonDuplicate))
	}
}

// intakeStep4: the same fingerprint with a new startsAt within the cooldown is skipped and counted.
func intakeStep4(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	again := crash
	again.StartsAt = t0.Add(30 * time.Second)
	f.post(token, again)
	if n := len(f.investigations()); n != 1 || f.ignored(ReasonCooldown) != 1 {
		t.Errorf("%d investigations, cooldown %v", n, f.ignored(ReasonCooldown))
	}
}

// intakeStep5: another alert of the same incident is folded into the first investigation.
func intakeStep5(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	notReady := alert(alertNotReady, "aa11bb22cc33dd44", "notifications-worker-5c7b9d8f4-q8zrt", t0.Add(time.Minute), nil)
	f.post(token, notReady)
	items := f.investigations()
	if len(items) != 1 {
		t.Fatalf("%d investigations for one incident", len(items))
	}
	if a := items[0].Status.Alerts; len(a) != 1 || a[0].Name != alertNotReady || a[0].Fingerprint != "aa11bb22cc33dd44" {
		t.Errorf("status.alerts = %+v", a)
	}
	f.post(token, notReady)
	if a := f.investigations()[0].Status.Alerts; len(a) != 1 {
		t.Errorf("a folded alert sent again is folded once: %+v", a)
	}
}

// intakeStep6: another workload is another incident.
func intakeStep6(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	other := alert("HighErrorRate", "77ee88ff99aa00bb", "billing-api-6b5c4d3e2f-abcde", t0, map[string]string{labelService: billingAPI})
	f.post(token, other)
	if n := len(f.investigations()); n != 2 {
		t.Errorf("%d investigations, want 2", n)
	}
}

// intakeStep7: out of scope, not matched, not firing: nothing, counted.
func intakeStep7(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	before := len(f.investigations())
	outside := alert("HighErrorRate", "0102030405060708", "x-1", t0, map[string]string{labelNamespace: "kube-system"})
	warning := alert("HighLatencyP99", "1112131415161718", "y-1", t0, map[string]string{sevLabel: "warning"})
	f.post(token, outside, warning)
	if n := len(f.investigations()); n != before {
		t.Errorf("%d investigations created", n-before)
	}
	if f.ignored(ReasonOutOfScope) != 1 || f.ignored(ReasonNotMatched) != 1 {
		t.Errorf("out of scope %v, not matched %v", f.ignored(ReasonOutOfScope), f.ignored(ReasonNotMatched))
	}
}

// intakeStep8: a silent alert is recorded as silent.
func intakeStep8(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	silent := alert("HighErrorRate", "2122232425262728", "bench-1", t0, map[string]string{"takecare_silent": "true", labelDeployment: "bench-run-1"})
	f.post(token, silent)
	var inv v1alpha1.TakeCareInvestigation
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: InvestigationName("doc", silent.Fingerprint, t0)}, &inv); err != nil {
		t.Fatal(err)
	}
	if !inv.Spec.Silent {
		t.Error("takecare_silent=true must make the investigation silent")
	}
}

// intakeStep9: a resolved alert stamps resolvedAt.
func intakeStep9(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	resolved := crash
	resolved.Status = "resolved"
	f.post(token, resolved)
	var inv v1alpha1.TakeCareInvestigation
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: InvestigationName("doc", crash.Fingerprint, t0)}, &inv); err != nil {
		t.Fatal(err)
	}
	if inv.Status.ResolvedAt == nil {
		t.Error("resolvedAt not set")
	}
}

// intakeStep10: after the cooldown, the same incident opens a new investigation.
func intakeStep10(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	f.now = time.Now().Add(16 * time.Minute)
	later := alert("PodCrashLooping", "3fa29c1b07e4d2aa", "notifications-worker-5c7b9d8f4-q8zrt", t0.Add(16*time.Minute), nil)
	before := len(f.investigations())
	f.post(token, later)
	if n := len(f.investigations()); n != before+1 {
		t.Errorf("%d new investigations, want 1", n-before)
	}
}

// intakeStep11: a suspended Doc takes nothing.
func intakeStep11(t *testing.T, f *fixture, t0 time.Time, crash Alert) {
	t.Helper()
	var doc v1alpha1.TakeCareDoc
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "doc"}, &doc); err != nil {
		t.Fatal(err)
	}
	doc.Spec.Suspend = true
	if err := f.c.Update(context.Background(), &doc); err != nil {
		t.Fatal(err)
	}
	before := len(f.investigations())
	f.post(token, alert("HighErrorRate", fmt.Sprintf("%016x", 99), "z-1", t0, map[string]string{labelDeployment: "elsewhere"}))
	if n := len(f.investigations()); n != before || f.ignored(ReasonSuspended) != 1 {
		t.Errorf("suspended Doc: %d new, counted %v", n-before, f.ignored(ReasonSuspended))
	}
}

// Two alerts of one incident in the same webhook (Alertmanager groups them)
// give one investigation: the second must not miss the record the first
// just created.
func TestOneWebhookOneIncident(t *testing.T) {
	f := start(t)
	t0 := time.Now().Add(-time.Minute).Truncate(time.Second)
	pod := "notifications-worker-5c7b9d8f4-q8zrt"
	if code := f.post(token, alert("PodCrashLooping", "0a0a0a0a0a0a0a01", pod, t0, nil), alert(alertNotReady, "0a0a0a0a0a0a0a02", pod, t0, nil)); code != http.StatusAccepted {
		t.Fatalf("status %d", code)
	}
	items := f.investigations()
	if len(items) != 1 {
		t.Fatalf("%d investigations for one incident in one webhook", len(items))
	}
	if a := items[0].Status.Alerts; len(a) != 1 || a[0].Name != alertNotReady {
		t.Errorf("status.alerts = %+v", a)
	}
}

// The token Secret can be one the customer created (alerting.existingSecret).
func TestTokenFromAnotherSecret(t *testing.T) {
	f := start(t)
	if err := f.c.Create(context.Background(), &corev1.Secret{Name: "gitops-token", Namespace: ns, StringData: map[string]string{TokenSecretKey: "from-gitops"}}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(&Handler{Client: f.c, Namespace: ns, Metrics: f.metrics, TokenSecret: "gitops-token"})
	defer srv.Close()
	for tok, want := range map[string]int{"from-gitops": http.StatusAccepted, token: http.StatusUnauthorized} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(`{"version":"4","alerts":[]}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req) //nolint:gosec // test server
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("token %q: %d, want %d", tok, resp.StatusCode, want)
		}
	}
}

// When the token Secrets cannot be read, the intake cannot tell a right
// token from a wrong one: it answers 503, which Alertmanager retries, and
// records nothing (spec 02 §1). 401 stays for a token that was read and
// does not match.
func TestTokenReadFailureAnswers503(t *testing.T) {
	f := start(t)
	base, err := client.NewWithWatch(f.cfg, client.Options{Scheme: f.c.Scheme()})
	if err != nil {
		t.Fatal(err)
	}
	failing := interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return errors.New("api server unavailable")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	srv := httptest.NewServer(&Handler{Client: failing, Namespace: ns, Metrics: f.metrics, Resolver: f, Now: func() time.Time { return f.now }})
	defer srv.Close()
	f.srv = srv
	t0 := f.now.Add(-time.Minute)
	for _, tok := range []string{token, "wrong-token"} {
		if got := f.post(tok, alert("KubePodCrashLooping", "fp-503", "worker-1", t0, nil)); got != http.StatusServiceUnavailable {
			t.Errorf("token %q, Secrets unreadable: %d, want %d", tok, got, http.StatusServiceUnavailable)
		}
	}
	if got := f.post("", alert("KubePodCrashLooping", "fp-503", "worker-1", t0, nil)); got != http.StatusUnauthorized {
		t.Errorf("no token, Secrets unreadable: %d, want %d", got, http.StatusUnauthorized)
	}
	if items := f.investigations(); len(items) != 0 {
		t.Errorf("%d investigations recorded while the tokens could not be read, want 0", len(items))
	}
}

func TestBodyLimit(t *testing.T) {
	f := start(t)
	big := bytes.Repeat([]byte("a"), MaxBody+10)
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL, bytes.NewReader(big))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // test server
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a body over 1 MiB: %d", resp.StatusCode)
	}
}

// ADR 0014 §2: an alert in a blind spot of the Doc's scope creates nothing
// and is counted apart from one no scope holds.
func TestOutsideGround(t *testing.T) {
	f := start(t)
	ctx := context.Background()
	var doc v1alpha1.TakeCareDoc
	if err := f.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: roleDoc}, &doc); err != nil {
		t.Fatal(err)
	}
	doc.Spec.Scope.Namespaces = append(doc.Spec.Scope.Namespaces, "payments")
	if err := f.c.Update(ctx, &doc); err != nil {
		t.Fatal(err)
	}
	doc.Status.BlindSpots = []v1alpha1.BlindSpot{{Entity: "environment/payments", Reason: v1alpha1.BlindSpotNoAccess}}
	if err := f.c.Status().Update(ctx, &doc); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().Add(-time.Minute).Truncate(time.Second)
	f.post(token,
		alert("HighErrorRate", "3132333435363738", "p-1", t0, map[string]string{labelNamespace: "payments"}),
		alert("HighErrorRate", "4142434445464748", "q-1", t0, map[string]string{labelNamespace: "elsewhere"}))
	if n := len(f.investigations()); n != 0 {
		t.Errorf("%d investigations created", n)
	}
	if f.ignored(ReasonOutsideGround) != 1 || f.ignored(ReasonOutOfScope) != 1 {
		t.Errorf("outside ground %v, out of scope %v", f.ignored(ReasonOutsideGround), f.ignored(ReasonOutOfScope))
	}
}

// A Doc takes an alert when its entity is in scope.entities or its
// namespace in scope.namespaces (ADR 0015 §5); the earlier Doc wins an
// overlap; an entity among the Doc's blind spots is outside_ground.
const (
	entityOrders = v1alpha1.EntityKey("service/orders")
	nsElsewhere  = "elsewhere"
)

func TestRoutingByScope(t *testing.T) {
	f := start(t)
	ctx := context.Background()
	byEntity := &v1alpha1.TakeCareDoc{Name: "entities", Namespace: ns}
	byEntity.Spec.Scope.Entities = []v1alpha1.EntityKey{"service/billing-api", "service/ledger", entityOrders}
	if err := f.c.Create(ctx, byEntity); err != nil {
		t.Fatal(err)
	}
	byEntity.Status.BlindSpots = []v1alpha1.BlindSpot{{Entity: entityOrders, Reason: v1alpha1.BlindSpotNotInMap}}
	if err := f.c.Status().Update(ctx, byEntity); err != nil {
		t.Fatal(err)
	}
	f.entities = map[string]v1alpha1.EntityKey{"BillingDown": "service/billing-api", "LedgerSlow": "service/ledger", "OrdersDown": entityOrders}
	t0 := time.Now().Add(-time.Minute).Truncate(time.Second)
	payments := map[string]string{labelNamespace: "payments"}
	f.post(token,
		alert("BillingDown", "8182838485868788", "billing-api-1", t0, payments),
		alert("LedgerSlow", "9192939495969798", "ledger-1", t0, nil),
		alert("OrdersDown", "a1a2a3a4a5a6a7a8", "orders-1", t0, payments),
		alert("Elsewhere", "b1b2b3b4b5b6b7b8", "x-1", t0, map[string]string{labelNamespace: nsElsewhere}))
	got := map[string]string{}
	for _, inv := range f.investigations() {
		got[inv.Spec.Alert.Name] = inv.Spec.RoleRef.Name
	}
	if want := map[string]string{"BillingDown": "entities", "LedgerSlow": roleDoc}; !maps.Equal(got, want) {
		t.Errorf("routed %v, want %v", got, want)
	}
	if f.ignored(ReasonOutsideGround) != 1 || f.ignored(ReasonOutOfScope) != 1 {
		t.Errorf("outside ground %v, out of scope %v", f.ignored(ReasonOutsideGround), f.ignored(ReasonOutOfScope))
	}
}

// A Doc stored with a name past its bound before the API refused it can
// never run: an alert in its scope creates no investigation that would
// wait on it, and is counted as name_too_long.
func TestDocNameTooLongTakesNoAlert(t *testing.T) {
	f := start(t)
	ctx := context.Background()
	var d v1alpha1.TakeCareDoc
	if err := f.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: roleDoc}, &d); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Delete(ctx, &d); err != nil {
		t.Fatal(err)
	}
	long := &v1alpha1.TakeCareDoc{Name: strings.Repeat("l", v1alpha1.MaxDocName+1), Namespace: ns, Spec: d.Spec}
	probe := long.DeepCopy()
	probe.Name = strings.Repeat("p", v1alpha1.MaxDocName+1)
	testenv.StoreUnvalidated(t, f.cfg, "takecaredocs.takecare.agaetis.fr",
		func() error { return f.c.Create(ctx, long.DeepCopy()) },
		func() error { return f.c.Create(ctx, probe.DeepCopy(), client.DryRunAll) })
	f.post(token, alert("HighErrorRate", "5152535455565758", "p-1", time.Now().Add(-time.Minute).Truncate(time.Second), nil))
	if n := len(f.investigations()); n != 0 {
		t.Errorf("%d investigations created", n)
	}
	if got := f.ignored(ReasonNameTooLong); got != 1 {
		t.Errorf("name_too_long %v, want 1", got)
	}
}
