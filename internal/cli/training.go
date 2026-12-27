// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"errors"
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
  takecare training up       [--name N]                     create the cluster, check the signatures, install the demo
  takecare training incident [--name N] [--scenario ID]     start the incident of the demo's scenario (switched to ID first)
  takecare training follow   [--name N]                     show the alert, the investigation, its diagnosis and its publication
  takecare training verdict  [--name N] [--value V] [--note T]  score the diagnosis against the scenario, record your verdict
  takecare training reset    [--name N]                     bring the demo back to its healthy state
  takecare training down     [--name N] [--yes]             delete the cluster and its state directory

Scenarios: ` + strings.Join(training.Scenarios(), ", ") + `. A verdict is right, partly or wrong;
on a terminal and without --value, it is asked ([r] [p] [w], q stops with
nothing written). down names what it deletes and asks [y/N] on a terminal;
without one, --yes. Ctrl-C at a prompt ends it, nothing written or deleted.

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
This release is tested with k3d ` + training.TestedK3D + ` and helm ` + training.TestedHelm + `: an older one gets a warning.
`

// The training commands.
const (
	trainUp       = "up"
	trainReset    = "reset"
	trainDown     = "down"
	trainIncident = "incident"
	trainFollow   = "follow"
	trainVerdict  = "verdict"
)

// trainCommands are the training commands, in the usage's order.
var trainCommands = []string{trainUp, trainIncident, trainFollow, trainVerdict, trainReset, trainDown}

// training runs takecare training up|incident|follow|verdict|reset|down.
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
	var name, scenario, value, note, envFile string
	var yes bool
	fs := a.newFlags("training " + sub)
	c.register(fs)
	fs.StringVar(&name, "name", training.DefaultName, "the training cluster's name")
	registerEnvFile(fs, &envFile)
	switch sub {
	case trainDown:
		fs.BoolVar(&yes, "yes", false, "delete without asking (required without a terminal)")
	case trainIncident:
		fs.StringVar(&scenario, "scenario", "", "switch the demo to this scenario first: "+strings.Join(training.Scenarios(), ", "))
	case trainVerdict:
		fs.StringVar(&value, "value", "", "your verdict on the diagnosis: right, partly or wrong (asked on a terminal without it)")
		fs.StringVar(&note, "note", "", "a note, at most 1,024 characters, never a credential")
	}
	if code := a.parse(fs, &c, args[1:]); code >= 0 {
		return code
	}
	if c.output != outputText {
		return a.fail("training %s: prints text only", sub)
	}
	if err := a.trainingSettings(name, envFile); err != nil {
		return a.fail("training %s: %v", sub, err)
	}
	base, err := training.StateBase(a.env)
	if err != nil {
		return a.fail("training %s: the state directory: %v", sub, err)
	}
	t := &training.Trainer{
		Version: a.cliVersion, Name: name, StateBase: base, Out: a.stdout, Environ: a.environ(),
		Resolve: training.NewResolver().Digest, NewGround: training.NewGround, NewView: training.NewView,
		NewWriter: training.NewVerdictWriter, Now: a.now,
	}
	if a.trainer != nil {
		a.trainer(t)
	}
	switch sub {
	case trainUp:
		err = t.Up(ctx, []byte(a.setting(training.ModelKeyEnv)))
	case trainIncident:
		err = t.Incident(ctx, scenario)
	case trainFollow:
		return a.trainingFollow(ctx, t)
	case trainVerdict:
		return a.trainingVerdict(ctx, t, value, note)
	case trainReset:
		err = t.Reset(ctx)
	case trainDown:
		if !yes && !a.terminal {
			return a.fail("training down: no terminal to confirm: pass --yes")
		}
		err = t.Down(ctx, func(what string) bool {
			return yes || a.confirm(ctx, "delete "+what+"? [y/N] ")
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

// trainingFollow follows the incident until its investigation ends;
// Ctrl-C stops it, which is no failure.
func (a *app) trainingFollow(ctx context.Context, t *training.Trainer) int {
	err := t.Follow(ctx)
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
// then records the person's verdict on it in the training cluster.
func (a *app) trainingVerdict(ctx context.Context, t *training.Trainer, value, note string) int {
	if err := checkNote(note); err != nil {
		return a.fail("training verdict: %v", err)
	}
	if value != "" {
		if _, err := verdictValue(value); err != nil {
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
	if value == "" {
		if value, err = a.askValue(ctx); err != nil {
			return a.fail("training verdict: %v", err)
		}
	}
	v, err := verdictValue(value)
	if err != nil {
		return a.fail("training verdict: %v", err)
	}
	got, err := t.RecordVerdict(ctx, inv.Name, v, note)
	if err != nil {
		return a.fail("training verdict: %v", err)
	}
	_, err = fmt.Fprintf(a.stdout, "Verdict %s created in the training cluster: %s on investigation/%s, as %s.\n",
		got.Name, got.Spec.Value, inv.Name, got.Spec.Actor)
	return a.printed(err, "training verdict")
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
