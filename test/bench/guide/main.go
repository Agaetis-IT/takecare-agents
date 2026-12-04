// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Command guide is the Guide bench's tool (spec 16 §13). hack/bench-guide.sh
// runs it:
//
//   - guide issuer -dir DIR: makes the test issuer's key (DIR/issuer.key,
//     0600) and its JWKS (DIR/jwks.json). DIR is the bench's temporary
//     directory: the key is made at each run and never committed;
//   - guide token -key FILE -issuer ISS -subject SUB [-audience AUD]
//     [-expired]: prints one token of the test issuer, valid for five
//     minutes from now, or expired ten minutes ago with -expired. The
//     chart smoke and the e2e call the Rope with it (spec 16 §14);
//   - guide list -file FILE: checks the scenarios file, prints its
//     reference (<id>@<version>), then one scenario id per line;
//   - guide play -file FILE -scenario ID ...: asks the scenario's question
//     through the Rope as the bench's assistant, with a token of the test
//     issuer made for each request, and prints the run's score as one JSON
//     line: ids, counts, states and fixed phrases, never the question's or
//     the answer's text.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"sigs.k8s.io/yaml"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "guide:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: guide issuer|token|list|play [flags]")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "issuer":
		dir := fs.String("dir", "", "Directory the key and the JWKS are written to.")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *dir == "" {
			return errors.New("-dir is required")
		}
		return newIssuer(*dir)
	case "token":
		return printToken(fs, args[1:], out)
	case "list":
		file := fs.String("file", "test/bench/guide/scenarios.yaml", "The scenarios file.")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		f, err := load(*file)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, f.Ref())
		for _, s := range f.Scenarios {
			fmt.Fprintln(out, s.ID)
		}
		return nil
	case "play":
		return play(ctx, fs, args[1:], out)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

// printToken prints one token of the test issuer: valid from now for
// tokenLifetime, or, with -expired, one that lived ten minutes and
// expired ten minutes ago, within the issuer's 15 minutes, so that its
// expiry is its only fault.
func printToken(fs *flag.FlagSet, args []string, out io.Writer) error {
	key := fs.String("key", "", "The test issuer's key (guide issuer).")
	iss := fs.String("issuer", "", "The token's iss.")
	sub := fs.String("subject", "", "The token's sub.")
	aud := fs.String("audience", "takecare-rope", "The token's aud.")
	expired := fs.Bool("expired", false, "Make a token that has expired.")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *key == "" || *iss == "" || *sub == "" {
		return errors.New("-key, -issuer and -subject are required")
	}
	k, err := readKey(*key)
	if err != nil {
		return fmt.Errorf("the issuer's key: %w", err)
	}
	now := time.Now()
	var tok string
	if *expired {
		tok, err = sign(k, claims{Iss: *iss, Sub: *sub, Aud: *aud, Iat: now.Add(-20 * time.Minute), Exp: now.Add(-10 * time.Minute)})
	} else {
		tok, err = token(k, *iss, *sub, *aud, now)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, tok)
	return err
}

func play(ctx context.Context, fs *flag.FlagSet, args []string, out io.Writer) error {
	file := fs.String("file", "test/bench/guide/scenarios.yaml", "The scenarios file.")
	id := fs.String("scenario", "", "The scenario to play.")
	endpoint := fs.String("endpoint", "", "The Guide's endpoint on the Rope, https://<host>/rope/<guide>/.")
	ca := fs.String("ca", "", "The CA bundle the Rope's certificate is verified with.")
	connect := fs.String("connect", "", "host:port every connection goes to (a port-forward), the endpoint's host kept for TLS.")
	key := fs.String("key", "", "The test issuer's key (guide issuer).")
	iss := fs.String("issuer", "", "The tokens' iss.")
	sub := fs.String("subject", "", "The tokens' sub: the bench's assistant.")
	aud := fs.String("audience", "takecare-rope", "The tokens' aud.")
	limit := fs.Duration("limit", 15*time.Minute, "How long one call may take, its waits for the limit included.")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *id == "" || *endpoint == "" || *ca == "" || *key == "" || *iss == "" || *sub == "" {
		return errors.New("-scenario, -endpoint, -ca, -key, -issuer and -subject are required")
	}
	f, err := load(*file)
	if err != nil {
		return err
	}
	s, err := f.Find(*id)
	if err != nil {
		return err
	}
	k, err := readKey(*key)
	if err != nil {
		return fmt.Errorf("the issuer's key: %w", err)
	}
	tok := func() (string, error) { return token(k, *iss, *sub, *aud, time.Now()) }
	c, err := newClient(ctx, *endpoint, *ca, *connect, tok)
	if err != nil {
		return err
	}
	turn, err := ask(ctx, c, s.Question, *limit)
	if err != nil {
		return fmt.Errorf("scenario %s: %w", s.ID, err)
	}
	r, err := Score(f, s, turn)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(r)
}

// load reads and checks the scenarios file, strictly: a misspelled key
// would score nothing.
func load(path string) (File, error) {
	var f File
	b, err := os.ReadFile(path) //nolint:gosec // a path the bench script gives
	if err != nil {
		return f, fmt.Errorf("read %s: %w", path, err)
	}
	if err := yaml.Unmarshal(b, &f, yaml.DisallowUnknownFields); err != nil {
		return f, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := f.Check(); err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}
