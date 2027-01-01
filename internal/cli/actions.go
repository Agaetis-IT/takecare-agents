// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
	"github.com/agaetis-it/takecare-agents/internal/questionnaire"
)

// The action commands (ADR 0023, spec 13 §14): a person's verdict on a
// run, and a pause of a role, written with the person's own identity
// through the write client of internal/kubeact. Nothing else is written.

// Action is what an action command prints with --output json.
type Action struct {
	Action    string `json:"action"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	// Verdict is the verdict created, with its value and actor.
	Verdict string `json:"verdict,omitempty"`
	Value   string `json:"value,omitempty"`
	Actor   string `json:"actor,omitempty"`
	// PausedUntil is the pause's end set, or, for resume, the one removed.
	PausedUntil string `json:"pausedUntil,omitempty"`
	// Written is false when resume found no pause.
	Written bool `json:"written"`
	// VersionSkew is set when takecare and the cluster are more than one
	// minor version apart (skew.go).
	VersionSkew *VersionSkew `json:"versionSkew,omitempty"`
}

// cluster are the flags of the commands that talk to a cluster.
type cluster struct {
	namespace, kubeconfig, context string
}

func (o *cluster) register(fs *flag.FlagSet) {
	fs.StringVar(&o.namespace, "namespace", "takecare-system", "the operator's namespace")
	fs.StringVar(&o.kubeconfig, "kubeconfig", "", "the kubeconfig file (default: KUBECONFIG, then ~/.kube/config)")
	fs.StringVar(&o.context, "context", "", "the kubeconfig context, for this run only")
}

// clients are the read-only client, to show a target, and the write
// client, on the person's kubeconfig.
func (o *cluster) clients() (*kubeview.Reader, *kubeact.Writer, error) {
	cfg, err := kubeview.Load(o.kubeconfig, o.context)
	if err != nil {
		return nil, nil, err
	}
	r, err := kubeview.New(cfg)
	if err != nil {
		return nil, nil, err
	}
	w, err := kubeact.New(cfg)
	if err != nil {
		return nil, nil, err
	}
	return r, w, nil
}

// parseMixed parses args whose flags may come after the positional
// arguments, and returns those, or the exit code to stop with (-1 to go
// on).
func (a *app) parseMixed(fs *flag.FlagSet, c *common, args []string) ([]string, int) {
	if a.described(fs) {
		return nil, ExitOK
	}
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, ExitOK
			}
			return nil, ExitError
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if c.output != outputText && c.output != outputJSON {
		return nil, a.fail("%s: --output must be text or json, got %q", command(fs), c.output)
	}
	return pos, -1
}

// reference splits "<kind>/<name>" or "<kind> <name>" off pos, and returns
// the kind word, the name and what follows.
func reference(pos []string) (kind, name string, rest []string, err error) {
	if len(pos) == 0 {
		return "", "", nil, errors.New("name the target: <kind> <name> or <kind>/<name>")
	}
	if k, n, ok := strings.Cut(pos[0], "/"); ok {
		kind, name, rest = k, n, pos[1:]
	} else if len(pos) > 1 {
		kind, name, rest = pos[0], pos[1], pos[2:]
	}
	if name == "" {
		return "", "", nil, errors.New("name the target: <kind> <name> or <kind>/<name>")
	}
	return strings.ToLower(kind), name, rest, nil
}

// cmdVerdict is the verdict command's name.
const cmdVerdict = "verdict"

// targetKinds are the words for a verdict's target.
var targetKinds = map[string]v1alpha1.VerdictTargetKind{
	"investigation": v1alpha1.VerdictOnInvestigation, "takecareinvestigation": v1alpha1.VerdictOnInvestigation,
	"review": v1alpha1.VerdictOnReview, "takecarereview": v1alpha1.VerdictOnReview,
	"maintenance": v1alpha1.VerdictOnMaintenance, "takecaremaintenance": v1alpha1.VerdictOnMaintenance,
	"peakreview": v1alpha1.VerdictOnPeakReview, "takecarepeakreview": v1alpha1.VerdictOnPeakReview,
}

// roleKinds are the words for a role, the Ranger's and the Pisteur's
// included, to refuse them by name.
var roleKinds = map[string]string{
	"doc": v1alpha1.KindTakeCareDoc, "intendant": v1alpha1.KindTakeCareIntendant,
	"kine": v1alpha1.KindTakeCareKine, "kiné": v1alpha1.KindTakeCareKine,
	"mecano": v1alpha1.KindTakeCareMecano, "mécano": v1alpha1.KindTakeCareMecano, "ranger": "TakeCareRanger",
	"pisteur": v1alpha1.KindTakeCarePisteur, "coach": v1alpha1.KindTakeCareCoach,
}

func roleKind(word string) (string, error) {
	kind, ok := roleKinds[word]
	if !ok {
		for _, k := range roleKinds {
			if strings.ToLower(k) == word {
				kind, ok = k, true
			}
		}
	}
	if !ok {
		return "", fmt.Errorf("unknown role %q: doc, intendant, kine, mecano or coach", word)
	}
	if _, pausable := kubeact.Pausable[kind]; !pausable {
		return "", kubeact.ErrNotPausable
	}
	return kind, nil
}

// verdictValue reads right, partly or wrong.
func verdictValue(s string) (v1alpha1.VerdictValue, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "right", "r":
		return v1alpha1.VerdictRight, nil
	case "partly", "p":
		return v1alpha1.VerdictPartly, nil
	case "wrong", "w":
		return v1alpha1.VerdictWrong, nil
	}
	return "", fmt.Errorf("a verdict is right, partly or wrong, got %q", s)
}

// items is the repeated --item <id>=<value> flag.
type items []v1alpha1.VerdictItem

func (it *items) String() string { return fmt.Sprint(*it) }

func (it *items) Set(s string) error {
	id, value, ok := strings.Cut(s, "=")
	if !ok || id == "" {
		return errors.New("an item is <id>=right|partly|wrong")
	}
	if len(id) > 128 {
		return errors.New("an item's id is at most 128 characters")
	}
	v, err := verdictValue(value)
	if err != nil {
		return err
	}
	for _, x := range *it {
		if x.ID == id {
			return fmt.Errorf("item %q given twice", id)
		}
	}
	if len(*it) == v1alpha1.MaxVerdictItems {
		return fmt.Errorf("at most %d items", v1alpha1.MaxVerdictItems)
	}
	*it = append(*it, v1alpha1.VerdictItem{ID: id, Value: v})
	return nil
}

// checkNote refuses a note that is too long, not printable or shaped like
// a credential (spec 13 §4.2). Its errors never hold the note.
func checkNote(note string) error { return checkNoteFlag("--note", note) }

// checkNoteFlag is checkNote for the note the flag name gives.
func checkNoteFlag(name, note string) error {
	if utf8.RuneCountInString(note) > v1alpha1.MaxVerdictNote {
		return fmt.Errorf("%s is at most %d characters", name, v1alpha1.MaxVerdictNote)
	}
	if strings.ContainsFunc(note, func(r rune) bool { return unicode.IsControl(r) || r == utf8.RuneError }) {
		return fmt.Errorf("%s holds a control character or invalid text", name)
	}
	if err := questionnaire.CheckCredential(note); err != nil {
		return fmt.Errorf("%s looks like a credential and is refused (it is not shown): a verdict's note is kept a year in the cluster", name)
	}
	return nil
}

func (a *app) verdict(ctx context.Context, args []string) int {
	var (
		c           common
		o           cluster
		value, note string
		its         items
	)
	fs := a.newFlags(cmdVerdict)
	c.register(fs)
	o.register(fs)
	fs.StringVar(&value, "value", "", "right, partly or wrong (or as the argument after the name)")
	fs.StringVar(&note, "note", "", "a note, at most 1,024 characters, never a credential")
	fs.Var(&its, "item", "a verdict on one action of a review, step of a plan or change of a peak review: <id>=right|partly|wrong (repeatable)")
	pos, code := a.parseMixed(fs, &c, args)
	if code >= 0 {
		return code
	}
	word, name, rest, err := reference(pos)
	if err != nil {
		return a.fail("verdict: %v", err)
	}
	kind, ok := targetKinds[word]
	if !ok {
		return a.fail("verdict: unknown kind %q: investigation, review, maintenance or peakreview", word)
	}
	if len(rest) > 1 || len(rest) == 1 && value != "" {
		return a.fail("verdict: unexpected argument %q", rest[len(rest)-1])
	}
	if len(rest) == 1 {
		value = rest[0]
	}
	if kind == v1alpha1.VerdictOnInvestigation && len(its) > 0 {
		return a.fail("verdict: a verdict on an investigation has no items")
	}
	if err := checkNote(note); err != nil {
		return a.fail("verdict: %v", err)
	}
	if value == "" && !a.terminal {
		return a.fail("verdict: give the value, right, partly or wrong: no terminal to ask on")
	}
	r, w, err := o.clients()
	if err != nil {
		return a.fail("verdict: %v", err)
	}
	if value == "" {
		if value, err = a.askVerdict(ctx, r, o.namespace, kind, name); err != nil {
			return a.fail("verdict: %v", err)
		}
	}
	v, err := verdictValue(value)
	if err != nil {
		return a.fail("verdict: %v", err)
	}
	got, err := w.CreateVerdict(ctx, kubeact.Verdict{
		Namespace: o.namespace, Target: v1alpha1.VerdictTargetRef{Kind: kind, Name: name}, Value: v, Items: its, Note: note,
	})
	if err != nil {
		return a.fail("verdict: %v", err)
	}
	res := Action{Action: cmdVerdict, Namespace: o.namespace, Kind: string(kind), Name: name,
		Verdict: got.Name, Value: string(got.Spec.Value), Actor: got.Spec.Actor, Written: true,
		VersionSkew: a.actionSkew(ctx, c, r)}
	if c.output == outputJSON {
		return a.printed(a.printJSON(res), cmdVerdict)
	}
	_, err = fmt.Fprintf(a.stdout, "Verdict %s created: %s on %s/%s, as %s.\nThe operator records it once the run has ended (condition Recorded).\n",
		kubeview.Line(got.Name), kubeview.Line(string(got.Spec.Value)), kind, kubeview.Line(name), kubeview.Line(got.Spec.Actor))
	return a.printed(err, cmdVerdict)
}

// askVerdict shows the run's result and reads the person's value.
func (a *app) askVerdict(ctx context.Context, r getLister, ns string, kind v1alpha1.VerdictTargetKind, name string) (string, error) {
	var b strings.Builder
	key := client.ObjectKey{Namespace: ns, Name: name}
	switch kind {
	case v1alpha1.VerdictOnInvestigation:
		var x v1alpha1.TakeCareInvestigation
		if err := r.Get(ctx, key, &x); err != nil {
			return "", fmt.Errorf("read %s/%s: %w", kind, name, err)
		}
		fmt.Fprintf(&b, "%s/%s by %s, alert %s: %s\n\n%s\n", kind, name, a.roleByline(ctx, r, ns, x.Spec.RoleRef),
			kubeview.Line(x.Spec.Alert.Name), runText(x.Status.RunStatus), kubeview.Printable(cmp.Or(x.Status.Diagnosis, "no diagnosis")))
	case v1alpha1.VerdictOnReview:
		var x v1alpha1.TakeCareReview
		if err := r.Get(ctx, key, &x); err != nil {
			return "", fmt.Errorf("read %s/%s: %w", kind, name, err)
		}
		fmt.Fprintf(&b, "%s/%s by %s: %s\n\nActions (--item <id>=right|partly|wrong):\n", kind, name,
			a.roleByline(ctx, r, ns, x.Spec.KineRef), runText(x.Status.RunStatus))
		for _, act := range x.Status.Actions {
			fmt.Fprintf(&b, "  %s  %s\n", kubeview.Line(act.ID), kubeview.Line(act.Text))
		}
	case v1alpha1.VerdictOnMaintenance:
		var x v1alpha1.TakeCareMaintenance
		if err := r.Get(ctx, key, &x); err != nil {
			return "", fmt.Errorf("read %s/%s: %w", kind, name, err)
		}
		fmt.Fprintf(&b, "%s/%s by %s: %s\n\nPlan steps (--item <id>=right|partly|wrong):\n", kind, name,
			a.roleByline(ctx, r, ns, x.Spec.MecanoRef), runText(x.Status.RunStatus))
		if x.Status.Plan != nil {
			for _, s := range x.Status.Plan.Steps {
				fmt.Fprintf(&b, "  %s  %s\n", kubeview.Line(s.ID), kubeview.Line(s.Text))
			}
		}
	case v1alpha1.VerdictOnPeakReview:
		var x v1alpha1.TakeCarePeakReview
		if err := r.Get(ctx, key, &x); err != nil {
			return "", fmt.Errorf("read %s/%s: %w", kind, name, err)
		}
		fmt.Fprintf(&b, "%s/%s by %s: %s\n\n", kind, name, a.roleByline(ctx, r, ns, v1alpha1.RoleRef(x.Spec.CoachRef)), runText(x.Status.RunStatus))
		for _, v := range x.Status.Verdicts {
			fmt.Fprintf(&b, "Peak %s, computed by the operator: %s%s%s%s\n", kubeview.Line(string(v.Peak)), kubeview.Line(string(v.Verdict)),
				blindText(&x.Status, v.Peak), kubeview.HeldBack(&x.Status, v.Peak), agentText(v.Summary))
		}
		b.WriteString("Changes (--item <id>=right|partly|wrong):\n")
		if x.Status.Plan != nil {
			for _, ch := range x.Status.Plan.Changes {
				fmt.Fprintf(&b, "  %s  %s %s %s -> %s%s\n", kubeview.Line(ch.ID), kubeview.Line(string(ch.Kind)), kubeview.Line(changeOn(ch)),
					kubeview.Line(cmp.Or(ch.From, "unset")), kubeview.Line(ch.To), agentText(ch.Text))
			}
		}
	}
	_, _ = fmt.Fprintln(a.stdout, b.String())
	return a.askValue(ctx)
}

// agentText is a text of a peak review's agent, told from what the operator
// computed: on a line of its own, in quotes it cannot close.
func agentText(s string) string {
	if s = kubeview.Unquoted(kubeview.Line(s)); s == "" {
		return ""
	}
	return "\n      the agent: \"" + s + `"`
}

// blindText names what a review did not see for a peak, beside its verdict:
// a Ready one is never shown without it (spec 19 §6.2).
func blindText(st *v1alpha1.TakeCarePeakReviewStatus, p v1alpha1.PeakName) string {
	var names []string
	for _, s := range st.BlindSpots {
		if name := kubeview.Line(string(s.Reason)); (s.Peak == "" || s.Peak == p) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if st.Counts != nil && st.Counts.BlindSpotsOmitted > 0 {
		names = append(names, fmt.Sprintf("%d more not listed", st.Counts.BlindSpotsOmitted))
	}
	if len(names) == 0 {
		return ""
	}
	return " (blind spots: " + strings.Join(names, ", ") + ")"
}

// changeOn is the object and field a peak review's change is on.
func changeOn(ch v1alpha1.PeakChange) string {
	if ch.Target == nil {
		return ch.Field
	}
	return strings.TrimSpace(ch.Target.Kind + " " + ch.Target.Namespace + "/" + ch.Target.Name + " " + ch.Field)
}

// askValue reads right, partly or wrong on the terminal; q stops, and so
// does an interrupt (Ctrl-C).
func (a *app) askValue(ctx context.Context) (string, error) {
	return a.askOne(ctx, "", false)
}

// askOne is askValue after a prompt of its own, whose answer stops only
// what it names; with skip, s gives no value.
func (a *app) askOne(ctx context.Context, prompt string, skip bool) (string, error) {
	choices, nothing := "[r] right  [p] partly  [w] wrong  ", "nothing written"
	if prompt != "" {
		nothing = "no verdict recorded on it"
	}
	if skip {
		choices += "[s] skip  "
	}
	for {
		_, _ = fmt.Fprint(a.stdout, prompt+choices+"[q] stop, "+nothing+": ")
		line, err := a.readLine(ctx, a.lines())
		if errors.Is(err, errInterrupted) {
			return "", errors.New("interrupted: " + nothing)
		}
		if errors.Is(err, io.EOF) {
			return "", errors.New("no answer: " + nothing)
		}
		if err != nil {
			return "", err
		}
		answer := strings.TrimSpace(line)
		if answer == "q" {
			return "", errors.New("stopped: " + nothing)
		}
		if skip && answer == "s" {
			return "", nil
		}
		if _, err := verdictValue(answer); err == nil {
			return answer, nil
		}
	}
}

// lines are the lines of the command's input, read by one scanner: it
// reads ahead, so that a second one would miss lines.
func (a *app) lines() *bufio.Scanner {
	if a.input == nil {
		a.input = bufio.NewScanner(a.stdin)
	}
	return a.input
}

// errInterrupted ends a prompt on an interrupt.
var errInterrupted = errors.New("interrupted")

// readLine reads one line of in, or returns errInterrupted as soon as ctx
// ends: Ctrl-C cancels the command's context, and a read of the terminal
// cannot be canceled. The reader then stays blocked until the next line
// or the end of the input, past the prompt, which ends the command; it
// never reads after its line.
func (a *app) readLine(ctx context.Context, in *bufio.Scanner) (string, error) {
	type read struct {
		text string
		ok   bool
		err  error
	}
	got := make(chan read, 1)
	go func() {
		ok := in.Scan()
		got <- read{in.Text(), ok, in.Err()}
	}()
	select {
	case <-ctx.Done():
		_, _ = fmt.Fprintln(a.stdout)
		return "", errInterrupted
	case r := <-got:
		if !r.ok {
			return "", cmp.Or(r.err, io.EOF)
		}
		return r.text, nil
	}
}

// roleByline is the run's role as "nickname · Kind/name", or Kind/name
// when the role cannot be read.
func (a *app) roleByline(ctx context.Context, r getLister, ns string, ref v1alpha1.RoleRef) string {
	obj, ok := newRole(ref.Kind)
	if !ok || r.Get(ctx, client.ObjectKey{Namespace: ns, Name: ref.Name}, obj) != nil {
		return kubeview.Line(ref.Kind + "/" + ref.Name)
	}
	return kubeview.Line(nickname(obj).Byline(ref.Kind + "/" + ref.Name))
}

func runText(s v1alpha1.RunStatus) string {
	return cmp.Or(kubeview.Line(string(s.Phase)), "no phase yet") + reasonText(s.Reason)
}

// newRole returns an empty object of a pausable role kind.
func newRole(kind string) (client.Object, bool) {
	switch kind {
	case v1alpha1.KindTakeCareDoc:
		return &v1alpha1.TakeCareDoc{}, true
	case v1alpha1.KindTakeCareIntendant:
		return &v1alpha1.TakeCareIntendant{}, true
	case v1alpha1.KindTakeCareKine:
		return &v1alpha1.TakeCareKine{}, true
	case v1alpha1.KindTakeCareMecano:
		return &v1alpha1.TakeCareMecano{}, true
	case v1alpha1.KindTakeCareCoach:
		return &v1alpha1.TakeCareCoach{}, true
	}
	return nil, false
}

func nickname(obj client.Object) v1alpha1.DisplayName {
	switch o := obj.(type) {
	case *v1alpha1.TakeCareDoc:
		return o.Spec.DisplayName
	case *v1alpha1.TakeCareIntendant:
		return o.Spec.DisplayName
	case *v1alpha1.TakeCareKine:
		return o.Spec.DisplayName
	case *v1alpha1.TakeCareMecano:
		return o.Spec.DisplayName
	case *v1alpha1.TakeCareCoach:
		return o.Spec.DisplayName
	}
	return ""
}

// pauseDuration reads --for: a Go duration, above zero, at most 24h.
func pauseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, errors.New("--for is required: how long the pause lasts, at most 24h (for example 2h or 90m)")
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("--for %q is not a duration (for example 2h or 90m)", s)
	}
	if d < time.Second || d > kubeact.MaxPause {
		return 0, fmt.Errorf("--for %s: a pause lasts from 1s to 24h; a longer stop is spec.suspend, through the role's pull request", s)
	}
	return d, nil
}

// roleCommand parses pause's and resume's arguments and reads the role.
func (a *app) roleCommand(ctx context.Context, name string, args []string, extra func(*flag.FlagSet)) (
	c common, o cluster, role kubeact.Role, obj client.Object, r *kubeview.Reader, w *kubeact.Writer, code int,
) {
	fs := a.newFlags(name)
	c.register(fs)
	o.register(fs)
	extra(fs)
	pos, code := a.parseMixed(fs, &c, args)
	if code >= 0 {
		return c, o, role, nil, nil, nil, code
	}
	word, roleName, rest, err := reference(pos)
	if err == nil && len(rest) > 0 {
		err = fmt.Errorf("unexpected argument %q", rest[0])
	}
	var kind string
	if err == nil {
		kind, err = roleKind(word)
	}
	if err != nil {
		return c, o, role, nil, nil, nil, a.fail("%s: %v", name, err)
	}
	role = kubeact.Role{Kind: kind, Namespace: o.namespace, Name: roleName}
	r, w, err = o.clients()
	if err != nil {
		return c, o, role, nil, nil, nil, a.fail("%s: %v", name, err)
	}
	obj, _ = newRole(kind)
	if err := r.Get(ctx, client.ObjectKey{Namespace: o.namespace, Name: roleName}, obj); err != nil {
		return c, o, role, nil, nil, nil, a.fail("%s: read %s/%s: %v", name, kind, roleName, kubeact.Explain(err, kubeact.RolePause))
	}
	return c, o, role, obj, r, w, -1
}

func (a *app) pause(ctx context.Context, args []string) int {
	var forFlag string
	var yes bool
	c, o, role, obj, r, w, code := a.roleCommand(ctx, "pause", args, func(fs *flag.FlagSet) {
		fs.StringVar(&forFlag, "for", "", "how long the pause lasts, at most 24h (for example 2h or 90m)")
		fs.BoolVar(&yes, "yes", false, "replace a pause already set without asking")
	})
	if code >= 0 {
		return code
	}
	d, err := pauseDuration(forFlag)
	if err != nil {
		return a.fail("pause: %v", err)
	}
	now := a.now()
	until := now.Add(d)
	who := kubeview.Line(nickname(obj).Byline(role.Kind + "/" + role.Name))
	if current, ok := obj.GetAnnotations()[v1alpha1.AnnotationPausedUntil]; ok {
		end, perr := time.Parse(time.RFC3339, current)
		if perr == nil && end.After(now) && !yes {
			if !a.terminal {
				return a.fail("pause: %s is already paused until %s: pass --yes to replace it", who, kubeview.Line(current))
			}
			if !a.confirm(ctx, fmt.Sprintf("%s is already paused until %s. Replace it with %s? [y/N] ", who, kubeview.Line(current), kubeact.FormatUntil(until))) {
				return a.fail("pause: nothing written")
			}
		}
	}
	if err := w.SetPause(ctx, role, until, now); err != nil {
		return a.fail("pause: %s: %v", who, err)
	}
	res := Action{Action: "pause", Namespace: o.namespace, Kind: role.Kind, Name: role.Name, PausedUntil: kubeact.FormatUntil(until), Written: true,
		VersionSkew: a.actionSkew(ctx, c, r)}
	if c.output == outputJSON {
		return a.printed(a.printJSON(res), "pause")
	}
	_, err = fmt.Fprintf(a.stdout, "%s is paused until %s (UTC): it starts no new run, and runs again by itself then.\nResume it earlier with: takecare resume %s %s\n",
		who, res.PausedUntil, strings.ToLower(strings.TrimPrefix(role.Kind, "TakeCare")), role.Name)
	return a.printed(err, "pause")
}

func (a *app) resume(ctx context.Context, args []string) int {
	c, o, role, obj, r, w, code := a.roleCommand(ctx, "resume", args, func(*flag.FlagSet) {})
	if code >= 0 {
		return code
	}
	who := kubeview.Line(nickname(obj).Byline(role.Kind + "/" + role.Name))
	res := Action{Action: "resume", Namespace: o.namespace, Kind: role.Kind, Name: role.Name}
	current, ok := obj.GetAnnotations()[v1alpha1.AnnotationPausedUntil]
	var err error
	if ok {
		if err := w.RemovePause(ctx, role); err != nil {
			return a.fail("resume: %s: %v", who, err)
		}
		res.PausedUntil, res.Written = current, true
	}
	res.VersionSkew = a.actionSkew(ctx, c, r)
	switch {
	case c.output == outputJSON:
		err = a.printJSON(res)
	case ok:
		_, err = fmt.Fprintf(a.stdout, "%s resumed: its pause until %s is removed.\n", who, kubeview.Line(current))
	default:
		_, err = fmt.Fprintf(a.stdout, "%s is not paused: nothing written.\n", who)
	}
	return a.printed(err, "resume")
}

// actionSkew checks the version skew once the action is done, so that
// the action's own outcome comes first, and prints its warning in text
// output. It reads the platforms with the read-only client; a person
// without the right to list them gets no warning, and never an error.
func (a *app) actionSkew(ctx context.Context, c common, r lister) *VersionSkew {
	s := a.clusterSkew(ctx, r)
	a.warnSkew(c, s)
	return s
}

// confirm asks a yes-or-no question on the terminal; no is the default,
// and the answer to an interrupt (Ctrl-C).
func (a *app) confirm(ctx context.Context, question string) bool {
	_, _ = fmt.Fprint(a.stdout, question)
	line, err := a.readLine(ctx, a.lines())
	if err != nil {
		return false
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

// printed turns an error printing a done action's result into exit 2,
// saying the action was done.
func (a *app) printed(err error, name string) int {
	if err != nil {
		return a.fail("%s: done, but printing the result failed: %v", name, err)
	}
	return ExitOK
}

// targetWords are the kinds a verdict names, without their takecare
// aliases, sorted: the words completion offers.
func targetWords() []string {
	var out []string
	for w := range targetKinds {
		if !strings.HasPrefix(w, "takecare") {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return out
}
