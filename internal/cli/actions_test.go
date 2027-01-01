// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
)

const (
	cmdPause    = "pause"
	cmdResume   = "resume"
	flagFor     = "--for"
	flagNote    = "--note"
	flagItem    = "--item"
	docName     = "doc"
	invName     = "doc-1"
	invRef      = "investigation/" + invName
	docRef      = "doc/" + docName
	valRight    = "right"
	valWrong    = "wrong"
	wordRanger  = "ranger"
	wordPisteur = "pisteur"
	rangerName  = "main"
	outputYAML  = "yaml"
	wordInv     = "investigation"
	neverIs     = "never is"
	noTerminal  = "no terminal"
)

func TestReference(t *testing.T) {
	for _, tc := range []struct {
		pos              []string
		kind, name, rest string
		bad              bool
	}{
		{pos: []string{invRef}, kind: wordInv, name: invName},
		{pos: []string{"Investigation/doc-1", valWrong}, kind: wordInv, name: invName, rest: valWrong},
		{pos: []string{"review", "kine-1"}, kind: "review", name: "kine-1"},
		{pos: []string{"TakeCareMaintenance", "m-1", valRight}, kind: "takecaremaintenance", name: "m-1", rest: valRight},
		{pos: nil, bad: true},
		{pos: []string{docName}, bad: true},
		{pos: []string{"doc/"}, bad: true},
	} {
		t.Run(strings.Join(tc.pos, " "), func(t *testing.T) {
			kind, name, rest, err := reference(tc.pos)
			if tc.bad != (err != nil) {
				t.Fatalf("err = %v, want bad %t", err, tc.bad)
			}
			if kind != tc.kind || name != tc.name || strings.Join(rest, " ") != tc.rest {
				t.Errorf("got %q %q %q", kind, name, rest)
			}
		})
	}
}

func TestRoleKind(t *testing.T) {
	for word, want := range map[string]string{
		docName: v1alpha1.KindTakeCareDoc, "takecaredoc": v1alpha1.KindTakeCareDoc, "intendant": v1alpha1.KindTakeCareIntendant,
		"kine": v1alpha1.KindTakeCareKine, "kiné": v1alpha1.KindTakeCareKine, "mecano": v1alpha1.KindTakeCareMecano, "takecaremecano": v1alpha1.KindTakeCareMecano,
		"coach": v1alpha1.KindTakeCareCoach, "takecarecoach": v1alpha1.KindTakeCareCoach,
	} {
		if got, err := roleKind(word); err != nil || got != want {
			t.Errorf("roleKind(%q) = %q, %v; want %q", word, got, err, want)
		}
	}
	for _, word := range []string{wordRanger, "takecareranger", wordPisteur, "takecarepisteur"} {
		if _, err := roleKind(word); !errors.Is(err, kubeact.ErrNotPausable) {
			t.Errorf("roleKind(%q): err = %v, want ErrNotPausable", word, err)
		}
	}
	if _, err := roleKind("survey"); err == nil {
		t.Error("a survey is a role")
	}
}

// Every pausable kind has its object and its nickname.
func TestNewRoleAndNickname(t *testing.T) {
	for _, kind := range []string{v1alpha1.KindTakeCareDoc, v1alpha1.KindTakeCareIntendant, v1alpha1.KindTakeCareKine, v1alpha1.KindTakeCareMecano, v1alpha1.KindTakeCareCoach} {
		obj, ok := newRole(kind)
		if !ok {
			t.Errorf("newRole(%s) gives nothing", kind)
			continue
		}
		if got := reflect.TypeOf(obj).Elem().Name(); got != kind {
			t.Errorf("newRole(%s) gives a %s", kind, got)
		}
		field := reflect.ValueOf(obj).Elem().FieldByName("Spec").FieldByName("DisplayName")
		field.Set(reflect.ValueOf(v1alpha1.DisplayName("Nick")))
		if got := nickname(obj); got != "Nick" {
			t.Errorf("nickname of a %s = %q", kind, got)
		}
	}
	if _, ok := newRole(v1alpha1.KindTakeCarePisteur); ok {
		t.Error("the Pisteur is a pausable role")
	}
}

func TestPauseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"2h": 2 * time.Hour, "90m": 90 * time.Minute, "24h": 24 * time.Hour, "1s": time.Second} {
		if got, err := pauseDuration(in); err != nil || got != want {
			t.Errorf("pauseDuration(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-1h", "500ms", "24h0m1s", "25h", "1d", "two hours"} {
		if _, err := pauseDuration(in); err == nil {
			t.Errorf("pauseDuration(%q) passed", in)
		}
	}
}

func TestVerdictValueAndItems(t *testing.T) {
	for in, want := range map[string]v1alpha1.VerdictValue{valRight: v1alpha1.VerdictRight, "Partly": v1alpha1.VerdictPartly, " WRONG ": v1alpha1.VerdictWrong, "w": v1alpha1.VerdictWrong} {
		if got, err := verdictValue(in); err != nil || got != want {
			t.Errorf("verdictValue(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := verdictValue(badVerdict); err == nil {
		t.Error("maybe is a verdict")
	}
	var its items
	for _, s := range []string{"a1=right", "s-2=wrong"} {
		if err := its.Set(s); err != nil {
			t.Fatal(err)
		}
	}
	want := items{{ID: "a1", Value: v1alpha1.VerdictRight}, {ID: "s-2", Value: v1alpha1.VerdictWrong}}
	if diff := cmp.Diff(want, its); diff != "" {
		t.Errorf("items (-want +got):\n%s", diff)
	}
	for _, s := range []string{"a1=partly", "a3", "=right", "a3=maybe", strings.Repeat("x", 129) + "=right"} {
		if err := its.Set(s); err == nil {
			t.Errorf("item %q passed", s)
		}
	}
	full := items{}
	for i := range v1alpha1.MaxVerdictItems {
		if err := full.Set(string(rune('a'+i)) + "=right"); err != nil {
			t.Fatal(err)
		}
	}
	if err := full.Set("z9=right"); err == nil {
		t.Error("a 21st item passed")
	}
}

// A run's phase and reason stay on their line and reach the terminal
// without control characters.
func TestRunTextOneLine(t *testing.T) {
	for want, s := range map[string]v1alpha1.RunStatus{
		"no phase yet":         {},
		"Failed (TimedOut)":    {Phase: v1alpha1.RunFailed, Reason: "TimedOut"},
		"Completed x[2J (a b)": {Phase: "Completed\nx\x1b[2J", Reason: "a\nb"},
	} {
		if got := runText(s); got != want {
			t.Errorf("runText(%+v) = %q, want %q", s, got, want)
		}
	}
}

// A note is checked as an answer is (spec 13 §4.2), and a refusal never
// echoes it.
func TestCheckNote(t *testing.T) {
	if err := checkNote("the diagnosis missed the database failover"); err != nil {
		t.Errorf("a plain note: %v", err)
	}
	// Assembled at run time: a secret-shaped literal would trip the scans.
	shaped := "ghp" + "_" + strings.Repeat("aB3d", 9)
	for name, note := range map[string]string{
		"credential": "use " + shaped,
		"too long":   strings.Repeat("é", v1alpha1.MaxVerdictNote+1),
		"control":    "one\x1b[2Jtwo",
		"newline":    "one\ntwo",
	} {
		err := checkNote(note)
		if err == nil {
			t.Errorf("%s: passed", name)
			continue
		}
		if strings.Contains(err.Error(), note) || name == "credential" && strings.Contains(err.Error(), shaped) {
			t.Errorf("%s: the refusal echoes the note: %v", name, err)
		}
	}
	if err := checkNote(strings.Repeat("é", v1alpha1.MaxVerdictNote)); err != nil {
		t.Errorf("1,024 characters: %v", err)
	}
}

// Every text of a peak review stands on its own line: no line break,
// control or bidirectional character of it reaches the terminal, whatever
// field holds it.
func TestAskVerdictKeepsEachTextOnItsLine(t *testing.T) {
	const evil = "a\nb\x1b[31m\u202ec\r\u2028d"
	coach := &v1alpha1.TakeCareCoach{ObjectMeta: meta(coachName, testNS, 0)}
	coach.Spec.DisplayName = evil
	rv := &v1alpha1.TakeCarePeakReview{ObjectMeta: meta("peak-1", testNS, 0)}
	rv.Spec.CoachRef = v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: coachName}
	rv.Status.Reason = evil
	rv.Status.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: evil, Verdict: evil, Summary: evil}}
	rv.Status.BlindSpots = []v1alpha1.PeakBlindSpot{{Reason: evil}}
	rv.Status.Plan = &v1alpha1.PeakPlan{Changes: []v1alpha1.PeakChange{{
		ID: evil, Kind: evil, Field: evil, From: evil, To: evil, Text: evil,
		Target: &v1alpha1.ObjectReference{Kind: evil, Namespace: evil, Name: evil},
	}}}
	other := &v1alpha1.TakeCarePeakReview{ObjectMeta: meta("peak-2", testNS, 0)}
	other.Spec.CoachRef = v1alpha1.CoachRef{Kind: evil, Name: evil}
	for _, name := range []string{"peak-1", "peak-2"} {
		var out bytes.Buffer
		a := &app{stdin: strings.NewReader("r\n"), stdout: &out, terminal: true}
		if _, err := a.askVerdict(t.Context(), reviewReader(t, coach, rv, other), testNS, v1alpha1.VerdictOnPeakReview, name); err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(out.String(), "\x1b\r\u202e\u2028") {
			t.Errorf("%s: a raw character in %q", name, out.String())
		}
		for line := range strings.SplitSeq(out.String(), "\n") {
			if strings.HasPrefix(line, "b[31m") {
				t.Errorf("%s: a text drew the line %q", name, line)
			}
		}
	}
}

// A verdict is never shown without what the review did not see for its peak,
// on the same line (spec 19 §6.2).
func TestBlindSpotsStandBesideTheVerdict(t *testing.T) {
	st := v1alpha1.TakeCarePeakReviewStatus{BlindSpots: []v1alpha1.PeakBlindSpot{
		{Reason: v1alpha1.PeakBlindVPANotListed},
		{Reason: v1alpha1.PeakBlindNoSeries, Peak: "winter", Workload: &v1alpha1.WorkloadRef{Name: "a"}},
		{Reason: v1alpha1.PeakBlindNoSeries, Peak: "winter", Workload: &v1alpha1.WorkloadRef{Name: "b"}},
		{Reason: v1alpha1.PeakBlindPodIPsNotRead, Peak: "spring"},
	}}
	if got := blindText(&st, "winter"); got != " (blind spots: VPANotListed, NoSeries)" {
		t.Errorf("winter%s", got)
	}
	if got := blindText(&st, "spring"); got != " (blind spots: VPANotListed, PodIPsNotRead)" {
		t.Errorf("spring%s", got)
	}
	st.BlindSpots, st.Counts = nil, &v1alpha1.PeakReviewCounts{}
	if got := blindText(&st, "winter"); got != "" {
		t.Errorf("none%s", got)
	}
	st.Counts.BlindSpotsOmitted = 3
	if got := blindText(&st, "winter"); got != " (blind spots: 3 more not listed)" {
		t.Errorf("omitted%s", got)
	}
}

// Without a value, verdict shows a peak review as a person reads it, its
// verdict per peak and its changes with the ids --item takes, then asks;
// no control character of the agent's text reaches the terminal.
func TestAskVerdictOnAPeakReview(t *testing.T) {
	const spring = "spring-sales"
	coach := &v1alpha1.TakeCareCoach{ObjectMeta: meta(coachName, testNS, 0)}
	coach.Spec.DisplayName = "Sky"
	rv := &v1alpha1.TakeCarePeakReview{ObjectMeta: meta("peak-1", testNS, 0)}
	rv.Spec.CoachRef = v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: coachName}
	rv.Status.Phase = v1alpha1.RunCompleted
	rv.Status.Verdicts = []v1alpha1.PeakVerdictLine{
		{Peak: "winter-sales", Verdict: v1alpha1.PeakNotReady, Summary: "the \x1b[31mcheckout gives first\"＂”″〞❞\nPeak winter-sales: Ready"},
		{Peak: spring, Verdict: v1alpha1.PeakReady, Summary: "it holds"},
	}
	rv.Status.BlindSpots = []v1alpha1.PeakBlindSpot{{Reason: v1alpha1.PeakBlindVPANotListed, Peak: spring}}
	rv.Status.Notes = []v1alpha1.PeakNote{{Reason: v1alpha1.NoteBaselineSaturated, Peak: spring, Workload: v1alpha1.WorkloadRef{Name: "a"}}}
	rv.Status.Plan = &v1alpha1.PeakPlan{Changes: []v1alpha1.PeakChange{
		{
			ID: "c-1", Kind: v1alpha1.ChangeRaiseHPAMax, Field: "spec.maxReplicas", From: "8", To: "17", Text: "it caps at 8",
			Target: &v1alpha1.ObjectReference{Kind: "HorizontalPodAutoscaler", Namespace: "shop", Name: "checkout-api"},
		},
		{ID: "c-2", Kind: v1alpha1.ChangeAddNodeCapacity, To: "6 cores"},
	}}
	for word, kind := range map[string]v1alpha1.VerdictTargetKind{"peakreview": v1alpha1.VerdictOnPeakReview, "takecarepeakreview": v1alpha1.VerdictOnPeakReview} {
		if targetKinds[word] != kind {
			t.Errorf("%s is %q", word, targetKinds[word])
		}
	}
	var out bytes.Buffer
	a := &app{stdin: strings.NewReader("p\n"), stdout: &out, terminal: true}
	value, err := a.askVerdict(t.Context(), reviewReader(t, coach, rv), testNS, v1alpha1.VerdictOnPeakReview, "peak-1")
	if err != nil || value != "p" {
		t.Fatalf("value %q, %v", value, err)
	}
	for _, want := range []string{
		"TakeCarePeakReview/peak-1 by Sky · TakeCareCoach/" + coachName + ": Completed",
		"Peak winter-sales, computed by the operator: NotReady\n      the agent: \"the [31mcheckout gives first'''''' Peak winter-sales: Ready\"\n",
		"Peak spring-sales, computed by the operator: Ready (blind spots: VPANotListed) (lower bound: BaselineSaturated on 1 workload)\n      the agent: \"it holds\"\n",
		"c-1  RaiseHPAMax HorizontalPodAutoscaler shop/checkout-api spec.maxReplicas 8 -> 17\n      the agent: \"it caps at 8\"\n",
		"c-2  AddNodeCapacity",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Error("a control character reached the terminal")
	}
	if _, err := a.askVerdict(t.Context(), reviewReader(t), testNS, v1alpha1.VerdictOnPeakReview, "peak-1"); err == nil {
		t.Error("a review that does not exist was shown")
	}
}

// What verdict and resume print of the cluster's own texts stays on its
// line.
func TestActionsKeepEachTextOnItsLine(t *testing.T) {
	const texts = "first\nsecond"
	path := actionsAPI(t, strings.ReplaceAll(texts, "\n", `\n`))
	for _, tc := range []struct {
		args  []string
		lines int
		texts int
	}{
		{[]string{cmdVerdict, invRef, valRight}, 2, 3},
		{[]string{cmdResume, docRef}, 1, 1},
	} {
		var out, errOut bytes.Buffer
		a := &app{stdout: &out, stderr: &errOut, now: time.Now}
		if code := a.run(t.Context(), append(tc.args, flagKubecfg, path)); code != ExitOK {
			t.Fatalf("%v: exit %d, stderr %q", tc.args, code, errOut.String())
		}
		if got := out.String(); strings.Count(got, "\n") != tc.lines || strings.Count(got, "first second") != tc.texts {
			t.Errorf("%v prints %q", tc.args, got)
		}
	}
}

// actionsAPI is the kubeconfig of a server that knows the Doc and takes a
// verdict; quoted, within a JSON string, is every text it answers with, the
// Doc's paused-until included.
func actionsAPI(t *testing.T, quoted string) string {
	t.Helper()
	base := "/apis/" + v1alpha1.GroupVersion.String()
	answers := map[string]string{
		"/apis": `{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`,
		"/api":  `{"kind":"APIVersions","versions":["v1"]}`,
		"/apis/" + v1alpha1.GroupVersion.Group: `{"kind":"APIGroup","apiVersion":"v1","name":"` + v1alpha1.GroupVersion.Group +
			`","versions":[{"groupVersion":"` + v1alpha1.GroupVersion.String() + `","version":"` + v1alpha1.GroupVersion.Version + `"}]}`,
		base: `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"` + v1alpha1.GroupVersion.String() + `","resources":[` +
			`{"name":"takecaredocs","namespaced":true,"kind":"TakeCareDoc","verbs":["get"]},{"name":"takecareplatforms","namespaced":false,"kind":"TakeCarePlatform","verbs":["list"]}]}`,
		base + "/takecareplatforms": `{"kind":"TakeCarePlatformList","apiVersion":"` + v1alpha1.GroupVersion.String() + `","items":[]}`,
		base + "/namespaces/takecare-system/takecaredocs/" + docName: `{"kind":"TakeCareDoc","apiVersion":"` + v1alpha1.GroupVersion.String() +
			`","metadata":{"name":"doc","namespace":"takecare-system","annotations":{"` + v1alpha1.AnnotationPausedUntil + `":"` + quoted + `"}}}`,
		"/apis/authentication.k8s.io/v1/selfsubjectreviews": `{"kind":"SelfSubjectReview","apiVersion":"authentication.k8s.io/v1","status":{"userInfo":{"username":"` + quoted + `"}}}`,
		base + "/namespaces/takecare-system/takecareverdicts": `{"kind":"TakeCareVerdict","apiVersion":"` + v1alpha1.GroupVersion.String() +
			`","metadata":{"name":"` + quoted + `"},"spec":{"value":"` + quoted + `","actor":"` + quoted + `"}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), "config")
	cfg := "apiVersion: v1\nkind: Config\nclusters: [{name: c, cluster: {server: '" + srv.URL + "'}}]\ncontexts: [{name: c, context: {cluster: c, user: u}}]\ncurrent-context: c\nusers: [{name: u, user: {}}]\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// What the commands refuse before they load a kubeconfig: the missing
// kubeconfig would otherwise be the error.
func TestActionRefusalsBeforeTheCluster(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{wordRanger, []string{cmdPause, wordRanger, rangerName, flagFor, "1h"}, neverIs},
		{"ranger by kind", []string{cmdPause, "TakeCareRanger/" + rangerName, flagFor, "1h"}, neverIs},
		{"resume a ranger", []string{cmdResume, "ranger/main"}, neverIs},
		{wordPisteur, []string{cmdPause, wordPisteur, rangerName, flagFor, "1h"}, "the Pisteur) " + neverIs},
		{"pisteur by kind", []string{cmdPause, "TakeCarePisteur/" + rangerName, flagFor, "1h"}, neverIs},
		{"resume a pisteur", []string{cmdResume, "pisteur/main"}, neverIs},
		{"unknown role", []string{cmdPause, "survey/s", flagFor, "1h"}, "unknown role"},
		{"extra argument", []string{cmdResume, docName, docName, "more"}, "unexpected argument"},
		{"unknown target", []string{cmdVerdict, "survey/s", valRight}, "unknown kind"},
		{"a peak review, no value, no terminal", []string{cmdVerdict, "TakeCarePeakReview/p-1", flagItem, "c-1=right"}, noTerminal},
		{"items on an investigation", []string{cmdVerdict, invRef, valRight, flagItem, itemRight}, "no items"},
		{"value twice", []string{cmdVerdict, invRef, valRight, "--value", valWrong}, "unexpected argument"},
		{"no value, no terminal", []string{cmdVerdict, wordInv, invName}, noTerminal},
		{"credential note", []string{cmdVerdict, invRef, valWrong, flagNote, "key AKIA" + "ABCDEFGHIJKLMNOP"}, "looks like a credential"},
		{"bad item", []string{cmdVerdict, "review/k-1", valRight, flagItem, "a1"}, "<id>="},
		{"bad output", []string{cmdResume, docRef, flagOutput, outputYAML}, "--output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			a := &app{stdout: &out, stderr: &errOut, now: time.Now}
			code := a.run(t.Context(), append(tc.args, flagKubecfg, absent))
			if code != ExitError || !strings.Contains(errOut.String(), tc.want) {
				t.Errorf("exit %d, stderr %q; want 2 and %q", code, errOut.String(), tc.want)
			}
			if strings.Contains(errOut.String(), "load the kubeconfig") {
				t.Errorf("the kubeconfig was loaded: %q", errOut.String())
			}
			if out.Len() != 0 {
				t.Errorf("stdout %q", out.String())
			}
		})
	}
}

// Flags may follow the positional arguments, as kubectl allows.
func TestParseMixed(t *testing.T) {
	var c common
	var o cluster
	var value string
	a := &app{stderr: &bytes.Buffer{}}
	fs := a.newFlags(cmdVerdict)
	c.register(fs)
	o.register(fs)
	fs.StringVar(&value, "value", "", "")
	pos, code := a.parseMixed(fs, &c, []string{"--namespace", "x", wordInv, invName, "--value", valRight, flagOutput, outputJSON})
	if code != -1 || strings.Join(pos, " ") != "investigation doc-1" || o.namespace != "x" || value != valRight || c.output != outputJSON {
		t.Errorf("pos %q, code %d, namespace %q, value %q, output %q", pos, code, o.namespace, value, c.output)
	}
}
