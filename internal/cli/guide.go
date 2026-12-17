// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
)

// takecare guide (spec 16 §6): a conversation with a Guide in the
// person's terminal, through the Rope, with the person's own token. It
// writes nothing to any cluster and no file; it reads at most the Guide's
// status.rope.url through the read-only client.

const guideUsage = `takecare guide: talk with a Guide in your terminal, through its Rope (spec 16 §6).

You converse with a Guide that serves you: the approved list names you,
an entry of kind Person, and the Guide's spec.rope.people names that
entry. Anyone else gets the Rope's 403, and this command exits 2.

Usage:
  takecare guide <guide> [--url U] [--ca-file F]                        an interactive conversation
  takecare guide <guide> --ask "<question>" [--continue <conversation>]  one question, for a script

The command calls the Guide's Rope with your own token and reaches no
other address. Its address is --url, else the Guide's status.rope.url,
read with your kubeconfig. TLS is verified against the system's roots plus
--ca-file.

Your token comes from the command ` + guideTokenEnv + ` names, read from
the process environment only, never from a settings file: its value is
split on spaces into a program and its arguments, with no shell, quoting
or expansion; the program prints the token on its standard output. It is
run again before a turn when the token expires within a minute. The token
is held in memory only: never written, logged or printed.

In a conversation, a line is a question; /exit, the end of input or Ctrl-C
between turns ends it; Ctrl-C during a turn stops waiting for it, and the
turn ends on the server as it would without the command.

Exit codes: 0 when the turn was answered or the Guide asked a question
back, and when a conversation ends normally; 1 when the turn was refused or
failed, or the conversation had ended; 2 when the command could not run,
the token command failing and the Rope's 401, 403 and 429 included.
--output json needs --ask.
`

// guideSchemaVersion versions the shape of guide --output json.
const guideSchemaVersion = 1

// guideName is a Guide's name: a DNS label of at most 48 characters
// (spec 16 §3.1), which the endpoint's path carries.
var guideName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,46}[a-z0-9])?$`)

// GuideTurn is what guide --ask --output json prints (spec 16 §6.4).
type GuideTurn struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Guide         string               `json:"guide"`
	Conversation  string               `json:"conversation"`
	Turn          int                  `json:"turn"`
	Outcome       string               `json:"outcome"`
	Answer        string               `json:"answer"`
	Sources       []ropeSource         `json:"sources"`
	Runbook       *ropeRunbook         `json:"runbook,omitempty"`
	BlindSpots    []v1alpha1.BlindSpot `json:"blindSpots,omitempty"`
	// EndCause is why the conversation ended, one of the Ended
	// condition's four reasons, on an Ended outcome only.
	EndCause    string `json:"endCause,omitempty"`
	VersionSkew string `json:"versionSkew,omitempty"`
}

type guideOpts struct {
	common
	url, caFile, ask, cont         string
	namespace, kubeconfig, kubectx string
	asked                          bool
}

// guide runs takecare guide.
func (a *app) guide(ctx context.Context, args []string) int {
	if len(args) > 0 && isHelp(args[0]) {
		_, _ = fmt.Fprint(a.stdout, guideUsage)
		return ExitOK
	}
	var o guideOpts
	fs := a.newFlags("guide")
	o.register(fs)
	fs.StringVar(&o.url, "url", "", "the Rope's address (default: the Guide's status.rope.url)")
	fs.StringVar(&o.caFile, "ca-file", "", "a PEM bundle trusted besides the system's roots")
	fs.Func("ask", "ask one question and print its answer; never prompts", func(v string) error {
		o.ask, o.asked = v, true
		return nil
	})
	fs.StringVar(&o.cont, "continue", "", "with --ask: the conversation to continue")
	fs.StringVar(&o.namespace, "namespace", "takecare-system", "the Guide's namespace, to read its address")
	fs.StringVar(&o.kubeconfig, "kubeconfig", "", "the kubeconfig file, to read the Guide's address (default: KUBECONFIG, then ~/.kube/config)")
	fs.StringVar(&o.kubectx, "context", "", "the kubeconfig context, for this run only")
	name, rest := "", args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, rest = args[0], args[1:]
	}
	if code := a.parse(fs, &o.common, rest); code >= 0 {
		return code
	}
	if code := a.guideChecks(name, &o); code >= 0 {
		return code
	}
	tokens, err := newTokenSource(a.env, a.stderr, a.now)
	if err != nil {
		return a.fail("guide: %v", err)
	}
	address, sk, err := a.ropeAddress(ctx, name, o)
	if err != nil {
		return a.fail("guide: %v", err)
	}
	a.warnSkew(o.common, sk)
	endpoint, err := ropeEndpoint(address, name)
	if err != nil {
		return a.fail("guide: %v", err)
	}
	tlsConfig, err := ropeTLS(o.caFile)
	if err != nil {
		return a.fail("guide: %v", err)
	}
	r, err := newRope(ctx, endpoint, tlsConfig, tokens.token, a.guidePollInterval())
	if err != nil {
		return a.fail("guide: %v", err)
	}
	s := &guideSession{a: a, name: name, opts: o, rope: r, tokens: tokens, skew: sk}
	if o.asked {
		return s.one(ctx)
	}
	return s.interactive(ctx)
}

// guideChecks checks the command line before any call. It returns the
// exit code to stop with, or -1 to go on.
func (a *app) guideChecks(name string, o *guideOpts) int {
	switch {
	case name == "":
		return a.fail("guide: name the Guide: takecare guide <guide>")
	case !guideName.MatchString(name):
		return a.fail("guide: %q is not a Guide's name", name)
	case o.asked && strings.TrimSpace(o.ask) == "":
		return a.fail("guide: --ask needs a question")
	case o.cont != "" && !o.asked:
		return a.fail("guide: --continue needs --ask")
	case !o.asked && o.output == outputJSON:
		return a.fail("guide: --output json needs --ask: a conversation prints text only")
	case !o.asked && !a.terminal:
		return a.fail("guide: no terminal on standard input for a conversation: use --ask")
	}
	o.accessible = o.accessible || accessibleEnv(a.env(accessibleEnvKey))
	return -1
}

// ropeAddress is --url, else the Guide's status.rope.url, read through
// the read-only client: the only call to the cluster, with the version
// skew warning.
func (a *app) ropeAddress(ctx context.Context, name string, o guideOpts) (string, *VersionSkew, error) {
	if o.url != "" {
		return o.url, nil, nil
	}
	r, err := a.guideReader(o.kubeconfig, o.kubectx)
	if err != nil {
		return "", nil, fmt.Errorf("read the Guide's address (or give --url): %w", err)
	}
	g := &v1alpha1.TakeCareGuide{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: o.namespace, Name: name}, g); err != nil {
		return "", nil, fmt.Errorf("read the Guide %s/%s (or give --url): %w", o.namespace, name, err)
	}
	var address string
	if g.Status.Rope != nil {
		address = g.Status.Rope.URL
	}
	if address == "" {
		return "", nil, fmt.Errorf("the Guide %s/%s has no Rope address in its status (status.rope.url): is spec.rope set and RopeReady true?", o.namespace, name)
	}
	return address, a.clusterSkew(ctx, r), nil
}

// guideReader is the read-only client that reads the Guide's address.
func (a *app) guideReader(kubeconfig, kubectx string) (getLister, error) {
	if a.newGuideReader != nil {
		return a.newGuideReader(kubeconfig, kubectx)
	}
	cfg, err := kubeview.Load(kubeconfig, kubectx)
	if err != nil {
		return nil, err
	}
	return kubeview.New(cfg)
}

func (a *app) guidePollInterval() time.Duration {
	if a.guidePoll > 0 {
		return a.guidePoll
	}
	return ropePoll
}

// guideSession is one run of takecare guide.
type guideSession struct {
	a      *app
	name   string
	opts   guideOpts
	rope   *rope
	tokens *tokenSource
	skew   *VersionSkew
	// conversation is the context of the conversation, once the first turn
	// returned it.
	conversation string
	turns        int
}

// fail prints why the session cannot go on, the token scrubbed from it.
func (s *guideSession) fail(format string, args ...any) int {
	return s.a.fail("%s", scrub(fmt.Sprintf("guide: "+format, args...), s.tokens.current()))
}

// turn fetches a fresh token when needed, so that a failing token command
// stops the turn before its send, then runs one turn; the transport asks
// again before each of the turn's requests.
func (s *guideSession) turn(ctx context.Context, question string) (*turnResult, error) {
	if _, err := s.tokens.token(ctx); err != nil {
		return nil, err
	}
	r, err := s.rope.ask(ctx, s.conversation, question)
	if err != nil {
		return nil, err
	}
	s.turns++
	if r.Turn == 0 && s.conversation == "" {
		r.Turn = s.turns
	}
	if r.Conversation != "" {
		s.conversation = r.Conversation
	}
	return r, nil
}

// one runs --ask: one turn, its result, and the exit code of its outcome.
func (s *guideSession) one(ctx context.Context) int {
	s.conversation = s.opts.cont
	r, err := s.turn(ctx, s.opts.ask)
	if errors.Is(err, context.Canceled) {
		return s.fail("stopped waiting: the turn goes on in the cluster, in conversation %s", kubeview.Printable(cmpOrDash(s.conversation)))
	}
	if err != nil {
		return s.fail("%s", s.errText(err))
	}
	if s.opts.output == outputJSON {
		if err := s.a.printJSON(s.json(r)); err != nil {
			return s.fail("print the answer: %v", err)
		}
	} else if err := s.print(r, true); err != nil {
		return s.fail("print the answer: %v", err)
	}
	return outcomeCode(r.Outcome)
}

// errText says why a turn or a call failed: the token command's own
// message, or the Rope's refusal, error or absence.
func (s *guideSession) errText(err error) string {
	if te, ok := errors.AsType[*tokenError](err); ok {
		return kubeview.Printable(te.Error())
	}
	return kubeview.Printable(ropeError(err, s.rope.endpoint))
}

// outcomeCode is the exit code of a turn's outcome (spec 16 §6.4).
func outcomeCode(outcome string) int {
	if outcome == outcomeAnswered || outcome == outcomeAsked {
		return ExitOK
	}
	return ExitFinding
}

// interactive holds a conversation: a question per line until /exit, the
// end of input, Ctrl-C between turns, or a conversation that ended.
func (s *guideSession) interactive(ctx context.Context) int {
	signals, stop := s.a.guideSignals()
	defer stop()
	// The parent context ends at the first Ctrl-C (cmd/takecare); the
	// session follows the signals itself, so that Ctrl-C during a turn
	// stops waiting only.
	ctx = context.WithoutCancel(ctx)
	if _, err := s.tokens.token(ctx); err != nil {
		return s.fail("%s", s.errText(err))
	}
	card, err := s.rope.card(ctx)
	if err != nil {
		return s.fail("%s", s.errText(err))
	}
	byline := "Guide/" + s.name
	if card.Name != "" && card.Name != s.name {
		byline = v1alpha1.DisplayName(card.Name).Byline(byline)
	}
	out := s.a.stdout
	_, _ = fmt.Fprintf(out, "%s\nAsk a question; /exit to end.\n", kubeview.Printable(byline))
	lines := readLines(s.a.stdin)
	for {
		_, _ = fmt.Fprint(out, "> ")
		var q string
		select {
		case l, ok := <-lines:
			if !ok {
				_, _ = fmt.Fprintln(out)
				return ExitOK
			}
			q = strings.TrimSpace(l)
		case <-signals:
			_, _ = fmt.Fprintln(out)
			return ExitOK
		}
		switch q {
		case "":
			continue
		case "/exit":
			return ExitOK
		}
		r, code := s.interactiveTurn(ctx, signals, q)
		switch {
		case code >= 0:
			return code
		case r == nil:
			continue
		}
		if err := s.print(r, false); err != nil {
			return s.fail("print the answer: %v", err)
		}
		if r.Outcome == outcomeEnded {
			return ExitFinding
		}
	}
}

// interactiveTurn runs one turn of a conversation. It returns the result,
// or nil when Ctrl-C stopped the wait, and the exit code to stop with, or
// -1 to go on.
func (s *guideSession) interactiveTurn(ctx context.Context, signals <-chan os.Signal, q string) (*turnResult, int) {
	type done struct {
		r   *turnResult
		err error
	}
	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	got := make(chan done, 1)
	go func() {
		r, err := s.turn(turnCtx, q)
		got <- done{r, err}
	}()
	stopSpin := s.spin()
	select {
	case d := <-got:
		stopSpin()
		if d.err != nil {
			return nil, s.fail("%s", s.errText(d.err))
		}
		return d.r, -1
	case sig := <-signals:
		stopSpin()
		cancel()
		<-got
		_, _ = fmt.Fprintf(s.a.stdout, "\nstopped waiting: the turn goes on in the cluster, in conversation %s\n",
			kubeview.Printable(cmpOrDash(s.conversation)))
		if sig != os.Interrupt {
			return nil, ExitOK
		}
		return nil, -1
	}
}

// spin shows that a turn runs: a spinner on stderr, or one plain line with
// --accessible. It returns the function that stops it.
func (s *guideSession) spin() func() {
	if s.opts.accessible {
		_, _ = fmt.Fprintln(s.a.stdout, "waiting for the answer…")
		return func() {}
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		frames := `|/-\`
		t := time.NewTicker(150 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			_, _ = fmt.Fprintf(s.a.stderr, "\r%c waiting for the answer", frames[i%len(frames)])
			select {
			case <-stop:
				_, _ = fmt.Fprint(s.a.stderr, "\r\033[K")
				return
			case <-t.C:
			}
		}
	}()
	return func() { close(stop); <-stopped }
}

// print prints a turn's result, every text the Rope returned through the
// printable filter.
func (s *guideSession) print(r *turnResult, footer bool) error {
	p := kubeview.Printable
	var b strings.Builder
	switch r.Outcome {
	case outcomeAnswered, outcomeAsked:
		b.WriteString(p(r.Text))
	default:
		fmt.Fprintf(&b, "%s: %s", r.Outcome, p(r.Text))
	}
	b.WriteString("\n")
	if why, ok := endCauses[r.EndCause]; ok && r.Outcome == outcomeEnded {
		fmt.Fprintf(&b, "The conversation ended: %s.\n", why)
	}
	if len(r.Sources) > 0 {
		b.WriteString("\nSources:\n")
		for _, src := range r.Sources {
			fmt.Fprintf(&b, "  - %s %s\n", p(src.Kind), p(src.Ref))
		}
	}
	if r.Runbook != nil {
		fmt.Fprintf(&b, "\nRunbook %s: step %d of %d\n", p(r.Runbook.Name), r.Runbook.Step, r.Runbook.Of)
	}
	if len(r.BlindSpots) > 0 {
		b.WriteString("\nBlind spots:\n")
		for _, bs := range r.BlindSpots {
			fmt.Fprintf(&b, "  - %s: %s%s\n", p(string(bs.Entity)), p(string(bs.Reason)), p(suffix(bs.Message)))
		}
	}
	if footer {
		fmt.Fprintf(&b, "\nconversation %s, turn %d\n", p(cmpOrDash(r.Conversation)), r.Turn)
	}
	_, err := io.WriteString(s.a.stdout, b.String())
	return err
}

// json is a turn's result as --output json prints it, every text through
// the printable filter.
func (s *guideSession) json(r *turnResult) GuideTurn {
	p := kubeview.Printable
	t := GuideTurn{SchemaVersion: guideSchemaVersion, Guide: s.name, Conversation: p(r.Conversation), Turn: r.Turn,
		Outcome: r.Outcome, Answer: p(r.Text), Sources: []ropeSource{}}
	if s.skew != nil {
		t.VersionSkew = s.skew.Message
	}
	if _, known := endCauses[r.EndCause]; known && r.Outcome == outcomeEnded {
		t.EndCause = r.EndCause
	}
	for _, src := range r.Sources {
		t.Sources = append(t.Sources, ropeSource{Kind: p(src.Kind), Ref: p(src.Ref)})
	}
	if r.Runbook != nil {
		t.Runbook = &ropeRunbook{Name: p(r.Runbook.Name), Step: r.Runbook.Step, Of: r.Runbook.Of}
	}
	for _, bs := range r.BlindSpots {
		t.BlindSpots = append(t.BlindSpots, v1alpha1.BlindSpot{Entity: v1alpha1.EntityKey(p(string(bs.Entity))),
			Reason: v1alpha1.BlindSpotReason(p(string(bs.Reason))), Message: p(bs.Message)})
	}
	return t
}

func cmpOrDash(v string) string {
	if v == "" {
		return "(none yet)"
	}
	return v
}

// readLines reads the person's lines until the end of input. The reader
// stays blocked on the terminal after the session ends, which ends the
// command.
func readLines(in io.Reader) <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	return lines
}

// guideSignals returns the interrupts a conversation follows, and the
// function that stops following them.
func (a *app) guideSignals() (<-chan os.Signal, func()) {
	if a.signals != nil {
		return a.signals, func() {}
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	return ch, func() { signal.Stop(ch) }
}
