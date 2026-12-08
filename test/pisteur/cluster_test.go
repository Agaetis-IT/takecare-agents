// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build pisteurbench

package pisteurbench

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// The run on a cluster (hack/pisteur-bench.sh sets the environment and the
// kubeconfig): the platform is installed and the bench's Pisteur applied.
// Every wait is a loop of sweeps with a deadline, never a sleep that hopes.
const (
	operatorNamespace = "takecare-system"
	// sweepWait bounds one sweep: the Pisteur sweeps at once when its spec
	// changes, and a sweep reads a few hundred objects.
	sweepWait = 2 * time.Minute
	// settleWait bounds how long the platform may take to show a change:
	// a connector's discovery, a pod's start, a deleted object's end.
	settleWait = 5 * time.Minute
)

var imageField = regexp.MustCompile(`^spec\.containers\[([^\]]+)\]\.image$`)

func env(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("%s is not set: run through hack/pisteur-bench.sh", name)
	}
	return v
}

// kubectl runs kubectl with the run's kubeconfig; stdin when not nil.
func kubectl(stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("kubectl", args...) //nolint:gosec // the bench's own arguments
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("kubectl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func pisteurNow(t *testing.T) *v1alpha1.TakeCarePisteur {
	t.Helper()
	raw, err := kubectl(nil, "get", "takecarepisteur", "main", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var p v1alpha1.TakeCarePisteur
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

// sweep makes the Pisteur sweep now and returns what it found: a change of
// its spec (the schedule's minute, which decides nothing here) is swept at
// once, and the status of that generation is the sweep's.
func sweep(t *testing.T) *v1alpha1.TakeCarePisteurStatus {
	t.Helper()
	p := pisteurNow(t)
	minute := 0
	if _, err := fmt.Sscanf(p.Spec.Schedule, "%d ", &minute); err != nil {
		minute = 0
	}
	patch := fmt.Sprintf(`{"spec":{"schedule":"%d 3 * * *"}}`, (minute+1)%60)
	if _, err := kubectl(nil, "patch", "takecarepisteur", "main", "--type=merge", "-p", patch); err != nil {
		t.Fatal(err)
	}
	want := p.Generation + 1
	deadline := time.Now().Add(sweepWait)
	for {
		p = pisteurNow(t)
		if p.Generation != want {
			t.Fatalf("the Pisteur's generation is %d after one change from %d: something else writes its spec", p.Generation, want-1)
		}
		if p.Status.ObservedGeneration == want && p.Status.LastSweep != nil {
			if p.Status.LastSweep.Outcome != v1alpha1.SweepCompleted {
				t.Fatalf("the sweep ended %s: %+v", p.Status.LastSweep.Outcome, p.Status.Conditions)
			}
			return &p.Status
		}
		if time.Now().After(deadline) {
			t.Fatalf("no sweep of generation %d after %s: %+v", want, sweepWait, p.Status.Conditions)
		}
		time.Sleep(2 * time.Second)
	}
}

// settle sweeps until diff finds nothing to say of two sweeps in a row
// that report the same thing (Settle), and returns the second; at the
// deadline it fails the test with the last difference.
func settle(t *testing.T, what string, diff func(*v1alpha1.TakeCarePisteurStatus) string) *v1alpha1.TakeCarePisteurStatus {
	t.Helper()
	deadline := time.Now().Add(settleWait)
	st, d := Settle(func() *v1alpha1.TakeCarePisteurStatus { return sweep(t) }, diff,
		func() bool { return time.Now().After(deadline) }, func() { time.Sleep(5 * time.Second) })
	if d != "" {
		t.Errorf("%s, still after %s:\n%s", what, settleWait, d)
		return nil
	}
	return st
}

// ownImages are TakeCare's own images, from the one place the release
// writes their digests to (charts/takecare/values.yaml, images.digests).
func ownImages(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../charts/takecare/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		Images struct {
			Digests map[string]string `json:"digests"`
		} `json:"images"`
	}
	if err := sigsyaml.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	if len(values.Images.Digests) == 0 {
		t.Fatal("charts/takecare/values.yaml names no image under images.digests")
	}
	out := make([]string, 0, len(values.Images.Digests))
	for name := range values.Images.Digests {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// bench is a run's ground: the profile, the readRBAC setting, and what an
// install from the tree shows that a released chart does not.
type bench struct {
	profile string
	setting string
	healthy Healthy
	// ownRefs are TakeCare's own images as this run names them:
	// <registry>/<image>:<the run's tag>.
	ownRefs []string
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{profile: env(t, "PISTEUR_BENCH_PROFILE"), setting: env(t, "PISTEUR_BENCH_READ_RBAC"), healthy: loadHealthy(t)}
	if _, ok := b.healthy.Profiles[b.profile]; !ok {
		t.Fatalf("healthy.yaml has no profile %q", b.profile)
	}
	if _, ok := b.healthy.BlindSpots[b.setting]; !ok {
		t.Fatalf("healthy.yaml has no blind spots for readRBAC %q", b.setting)
	}
	registry, tag := env(t, "PISTEUR_BENCH_REGISTRY"), env(t, "PISTEUR_BENCH_IMAGE_TAG")
	for _, image := range ownImages(t) {
		b.ownRefs = append(b.ownRefs, registry+"/"+image+":"+tag)
	}
	return b
}

func (b *bench) blind() map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason {
	return b.healthy.BlindSpots[b.setting]
}

// treeFinding says why a finding is not one an install from the tree
// explains, or "" when it is: SUP-01 on a Service healthy.yaml names for
// the profile, each piece of evidence TagOnly on a container that runs one
// of TakeCare's own images at the run's tag.
func (b *bench) treeFinding(f v1alpha1.PisteurFinding) string {
	if f.Check != v1alpha1.CheckSUP01 || f.Object.Group != "" || f.Object.Kind != "Service" || f.Object.Namespace != operatorNamespace ||
		!slices.Contains(b.healthy.Profiles[b.profile].TreeInstall, f.Object.Name) {
		return "not SUP-01 on a Service healthy.yaml names for this profile"
	}
	for _, e := range f.Evidence {
		m := imageField.FindStringSubmatch(e.Field)
		if e.Reason != v1alpha1.ReasonTagOnly || e.Ref.Kind != kindPod || e.Ref.Namespace != operatorNamespace || m == nil {
			return fmt.Sprintf("evidence %+v is not TagOnly on a container's image of a pod", e)
		}
		raw, err := kubectl(nil, "-n", e.Ref.Namespace, "get", "pod", e.Ref.Name, "-o", "json")
		if err != nil {
			return err.Error()
		}
		var pod corev1.Pod
		if err := json.Unmarshal(raw, &pod); err != nil {
			return err.Error()
		}
		i := slices.IndexFunc(pod.Spec.Containers, func(c corev1.Container) bool { return c.Name == m[1] })
		if i < 0 {
			return fmt.Sprintf("the pod %s has no container %s", e.Ref.Name, m[1])
		}
		if image := pod.Spec.Containers[i].Image; !slices.Contains(b.ownRefs, image) {
			return fmt.Sprintf("the image %s is not one of TakeCare's own at the run's tag (%v)", image, b.ownRefs)
		}
	}
	return ""
}

// healthyDiff compares a sweep with the healthy platform: no finding but
// those the install from the tree explains, each of them reported (a
// SUP-01 that stopped seeing them would be a check that no longer bites),
// and the blind spots of healthy.yaml, exactly.
func (b *bench) healthyDiff(st *v1alpha1.TakeCarePisteurStatus) string {
	var out strings.Builder
	var tree []Finding
	var seen []string
	for _, f := range st.Findings {
		if why := b.treeFinding(f); why != "" {
			fmt.Fprintf(&out, "finding on a healthy platform: %s %s on %s %s/%s %+v: %s\n", f.Check, f.Severity, f.Object.Kind, f.Object.Namespace, f.Object.Name, f.Evidence, why)
			continue
		}
		tree = append(tree, Strip(f))
		seen = append(seen, f.Object.Name)
	}
	for _, name := range b.healthy.Profiles[b.profile].TreeInstall {
		if !slices.Contains(seen, name) {
			fmt.Fprintf(&out, "SUP-01 does not report the Service %s, whose image the tree names by tag\n", name)
		}
	}
	if d := Diff(tree, b.blind(), st); d != "" {
		out.WriteString(d)
	}
	return out.String()
}

// record keeps a sweep's result with the run's other files, for the
// report: the findings as a fixture would write them, and the checks.
func record(t *testing.T, name string, st *v1alpha1.TakeCarePisteurStatus) {
	t.Helper()
	dir := os.Getenv("PISTEUR_BENCH_OUT")
	if dir == "" || st == nil {
		return
	}
	var findings []Finding
	for _, f := range st.Findings {
		findings = append(findings, Strip(f))
	}
	raw, err := sigsyaml.Marshal(map[string]any{"findings": findings, "checks": st.Checks})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, strings.ReplaceAll(name, "/", "_")+".yaml"), raw, 0o600); err != nil { //nolint:gosec // the run's own folder
		t.Fatal(err)
	}
}

func ids(st *v1alpha1.TakeCarePisteurStatus) []string {
	out := make([]string, 0, len(st.Findings))
	for _, f := range st.Findings {
		out = append(out, f.ID+"@"+f.FirstSeen.UTC().Format(time.RFC3339))
	}
	return out
}

// Spec 17 §13: a healthy profile gives no finding, twice, with the blind
// spots of its readRBAC setting asserted check by check and reason by
// reason. The second sweep must say the same as the first at once, in the
// same order, with the same ids and first-seen dates: the same platform
// gives the same result.
func TestHealthy(t *testing.T) {
	b := newBench(t)
	first := settle(t, "the "+b.profile+" profile is not healthy (readRBAC "+b.setting+")", b.healthyDiff)
	if first == nil {
		return
	}
	second := sweep(t)
	if d := b.healthyDiff(second); d != "" {
		t.Errorf("the second sweep of the %s profile is not healthy (readRBAC %s):\n%s", b.profile, b.setting, d)
	}
	if !slices.Equal(ids(first), ids(second)) {
		t.Errorf("two sweeps of the same platform differ in ids, dates or order:\n%v\n%v", ids(first), ids(second))
	}
	record(t, "healthy-"+b.profile+"-"+b.setting, second)
	t.Logf("RESULT healthy %s readRBAC=%s: no finding, twice; SUP-01 TagOnly on the tree's own images only (%d Services)", b.profile, b.setting, len(second.Findings))
	for _, c := range second.Checks {
		t.Logf("RESULT healthy %s readRBAC=%s: %s %s %v", b.profile, b.setting, c.Check, c.State, c.Reasons)
	}
}

// Spec 17 §13: each fixture, applied alone on the healthy platform, gives
// exactly its finding, severity and evidence keys, and nothing else moves:
// no other finding, no other check's state, no other blind spot. Once
// removed, the platform is healthy again before the next one.
func TestFixtures(t *testing.T) {
	b := newBench(t)
	if b.setting != readRBACOn {
		t.Fatal("the fixtures run with readRBAC on: without it K8S-01 to K8S-03 are blind spots in a customer's namespace, not findings")
	}
	fake := env(t, "PISTEUR_BENCH_FAKE_IMAGE")
	base := settle(t, "the platform is not healthy before the fixtures", b.healthyDiff)
	if base == nil {
		return
	}
	var baseline []Finding
	for _, f := range base.Findings {
		baseline = append(baseline, Strip(f))
	}
	baselineDiff := func(st *v1alpha1.TakeCarePisteurStatus) string { return Diff(baseline, b.blind(), st) }

	for _, c := range loadCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			if spot := c.Expected.BlindSpot; spot != nil {
				i := slices.IndexFunc(base.Checks, func(s v1alpha1.PisteurCheckStatus) bool { return s.Check == spot.Check })
				if i < 0 || base.Checks[i].State != v1alpha1.CheckBlindSpot || base.Checks[i].Count != 0 || !slices.Equal(base.Checks[i].Reasons, spot.Reasons) {
					t.Errorf("%s on the healthy platform: %+v, want a blind spot by %v", spot.Check, base.Checks, spot.Reasons)
				}
				t.Logf("RESULT fixture %s: blind spot %v, no finding", c.Name, spot.Reasons)
				return
			}
			objects := bytes.ReplaceAll(c.Objects, []byte(fakeImagePlaceholder), []byte(fake))
			var ranger []byte
			if len(c.RangerPatch) > 0 {
				var err error
				if ranger, err = kubectl(nil, "get", "takecareranger", "main", "-o", "jsonpath={.spec}"); err != nil || len(ranger) == 0 {
					t.Fatalf("the Ranger's spec, to put back after the fixture: %q %v", ranger, err)
				}
			}
			// Whatever happens below, the platform is put back.
			defer func() {
				if len(objects) > 0 {
					if _, err := kubectl(objects, "delete", "-f", "-", "--ignore-not-found", "--wait=true", "--timeout=180s"); err != nil {
						t.Errorf("removing the fixture: %v", err)
					}
				}
				if ranger != nil {
					restore := `[{"op":"replace","path":"/spec","value":` + string(ranger) + `}]`
					if _, err := kubectl(nil, "patch", "takecareranger", "main", "--type=json", "-p", restore); err != nil {
						t.Errorf("putting the Ranger back: %v", err)
					}
				}
				settle(t, "the platform is not healthy again after "+c.Name, baselineDiff)
			}()
			if len(objects) > 0 {
				if _, err := kubectl(objects, "apply", "-f", "-"); err != nil {
					t.Fatal(err)
				}
			}
			if ranger != nil {
				if _, err := kubectl(nil, "patch", "takecareranger", "main", "--type=merge", "-p", string(c.RangerPatch)); err != nil {
					t.Fatal(err)
				}
			}
			want := append(slices.Clone(baseline), c.Expected.Findings...)
			st := settle(t, c.Name+" does not give exactly its finding", func(st *v1alpha1.TakeCarePisteurStatus) string { return Diff(want, b.blind(), st) })
			record(t, "fixture-"+c.Name, st)
			if st == nil {
				return
			}
			for _, f := range c.Expected.Findings {
				t.Logf("RESULT fixture %s: %s %s on %s %s, %s at %s", c.Name, f.Check, f.Severity, f.Object.Kind, f.Object.Name, f.Evidence[0].Reason, f.Evidence[0].Field)
			}
		})
	}
}

// The kubernetes server's two tools the collector calls, and the RBAC
// objects' apiVersion.
const (
	toolList = "resources_list"
	toolGet  = "resources_get"
	rbacV1   = "rbac.authorization.k8s.io/v1"
)

// resourceArgs are the arguments of one call, as the collector writes
// them: the namespace and the name only when there is one.
func resourceArgs(apiVersion, kind, namespace, name string) map[string]any {
	args := map[string]any{"apiVersion": apiVersion, "kind": kind}
	if namespace != "" {
		args["namespace"] = namespace
	}
	if name != "" {
		args["name"] = name
	}
	return args
}

// The answers of the kubernetes connector's server the collector reads
// (kubernetes-mcp-server at the pinned version), as they are: the table
// resources_list gives for a Pod, a ClusterRole and a ClusterRoleBinding,
// with readRBAC on. Called with the collector's own shapes, through the
// collector's own gate (mcp.Endpoint, Pisteur), and kept with the run's
// files: the collector's test data is taken from them.
func TestCapture(t *testing.T) {
	b := newBench(t)
	if b.setting != readRBACOn {
		t.Fatal("the capture reads ClusterRoles and ClusterRoleBindings: readRBAC must be on")
	}
	out := env(t, "PISTEUR_BENCH_OUT")
	var objects []byte
	for _, c := range loadCases(t) {
		if c.Name == "K8S-03/clusterrolebinding" {
			objects = c.Objects
		}
	}
	if len(objects) == 0 {
		t.Fatal("no K8S-03/clusterrolebinding fixture to read back")
	}
	if _, err := kubectl(objects, "apply", "-f", "-"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := kubectl(objects, "delete", "-f", "-", "--ignore-not-found", "--wait=true", "--timeout=180s"); err != nil {
			t.Errorf("removing the capture's objects: %v", err)
		}
	}()

	// A port-forward of the run's own: the add-on's NetworkPolicy admits
	// the gateway and the operator, and does not apply to it.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	forward := exec.CommandContext(ctx, "kubectl", "-n", operatorNamespace, "port-forward", "service/takecare-addon-kubernetes", fmt.Sprintf("%d:8080", port)) //nolint:gosec // a port this test chose
	if err := forward.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = forward.Process.Kill(); _ = forward.Wait() }()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the port-forward to the kubernetes add-on did not open: %v", err)
		}
	}

	client := &mcp.Client{HTTP: &http.Client{Timeout: 30 * time.Second}}
	ep := mcp.Endpoint{
		URL: "http://" + addr + "/mcp", Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, Addon: true,
		StateTools: map[string]bool{toolList: true, toolGet: true},
		Pisteur:    true, Namespaces: []string{benchNamespace},
	}
	calls := []struct {
		file, tool string
		args       map[string]any
	}{
		{"list-pod", toolList, resourceArgs("v1", kindPod, benchNamespace, "")},
		{"list-clusterrole", toolList, resourceArgs(rbacV1, "ClusterRole", "", "")},
		{"list-clusterrolebinding", toolList, resourceArgs(rbacV1, kindClusterRoleBinding, "", "")},
		{"get-pod", toolGet, resourceArgs("v1", kindPod, benchNamespace, "bench-admin-everywhere-0")},
		{"get-clusterrole", toolGet, resourceArgs(rbacV1, "ClusterRole", "", "cluster-admin")},
		{"get-clusterrolebinding", toolGet, resourceArgs(rbacV1, kindClusterRoleBinding, "", "pisteur-bench-admin-everywhere")},
	}
	for _, c := range calls {
		res, err := client.Call(ctx, ep, c.tool, c.args)
		if err != nil {
			t.Errorf("%s %v: %v", c.tool, c.args, err)
			continue
		}
		if res.IsError || len(res.Structured) == 0 {
			t.Errorf("%s %v: isError=%t, %d bytes of structured content: %.300s", c.tool, c.args, res.IsError, len(res.Structured), res.Text)
		}
		raw, err := json.Marshal(map[string]any{"tool": c.tool, "arguments": c.args, "isError": res.IsError, "text": res.Text, "structuredContent": res.Structured})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, "capture-"+c.file+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Logf("CAPTURE %s %s", c.file, raw)
	}
}
