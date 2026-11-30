// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/training"
)

const trainingUsage = `takecare training: the demo on a k3d cluster of your own (spec 13 §13).

Usage:
  takecare training up     [--name N]          create the cluster, check the signatures, install the demo
  takecare training reset  [--name N]          bring the demo back to its healthy state
  takecare training down   [--name N] [--yes]  delete the cluster and its state directory

It writes only into the k3d cluster it created, with that cluster's own
kubeconfig: --kubeconfig and --context are refused. The model key comes from
` + training.ModelKeyEnv + ` in the environment only.
Prerequisites: Docker with at least 5 GiB of memory, k3d ` + training.MinK3D + `+, helm ` + training.MinHelm + `+ and cosign v3.
`

// The training commands.
const (
	trainUp    = "up"
	trainReset = "reset"
	trainDown  = "down"
)

// training runs takecare training up|down|reset.
func (a *app) training(ctx context.Context, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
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
	if sub != trainUp && sub != trainDown && sub != trainReset {
		return a.fail("training: unknown command %q: up, reset or down", sub)
	}
	for _, arg := range args[1:] {
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if strings.HasPrefix(arg, "-") && (name == "kubeconfig" || name == "context") {
			return a.fail("training %s: --%s is refused: training commands use only their own cluster's kubeconfig, never yours", sub, name)
		}
	}
	var c common
	var name string
	var yes bool
	fs := a.newFlags("training " + sub)
	c.register(fs)
	fs.StringVar(&name, "name", training.DefaultName, "the training cluster's name")
	if sub == trainDown {
		fs.BoolVar(&yes, "yes", false, "delete without asking (required without a terminal)")
	}
	if code := a.parse(fs, &c, args[1:]); code >= 0 {
		return code
	}
	if c.output != outputText {
		return a.fail("training %s: prints text only", sub)
	}
	if err := training.CheckName(name); err != nil {
		return a.fail("training %s: %v", sub, err)
	}
	base, err := training.StateBase(a.env)
	if err != nil {
		return a.fail("training %s: the state directory: %v", sub, err)
	}
	t := &training.Trainer{
		Version: a.cliVersion, Name: name, StateBase: base, Out: a.stdout, Environ: a.environ(),
		Resolve: training.NewResolver().Digest, NewGround: training.NewGround, Now: a.now,
	}
	if a.trainer != nil {
		a.trainer(t)
	}
	switch sub {
	case trainUp:
		err = t.Up(ctx, []byte(a.env(training.ModelKeyEnv)))
	case trainReset:
		err = t.Reset(ctx)
	case trainDown:
		if !yes && !a.terminal {
			return a.fail("training down: no terminal to confirm: pass --yes")
		}
		err = t.Down(ctx, func(what string) bool {
			return yes || a.confirm("delete "+what+"? [y/N] ")
		})
	}
	if err != nil {
		return a.fail("training %s: %v", sub, err)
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
		return []string{"PATH=" + a.getenv("PATH")}
	}
	return os.Environ()
}
