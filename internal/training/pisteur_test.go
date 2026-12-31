// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
)

const (
	openPlants  = "plants"
	openHealer  = "healer"
	openPisteur = "pisteur view"
	checkMCP03  = "MCP-03"
	plantedName = "training-plant-mcp-03"
	kindService = "Service"
	demoService = "billing-api"
	noResult    = "gave no result"
)

func serviceRef(namespace, name string) v1alpha1.ObjectReference {
	return v1alpha1.ObjectReference{Kind: kindService, Namespace: namespace, Name: name}
}

// fakePlants is the cluster's planted flaw and its three clients.
type fakePlants struct {
	flaw                               *Planted
	next                               string
	at                                 time.Time
	openErr, plantErr, healErr, seeErr error
	onHeal, onPlant, onPlanted         func()
	calls                              []string
}

func (p *fakePlants) Plant(context.Context) (time.Time, error) {
	p.calls = append(p.calls, "plant "+p.next)
	if p.onPlant != nil {
		p.onPlant()
	}
	pl, err := plantOf(p.next)
	if err != nil {
		return p.at, err
	}
	p.flaw = &Planted{Check: p.next, Since: p.at, Namespace: testAppNS, services: []string{pl.name()}}
	if p.onPlanted != nil {
		p.onPlanted()
	}
	return p.at, p.plantErr
}

func (p *fakePlants) Heal(context.Context) error {
	p.calls = append(p.calls, "heal")
	if p.healErr != nil {
		return p.healErr
	}
	p.flaw = nil
	if p.onHeal != nil {
		p.onHeal()
	}
	return nil
}

func (p *fakePlants) Planted(ctx context.Context) (*Planted, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return p.flaw, p.seeErr
}

// theFlaw is a flaw planted for check an hour before the rig's clock.
func theFlaw(check string) *Planted {
	return &Planted{Check: check, Since: time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC), Namespace: testAppNS, services: []string{"training-plant-" + strings.ToLower(check)}}
}

// sweptPisteur is the demo's Pisteur after a sweep started at, with one
// open finding per check on the Service name.
func sweptPisteur(at time.Time, outcome v1alpha1.SweepOutcome, name string, checks ...v1alpha1.PisteurCheck) *v1alpha1.TakeCarePisteur {
	p := &v1alpha1.TakeCarePisteur{Name: demoPisteur}
	p.Spec.Scope.Namespaces = []v1alpha1.Namespace{testAppNS}
	if at.IsZero() {
		return p
	}
	end := metav1.NewTime(at.Add(time.Second))
	p.Status.LastSweep = &v1alpha1.PisteurSweep{StartedAt: metav1.NewTime(at), CompletedAt: &end, Outcome: outcome}
	for _, c := range checks {
		p.Status.Findings = append(p.Status.Findings, v1alpha1.PisteurFinding{Check: c, Object: serviceRef(testAppNS, name)})
	}
	return p
}

// pisteurRig is a playRig whose demo has a Pisteur that never swept.
func pisteurRig(t *testing.T) *rig {
	t.Helper()
	r := playRig(t)
	r.plants.at = incidentAt
	r.view.put(sweptPisteur(time.Time{}, "", ""))
	return r
}

// --plant heals the flaw there, plants its own, and waits for a sweep
// that completed and started after it: not one before, nor one in the same
// second, nor a failed one. It returns the findings on its own Service.
func TestPlant(t *testing.T) {
	r := pisteurRig(t)
	r.plants.flaw = theFlaw("SUP-01")
	mine, other := v1alpha1.CheckMCP03, v1alpha1.CheckK8S01
	r.view.onRead = func(n int) {
		switch n {
		case 3:
			r.view.put(sweptPisteur(incidentAt.Add(-time.Minute), v1alpha1.SweepCompleted, plantedName, other))
		case 4:
			r.view.put(sweptPisteur(incidentAt, v1alpha1.SweepCompleted, plantedName, other))
		case 5:
			r.view.put(sweptPisteur(incidentAt.Add(time.Minute), v1alpha1.SweepFailed, plantedName, other))
		case 6:
			p := sweptPisteur(incidentAt.Add(2*time.Minute), v1alpha1.SweepCompleted, plantedName, mine)
			p.Status.Findings = append(p.Status.Findings,
				v1alpha1.PisteurFinding{Check: other, Object: serviceRef(testAppNS, demoService)},
				v1alpha1.PisteurFinding{Check: other, Object: serviceRef(Namespace, plantedName)},
				v1alpha1.PisteurFinding{Check: other, Object: v1alpha1.ObjectReference{Kind: "Pod", Namespace: testAppNS, Name: plantedName}})
			r.view.put(p)
		}
	}
	got, made, err := r.tr.Plant(t.Context(), checkMCP03)
	if err != nil || made == nil {
		t.Fatalf("made %v, %v", made, err)
	}
	if len(got.Findings) != 1 || got.Findings[0].Check != mine || len(got.Missing()) != 0 || got.Namespace != testAppNS || r.view.kube != 6 || got.Replaced {
		t.Errorf("after %d reads: %+v, missing %q", r.view.kube, got, got.Missing())
	}
	if d := cmp.Diff([]string{"heal", "plant MCP-03"}, r.plants.calls); d != "" {
		t.Errorf("calls (-want +got):\n%s", d)
	}
	if d := cmp.Diff([]string{openPisteur, openPlants, openHealer, "planter of MCP-03", openPlants}, r.opened); d != "" {
		t.Errorf("opened (-want +got):\n%s", d)
	}
	if out := r.out.String(); !strings.Contains(out, "deleted the flaw planted for SUP-01 in demo-apps\nplanted a flaw for MCP-03 in demo-apps") {
		t.Errorf("out:\n%s", out)
	}
	if m := (&Swept{Expected: []v1alpha1.PisteurCheck{mine, other}, Findings: got.Findings}).Missing(); !slices.Equal(m, []string{"K8S-01"}) {
		t.Errorf("missing %q", m)
	}
}

// What --plant refuses before it plants, or heals, anything; and what it
// leaves planted when it stops later.
func TestPlantRefusedOrStopped(t *testing.T) {
	for name, tc := range map[string]struct {
		check  string
		change func(*rig)
		want   string
	}{
		"another check":      {"AGT-01", nil, "one of MCP-01, MCP-03, SUP-01"},
		"no check":           {"", nil, "one of MCP-01"},
		"no Pisteur":         {checkMCP03, func(r *rig) { _ = r.view.c.Delete(context.Background(), sweptPisteur(time.Time{}, "", "")) }, "read the demo's Pisteur"},
		"a suspended one":    {checkMCP03, func(r *rig) { p := sweptPisteur(time.Time{}, "", ""); p.Spec.Suspend = true; r.view.put(p) }, "suspended: nothing planted"},
		"out of its scope":   {checkMCP03, func(r *rig) { p := sweptPisteur(time.Time{}, "", ""); p.Spec.Scope.Namespaces[0] = "x"; r.view.put(p) }, "does not check demo-apps"},
		"a flaw not healed":  {checkMCP03, func(r *rig) { r.plants.flaw, r.plants.healErr = theFlaw("MCP-01"), errors.New("forbidden") }, "forbidden"},
		"flaws not readable": {checkMCP03, func(r *rig) { r.plants.seeErr = errors.New("unreadable") }, "unreadable"},
	} {
		t.Run(name, func(t *testing.T) {
			r := pisteurRig(t)
			if tc.change != nil {
				tc.change(r)
			}
			_, made, err := r.tr.Plant(t.Context(), tc.check)
			if made != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("made %v, %v; want %q", made, err, tc.want)
			}
			if slices.ContainsFunc(r.plants.calls, func(c string) bool { return strings.HasPrefix(c, "plant ") }) {
				t.Errorf("calls %q", r.plants.calls)
			}
		})
	}
	// Ctrl-C while it waits, and a creation refused half-way: there is a
	// flaw to heal.
	r := pisteurRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	r.view.onRead = func(n int) {
		if n == 3 {
			cancel()
		}
	}
	if _, made, err := r.tr.Plant(ctx, checkMCP03); made == nil || !errors.Is(err, context.Canceled) {
		t.Errorf("Ctrl-C: made %v, %v", made, err)
	}
	r = pisteurRig(t)
	r.plants.plantErr = errors.New("quota")
	if _, made, err := r.tr.Plant(t.Context(), checkMCP03); made == nil || err == nil || !strings.Contains(err.Error(), "quota") {
		t.Errorf("half planted: made %v, %v", made, err)
	}
	// A first creation whose answer was lost gives no time: the flaw read
	// on the cluster is still the command's to heal.
	r = pisteurRig(t)
	r.plants.at, r.plants.plantErr = time.Time{}, errors.New("no answer")
	r.plants.onPlanted = func() { r.plants.flaw.Since = incidentAt }
	_, made, err := r.tr.Plant(t.Context(), checkMCP03)
	if made == nil || err == nil {
		t.Fatalf("no answer: made %v, %v", made, err)
	}
	if err := r.tr.HealMade(t.Context(), made); err != nil || r.plants.flaw != nil {
		t.Errorf("no answer: %v, left %+v", err, r.plants.flaw)
	}
}

// A command that finds runs.lock held says who holds it, that nothing was
// deleted, and what to do. The guard before the lock makes a TLS call,
// which has no place under a fake clock.
func TestRunsLockHeld(t *testing.T) {
	r := pisteurRig(t)
	r.plants.flaw = theFlaw(checkMCP03)
	lock, err := r.tr.lockRuns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	for name, run := range map[string]func(context.Context) error{
		"--heal and reset": func(ctx context.Context) error { _, err := r.tr.healLocked(ctx, nil, nil); return err },
		"--plant":          func(ctx context.Context) error { _, err := r.tr.replacePlanted(ctx, nil, checkMCP03); return err },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				err := run(t.Context())
				if err == nil {
					t.Fatal("it did not wait for the lock")
				}
				for _, want := range []string{"nothing was deleted", "another takecare training command still holds", "run this command again"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("%v, want %q", err, want)
					}
				}
			})
		})
	}
	if len(r.plants.calls) != 0 {
		t.Errorf("calls %q", r.plants.calls)
	}
}

// A flaw another command deleted, or replaced, for another check or for the
// same one, is said once the sweep ended.
func TestPlantReplaced(t *testing.T) {
	again := theFlaw(checkMCP03)
	again.Since = incidentAt.Add(time.Second)
	for name, tc := range map[string]struct {
		flaw *Planted
		err  error
		want bool
	}{
		"deleted":               {nil, nil, true},
		"another check's":       {theFlaw("SUP-01"), nil, true},
		"the same check's":      {again, nil, true},
		"not readable any more": {nil, errors.New("unreadable"), false},
	} {
		t.Run(name, func(t *testing.T) {
			r := pisteurRig(t)
			r.view.onRead = func(n int) {
				if n == 2 {
					r.plants.flaw, r.plants.seeErr = tc.flaw, tc.err
					r.view.put(sweptPisteur(incidentAt.Add(time.Minute), v1alpha1.SweepCompleted, demoService))
				}
			}
			got, made, err := r.tr.Plant(t.Context(), checkMCP03)
			if made == nil || !errors.Is(err, tc.err) || (got != nil && got.Replaced) != tc.want {
				t.Errorf("%+v, made %v, %v", got, made, err)
			}
		})
	}
}

// lockFree tells whether another command could take runs.lock now.
func lockFree(t *testing.T, r *rig) bool {
	t.Helper()
	other, err := openLock(r.tr.runsLockPath(), false)
	if err != nil {
		t.Error(err)
		return false
	}
	defer func() { _ = other.Close() }()
	ok, err := tryLock(other)
	if err != nil {
		t.Error(err)
	}
	return ok
}

// --heal and reset delete under the lock --plant creates under, and hold
// it neither while they wait for a sweep nor while the demo is reset.
func TestHealAndResetHoldTheLock(t *testing.T) {
	for name, run := range map[string]func(*rig) error{
		"--heal": func(r *rig) error { return r.tr.Heal(t.Context()) },
		"reset":  func(r *rig) error { return r.tr.Reset(t.Context()) },
	} {
		t.Run(name, func(t *testing.T) {
			r := pisteurRig(t)
			lock, err := r.tr.lockRuns(t.Context()) // makes the file
			if err != nil {
				t.Fatal(err)
			}
			_ = lock.Close()
			r.plants.flaw = theFlaw(checkMCP03)
			healed := false
			r.plants.onHeal = func() {
				if healed = true; lockFree(t, r) {
					t.Error("runs.lock is free at the healing")
				}
			}
			r.view.onRead = func(int) {
				if !lockFree(t, r) {
					t.Error("runs.lock is held while the command waits for a sweep")
				}
			}
			if err := run(r); err != nil || !healed || !lockFree(t, r) {
				t.Errorf("healed %v, %v, or runs.lock is still held", healed, err)
			}
		})
	}
}

// Before any completed sweep, --heal does not say that no finding is open.
func TestHealBeforeAnySweep(t *testing.T) {
	const notKnown = "whether a finding on it is open is not known: the Pisteur has completed no sweep yet\n"
	kept := sweptPisteur(incidentAt, v1alpha1.SweepFailed, "")
	kept.Status.FindingsConfigMap = v1alpha1.PisteurFindingsConfigMap
	for name, tc := range map[string]struct {
		p    *v1alpha1.TakeCarePisteur
		want string
	}{
		"no sweep":                       {sweptPisteur(time.Time{}, "", ""), notKnown},
		"a failed one":                   {sweptPisteur(incidentAt, v1alpha1.SweepFailed, ""), notKnown},
		"a failed one, after a complete": {kept, "no finding on it is open\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := pisteurRig(t)
			r.plants.flaw = theFlaw(checkMCP03)
			r.view.put(tc.p)
			if err := r.tr.Heal(t.Context()); err != nil || !strings.HasSuffix(r.out.String(), "in demo-apps\n"+tc.want) {
				t.Errorf("%v, out:\n%s", err, r.out)
			}
		})
	}
}

// Two --plant at once: one lock is held from before the healing until the
// flaw is created, and released before the wait for a sweep, so that the
// other terminal finds the whole flaw and replaces it.
func TestPlantHoldsTheLock(t *testing.T) {
	r := pisteurRig(t)
	r.plants.flaw = theFlaw("SUP-01")
	free := func() bool { return lockFree(t, r) }
	at := func(what string) func() {
		return func() {
			if free() {
				t.Errorf("runs.lock is free at %s", what)
			}
		}
	}
	r.plants.onHeal, r.plants.onPlant = at("the healing"), at("the creation")
	waited := false
	r.view.onRead = func(n int) {
		if n < 2 {
			return
		}
		waited = true
		if !free() {
			t.Error("runs.lock is held while the command waits for a sweep")
		}
		r.view.put(sweptPisteur(incidentAt.Add(time.Minute), v1alpha1.SweepCompleted, plantedName, v1alpha1.CheckMCP03))
	}
	if _, _, err := r.tr.Plant(t.Context(), checkMCP03); err != nil || !waited {
		t.Errorf("waited %v, %v", waited, err)
	}
	if d := cmp.Diff([]string{"heal", "plant MCP-03"}, r.plants.calls); d != "" {
		t.Errorf("calls (-want +got):\n%s", d)
	}
	if !free() {
		t.Error("runs.lock is held after the command")
	}
}

// A --plant that does not heal says what is planted as the cluster has it,
// Ctrl-C included, and says so when it cannot read it.
func TestSayPlanted(t *testing.T) {
	for name, tc := range map[string]struct {
		flaw *Planted
		err  error
		want string
	}{
		"the flaw":           {theFlaw(checkMCP03), nil, "the flaw for MCP-03 stays planted in demo-apps: takecare training pisteur --heal deletes it\n"},
		"another terminal's": {theFlaw("SUP-01"), nil, "the flaw for SUP-01 stays planted in demo-apps: takecare training pisteur --heal deletes it\n"},
		"nothing":            {nil, nil, "no flaw is planted\n"},
		"unreadable":         {nil, errors.New("refused"), "whether the flaw stays planted cannot be read: refused; if it does, takecare training pisteur --heal deletes it\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := pisteurRig(t)
			if _, err := r.tr.Guard(t.Context()); err != nil {
				t.Fatal(err)
			}
			r.out.Reset()
			r.plants.flaw, r.plants.seeErr = tc.flaw, tc.err
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if r.tr.SayPlanted(ctx); r.out.String() != tc.want {
				t.Errorf("%q, want %q", r.out, tc.want)
			}
		})
	}
}

// --heal deletes, then waits until no finding on what was planted is
// open; with nothing planted, it deletes nothing. reset deletes first, and
// waits for no sweep.
func TestHealAndReset(t *testing.T) {
	r := pisteurRig(t)
	if err := r.tr.Heal(t.Context()); err != nil || len(r.plants.calls) != 0 || !strings.Contains(r.out.String(), "nothing deleted") {
		t.Errorf("nothing planted: %v, calls %q\n%s", err, r.plants.calls, r.out)
	}
	r.plants.flaw = theFlaw(checkMCP03)
	r.view.put(sweptPisteur(incidentAt, v1alpha1.SweepCompleted, plantedName, v1alpha1.CheckMCP03))
	r.view.kube = 0
	r.view.onRead = func(n int) {
		if n == 3 {
			r.view.put(sweptPisteur(incidentAt.Add(5*time.Minute), v1alpha1.SweepCompleted, demoService, v1alpha1.CheckMCP03))
		}
	}
	if err := r.tr.Heal(t.Context()); err != nil || r.view.kube != 3 || r.plants.flaw != nil {
		t.Errorf("heal: %v after %d reads", err, r.view.kube)
	}
	if out := r.out.String(); strings.Count(out, "waiting for the sweep") != 1 || !strings.HasSuffix(out, "no finding on it is open\n") {
		t.Errorf("out:\n%s", out)
	}

	r = pisteurRig(t)
	r.plants.flaw = theFlaw(checkMCP03)
	r.plants.onHeal = func() {
		if len(r.ground.calls) != 0 {
			t.Errorf("reset the demo first: %q", r.ground.calls)
		}
	}
	if err := r.tr.Reset(t.Context()); err != nil || r.plants.flaw != nil || !slices.Contains(r.ground.calls, callReset) || r.view.kube != 0 {
		t.Errorf("reset: %v, flaw %+v, ground %q", err, r.plants.flaw, r.ground.calls)
	}
	// A flaw that cannot be deleted fails the reset, said; an app
	// namespace nothing is planted in has none.
	r = pisteurRig(t)
	r.plants.flaw, r.plants.healErr = theFlaw(checkMCP03), errors.New("forbidden")
	if err := r.tr.Reset(t.Context()); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Errorf("reset with a flaw it cannot delete: %v", err)
	}
	r = pisteurRig(t)
	r.plants.openErr = errNoPlantNamespace
	if err := r.tr.Reset(t.Context()); err != nil || slices.Contains(r.opened, openHealer) {
		t.Errorf("reset without an app namespace: %v, opened %q", err, r.opened)
	}
}

// Spec 13 criterion 41: a command that passed the guard ends with the flaw
// planted, its age and how to heal it, Ctrl-C included; one whose guard
// failed says nothing and opens nothing; what cannot be read is said.
func TestRemindPlanted(t *testing.T) {
	const line = "reminder: a flaw for MCP-03 is planted in demo-apps, 60m old: takecare training pisteur --heal deletes it\n"
	passed := func(t *testing.T) *rig {
		r := pisteurRig(t)
		if _, err := r.tr.Guard(t.Context()); err != nil {
			t.Fatal(err)
		}
		r.out.Reset()
		return r
	}
	r := passed(t)
	r.plants.flaw = theFlaw(checkMCP03)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r.tr.RemindPlanted(ctx); r.out.String() != line {
		t.Errorf("reminder %q, want %q", r.out, line)
	}
	r = passed(t)
	if r.tr.RemindPlanted(t.Context()); r.out.Len() != 0 {
		t.Errorf("nothing planted: %q", r.out)
	}
	r = passed(t)
	r.plants.seeErr = errors.New("a refused " + hostile)
	r.tr.RemindPlanted(t.Context())
	if !strings.HasPrefix(r.out.String(), "reminder: whether a flaw is planted cannot be read: a refused") {
		t.Errorf("unreadable: %q", r.out)
	}
	checkFiltered(t, r.out.String())
	r = passed(t)
	r.plants.flaw = theFlaw(checkMCP03)
	r.plants.flaw.Check = hostile
	r.tr.RemindPlanted(t.Context())
	checkFiltered(t, r.out.String())

	// The guard failed: no reminder, no client.
	r = pisteurRig(t)
	r.plants.flaw = theFlaw(checkMCP03)
	if err := os.Remove(filepath.Join(r.tr.dir(), "record.json")); err != nil {
		t.Fatal(err)
	}
	if err := r.tr.Incident(t.Context(), ""); err == nil {
		t.Fatal("the guard passed")
	}
	r.out.Reset()
	if r.tr.RemindPlanted(t.Context()); r.out.Len() != 0 || len(r.opened) != 0 {
		t.Errorf("after a failed guard: %q, opened %q", r.out, r.opened)
	}
}

// survey first warns that it may have read the planted flaw.
func TestSurveyWarnsOfThePlant(t *testing.T) {
	const warning = "warning: a flaw is planted for MCP-03 in demo-apps: the survey may read its objects (training-plant-mcp-03)"
	for _, flaw := range []*Planted{nil, theFlaw(checkMCP03)} {
		r := playRig(t)
		r.plants.flaw = flaw
		r.view.put(survey("s-1", demoIntendant, incidentAt, v1alpha1.RunCompleted))
		if _, _, err := r.tr.Survey(t.Context(), false, nil); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(r.out.String(), warning) != (flaw != nil) || flaw == nil && r.out.Len() != 0 {
			t.Errorf("flaw %+v: %q", flaw, r.out)
		}
	}
	// On --new, before what it spends is asked.
	r := playRig(t)
	r.plants.flaw = theFlaw(checkMCP03)
	_, _, _ = r.tr.Survey(t.Context(), true, func(string) bool {
		if !strings.HasPrefix(r.out.String(), warning) {
			t.Errorf("asked before the warning: %q", r.out)
		}
		return false
	})
}

// fakeRanger is the Ranger's view.
type fakeRanger struct {
	demo      v1alpha1.TakeCareDemo
	since     time.Time
	countsErr error
}

func (f *fakeRanger) Demo(context.Context) (*v1alpha1.TakeCareDemo, error) { return &f.demo, nil }

func (f *fakeRanger) Ranger(context.Context) (*v1alpha1.TakeCareRanger, error) {
	return &v1alpha1.TakeCareRanger{Name: "main"}, nil
}

func (f *fakeRanger) Counts(_ context.Context, since time.Time) (*RangerCounts, error) {
	f.since = since
	if f.countsErr != nil {
		return nil, f.countsErr
	}
	return &RangerCounts{}, nil
}

// The counts are since the incident, or since the demo's creation when
// none ran; a Prometheus that cannot be read leaves the Ranger shown.
func TestRanger(t *testing.T) {
	r := playRig(t)
	made := incidentAt.Add(-time.Hour)
	r.ranger.demo.CreationTimestamp = metav1.NewTime(made)
	got, err := r.tr.Ranger(t.Context())
	if err != nil || got.Incident || !got.Since.Equal(made) || !r.ranger.since.Equal(made) || got.Counts == nil || got.Unread != nil {
		t.Errorf("no incident: %+v, %v", got, err)
	}
	r.ranger.demo.Status.IncidentStartedAt = &metav1.Time{Time: incidentAt}
	r.ranger.countsErr = errors.New("no Prometheus")
	got, err = r.tr.Ranger(t.Context())
	if err != nil || !got.Incident || !r.ranger.since.Equal(incidentAt) || got.Ranger == nil || got.Counts != nil || !errors.Is(got.Unread, r.ranger.countsErr) {
		t.Errorf("after an incident, no Prometheus: %+v, %v", got, err)
	}
	if d := cmp.Diff([]string{"ranger view", "ranger view"}, r.opened); d != "" {
		t.Errorf("opened (-want +got):\n%s", d)
	}
}

// Spec 13 criterion 28: the three counts are the difference between now
// and then; a series absent then counts from zero, an operator started
// since is counted whole and said, and an answer that cannot tell is an
// error, never a zero.
func TestRangerCounts(t *testing.T) {
	since := time.Unix(1000, 0)
	one := func(read, pod, kind, v string) string {
		labels := `"read":"` + read + `","pod":"` + pod + `"`
		if kind != "" {
			labels += `,"kind":"` + kind + `"`
		}
		return `{"metric":{` + labels + `},"value":[2000,"` + v + `"]}`
	}
	vector := func(series ...string) string {
		return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(series, ",") + `]}}`
	}
	up := []string{one(startNow, "op-1", "", "500.5"), one(startThen, "op-1", "", "500.5")}
	at := func(s int64) *time.Time { u := time.Unix(s, 0); return &u }
	counts := func(masked, limited int64) map[string]int64 {
		return map[string]int64{"masked": masked, "rejected": 0, "rate-limited": limited}
	}
	for name, tc := range map[string]struct {
		answer string
		want   *RangerCounts
		err    string
	}{
		"moved, unmoved and new": {vector(append(up, one(readNow, "op-1", "masked", "7"), one(readThen, "op-1", "masked", "3"),
			one(readNow, "op-1", "rejected", "2"), one(readThen, "op-1", "rejected", "2"), one(readNow, "op-1", "rate-limited", "4"))...),
			&RangerCounts{ByKind: counts(4, 4)}, ""},
		"no series at all": {vector(up...), &RangerCounts{ByKind: counts(0, 0)}, ""},
		"an operator started since, the old one's series left out": {vector(one(startNow, "op-2", "", "1500"), one(startThen, "op-1", "", "500"),
			one(readNow, "op-2", "masked", "2"), one(readThen, "op-1", "masked", "9")),
			&RangerCounts{ByKind: counts(2, 0), From: at(1500)}, ""},
		"a container restarted in its pod": {vector(one(startNow, "op-1", "", "1500"), one(startThen, "op-1", "", "500"),
			one(readNow, "op-1", "masked", "2"), one(readThen, "op-1", "masked", "9")),
			&RangerCounts{ByKind: counts(2, 0), From: at(1500)}, ""},
		"nothing held of then": {vector(one(startNow, "op-1", "", "500"), one(readNow, "op-1", "masked", "2")),
			&RangerCounts{ByKind: counts(2, 0), From: at(500)}, ""},
		"no operator":         {vector(), nil, "does not read the operator"},
		"counts, no operator": {vector(one(readNow, "op-1", "masked", "2")), nil, "does not read the operator"},
		"an error":            {`{"status":"error","error":"x"}`, nil, noResult},
		"another type":        {`{"status":"success","data":{"resultType":"matrix","result":[]}}`, nil, noResult},
		"no JSON":             {`<html>`, nil, noResult},
		"empty":               {``, nil, noResult},
		"not a number":        {vector(append(up, one(readNow, "op-1", "masked", "NaN"))...), nil, "is no count"},
		"a text":              {vector(append(up, one(readNow, "op-1", "masked", `a\u001b[2J\nVerdict forged`))...), nil, "is no count"},
		"fewer than then":     {vector(append(up, one(readNow, "op-1", "masked", "1"), one(readThen, "op-1", "masked", "3"))...), nil, "fewer masked requests"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseCounts([]byte(tc.answer), since)
			if tc.err != "" {
				if got != nil || err == nil || !strings.Contains(err.Error(), tc.err) || err.Error() != kubeview.Line(err.Error()) {
					t.Errorf("%+v, %v; want %q", got, err, tc.err)
				}
				return
			}
			if d := cmp.Diff(tc.want, got); err != nil || d != "" {
				t.Errorf("%v, counts (-want +got):\n%s", err, d)
			}
		})
	}
	q := countsQuery(since)
	for _, want := range []string{`(takecare_ranger_alerts_total @ 1000)`, `(takecare_ranger_alerts_total)`, `process_start_time_seconds{job="takecare-operator"} @ 1000)`} {
		if !strings.Contains(q, want) {
			t.Errorf("the query lacks %q: %s", want, q)
		}
	}
}
