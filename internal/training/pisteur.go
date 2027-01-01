// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
)

// The demo's Pisteur on the training cluster, and the life of the flaw
// planted for it (spec 13 §13.6.5).

// demoPisteur is the demo's Pisteur, the one there is.
const demoPisteur = "main"

// pisteurPath is its path: it has no namespace.
const pisteurPath = `^/apis/takecare\.agaetis\.fr/v1alpha1/takecarepisteurs/` + demoPisteur + `$`

const (
	// sweepWait is how long a plant and its healing wait for the next
	// sweep: the demo's Pisteur sweeps every five minutes.
	sweepWait = 10 * time.Minute
	// goneWait is how long the deleted objects may take to go: the Pods run
	// nowhere, so nothing delays them.
	goneWait = time.Minute
	// remindWait bounds the reminder's read, after the command itself.
	remindWait = 10 * time.Second
)

var pisteurView = regexp.MustCompile(discoveryPath + `|` + pisteurPath)

// NewPisteurView opens the training cluster the guard proved, to read the
// Pisteur only.
func NewPisteurView(cluster *Cluster) (Reader, error) {
	cfg, host, err := cluster.config()
	if err != nil {
		return nil, err
	}
	cfg.Wrap(pisteurOnly(host))
	c, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	return kubeReader{c}, nil
}

// pisteurOnly refuses, before it leaves the process, any request but a GET
// within pisteurView on the training cluster's API server.
func pisteurOnly(host string) func(http.RoundTripper) http.RoundTripper {
	return fence(host, "takecare training only reads its own cluster's Pisteur here", func(req *http.Request) bool {
		return req.Method == http.MethodGet && pisteurView.MatchString(req.URL.Path)
	})
}

// Pisteur reads the demo's Pisteur. It only reads.
func (t *Trainer) Pisteur(ctx context.Context) (*v1alpha1.TakeCarePisteur, error) {
	c, err := t.Guard(ctx)
	if err != nil {
		return nil, err
	}
	v, err := t.NewPisteurView(c)
	if err != nil {
		return nil, err
	}
	return readPisteur(ctx, v)
}

func readPisteur(ctx context.Context, v Reader) (*v1alpha1.TakeCarePisteur, error) {
	var p v1alpha1.TakeCarePisteur
	if err := v.Get(ctx, client.ObjectKey{Name: demoPisteur}, &p); err != nil {
		return nil, fmt.Errorf("read the demo's Pisteur: %w", err)
	}
	return &p, nil
}

// Swept is what a sweep gave on a planted flaw.
type Swept struct {
	Check, Namespace string
	// Expected are the checks its objects fail; Findings those the sweep
	// gave on them.
	Expected []v1alpha1.PisteurCheck
	Findings []v1alpha1.PisteurFinding
	At       time.Time
	// Replaced: once the sweep ended, the flaw was not there anymore, or
	// another command had planted one in its place.
	Replaced bool
}

// Missing are the expected checks the sweep gave no finding of.
func (s *Swept) Missing() []string {
	var out []string
	for _, c := range s.Expected {
		if !slices.ContainsFunc(s.Findings, func(f v1alpha1.PisteurFinding) bool { return f.Check == c }) {
			out = append(out, string(c))
		}
	}
	return out
}

// Plant puts the flaw of check in the demo's app namespace, in place of
// the one there, then waits for the next completed sweep and returns what
// it gave on it. There may be a flaw to heal as soon as it returns made,
// what HealMade takes, an error or not. The guard comes first, so that
// every later refusal can remind of the flaw that is there.
func (t *Trainer) Plant(ctx context.Context, check string) (swept *Swept, made *Planted, err error) {
	c, err := t.Guard(ctx)
	if err != nil {
		return nil, nil, err
	}
	p, err := plantOf(check)
	if err != nil {
		return nil, nil, err
	}
	v, err := t.NewPisteurView(c)
	if err != nil {
		return nil, nil, err
	}
	pisteur, err := readPisteur(ctx, v)
	if err != nil {
		return nil, nil, err
	}
	ns, err := c.plantNamespace()
	if err != nil {
		return nil, nil, err
	}
	// A flaw no sweep would find is not planted.
	switch {
	case pisteur.Spec.Suspend:
		return nil, nil, errors.New("the demo's Pisteur is suspended: nothing planted")
	case !slices.Contains(pisteur.Spec.Scope.Namespaces, v1alpha1.Namespace(ns)):
		return nil, nil, fmt.Errorf("the demo's Pisteur does not check %s: nothing planted", ns)
	}
	made, err = t.replacePlanted(ctx, c, check)
	if err != nil {
		return nil, made, err
	}
	t.linef("planted a flaw for %s in %s: it grants nothing and runs nothing", check, ns)
	t.linef("waiting for the Pisteur's next sweep, at most %s (Ctrl-C to stop, the flaw stays)", duration.HumanDuration(sweepWait))
	swept = &Swept{Check: check, Namespace: ns, Expected: p.expected}
	err = poll(ctx, sweepWait, func() (bool, string, error) {
		pisteur, err := readPisteur(ctx, v)
		if err != nil {
			return false, "", err
		}
		s := pisteur.Status.LastSweep
		// Both times are the cluster's, to the second: a sweep started in
		// the very second of the creation may have read before it.
		if s == nil || s.Outcome != v1alpha1.SweepCompleted || s.CompletedAt == nil || !s.StartedAt.After(made.Since) {
			return false, "no sweep completed since the flaw was planted" + sweepText(s), nil
		}
		swept.At = s.CompletedAt.Time
		swept.Findings = findingsOn(pisteur, ns, []string{p.name()})
		return true, "", nil
	})
	if err != nil {
		return nil, made, fmt.Errorf("wait for the sweep: %w", err)
	}
	// Read after the sweep: a flaw still there was there during all of it.
	pl, err := t.planted(ctx, c)
	if err != nil {
		return nil, made, fmt.Errorf("read what is planted after the sweep: %w", err)
	}
	swept.Replaced = pl == nil || pl.replaced(made)
	return swept, made, nil
}

// replacePlanted heals what is planted and plants check's flaw, under one
// lock (runs.lock), so that two terminals never leave two flaws. The lock
// is released before the wait for a sweep and before any question. It
// returns the flaw it made, Since its last creation, nil when there is none.
func (t *Trainer) replacePlanted(ctx context.Context, c *Cluster, check string) (*Planted, error) {
	lock, err := t.lockRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("nothing was deleted: %w", err)
	}
	defer func() { _ = lock.Close() }()
	if _, err := t.healPlanted(ctx, c, nil); err != nil {
		return nil, err
	}
	pl, err := t.NewPlanter(c, check)
	if err != nil {
		return nil, err
	}
	made := &Planted{Check: check}
	made.Since, err = pl.Plant(ctx)
	if err != nil && made.Since.IsZero() {
		// The first creation got no answer, but may have been made.
		if left, lerr := t.planted(ctx, c); lerr == nil && left != nil {
			made.Since = left.Since
		}
	}
	return made, err
}

// replaced tells whether p, read on the cluster, is another flaw than made.
func (p *Planted) replaced(made *Planted) bool {
	return p.Check != made.Check || p.Since.After(made.Since)
}

func sweepText(s *v1alpha1.PisteurSweep) string {
	if s == nil {
		return ""
	}
	return fmt.Sprintf(": the last one started at %s, %s", s.StartedAt.UTC().Format(time.TimeOnly), kubeview.Line(string(s.Outcome)))
}

// findingsOn are the open findings on the named Services of namespace.
func findingsOn(p *v1alpha1.TakeCarePisteur, namespace string, services []string) []v1alpha1.PisteurFinding {
	var out []v1alpha1.PisteurFinding
	for _, f := range p.Status.Findings {
		if f.Object.Group == "" && f.Object.Kind == "Service" && f.Object.Namespace == namespace && slices.Contains(services, f.Object.Name) {
			out = append(out, f)
		}
	}
	return out
}

// Heal deletes the planted flaw, whoever planted it, then waits for the
// sweep that resolves its findings.
func (t *Trainer) Heal(ctx context.Context) error { return t.heal(ctx, nil) }

// HealMade is Heal for the flaw Plant made only: one that another command
// planted in its place stays, and is said.
func (t *Trainer) HealMade(ctx context.Context, made *Planted) error {
	err := t.heal(ctx, made)
	if errors.Is(err, errReplaced) {
		t.linef("%v: nothing deleted", err)
		t.SayPlanted(ctx)
		return nil
	}
	return err
}

// errReplaced: what is planted is not what the command made.
var errReplaced = errors.New("another command replaced the flaw meanwhile")

func (t *Trainer) heal(ctx context.Context, only *Planted) error {
	c, err := t.Guard(ctx)
	if err != nil {
		return err
	}
	pl, err := t.healLocked(ctx, c, only)
	if err != nil {
		return err
	}
	if pl == nil {
		t.linef("no planted flaw: nothing deleted")
		return nil
	}
	v, err := t.NewPisteurView(c)
	if err != nil {
		return err
	}
	waiting, known := false, false
	err = poll(ctx, sweepWait, func() (bool, string, error) {
		p, err := readPisteur(ctx, v)
		if err != nil {
			return false, "", err
		}
		known = SweptOnce(p)
		// A finding on a planted object goes only with a sweep that no
		// longer read it.
		open := len(findingsOn(p, pl.Namespace, pl.services))
		if open > 0 && !waiting {
			waiting = true
			t.linef("waiting for the sweep that resolves its findings, at most %s (Ctrl-C to stop)", duration.HumanDuration(sweepWait))
		}
		return open == 0, fmt.Sprintf("%d finding(s) on it still open", open), nil
	})
	if err != nil {
		return fmt.Errorf("the flaw is deleted; wait for its findings to be resolved: %w", err)
	}
	if !known {
		t.linef("whether a finding on it is open is not known: the Pisteur has completed no sweep yet")
		return nil
	}
	t.linef("no finding on it is open")
	return nil
}

// SweptOnce tells whether the Pisteur has completed a sweep, without which
// a status with no finding says nothing. A sweep that failed leaves the
// status as the last completed one wrote it, the findings ConfigMap's name
// included.
func SweptOnce(p *v1alpha1.TakeCarePisteur) bool {
	s := p.Status.LastSweep
	return p.Status.FindingsConfigMap != "" || s != nil && s.Outcome == v1alpha1.SweepCompleted
}

// healLocked is healPlanted under runs.lock, so that it never deletes half
// of what another terminal is planting. The lock is released before any
// wait for a sweep.
func (t *Trainer) healLocked(ctx context.Context, c *Cluster, only *Planted) (*Planted, error) {
	lock, err := t.lockRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("nothing was deleted: %w", err)
	}
	defer func() { _ = lock.Close() }()
	return t.healPlanted(ctx, c, only)
}

// healPlanted deletes what is planted, if anything, waits for it to be
// gone and returns it; given only, it leaves any other flaw (errReplaced).
// It opens the client that deletes only when there is something to. Its
// caller holds runs.lock.
func (t *Trainer) healPlanted(ctx context.Context, c *Cluster, only *Planted) (*Planted, error) {
	r, err := t.NewPlants(c)
	if errors.Is(err, errNoPlantNamespace) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pl, err := r.Planted(ctx)
	if err != nil || pl == nil {
		return nil, err
	}
	if only != nil && pl.replaced(only) {
		return nil, errReplaced
	}
	h, err := t.NewHealer(c)
	if err != nil {
		return nil, err
	}
	if err := h.Heal(ctx); err != nil {
		return nil, err
	}
	err = poll(ctx, goneWait, func() (bool, string, error) {
		left, err := r.Planted(ctx)
		return left == nil, "its objects are still there", err
	})
	if err != nil {
		return nil, fmt.Errorf("delete the flaw planted for %s: %w", kubeview.Line(pl.Check), err)
	}
	t.linef("deleted the flaw planted for %s in %s", pl.Check, pl.Namespace)
	return pl, nil
}

// RemindPlanted ends a command with the flaw still planted, if one is, and
// how to heal it. It reads only a cluster whose checks passed in this
// command, and says so when it cannot; the command's own context may be
// over (Ctrl-C).
func (t *Trainer) RemindPlanted(ctx context.Context) {
	if t.proven == nil {
		return
	}
	pl, err := t.plantedNow(ctx)
	switch {
	case err != nil:
		t.linef("reminder: whether a flaw is planted cannot be read: %v", err)
	case pl != nil:
		t.linef("reminder: a flaw for %s is planted in %s, %s old: %s deletes it", pl.Check, pl.Namespace,
			duration.HumanDuration(t.Now().Sub(pl.Since)), t.HealCommand())
	}
}

// SayPlanted ends a --plant that does not heal with what is planted, read
// on the cluster: a creation may have failed before its first object, and
// another terminal may have healed the flaw or replaced it.
func (t *Trainer) SayPlanted(ctx context.Context) {
	if t.proven == nil {
		return
	}
	pl, err := t.plantedNow(ctx)
	switch {
	case err != nil:
		t.linef("whether the flaw stays planted cannot be read: %v; if it does, %s deletes it", err, t.HealCommand())
	case pl == nil:
		t.linef("no flaw is planted")
	default:
		t.linef("the flaw for %s stays planted in %s: %s deletes it", pl.Check, pl.Namespace, t.HealCommand())
	}
}

// plantedNow is what is planted on the proven cluster, read within
// remindWait even when the command's own context is over.
func (t *Trainer) plantedNow(ctx context.Context) (*Planted, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), remindWait)
	defer cancel()
	return t.planted(ctx, t.proven)
}

// HealCommand is the command that deletes the planted flaw.
func (t *Trainer) HealCommand() string { return t.command("pisteur --heal") }

// ReviewCommand is the command that judges the Kiné's review alone.
func (t *Trainer) ReviewCommand() string { return t.command("verdict --review") }

// planted is what is planted on c, nil when nothing is.
func (t *Trainer) planted(ctx context.Context, c *Cluster) (*Planted, error) {
	r, err := t.NewPlants(c)
	if errors.Is(err, errNoPlantNamespace) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.Planted(ctx)
}

// warnSurvey warns, before a survey is shown, that it may have read the
// planted flaw.
func (t *Trainer) warnSurvey(ctx context.Context, c *Cluster) error {
	pl, err := t.planted(ctx, c)
	if err == nil && pl != nil {
		t.linef("warning: a flaw is planted for %s in %s: the survey may read its objects (%s), and a proposal that names one comes from the exercise, not from the demo",
			pl.Check, pl.Namespace, strings.Join(pl.services, ", "))
	}
	return err
}
