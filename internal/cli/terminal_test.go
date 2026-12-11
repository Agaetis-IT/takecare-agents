// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"strings"
	"testing"
	"unicode"
)

// screenTrap is a text a cluster object or a model could hold: a colour, a
// hyperlink, a clipboard write, a screen clear through the one-rune C1
// introducer, a bidi override, and a line break that draws a row.
const screenTrap = "x\x1b[31mred\x1b]8;;https://x.example\x1b\\link\x1b]8;;\x1b\\\x1b]52;c;aGk=\x07\u009b2J\u202Eevil\r\n  forged-row\tcell"

// assertTerminalSafe fails when out holds a control or format character
// other than a line break, or a line screenTrap drew.
func assertTerminalSafe(t *testing.T, out string) {
	t.Helper()
	for _, r := range out {
		if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			t.Errorf("output holds %U:\n%q", r, out)
			return
		}
	}
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "forged-row") {
			t.Errorf("a value drew its own line:\n%s", out)
		}
	}
}

func TestStatusTextIsTerminalSafe(t *testing.T) {
	c := Condition{Type: "Reachable", Status: "False", Reason: screenTrap, Message: screenTrap}
	s := &Status{
		Namespace: testNS,
		Platforms: []Platform{{Name: "main", Conditions: []Condition{c}}},
		Roles: []Role{{Kind: "TakeCareDoc", Name: "doc", DisplayName: screenTrap, Level: screenTrap, Ready: &c, Conditions: []Condition{c},
			BlindSpots: []BlindSpot{{Entity: screenTrap, Reason: screenTrap, Message: screenTrap}}}},
		Connectors:     []Connector{{Name: "slack", Types: []string{screenTrap}, Ready: &c, MapRevision: screenTrap}},
		Surveys:        []RunRecord{{Name: "s", Phase: screenTrap, Trigger: screenTrap, Reason: screenTrap, Created: testNow}},
		Investigations: []RunRecord{{Name: "i", Phase: "Failed", Trigger: screenTrap, Reason: screenTrap, Created: testNow}},
		NotReady:       []string{screenTrap},
	}
	var out bytes.Buffer
	if err := s.write(&out, testNow); err != nil {
		t.Fatal(err)
	}
	assertTerminalSafe(t, out.String())
}

func TestDiscoverTextIsTerminalSafe(t *testing.T) {
	d := &Discover{
		Namespace: testNS, Intendant: "intendant", MapConnector: screenTrap, ServedRevision: screenTrap, Command: "kubectl create -f -\n",
		Survey: &DiscoveredSurvey{
			RunRecord:   RunRecord{Name: "s", Phase: screenTrap, Trigger: screenTrap, Reason: screenTrap, Created: testNow},
			MapRevision: screenTrap,
			Layers:      []SurveyLayer{{Name: screenTrap, NotSeen: []NotSeen{{Ref: screenTrap, Reason: screenTrap}}}},
			BlindSpots:  []BlindSpot{{Entity: screenTrap, Reason: screenTrap, Message: screenTrap}},
		},
	}
	var out bytes.Buffer
	if err := d.write(&out, testNow); err != nil {
		t.Fatal(err)
	}
	assertTerminalSafe(t, out.String())
}

func TestValidateFaultsAreTerminalSafe(t *testing.T) {
	var out bytes.Buffer
	a := &app{stdout: &out}
	if err := a.printValidation(Validation{MapDir: "map", Faults: []string{"map/service/a.yaml: " + screenTrap}, QuestionsDir: "q", QuestionFaults: []string{screenTrap}}); err != nil {
		t.Fatal(err)
	}
	assertTerminalSafe(t, out.String())
}

func TestErrorsAndWarningsAreTerminalSafe(t *testing.T) {
	var errOut bytes.Buffer
	a := &app{stderr: &errOut}
	a.warnSkew(common{}, &VersionSkew{Message: screenTrap})
	assertTerminalSafe(t, errOut.String())
	// An error keeps its line breaks and tabs (some span lines), not its
	// other controls.
	errOut.Reset()
	a.fail("read the cluster: %v", screenTrap)
	if strings.ContainsFunc(errOut.String(), func(r rune) bool {
		return r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r))
	}) {
		t.Errorf("stderr holds a control sequence: %q", errOut.String())
	}
}
