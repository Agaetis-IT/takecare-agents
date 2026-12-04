// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// The person's token for takecare guide (spec 16 §6.1, spec 13 §3.7): the
// standard output of the person's own token command, which
// TAKECARE_GUIDE_TOKEN_COMMAND names in the process environment only. The
// command is run without a shell, with the process environment unchanged;
// the token is held in memory only, for the calls to the Rope.
const (
	guideTokenEnv = "TAKECARE_GUIDE_TOKEN_COMMAND"
	// tokenRefresh: a token expiring within it is fetched again before a
	// turn.
	tokenRefresh = time.Minute
	// maxTokenOutput bounds what is read of the token command's output.
	maxTokenOutput = 64 << 10
)

// tokenError is a token command's failure. Its message says how it
// failed, never what the command printed.
type tokenError struct{ msg string }

func (e *tokenError) Error() string { return e.msg }

func tokenErrorf(format string, args ...any) error {
	return &tokenError{msg: fmt.Sprintf(format, args...)}
}

// envOnlySettings are read from the process environment only: a settings
// file line holding one is ignored, with a warning naming the file and the
// line, never the value. A settings file never makes the command run a
// program.
var envOnlySettings = []string{guideTokenEnv}

// splitTokenCommand splits the setting's value on spaces into a program
// and its arguments: no quoting, no escape, no expansion; empty fields
// from repeated spaces are dropped.
func splitTokenCommand(v string) []string {
	var argv []string
	for f := range strings.SplitSeq(v, " ") {
		if f != "" {
			argv = append(argv, f)
		}
	}
	return argv
}

// tokenSource runs the token command and keeps its token in memory. The
// Rope's transport asks it for the token before every request, so a turn
// that outlives its token gets a fresh one; mu orders those asks.
type tokenSource struct {
	mu   sync.Mutex
	argv []string
	// stderr receives the token command's standard error: the person's
	// terminal.
	stderr io.Writer
	now    func() time.Time
	value  string
	// expiry is the token's exp claim; zero when it holds none.
	expiry time.Time
}

// newTokenSource reads the token command from the process environment
// only. An empty value is unset.
func newTokenSource(getenv func(string) string, stderr io.Writer, now func() time.Time) (*tokenSource, error) {
	argv := splitTokenCommand(getenv(guideTokenEnv))
	if len(argv) == 0 {
		return nil, tokenErrorf("%s is not set in the environment: set it to the command that prints your token for the Rope", guideTokenEnv)
	}
	return &tokenSource{argv: argv, stderr: stderr, now: now}, nil
}

// token returns the token, running the token command first when none is
// held or the one held expires within tokenRefresh.
func (s *tokenSource) token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value != "" && (s.expiry.IsZero() || s.expiry.Sub(s.now()) > tokenRefresh) {
		return s.value, nil
	}
	v, err := s.run(ctx)
	if err != nil {
		return "", err
	}
	s.value, s.expiry = v, jwtExpiry(v)
	return s.value, nil
}

// current is the token held, empty when none: what scrub hides.
func (s *tokenSource) current() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value
}

// run runs the token command directly, found on PATH when it has no /,
// with the process environment (Env left nil) and no standard input. Its
// errors say how it failed, never what it printed.
func (s *tokenSource) run(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, s.argv[0], s.argv[1:]...) // #nosec G204 -- the person's own token command, from their environment, run without a shell
	out := &capped{max: maxTokenOutput}
	cmd.Stdout, cmd.Stderr = out, s.stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, exec.ErrDot):
		return "", tokenErrorf("the token command of %s: its program %q is not found on PATH", guideTokenEnv, s.argv[0])
	case errors.As(err, &exit):
		return "", tokenErrorf("the token command of %s failed with exit code %d", guideTokenEnv, exit.ExitCode())
	case err != nil:
		return "", tokenErrorf("the token command of %s could not run", guideTokenEnv)
	case out.over:
		return "", tokenErrorf("the token command of %s printed more than %d bytes", guideTokenEnv, maxTokenOutput)
	}
	v := strings.TrimSpace(out.String())
	switch {
	case v == "":
		return "", tokenErrorf("the token command of %s printed no token", guideTokenEnv)
	case strings.ContainsAny(v, " \t\r\n"):
		return "", tokenErrorf("the token command of %s printed more than a token: it must print the token alone", guideTokenEnv)
	}
	return v, nil
}

// jwtExpiry reads a JWT's exp claim, without checking its signature: the
// gateway checks the token, the command only knows when to fetch a new
// one. Zero when the token is no JWT or holds no exp.
func jwtExpiry(tok string) time.Time {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp json.Number `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return time.Time{}
	}
	exp, err := claims.Exp.Float64()
	if err != nil || exp <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(exp), 0)
}

// capped keeps at most max bytes and says whether more came.
type capped struct {
	bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); len(p) > room {
		c.over = true
		if room > 0 {
			c.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return c.Buffer.Write(p)
}

// scrub replaces the token in a text the command prints: no path prints
// it, and this is the second fence.
func scrub(text, tok string) string {
	if tok == "" {
		return text
	}
	return strings.ReplaceAll(text, tok, masked)
}
