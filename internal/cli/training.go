// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/kubeview"
	"github.com/agaetis-it/takecare-agents/internal/player"
	"github.com/agaetis-it/takecare-agents/internal/training"
)

var trainingUsage = `takecare training: the demo on a k3d cluster of your own (spec 13 §13).

Usage:
  takecare training up          create the cluster, check the signatures, install the demo
  takecare training incident    [--scenario ID]
                                start the incident of the demo's scenario (switched to ID first)
  takecare training follow      [--no-review]
                                show the alert, the investigation, its diagnosis, its publication,
                                then the Kiné's review of it
  takecare training verdict     [--value V] [--note T] [--review-value V [--item ID=V ...]] [--review-note T]
                                score the diagnosis against the scenario, record your verdict on it,
                                then on the Kiné's review and its actions once it has ended
  takecare training verdict     --review [--review-value V [--item ID=V ...]] [--review-note T]
                                your verdict on the review alone
  takecare training maintenance [--value V [--item ID=V ...]] [--note T] [--yes]
                                ask the Mécano for a maintenance, score it, record your verdict on
                                its plan and its steps
  takecare training survey      [--new] [--yes]
                                show the Intendant's newest survey and its proposals; --new asks for one
  takecare training ranger      show the Ranger's Markers and caps, and what it masked, refused or
                                limited since the incident
  takecare training pisteur     show the Pisteur's last sweep, its findings and its blind spots
  takecare training pisteur     --plant CHECK [--keep | --yes]
                                plant a flaw, show what the next sweep finds, then delete it
  takecare training pisteur     --heal
                                delete the planted flaw
  takecare training reset       bring the demo back to its healthy state
  takecare training down        [--yes]
                                delete the cluster and its state directory

Each takes --name N, the training cluster's name.
Scenarios: ` + strings.Join(training.Scenarios(), ", ") + `. A verdict is right, partly or wrong;
on a terminal and without --value, it is asked ([r] [p] [w], q stops with
nothing written), and so is the one on the review; an action or a step can
be skipped. Without a terminal, --value, and --review-value for the review.
down names what it deletes and asks [y/N] on a terminal; without one, --yes.
maintenance and survey --new spend your model key: they ask first, too, and
without a terminal need --yes. They follow a run in flight rather than start
a second one, and Ctrl-C stops following: the run goes on.
CHECK is one of ` + strings.Join(training.Plantable(), ", ") + `. A planted flaw grants nothing and runs nothing.
pisteur --plant waits for a sweep, at most 10 minutes, then asks whether to
delete it: yes by default, and without a terminal. --yes does not ask and
--keep leaves it: the other commands then remind you of it, until --heal,
reset or down.
Ctrl-C at a prompt ends it, nothing more written or deleted.

It writes only into the k3d cluster it created, on this machine's Docker,
with that cluster's own kubeconfig: --kubeconfig and --context are refused,
and so is a Docker endpoint that is not a local socket. Every command first
checks that the cluster is that one. A cluster made by an earlier version
is refused by every command but down: down, then up. The model key is
` + training.ModelKeyEnv + `: from the environment, else from the file --env-file
or TAKECARE_ENV_FILE names, else from the user's file
$XDG_CONFIG_HOME/takecare/env, which must then have mode 0600 or narrower
("takecare config view" shows which one); a .env in the current directory
is not read. It is never exported to a
binary the command runs.
Prerequisites: Docker with at least 6 GiB of memory, k3d ` + training.MinK3D + `+, helm ` + training.MinHelm + `+ and cosign v3.
An older k3d or helm is refused. This release is tested with k3d ` + training.TestedK3D + `
and helm ` + training.TestedHelm + `: one between the two only gets a warning.
`

// The training commands.
const (
	trainUp          = "up"
	trainReset       = "reset"
	trainDown        = "down"
	trainIncident    = "incident"
	trainFollow      = "follow"
	trainVerdict     = "verdict"
	trainMaintenance = "maintenance"
	trainSurvey      = "survey"
	trainRanger      = "ranger"
	trainPisteur     = "pisteur"
)

// trainCommands are the training commands, in the usage's order.
var trainCommands = []string{trainUp, trainIncident, trainFollow, trainVerdict, trainMaintenance, trainSurvey, trainRanger, trainPisteur, trainReset, trainDown}

// training runs takecare training and one of trainCommands.
func (a *app) training(ctx context.Context, args []string) int {
	if len(args) == 0 || isHelp(args[0]) {
		w := a.stderr
		if len(args) > 0 {
			w = a.stdout
		}
		_, _ = fmt.Fprint(w, trainingUsage)
		if len(args) == 0 {
			return ExitError
		}
		return ExitOK
	}
	sub := args[0]
	if !slices.Contains(trainCommands, sub) {
		return a.fail("training: unknown command %q: %s", sub, strings.Join(trainCommands, ", "))
	}
	for _, arg := range args[1:] {
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if strings.HasPrefix(arg, "-") && (name == "kubeconfig" || name == "context") {
			return a.fail("training %s: --%s is refused: training commands use only their own cluster's kubeconfig, never yours", sub, name)
		}
	}
	var c common
	var o trainOpts
	fs := a.newFlags("training " + sub)
	c.register(fs)
	o.register(fs, sub)
	if code := a.parse(fs, &c, args[1:]); code >= 0 {
		return code
	}
	if c.output != outputText {
		return a.fail("training %s: prints text only", sub)
	}
	if err := a.trainingSettings(o.name, o.envFile); err != nil {
		return a.fail("training %s: %v", sub, err)
	}
	base, err := training.StateBase(a.env)
	if err != nil {
		return a.fail("training %s: the state directory: %v", sub, err)
	}
	t := &training.Trainer{
		Version: a.cliVersion, Name: o.name, Command: sub, StateBase: base, Out: a.stdout, Environ: a.environ(),
		Resolve: training.NewResolver().Digest, NewGround: training.NewGround, NewView: training.NewView,
		NewWriter: training.NewVerdictWriter, NewSurveyView: training.NewSurveyView, NewStarter: training.NewStarter, Now: a.now,
		NewRangerView: training.NewRangerView, NewPisteurView: training.NewPisteurView,
		NewPlants: training.NewPlants, NewPlanter: training.NewPlanter, NewHealer: training.NewHealer,
	}
	if a.trainer != nil {
		a.trainer(t)
	}
	code := a.runTraining(ctx, t, sub, &o)
	// down deletes the cluster, and what plants or heals says what it left.
	if sub != trainDown && o.plant.check == "" && !o.plant.heal {
		t.RemindPlanted(ctx)
	}
	return code
}

// trainOpts are the training commands' options, each for the commands
// that take it.
type trainOpts struct {
	name, scenario, envFile string
	yes, noReview, start    bool
	judged                  judged
	review                  trainReviewOpts
	plant                   plantOpts
}

// register declares the flags of sub.
func (o *trainOpts) register(fs *flag.FlagSet, sub string) {
	fs.StringVar(&o.name, "name", training.DefaultName, "the training cluster's name")
	registerEnvFile(fs, &o.envFile)
	switch sub {
	case trainDown:
		fs.BoolVar(&o.yes, "yes", false, "delete without asking (required without a terminal)")
	case trainIncident:
		fs.StringVar(&o.scenario, "scenario", "", "switch the demo to this scenario first: "+strings.Join(training.Scenarios(), ", "))
	case trainVerdict:
		fs.StringVar(&o.judged.value, "value", "", "your verdict on the diagnosis: right, partly or wrong (asked on a terminal without it)")
		fs.StringVar(&o.judged.note, "note", "", "a note, at most 1,024 characters, never a credential")
		o.review.flags(fs)
	case trainFollow:
		fs.BoolVar(&o.noReview, "no-review", false, "stop at the publication, without the Kiné's review")
	case trainMaintenance:
		fs.StringVar(&o.judged.value, "value", "", "your verdict on the plan: right, partly or wrong (asked on a terminal without it)")
		fs.Var(&o.judged.items, "item", "with --value: your verdict on one step of the plan, <id>=right|partly|wrong (repeatable)")
		fs.StringVar(&o.judged.note, "note", "", "a note, at most 1,024 characters, never a credential")
		fs.BoolVar(&o.yes, "yes", false, "start without asking: it spends your model key (required without a terminal)")
	case trainSurvey:
		fs.BoolVar(&o.start, "new", false, "ask for a new survey first: it spends your model key")
		fs.BoolVar(&o.yes, "yes", false, "with --new: start without asking (required without a terminal)")
	case trainPisteur:
		o.plant.flags(fs)
	}
}

// runTraining runs sub, its options read and its trainer made.
func (a *app) runTraining(ctx context.Context, t *training.Trainer, sub string, o *trainOpts) int {
	var err error
	switch sub {
	case trainUp:
		err = t.Up(ctx, []byte(a.setting(training.ModelKeyEnv)))
	case trainIncident:
		err = t.Incident(ctx, o.scenario)
	case trainFollow:
		return a.trainingFollow(ctx, t, !o.noReview)
	case trainVerdict:
		if err := o.review.checkAll(o.judged, a.terminal); err != nil {
			return a.fail("training verdict: %v", err)
		}
		if o.review.alone {
			return a.trainingReview(ctx, t, &o.review)
		}
		return a.trainingVerdict(ctx, t, o.judged, &o.review)
	case trainMaintenance:
		return a.trainingMaintenance(ctx, t, o.judged, o.yes)
	case trainSurvey:
		return a.trainingSurvey(ctx, t, o.start, o.yes)
	case trainRanger:
		return a.trainingRanger(ctx, t)
	case trainPisteur:
		return a.trainingPisteur(ctx, t, &o.plant)
	case trainReset:
		err = t.Reset(ctx)
	case trainDown:
		if !o.yes && !a.terminal {
			return a.fail("training down: no terminal to confirm: pass --yes")
		}
		err = t.Down(ctx, func(what string) bool {
			return o.yes || a.confirm(ctx, "delete "+what+"? [y/N] ")
		})
	}
	if err != nil {
		return a.fail("training %s: %v", sub, err)
	}
	return ExitOK
}

// trainingSettings checks the cluster's name and reads the settings
// files.
func (a *app) trainingSettings(name, envFile string) error {
	if err := training.CheckName(name); err != nil {
		return err
	}
	return a.readSettings(envFile)
}

// trainingFollow follows the incident until its investigation ends, and
// with review until the Kiné's review of it does; Ctrl-C stops it, which
// is no failure.
func (a *app) trainingFollow(ctx context.Context, t *training.Trainer, review bool) int {
	err := t.Follow(ctx, review)
	if errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintln(a.stdout, "stopped following: nothing was written")
		return ExitOK
	}
	if err != nil {
		return a.fail("training follow: %v", err)
	}
	return ExitOK
}

// trainingVerdict scores the incident's diagnosis against its scenario,
// then records the person's verdict on it in the training cluster, then
// the one on the Kiné's review of it.
func (a *app) trainingVerdict(ctx context.Context, t *training.Trainer, j judged, review *trainReviewOpts) int {
	if err := checkNote(j.note); err != nil {
		return a.fail("training verdict: %v", err)
	}
	if j.value != "" {
		if _, err := verdictValue(j.value); err != nil {
			return a.fail("training verdict: %v", err)
		}
	} else if !a.terminal {
		return a.fail("training verdict: give --value right, partly or wrong: no terminal to ask on")
	}
	sc, err := t.Score(ctx)
	if err != nil {
		return a.fail("training verdict: %v", err)
	}
	inv := sc.Investigation
	_, err = fmt.Fprintf(a.stdout, "investigation %s by %s, alert %s: %s\n\n%s\n\n%s\n", inv.Name, kubeview.Printable(sc.Byline),
		kubeview.Printable(inv.Spec.Alert.Name), runText(inv.Status.RunStatus), kubeview.Printable(cmp.Or(inv.Status.Diagnosis, "no diagnosis")),
		player.Text(sc.Result))
	if err != nil {
		return a.fail("training verdict: %v", err)
	}
	if review.value != "" {
		// An --item that names no action is refused before anything is
		// written.
		if _, err := checkedReview(ctx, t, inv, review); err != nil {
			return a.fail("training verdict: %v", err)
		}
	}
	if j.value == "" {
		if j.value, err = a.askValue(ctx); err != nil {
			return a.fail("training verdict: %v", err)
		}
	}
	v, err := verdictValue(j.value)
	if err != nil {
		return a.fail("training verdict: %v", err)
	}
	got, err := t.RecordVerdict(ctx, inv.Name, v, j.note)
	if err != nil {
		return a.fail("training verdict: %v", err)
	}
	_, err = fmt.Fprintf(a.stdout, "Verdict %s created in the training cluster: %s on investigation/%s, as %s.\n",
		got.Name, got.Spec.Value, inv.Name, got.Spec.Actor)
	if err != nil {
		return a.printed(err, "training verdict")
	}
	r, err := checkedReview(ctx, t, inv, review)
	if err == nil {
		err = a.reviewVerdict(ctx, t, r, review)
	}
	if err != nil {
		return a.fail("training verdict: your verdict on the diagnosis is recorded; on the review: %v", err)
	}
	return ExitOK
}

// env reads the environment, the test's when it sets one.
func (a *app) env(key string) string {
	if a.getenv != nil {
		return a.getenv(key)
	}
	return os.Getenv(key)
}

// environ is the environment handed to the training's binaries.
func (a *app) environ() []string {
	if a.getenv != nil {
		env := []string{"PATH=" + a.getenv("PATH")}
		for _, k := range []string{"HOME", "DOCKER_HOST", "DOCKER_CONTEXT"} {
			if v := a.getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
		return env
	}
	return os.Environ()
}
