// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/equipment/listfile"
)

const (
	equipmentCM     = "survey-intendant-q6w6z-equipment"
	flagEquipFile   = "--equipment-file"
	equipmentPath   = "base-camp/equipment.yaml"
	equipmentHeader = "# The base camp's equipment list, reviewed by the platform team."
)

func eqd(n int) string { return fmt.Sprintf("sha256:%064x", n) }

// equipmentFile is a list a team wrote, with its comments.
var equipmentFile = equipmentHeader + `
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareEquipmentList
metadata:
  name: main
spec:
  enforcement: Enforce # switched after the Audit window
  mcpServers:
    - name: kubernetes
      addon: kubernetes
      toolsDigests: ["` + eqd(1) + `"]
    - name: gone
      addon: gone
      toolsDigests: ["` + eqd(2) + `"]
  instructions:
    - role: Doc
      digests: ["` + eqd(9) + `"]
`

func eqProposal(action v1alpha1.ProposalAction, kind v1alpha1.EquipmentKind, name, entry string, evidence ...string) v1alpha1.EquipmentProposal {
	return v1alpha1.EquipmentProposal{ID: equipment.ProposalID(action, kind, name), Action: action, Kind: kind, Name: name, Entry: entry, Evidence: evidence}
}

// fixtureEquipment are an Add, an Update, a Remove of an MCP server, an
// Add of instructions, and an Update whose entry is full.
func fixtureEquipment() []v1alpha1.EquipmentProposal {
	return []v1alpha1.EquipmentProposal{
		eqProposal(v1alpha1.ProposalAdd, v1alpha1.EquipmentKindMcpServer, "shop", "name: shop\ntoolsDigests:\n- "+eqd(5)+"\nurl: https://runbooks.shop.example.internal/mcp\n", eqd(5)),
		eqProposal(v1alpha1.ProposalUpdate, v1alpha1.EquipmentKindMcpServer, "kubernetes", "addon: kubernetes\nname: kubernetes\ntoolsDigests:\n- "+eqd(1)+"\n- "+eqd(4)+"\n", "new "+eqd(4), "added tool get"),
		eqProposal(v1alpha1.ProposalRemove, v1alpha1.EquipmentKindMcpServer, "gone", ""),
		eqProposal(v1alpha1.ProposalAdd, v1alpha1.EquipmentKindInstructions, "Intendant", "digests:\n- "+eqd(8)+"\nrole: Intendant\n", eqd(8)),
		eqProposal(v1alpha1.ProposalUpdate, v1alpha1.EquipmentKindMcpServer, "full", "", v1alpha1.EvidenceEntryFull, "new "+eqd(6)),
	}
}

// equipmentObjects are the review fixture's survey with equipment
// proposals: the first in its status, all in its equipment ConfigMap.
func equipmentObjects(props ...v1alpha1.EquipmentProposal) []client.Object {
	objs := surveyObjects(v1alpha1.RunCompleted, true)
	s := objs[0].(*v1alpha1.TakeCareSurvey)
	s.Status.EquipmentProposals = &v1alpha1.EquipmentProposals{Items: props[:1], ConfigMap: equipmentCM}
	data := map[string]string{"toolsets": "{}\n"}
	for _, p := range props {
		raw, _ := yaml.Marshal(p)
		data[p.ID] = string(raw)
		s.Status.EquipmentProposals.Counts.Total++
	}
	return append(objs, &corev1.ConfigMap{Name: equipmentCM, Namespace: testNS, Data: data})
}

func idOf(ps []v1alpha1.EquipmentProposal, name string) string {
	i := slices.IndexFunc(ps, func(p v1alpha1.EquipmentProposal) bool { return p.Name == name })
	return ps[i].ID
}

// Spec 18 §6.2: the accepted equipment proposals are written into the
// file after the Map's, its comments and enforcement kept, the result
// valid, the ids recorded; an entryFull Update is left for later.
func TestReviewEquipment(t *testing.T) {
	dir, state, files := t.TempDir(), t.TempDir(), t.TempDir()
	writeTree(t, dir, fixtureMap)
	path := filepath.Join(files, equipmentPath)
	writeEquipment(t, path, equipmentFile)
	props := fixtureEquipment()
	r := reviewReader(t, equipmentObjects(props...)...)
	run := runReviewWith(t, r, "", flagAccept, acceptAll, flagNoCommit, flagMapDir, dir, flagStateDir, state, flagEquipFile, path, flagOutput, outputJSON)
	if run.code != ExitOK {
		t.Fatalf("review: exit %d, stdout %s, stderr %s", run.code, run.stdout, run.stderr)
	}
	var res Review
	if err := json.Unmarshal([]byte(run.stdout), &res); err != nil {
		t.Fatalf("%v: %s", err, run.stdout)
	}
	full := idOf(props, "full")
	if res.EquipmentFile != path || !slices.Contains(res.Written, path) || len(res.Accepted) != 3+4 || slices.Contains(res.Accepted, full) {
		t.Errorf("result: %+v", res)
	}
	if !strings.Contains(run.stderr, full+" cannot be accepted, its entry is full") {
		t.Errorf("the entryFull proposal is not said: %s", run.stderr)
	}
	raw, err := os.ReadFile(path) //nolint:gosec // the test's file
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	for _, want := range []string{equipmentHeader, "# switched after the Audit window", "enforcement: Enforce", "name: shop", eqd(4), "role: Intendant"} {
		if !strings.Contains(out, want) {
			t.Errorf("the file lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "gone") {
		t.Errorf("the removed entry is still there:\n%s", out)
	}
	if faults, err := listfile.Check(t.Context(), raw); err != nil || len(faults) > 0 {
		t.Errorf("the written file does not validate: %v %v", faults, err)
	}
	record, err := os.ReadFile(filepath.Join(state, reviewRecord)) //nolint:gosec // the test's file
	if err != nil || !strings.Contains(string(record), idOf(props, "shop")) || strings.Contains(string(record), full) {
		t.Errorf("the review record: %v\n%s", err, record)
	}

	// Decided ids are hidden next time; the entryFull one stays shown,
	// and is still never accepted.
	run = runReviewWith(t, r, "", flagAccept, acceptAll, flagNoCommit, flagMapDir, dir, flagStateDir, state, flagEquipFile, path)
	if run.code != ExitOK || !strings.Contains(run.stdout, "nothing decided") {
		t.Errorf("second review: exit %d, stdout %q", run.code, run.stdout)
	}
	run = runReviewWith(t, r, "", flagAccept, full, flagNoCommit, flagMapDir, dir, flagStateDir, state, flagEquipFile, path)
	if run.code == ExitOK || !strings.Contains(run.stderr, "cannot be accepted") {
		t.Errorf("--accept of an entryFull proposal: exit %d, stderr %q", run.code, run.stderr)
	}
}

func writeEquipment(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A resulting list that does not validate writes nothing, exit 1: neither
// the file nor the review record.
func TestReviewEquipmentInvalidWritesNothing(t *testing.T) {
	dir, state, files := t.TempDir(), t.TempDir(), t.TempDir()
	writeTree(t, dir, fixtureMap)
	path := filepath.Join(files, equipmentPath)
	writeEquipment(t, path, equipmentFile)
	dup := eqProposal(v1alpha1.ProposalAdd, v1alpha1.EquipmentKindMcpServer, "again", "addon: kubernetes\nname: again\ntoolsDigests:\n- "+eqd(7)+"\n")
	run := runReviewWith(t, reviewReader(t, equipmentObjects(dup)...), "", flagAccept, dup.ID, flagNoCommit, flagMapDir, dir, flagStateDir, state, flagEquipFile, path, flagOutput, outputJSON)
	var res Review
	if err := json.Unmarshal([]byte(run.stdout), &res); err != nil {
		t.Fatalf("%v: %s", err, run.stdout)
	}
	if run.code != ExitFinding || len(res.EquipmentFaults) == 0 || !strings.Contains(strings.Join(res.EquipmentFaults, " "), "an addon is listed once") {
		t.Fatalf("exit %d, faults %v", run.code, res.EquipmentFaults)
	}
	if raw, _ := os.ReadFile(path); string(raw) != equipmentFile { //nolint:gosec // the test's file
		t.Errorf("the equipment file changed:\n%s", raw)
	}
	if _, err := os.Stat(filepath.Join(state, reviewRecord)); err == nil {
		t.Errorf("the review record was written")
	}
}

// A survey without equipment proposals never reads the equipment file:
// an absent one is no fault.
func TestReviewWithoutEquipment(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	writeTree(t, dir, fixtureMap)
	run := runReviewWith(t, reviewReader(t, surveyObjects(v1alpha1.RunCompleted, true)...), "",
		flagAccept, acceptAll, flagNoCommit, flagMapDir, dir, flagStateDir, state, flagEquipFile, filepath.Join(t.TempDir(), "absent", "equipment.yaml"))
	if run.code != ExitOK {
		t.Errorf("exit %d: %s %s", run.code, run.stdout, run.stderr)
	}
}

// Spec 13 §7, spec 18 §6.2: with equipment, review commits the file on
// its local branch in a repository with no remote, and runs no git verb
// but those it needs: never a push, a fetch or a remote.
func TestReviewEquipmentGitVerbs(t *testing.T) {
	repo := gitRepo(t)
	writeEquipment(t, filepath.Join(repo, equipmentPath), equipmentFile)
	mustGit(t, "add", "--all")
	mustGit(t, "commit", "--quiet", "--message", "the equipment list")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim, log := t.TempDir(), filepath.Join(t.TempDir(), "verbs")
	script := "#!/bin/sh\nprintf '%s\\n' \"$1\" >> '" + log + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // the test's shim, executable
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := runReviewWith(t, reviewReader(t, equipmentObjects(fixtureEquipment()[:4]...)...), "", flagAccept, acceptAll)
	if run.code != ExitOK {
		t.Fatalf("exit %d: %s %s", run.code, run.stdout, run.stderr)
	}
	raw, err := os.ReadFile(log) //nolint:gosec // the test's file
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{"rev-parse", "check-ref-format", "branch", cmdStatus, "switch", "add", "commit"}
	verbs := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if !slices.Contains(verbs, "commit") || !slices.Contains(verbs, "switch") {
		t.Fatalf("the shim did not see review's git calls: %q", verbs)
	}
	for _, verb := range verbs {
		if !slices.Contains(allowed, verb) {
			t.Errorf("review ran git %s, outside %v", verb, allowed)
		}
	}
	files := mustGit(t, "show", "--name-status", "--format=", "HEAD")
	for _, want := range []string{"M\t" + equipmentPath, "A\t.takecare/review.yaml"} {
		if !strings.Contains(files, want) {
			t.Errorf("the commit lacks %q:\n%s", want, files)
		}
	}
	if remotes := mustGit(t, "remote"); remotes != "" {
		t.Errorf("remotes %q", remotes)
	}
	if got := mustGit(t, "branch", "--show-current"); got != "takecare/review-"+surveyName {
		t.Errorf("branch %s", got)
	}
}

// Spec 18 §6.3, Q5 of the lot: validate --equipment checks the file
// alone, the Map too only with --map-dir; an invalid file is exit 1.
func TestValidateEquipment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "equipment.yaml")
	writeEquipment(t, path, equipmentFile)
	t.Chdir(t.TempDir()) // no map/ here: the Map is not read
	code, out, stderr := runValidate(t, "--equipment", path)
	if code != ExitOK || out != path+": valid\n" {
		t.Errorf("a valid file: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	broken := strings.Replace(equipmentFile, "addon: gone", "addon: kubernetes", 1)
	writeEquipment(t, path, broken)
	code, out, _ = runValidate(t, "--equipment", path, flagOutput, outputJSON)
	var v Validation
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	if code != ExitFinding || v.Valid || v.MapDir != "" || len(v.EquipmentFaults) == 0 {
		t.Errorf("an invalid file: exit %d, %+v", code, v)
	}
	dir := t.TempDir()
	writeTree(t, dir, fixtureMap)
	writeEquipment(t, path, equipmentFile)
	code, out, _ = runValidate(t, "--equipment", path, flagMapDir, dir)
	if code != ExitOK || out != dir+": valid, 5 entries\n"+path+": valid\n" {
		t.Errorf("with --map-dir: exit %d, stdout %q", code, out)
	}
}
