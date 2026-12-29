// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// hostile is a text a model wrote: an escape sequence, a bidirectional
// override and a line that would look like the command's.
const hostile = "a\x1b[2J\u202eb\nVerdict forged"

// checkFiltered: nothing of hostile acts on the terminal, nor starts a
// line of its own.
func checkFiltered(t *testing.T, out string) {
	t.Helper()
	if strings.ContainsAny(out, "\x1b\x07\u202e") || strings.Contains(out, "\nVerdict forged") {
		t.Errorf("unfiltered output:\n%q", out)
	}
	if !strings.Contains(out, "b Verdict forged") {
		t.Errorf("the hostile text is not shown at all:\n%s", out)
	}
}

// fakeKube serves the demo namespace's objects. onRead runs before the
// n-th read, from 1: the tests change the objects there.
type fakeKube struct {
	c      client.Client
	t      *testing.T
	onRead func(n int)
	kube   int
}

func newFakeKube(t *testing.T) *fakeKube {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return &fakeKube{t: t, c: fake.NewClientBuilder().WithScheme(scheme).Build()}
}

func (k *fakeKube) read() {
	k.kube++
	if k.onRead != nil {
		k.onRead(k.kube)
	}
}

func (k *fakeKube) Get(ctx context.Context, key client.ObjectKey, obj client.Object) error {
	k.read()
	return k.c.Get(ctx, key, obj)
}

func (k *fakeKube) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	k.read()
	return k.c.List(ctx, list, opts...)
}

// put creates obj, or replaces it.
func (k *fakeKube) put(objs ...client.Object) {
	k.t.Helper()
	for _, obj := range objs {
		_ = k.c.Delete(context.Background(), obj)
		obj.SetResourceVersion("")
		if err := k.c.Create(context.Background(), obj); err != nil {
			k.t.Fatal(err)
		}
	}
}

// fakeStarter starts through start, and counts.
type fakeStarter struct {
	start func() (string, error)
	n     int
}

func (s *fakeStarter) Start(context.Context) (string, error) {
	s.n++
	return s.start()
}

func objMeta(name string, at time.Time) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: Namespace, CreationTimestamp: metav1.Time{Time: at}}
}

const testReview = "kine-1"

func kine(change func(*v1alpha1.TakeCareKine)) *v1alpha1.TakeCareKine {
	k := &v1alpha1.TakeCareKine{ObjectMeta: objMeta(demoKine, incidentAt)}
	if change != nil {
		change(k)
	}
	return k
}

func review(name string, at time.Time, phase v1alpha1.RunPhase, investigations ...string) *v1alpha1.TakeCareReview {
	rv := &v1alpha1.TakeCareReview{ObjectMeta: objMeta(name, at), Spec: v1alpha1.TakeCareReviewSpec{
		KineRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareKine, Name: demoKine}, Investigations: investigations}}
	rv.Status.Phase = phase
	if phase == v1alpha1.RunCompleted {
		rv.Status.Problem = &v1alpha1.Problem{Statement: "the pool outlives the proxy " + hostile}
		rv.Status.Actions = []v1alpha1.CorrectiveAction{
			{ID: "check/pool-timeout", Kind: v1alpha1.ActionCheck, State: v1alpha1.ActionProposed, Text: "compare both timeouts " + hostile},
			{ID: "runbook/RB-014", Kind: v1alpha1.ActionRunbook, State: v1alpha1.ActionDone, Text: "name the proxy"},
		}
	}
	return rv
}

// reviewedRig is a playRig whose investigation has ended at incidentAt +
// 5 min, published; now is the clock.
func reviewedRig(t *testing.T, change func(*v1alpha1.TakeCareInvestigation)) (*rig, *time.Time) {
	t.Helper()
	r := playRig(t)
	end := incidentAt.Add(5 * time.Minute)
	now := end
	r.tr.Now = func() time.Time { return now }
	r.view.steps = [][]v1alpha1.TakeCareInvestigation{{investigation(testInv, incidentAt.Add(2*time.Minute), v1alpha1.PhaseCompleted, func(i *v1alpha1.TakeCareInvestigation) {
		i.Status.Diagnosis = "the proxy"
		i.Status.CompletedAt = &metav1.Time{Time: end}
		i.Status.Published = &v1alpha1.Publication{Connector: testConnector, Destination: testDest, OK: true}
		if change != nil {
			change(i)
		}
	})}}
	return r, &now
}

// Once the investigation is published, follow goes on to the newest
// review that names it: its phases, then its problem and its actions with
// their ids, through the filter. It only reads.
func TestFollowReview(t *testing.T) {
	r, now := reviewedRig(t, nil)
	r.view.put(kine(nil), review("kine-other", incidentAt.Add(9*time.Minute), v1alpha1.RunCompleted, "doc-2"))
	at := now.Add(2 * time.Minute)
	r.view.onRead = func(n int) {
		*now = now.Add(10 * time.Second)
		switch n {
		case 5:
			r.view.put(review("kine-0", at.Add(-time.Minute), v1alpha1.RunQueued, testInv))
		case 9:
			r.view.put(review(testReview, at, v1alpha1.RunRunning, "doc-0", testInv))
		case 12:
			r.view.put(review(testReview, at, v1alpha1.RunCompleted, "doc-0", testInv))
		}
	}
	if err := r.tr.Follow(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	out := r.out.String()
	for _, want := range []string{
		"published by report to on-call", "waiting for the Kiné's review",
		"review kine-0 by TakeCareKine/kine: Queued\n",
		"review kine-1 by TakeCareKine/kine: Running\n",
		"\nreview kine-1 by TakeCareKine/kine: Completed\nproblem: the pool outlives the proxy a[2Jb Verdict forged\nactions: 2 in all, 1 to do\n",
		"  check/pool-timeout  [Check, Proposed]  compare both timeouts a[2Jb Verdict forged\n  runbook/RB-014  [Runbook, Done]  name the proxy\n",
		"the review kine-1 has ended: takecare training verdict records your verdict on it too",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("follow lacks %q:\n%s", want, out)
		}
	}
	checkFiltered(t, out)
	if strings.Count(out, "waiting for the Kiné's review") != 1 || strings.Count(out, ": Running") != 1 || strings.Contains(out, "kine-other") {
		t.Errorf("follow printed:\n%s", out)
	}
	if d := cmp.Diff([]string{openView}, r.opened); d != "" {
		t.Errorf("opened (-want +got):\n%s", d)
	}

	// --no-review stops at the publication, with no read of a review.
	r, _ = reviewedRig(t, nil)
	r.view.put(kine(nil), review(testReview, incidentAt.Add(7*time.Minute), v1alpha1.RunCompleted, testInv))
	if err := r.tr.Follow(t.Context(), false); err != nil || r.view.kube != 0 || strings.Contains(r.out.String(), testReview) {
		t.Errorf("without the review: %v, %d reads:\n%s", err, r.view.kube, r.out)
	}
}

// follow says why no review will come, at once, and that none came, 10
// minutes after the investigation's end.
func TestFollowReviewNever(t *testing.T) {
	queued := review(testReview, incidentAt.Add(7*time.Minute), v1alpha1.RunQueued, testInv)
	suspended := kine(func(k *v1alpha1.TakeCareKine) { k.Spec.Suspend = true })
	for name, tc := range map[string]struct {
		change func(*v1alpha1.TakeCareInvestigation)
		objs   []client.Object
		want   string
		waits  bool
	}{
		"suspended":                  {nil, []client.Object{suspended}, "review: none, the Kiné is suspended", false},
		"suspended, a review queued": {nil, []client.Object{suspended.DeepCopy(), queued}, "the review kine-1 is still Queued: the Kiné is suspended", false},
		"no Kiné":                    {nil, nil, "review: none, the demo has no Kiné", false},
		"a failed investigation": {func(i *v1alpha1.TakeCareInvestigation) {
			i.Status.Phase, i.Status.Reason = v1alpha1.PhaseFailed, "the model "+hostile
		}, []client.Object{kine(nil)}, "Completed investigations only, and this one is Failed (the model a[2Jb Verdict forged)", false},
		"a silent investigation": {func(i *v1alpha1.TakeCareInvestigation) { i.Spec.Silent = true }, []client.Object{kine(nil)}, "neither a silent investigation", false},
		"no diagnosis":           {func(i *v1alpha1.TakeCareInvestigation) { i.Status.Diagnosis = "" }, []client.Object{kine(nil)}, "nor one without a diagnosis", false},
		"none came":              {nil, []client.Object{kine(nil)}, "review: none yet, the Kiné reviews an investigation about 2 minutes after its end, 10m0s after", true},
		"not ended in time":      {nil, []client.Object{kine(nil), queued.DeepCopy()}, "the review kine-1 is still Queued, 10m0s after the investigation's end", true},
	} {
		t.Run(name, func(t *testing.T) {
			r, now := reviewedRig(t, tc.change)
			end := *now
			r.view.put(tc.objs...)
			r.view.onRead = func(int) { *now = now.Add(30 * time.Second) }
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := r.tr.Follow(ctx, true); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(r.out.String(), tc.want) || strings.ContainsAny(r.out.String(), "\x1b\u202e") {
				t.Errorf("follow lacks %q:\n%s", tc.want, r.out)
			}
			if waited := now.Sub(end); tc.waits != (waited >= reviewWait) || waited > reviewWait+time.Minute {
				t.Errorf("waited %s", waited)
			}
		})
	}
	// Ctrl-C while it waits.
	r, _ := reviewedRig(t, nil)
	r.view.put(kine(nil))
	ctx, cancel := context.WithCancel(t.Context())
	r.view.onRead = func(n int) {
		if n == 6 {
			cancel()
		}
	}
	if err := r.tr.Follow(ctx, true); !errors.Is(err, context.Canceled) {
		t.Errorf("Ctrl-C: %v", err)
	}
}

// Review reads the incident's review without waiting, and refuses an
// incident whose investigation has not ended.
func TestReview(t *testing.T) {
	r, _ := reviewedRig(t, nil)
	r.view.put(kine(nil), review(testReview, incidentAt.Add(7*time.Minute), v1alpha1.RunCompleted, testInv))
	got, err := r.tr.Review(t.Context(), nil)
	if err != nil || !got.Ended() || got.Review.Name != testReview {
		t.Errorf("%+v, %v", got, err)
	}
	r, _ = reviewedRig(t, nil)
	r.view.put(kine(nil))
	if got, err = r.tr.Review(t.Context(), nil); err != nil || got.Ended() || !strings.Contains(got.State(), "none yet") {
		t.Errorf("no review yet: %+v, %v", got, err)
	}
	r, _ = reviewedRig(t, func(i *v1alpha1.TakeCareInvestigation) { i.Status.Phase = v1alpha1.PhaseRunning })
	if _, err = r.tr.Review(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "the investigation doc-1 is Running") {
		t.Errorf("a running investigation: %v", err)
	}
	r, _ = reviewedRig(t, nil)
	r.view.steps = nil
	if _, err = r.tr.Review(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "no investigation of the incident yet") {
		t.Errorf("no investigation: %v", err)
	}
}

const testMaintenance = "demo-m1"

func maintenance(name, mecano string, phase v1alpha1.RunPhase) *v1alpha1.TakeCareMaintenance {
	m := &v1alpha1.TakeCareMaintenance{ObjectMeta: objMeta(name, incidentAt),
		Spec: v1alpha1.TakeCareMaintenanceSpec{MecanoRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareMecano, Name: mecano}}}
	m.Status.Phase = phase
	if phase == v1alpha1.RunCompleted {
		m.Status.Findings = []v1alpha1.MaintenanceFinding{{ID: "RemovedAPI/autoscaling/v2beta2/HorizontalPodAutoscaler", Kind: v1alpha1.FindingRemovedAPI,
			Severity: v1alpha1.SeverityNow, Component: "billing-api", Text: "billing-api declares autoscaling/v2beta2, move it to autoscaling/v2"}}
		m.Status.Published = &v1alpha1.Publication{Connector: testConnector, Destination: testDest, OK: true}
	}
	return m
}

// roleRig is a playRig with the demo's Mécano, an Apprentice as the chart
// makes it: its maintenances hold findings and no plan.
func roleRig(t *testing.T) *rig {
	t.Helper()
	r := playRig(t)
	r.view.put(&v1alpha1.TakeCareMecano{ObjectMeta: objMeta(demoMecano, incidentAt), Spec: v1alpha1.TakeCareMecanoSpec{Level: v1alpha1.LevelApprentice}},
		maintenance("demo-ended", demoMecano, v1alpha1.RunCompleted), maintenance("other-1", "other", v1alpha1.RunRunning))
	return r
}

// maintenance asks first and names what it spends, creates one record,
// follows it to its end and its publication, and scores it. A run in
// flight, before the question or appeared while it was asked, is followed
// with no other one created.
func TestMaintain(t *testing.T) {
	running := maintenance("demo-other", demoMecano, v1alpha1.RunRunning)
	for name, tc := range map[string]struct {
		before, during client.Object
		asked, started int
		want           string
	}{
		"a new one":                           {nil, nil, 1, 1, testMaintenance},
		"one in flight":                       {running, nil, 0, 0, running.Name},
		"one that starts during the question": {nil, running.DeepCopy(), 1, 0, running.Name},
	} {
		t.Run(name, func(t *testing.T) {
			r := roleRig(t)
			if tc.before != nil {
				r.view.put(tc.before)
			}
			r.starter.start = func() (string, error) {
				r.view.put(maintenance(testMaintenance, demoMecano, ""))
				return testMaintenance, nil
			}
			asked, after := 0, 0
			r.view.onRead = func(n int) {
				if after > 0 && n == after+4 {
					m := maintenance(tc.want, demoMecano, v1alpha1.RunCompleted)
					m.Status.Published = nil
					r.view.put(m)
				}
				if after > 0 && n == after+6 {
					r.view.put(maintenance(tc.want, demoMecano, v1alpha1.RunCompleted))
				}
			}
			if tc.before != nil {
				after = 1
			}
			got, err := r.tr.Maintain(t.Context(), func(q string) bool {
				asked++
				if !strings.Contains(q, "spends your model key") || !strings.Contains(q, "at its level, Apprentice,") {
					t.Errorf("asked %q", q)
				}
				if r.starter.n != 0 {
					t.Error("started before the answer")
				}
				if tc.during != nil {
					r.view.put(tc.during)
				}
				after = r.view.kube
				return true
			})
			if err != nil {
				t.Fatal(err)
			}
			if asked != tc.asked || r.starter.n != tc.started {
				t.Errorf("asked %d times, started %d; want %d, %d", asked, r.starter.n, tc.asked, tc.started)
			}
			if m := got.Maintenance; m.Name != tc.want || m.Status.Phase != v1alpha1.RunCompleted || m.Status.Published == nil || got.Byline != "TakeCareMecano/mecano" {
				t.Errorf("maintenance %s %+v by %s", m.Name, m.Status, got.Byline)
			}
			if got.Result == nil || !got.Result.Pass || !strings.HasPrefix(got.Result.Scenario, maintenanceScenario+"@") {
				t.Errorf("score %+v", got.Result)
			}
			if opened := slices.Contains(r.opened, "starter of takecaremaintenances"); opened != (tc.started == 1) || len(r.ground.calls) != 0 {
				t.Errorf("opened %q", r.opened)
			}
			if !strings.Contains(r.out.String(), "maintenance "+tc.want+": Completed\n") {
				t.Errorf("out = %s", r.out)
			}
		})
	}
}

// Two terminals that both had a yes create one run: the second look and the
// creation hold runs.lock, so that the other one waits, then follows it.
func TestLaunchFromTwoTerminals(t *testing.T) {
	r := roleRig(t)
	var mu sync.Mutex
	running, made := "", 0
	starting, second := make(chan struct{}), make(chan struct{})
	r.starter.start = func() (string, error) {
		close(starting)
		<-second // the other terminal has its yes, and is at the lock
		if other, err := openLock(r.tr.runsLockPath(), false); err != nil {
			t.Error(err)
		} else {
			if free, err := tryLock(other); free || err != nil {
				t.Errorf("runs.lock while a run is created: free %v, %v", free, err)
			}
			_ = other.Close()
		}
		mu.Lock()
		defer mu.Unlock()
		made++
		running = testMaintenance
		return running, nil
	}
	inFlight := func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return running, nil
	}
	c, err := r.tr.Guard(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	launch := func(approve func() bool) (string, error) {
		return r.tr.launch(t.Context(), c, RunMaintenance, inFlight, approve)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if name, err := launch(func() bool { return true }); err != nil || name != testMaintenance {
			t.Errorf("the first terminal: %q, %v", name, err)
		}
	})
	<-starting
	if name, err := launch(func() bool { close(second); return true }); err != nil || name != testMaintenance {
		t.Errorf("the second terminal: %q, %v", name, err)
	}
	wg.Wait()
	if made != 1 {
		t.Errorf("%d runs created", made)
	}
}

// Refused, maintenance and survey create nothing; interrupted, they leave
// the record, which the caller can name.
func TestRunsRefusedAndInterrupted(t *testing.T) {
	r := roleRig(t)
	if m, err := r.tr.Maintain(t.Context(), func(string) bool { return false }); m != nil || err == nil || !strings.Contains(err.Error(), "nothing created") {
		t.Errorf("maintenance refused: %v, %v", m, err)
	}
	if _, _, err := r.tr.Survey(t.Context(), true, func(string) bool { return false }); err == nil || !strings.Contains(err.Error(), "nothing created") {
		t.Errorf("survey refused: %v", err)
	}
	if d := cmp.Diff([]string{openView, openPlants, "survey view"}, r.opened); d != "" {
		t.Errorf("opened (-want +got):\n%s", d)
	}

	r = roleRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	r.starter.start = func() (string, error) {
		r.view.put(maintenance(testMaintenance, demoMecano, v1alpha1.RunRunning))
		r.view.onRead = func(int) { cancel() }
		return testMaintenance, nil
	}
	m, err := r.tr.Maintain(ctx, func(string) bool { return true })
	if !errors.Is(err, context.Canceled) || m == nil || m.Maintenance.Name != testMaintenance {
		t.Errorf("interrupted: %+v, %v", m, err)
	}
	var left v1alpha1.TakeCareMaintenance
	if err := r.view.Get(t.Context(), client.ObjectKey{Namespace: Namespace, Name: testMaintenance}, &left); err != nil {
		t.Errorf("the record is gone: %v", err)
	}

	r = roleRig(t)
	r.starter.start = func() (string, error) { return "", errors.New("forbidden") }
	if m, err := r.tr.Maintain(t.Context(), func(string) bool { return true }); m != nil || err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Errorf("a refused creation: %v, %v", m, err)
	}
}

// The waits are bounded: 15 minutes for a maintenance's end, then 2 for
// its publication, 17 for a survey.
func TestRunWaits(t *testing.T) {
	for name, tc := range map[string]struct {
		phase  v1alpha1.RunPhase
		silent bool
		wait   time.Duration
		failed bool
		out    string
	}{
		"never ends":      {v1alpha1.RunRunning, false, maintenanceWait, true, ""},
		"never published": {v1alpha1.RunCompleted, false, publicationWait, false, "not published 2m0s after its end"},
		"silent":          {v1alpha1.RunCompleted, true, 0, false, ""},
		"failed":          {v1alpha1.RunFailed, false, 0, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				k := newFakeKube(t)
				m := maintenance(testMaintenance, demoMecano, tc.phase)
				m.Spec.Silent, m.Status.Published = tc.silent, nil
				if tc.phase == v1alpha1.RunFailed {
					m.Status.Reason = "the model " + hostile
				}
				k.put(m)
				var out bytes.Buffer
				tr := &Trainer{Out: &out, Now: time.Now}
				start := time.Now()
				got := &v1alpha1.TakeCareMaintenance{}
				got.Name = testMaintenance
				err := tr.awaitMaintenance(t.Context(), &fakeView{fakeKube: k}, got)
				if waited := time.Since(start); waited != tc.wait || (err != nil) != tc.failed || !strings.Contains(out.String(), tc.out) {
					t.Errorf("waited %s, %v, %s", waited, err, &out)
				}
				if tc.phase == v1alpha1.RunFailed {
					checkFiltered(t, out.String())
				}
			})
		})
	}
}

// The survey's reader gives only the ConfigMaps that survey owns: one its
// status names and another object made is an error, with none of its data.
func TestSurveyReadsItsOwnConfigMaps(t *testing.T) {
	r := playRig(t)
	s := survey("s-1", demoIntendant, incidentAt, v1alpha1.RunCompleted)
	s.UID = "uid-1"
	other := s.DeepCopy()
	other.UID = "uid-2"
	configMap := func(name string, owner *v1alpha1.TakeCareSurvey) *corev1.ConfigMap {
		cm := &corev1.ConfigMap{ObjectMeta: objMeta(name, incidentAt), Data: map[string]string{"x": name}}
		if owner != nil {
			cm.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(owner, v1alpha1.GroupVersion.WithKind("TakeCareSurvey"))}
		}
		return cm
	}
	r.view.put(s, configMap("own", s), configMap("another", other), configMap("nobody", nil))
	_, rd, err := r.tr.Survey(t.Context(), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, ok := range map[string]bool{"own": true, "another": false, "nobody": false, "missing": false} {
		var cm corev1.ConfigMap
		err := rd.Get(t.Context(), client.ObjectKey{Namespace: Namespace, Name: name}, &cm)
		if (err == nil) != ok || (len(cm.Data) > 0) != ok {
			t.Errorf("%s: %v, data %v", name, err, cm.Data)
		}
	}
}

func survey(name, intendant string, at time.Time, phase v1alpha1.RunPhase) *v1alpha1.TakeCareSurvey {
	s := &v1alpha1.TakeCareSurvey{ObjectMeta: objMeta(name, at),
		Spec: v1alpha1.TakeCareSurveySpec{IntendantRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareIntendant, Name: intendant}}}
	s.Status.Phase = phase
	return s
}

// survey shows the demo Intendant's newest survey, with no question and
// no write; --new asks, then creates one or follows the one in flight.
func TestSurvey(t *testing.T) {
	never := func(q string) bool { t.Errorf("asked %q", q); return false }
	r := playRig(t)
	if _, _, err := r.tr.Survey(t.Context(), false, never); err == nil || !strings.Contains(err.Error(), "takecare training survey --new asks for one") {
		t.Errorf("no survey: %v", err)
	}
	r.view.put(survey("s-1", demoIntendant, incidentAt, v1alpha1.RunCompleted), survey("s-2", demoIntendant, incidentAt.Add(time.Minute), v1alpha1.RunFailed),
		survey("s-3", "other", incidentAt.Add(time.Hour), v1alpha1.RunRunning))
	s, rd, err := r.tr.Survey(t.Context(), false, never)
	if err != nil || s.Name != "s-2" || rd == nil || r.starter.n != 0 {
		t.Fatalf("newest: %v, %v", s, err)
	}

	asked := 0
	r.starter.start = func() (string, error) {
		r.view.put(survey("demo-s", demoIntendant, incidentAt.Add(2*time.Minute), ""))
		n := r.view.kube
		r.view.onRead = func(k int) {
			if k == n+3 {
				r.view.put(survey("demo-s", demoIntendant, incidentAt.Add(2*time.Minute), v1alpha1.RunCompleted))
			}
		}
		return "demo-s", nil
	}
	s, _, err = r.tr.Survey(t.Context(), true, func(q string) bool {
		asked++
		return strings.Contains(q, "spends your model key")
	})
	if err != nil || s.Name != "demo-s" || s.Status.Phase != v1alpha1.RunCompleted || asked != 1 || r.starter.n != 1 {
		t.Errorf("new: %v, %v, asked %d, started %d", s, err, asked, r.starter.n)
	}

	// In flight: followed, neither asked nor started.
	r.view.put(survey("s-4", demoIntendant, incidentAt.Add(3*time.Minute), v1alpha1.RunRunning))
	n := r.view.kube
	r.view.onRead = func(k int) {
		if k == n+3 {
			r.view.put(survey("s-4", demoIntendant, incidentAt.Add(3*time.Minute), v1alpha1.RunCompleted))
		}
	}
	if s, _, err = r.tr.Survey(t.Context(), true, never); err != nil || s.Name != "s-4" || r.starter.n != 1 {
		t.Errorf("in flight: %v, %v, started %d", s, err, r.starter.n)
	}
	if slices.Contains(r.opened, openView) || len(r.ground.calls) != 0 {
		t.Errorf("opened %q", r.opened)
	}
}
