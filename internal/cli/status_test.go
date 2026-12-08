// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
)

const (
	testNS         = "takecare-system"
	alertName      = "HighErrorRate"
	reasonTimedOut = "TimedOut"
	cmdStatus      = "status"
	cmdVersion     = "version"
	flagOutput     = "--output"
)

var testNow = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

func cond(typ string, status metav1.ConditionStatus, reason, message string) metav1.Condition {
	return metav1.Condition{Type: typ, Status: status, Reason: reason, Message: message}
}

func meta(name, ns string, age time.Duration) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: ns, CreationTimestamp: metav1.NewTime(testNow.Add(-age))}
}

// fixtures is an install with one of each kind, a few faults, and six
// surveys, one more than status shows.
func fixtures() []client.Object {
	readyTrue := cond(v1alpha1.ConditionReady, metav1.ConditionTrue, "Ready", "")
	objs := make([]client.Object, 0, 16)
	objs = append(objs,
		&v1alpha1.TakeCarePlatform{ObjectMeta: meta("main", "", time.Hour), Status: v1alpha1.TakeCarePlatformStatus{Conditions: []metav1.Condition{
			readyTrue,
			cond(v1alpha1.ConditionProductionReady, metav1.ConditionFalse, "Gaps", "2 advisory gaps"),
		}}},
		&v1alpha1.TakeCareDoc{ObjectMeta: meta("doc", testNS, time.Hour), Status: v1alpha1.TakeCareDocStatus{RoleStatus: v1alpha1.RoleStatus{
			Level: v1alpha1.LevelPractitioner,
			Conditions: []metav1.Condition{
				readyTrue,
				cond(v1alpha1.ConditionDegraded, metav1.ConditionTrue, v1alpha1.ReasonBlindSpots, "1 entity not covered"),
				cond(v1alpha1.ConditionConnectorsReady, metav1.ConditionTrue, "Ready", ""),
			},
			BlindSpots: []v1alpha1.BlindSpot{{Entity: "service/billing-api", Reason: v1alpha1.BlindSpotNotValidated, Message: "the entry is proposed"}},
		}}},
		&v1alpha1.TakeCareIntendant{ObjectMeta: meta("intendant", testNS, time.Hour), Status: v1alpha1.TakeCareIntendantStatus{RoleStatus: v1alpha1.RoleStatus{
			Level: v1alpha1.LevelApprentice,
			Conditions: []metav1.Condition{
				cond(v1alpha1.ConditionReady, metav1.ConditionFalse, "ConnectorsNotReady", "map is not Ready"),
				cond(v1alpha1.ConditionConnectorsReady, metav1.ConditionFalse, "NotReady", "map"),
				// Degraded is good when False: not shown.
				cond(v1alpha1.ConditionDegraded, metav1.ConditionFalse, "Complete", "the scope is covered"),
			},
		}}},
		// Another namespace's role is not shown.
		&v1alpha1.TakeCareDoc{ObjectMeta: meta("elsewhere", "other", time.Hour)},
		&v1alpha1.TakeCareRanger{ObjectMeta: meta("main", "", time.Hour), Spec: v1alpha1.TakeCareRangerSpec{GuardrailCommonSpec: v1alpha1.GuardrailCommonSpec{Level: v1alpha1.LevelApprentice, DisplayName: "Rescue One"}},
			Status: v1alpha1.TakeCareRangerStatus{Conditions: []metav1.Condition{readyTrue}}},
		// The Pisteur's line: its counts summed over the families.
		&v1alpha1.TakeCarePisteur{ObjectMeta: meta("main", "", time.Hour), Status: v1alpha1.TakeCarePisteurStatus{
			RoleStatus: v1alpha1.RoleStatus{Level: v1alpha1.LevelApprentice, Conditions: []metav1.Condition{
				readyTrue,
				cond("FindingsOpen", metav1.ConditionTrue, "HighFindings", "3 findings at High or above"),
			}},
			LastSweep: &v1alpha1.PisteurSweep{StartedAt: metav1.NewTime(testNow.Add(-2 * time.Hour)), Outcome: v1alpha1.SweepCompleted},
			Counts: []v1alpha1.PisteurCount{
				{Family: v1alpha1.FamilyAgent, Severity: v1alpha1.SeverityCritical, Open: 1},
				{Family: v1alpha1.FamilyMCP, Severity: v1alpha1.SeverityHigh, Open: 1},
				{Family: v1alpha1.FamilyRights, Severity: v1alpha1.SeverityHigh, Open: 1},
				{Family: v1alpha1.FamilyGateway, Severity: v1alpha1.SeverityMedium, Open: 4},
			},
		}},
		&v1alpha1.TakeCareConnector{ObjectMeta: meta("kubernetes", testNS, time.Hour),
			Spec: v1alpha1.TakeCareConnectorSpec{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster, v1alpha1.ConnectorLogs}},
			Status: v1alpha1.TakeCareConnectorStatus{Conditions: []metav1.Condition{readyTrue}, Tools: []v1alpha1.ToolStatus{
				{Name: "list_pods", Class: v1alpha1.ToolRead}, {Name: "get_events", Class: v1alpha1.ToolRead},
				{Name: "pod_logs", Class: v1alpha1.ToolRead, Content: true}, {Name: "scale", Class: v1alpha1.ToolAct},
			}}},
		&v1alpha1.TakeCareConnector{ObjectMeta: meta("map", testNS, time.Hour),
			Spec: v1alpha1.TakeCareConnectorSpec{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMap}},
			Status: v1alpha1.TakeCareConnectorStatus{
				Conditions:  []metav1.Condition{cond(v1alpha1.ConditionReady, metav1.ConditionFalse, "Unreachable", "connection refused")},
				Tools:       []v1alpha1.ToolStatus{{Name: "propose_entry", Class: v1alpha1.ToolPropose}},
				MapRevision: "4f9c2e1",
			}},
		// No Ready condition yet: not Ready.
		&v1alpha1.TakeCareConnector{ObjectMeta: meta("report", testNS, time.Hour),
			Spec: v1alpha1.TakeCareConnectorSpec{Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}}},
		&v1alpha1.TakeCareInvestigation{ObjectMeta: meta("doc-higherrorrate-1", testNS, 3*time.Minute),
			Spec:   v1alpha1.TakeCareInvestigationSpec{Alert: v1alpha1.AlertRecord{Name: alertName}},
			Status: v1alpha1.TakeCareInvestigationStatus{RunStatus: v1alpha1.RunStatus{Phase: v1alpha1.RunFailed, Reason: reasonTimedOut}}},
		&v1alpha1.TakeCareInvestigation{ObjectMeta: meta("doc-higherrorrate-0", testNS, 2*time.Hour),
			Spec:   v1alpha1.TakeCareInvestigationSpec{Alert: v1alpha1.AlertRecord{Name: alertName}},
			Status: v1alpha1.TakeCareInvestigationStatus{RunStatus: v1alpha1.RunStatus{Phase: v1alpha1.RunCompleted, Reason: "ignored once completed"}}},
	)
	for i := range 6 {
		objs = append(objs, &v1alpha1.TakeCareSurvey{ObjectMeta: meta(fmt.Sprintf("intendant-%d", i), testNS, time.Duration(i+1)*24*time.Hour),
			Spec:   v1alpha1.TakeCareSurveySpec{Trigger: v1alpha1.TriggerSchedule},
			Status: v1alpha1.TakeCareSurveyStatus{RunStatus: v1alpha1.RunStatus{Phase: v1alpha1.RunCompleted}}})
	}
	return objs
}

func fakeReader(t *testing.T, objs ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func TestStatusOutput(t *testing.T) {
	s, err := readStatus(t.Context(), fakeReader(t, fixtures()...), testNS)
	if err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	if err := s.write(&text, testNow); err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "status.txt", text.Bytes())

	a := &app{stdout: new(bytes.Buffer)}
	if err := a.printJSON(s); err != nil {
		t.Fatal(err)
	}
	out := a.stdout.(*bytes.Buffer).Bytes()
	golden.Assert(t, "status.json", out)
	var back Status
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if back.SchemaVersion != statusSchemaVersion {
		t.Errorf("schemaVersion = %d, want %d", back.SchemaVersion, statusSchemaVersion)
	}
}

// Spec 13 §3.2: exit code 1 when the platform, a role or a connector is
// not Ready, and only then.
func TestStatusNotReady(t *testing.T) {
	ready := []metav1.Condition{cond(v1alpha1.ConditionReady, metav1.ConditionTrue, "Ready", "")}
	notReady := []metav1.Condition{cond(v1alpha1.ConditionReady, metav1.ConditionFalse, "X", "")}
	platform := func(c []metav1.Condition) client.Object {
		return &v1alpha1.TakeCarePlatform{ObjectMeta: meta("main", "", 0), Status: v1alpha1.TakeCarePlatformStatus{Conditions: c}}
	}
	doc := func(c []metav1.Condition) client.Object {
		return &v1alpha1.TakeCareDoc{ObjectMeta: meta("doc", testNS, 0), Status: v1alpha1.TakeCareDocStatus{RoleStatus: v1alpha1.RoleStatus{Conditions: c}}}
	}
	ranger := func(c []metav1.Condition) client.Object {
		return &v1alpha1.TakeCareRanger{ObjectMeta: meta("main", "", 0), Status: v1alpha1.TakeCareRangerStatus{Conditions: c}}
	}
	connector := func(c []metav1.Condition) client.Object {
		return &v1alpha1.TakeCareConnector{ObjectMeta: meta("k", testNS, 0), Status: v1alpha1.TakeCareConnectorStatus{Conditions: c}}
	}
	failed := &v1alpha1.TakeCareSurvey{ObjectMeta: meta("s", testNS, 0), Status: v1alpha1.TakeCareSurveyStatus{RunStatus: v1alpha1.RunStatus{Phase: v1alpha1.RunFailed}}}
	for _, tc := range []struct {
		name string
		objs []client.Object
		want []string
	}{
		{"all Ready", []client.Object{platform(ready), doc(ready), ranger(ready), connector(ready)}, []string{}},
		{"a failed survey is not a readiness finding", []client.Object{platform(ready), failed}, []string{}},
		{"no platform", []client.Object{doc(ready)}, []string{"TakeCarePlatform (none found)"}},
		{"platform not Ready", []client.Object{platform(notReady)}, []string{"TakeCarePlatform/main"}},
		{"platform without Ready", []client.Object{platform(nil)}, []string{"TakeCarePlatform/main"}},
		{"role not Ready", []client.Object{platform(ready), doc(notReady)}, []string{"TakeCareDoc/doc"}},
		{"Ranger not Ready", []client.Object{platform(ready), ranger(notReady)}, []string{"TakeCareRanger/main"}},
		{"connector without Ready", []client.Object{platform(ready), connector(nil)}, []string{"TakeCareConnector/k"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := readStatus(t.Context(), fakeReader(t, tc.objs...), testNS)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, s.NotReady); diff != "" {
				t.Errorf("notReady (-want +got):\n%s", diff)
			}
		})
	}
}

// refusing fails the List of one resource.
type refusing struct {
	client.Reader
	refuse string
}

func (r refusing) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*v1alpha1.TakeCareConnectorList); ok {
		return errors.New(r.refuse)
	}
	return r.Reader.List(ctx, list, opts...)
}

// A list status cannot read stops it, naming what it could not read: a
// partial install is never shown as complete.
func TestStatusReadError(t *testing.T) {
	r := refusing{Reader: fakeReader(t, fixtures()...), refuse: "forbidden"}
	_, err := readStatus(t.Context(), r, testNS)
	if err == nil || err.Error() != "list takecareconnectors in namespace takecare-system: forbidden" {
		t.Errorf("err = %v", err)
	}
}

// pisteurLists answers the Pisteurs' list with err.
type pisteurLists struct {
	client.Reader
	err error
}

func (r pisteurLists) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*v1alpha1.TakeCarePisteurList); ok {
		return r.err
	}
	return r.Reader.List(ctx, list, opts...)
}

// A cluster installed before the Pisteur's kind has no Pisteur: status
// shows the rest. Any other failure of that list stops it, as for the
// other kinds.
func TestStatusWithoutThePisteurKind(t *testing.T) {
	noKind := &apimeta.NoKindMatchError{GroupKind: v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCarePisteur).GroupKind()}
	s, err := readStatus(t.Context(), pisteurLists{Reader: fakeReader(t, fixtures()...), err: noKind}, testNS)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range s.Roles {
		if r.Kind == v1alpha1.KindTakeCarePisteur || r.Sweep != nil {
			t.Errorf("role %s/%s shown without the kind (sweep %v)", r.Kind, r.Name, r.Sweep)
		}
	}
	if len(s.Roles) != 3 {
		t.Errorf("%d roles, want the Doc, the Intendant and the Ranger", len(s.Roles))
	}
	_, err = readStatus(t.Context(), pisteurLists{Reader: fakeReader(t, fixtures()...), err: errors.New("timeout")}, testNS)
	if err == nil || err.Error() != "list takecarepisteurs in the cluster: timeout" {
		t.Errorf("err = %v", err)
	}
}

// A reader's role written before the Pisteur may not list it: status shows
// the rest, as when the kind is absent, and says the Pisteur is not
// readable instead of stopping. Its exit code is the rest's: what status
// cannot read is not counted as not Ready. Forbidden on another kind still
// stops it.
func TestStatusPisteurForbidden(t *testing.T) {
	forbidden := func(resource string) error {
		return apierrors.NewForbidden(schema.GroupResource{Group: v1alpha1.GroupVersion.Group, Resource: resource}, "", errors.New("the reader may not list it"))
	}
	s, err := readStatus(t.Context(), pisteurLists{Reader: fakeReader(t, fixtures()...), err: forbidden("takecarepisteurs")}, testNS)
	if err != nil {
		t.Fatal(err)
	}
	if !s.PisteurNotReadable {
		t.Error("pisteurNotReadable is not set")
	}
	for _, r := range s.Roles {
		if r.Kind == v1alpha1.KindTakeCarePisteur {
			t.Errorf("a Pisteur row %s is shown though the list was refused", r.Name)
		}
	}
	all, err := readStatus(t.Context(), fakeReader(t, fixtures()...), testNS)
	if err != nil {
		t.Fatal(err)
	}
	if all.PisteurNotReadable {
		t.Error("pisteurNotReadable is set though the list was read")
	}
	if diff := cmp.Diff(all.NotReady, s.NotReady); diff != "" {
		t.Errorf("notReady changes when the Pisteur is not readable (-readable +refused):\n%s", diff)
	}
	var text bytes.Buffer
	if err := s.write(&text, testNow); err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "status-pisteur-forbidden.txt", text.Bytes())
	a := &app{stdout: new(bytes.Buffer)}
	if err := a.printJSON(s); err != nil {
		t.Fatal(err)
	}
	if out := a.stdout.(*bytes.Buffer).String(); !strings.Contains(out, `"pisteurNotReadable": true`) {
		t.Errorf("the JSON output does not say pisteurNotReadable:\n%s", out)
	}

	// With no role at all, the line stands alone: not "none found".
	only := &Status{Namespace: testNS, PisteurNotReadable: true}
	text.Reset()
	if err := only.write(&text, testNow); err != nil {
		t.Fatal(err)
	}
	if got := text.String(); strings.Contains(got, "ROLES\n  none found") || !strings.Contains(got, "ROLES\n  TakeCarePisteur: not readable") {
		t.Errorf("no role and the Pisteur not readable:\n%s", got)
	}

	// The same refusal on another kind stops status, naming it.
	r := refusingWith{Reader: fakeReader(t, fixtures()...), err: forbidden("takecareconnectors")}
	if _, err := readStatus(t.Context(), r, testNS); err == nil || !apierrors.IsForbidden(err) || !strings.HasPrefix(err.Error(), "list takecareconnectors in namespace "+testNS+": ") {
		t.Errorf("forbidden on the connectors: err = %v, want status stopped", err)
	}
}

// refusingWith answers the connectors' list with err.
type refusingWith struct {
	client.Reader
	err error
}

func (r refusingWith) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*v1alpha1.TakeCareConnectorList); ok {
		return r.err
	}
	return r.Reader.List(ctx, list, opts...)
}

// Spec 17 §12: the Pisteur's line gives its last sweep and its open
// findings by severity; before the first sweep it says so, and a Pisteur
// that is not Ready counts as any role.
func TestStatusPisteurLine(t *testing.T) {
	started := metav1.NewTime(testNow.Add(-time.Minute))
	for _, tc := range []struct {
		name   string
		status v1alpha1.TakeCarePisteurStatus
		want   string
	}{
		{"before the first sweep", v1alpha1.TakeCarePisteurStatus{}, "no sweep yet; open findings: 0 Critical, 0 High, 0 Medium, 0 Low"},
		{"a failed sweep keeps the last counts", v1alpha1.TakeCarePisteurStatus{
			LastSweep: &v1alpha1.PisteurSweep{StartedAt: started, Outcome: v1alpha1.SweepFailed},
			Counts: []v1alpha1.PisteurCount{
				{Family: v1alpha1.FamilySupplyChain, Severity: v1alpha1.SeverityMedium, Open: 2},
				{Family: v1alpha1.FamilyTraces, Severity: v1alpha1.SeverityMedium, Open: 1},
				{Family: v1alpha1.FamilyAgent, Severity: v1alpha1.SeverityLow, Open: 5},
			},
		}, "last sweep 2026-11-24T11:59:00Z (Failed); open findings: 0 Critical, 0 High, 3 Medium, 5 Low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &v1alpha1.TakeCarePisteur{ObjectMeta: meta("main", "", 0), Status: tc.status}
			s, err := readStatus(t.Context(), fakeReader(t, p), testNS)
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Roles) != 1 || s.Roles[0].Sweep == nil {
				t.Fatalf("roles = %+v", s.Roles)
			}
			if got := s.Roles[0].Sweep.text(); got != tc.want {
				t.Errorf("line = %q, want %q", got, tc.want)
			}
			if !slices.Contains(s.NotReady, "TakeCarePisteur/main") {
				t.Errorf("notReady = %v: a Pisteur without Ready is not Ready", s.NotReady)
			}
		})
	}
}

func TestUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, ExitError},
		{[]string{"apply"}, ExitError},
		{[]string{"help"}, ExitOK},
		{[]string{cmdStatus, "-h"}, ExitOK},
		{[]string{cmdStatus, flagOutput, "yaml"}, ExitError},
		{[]string{cmdStatus, "extra"}, ExitError},
		{[]string{cmdStatus, "--unknown"}, ExitError},
		{[]string{cmdStatus, flagKubecfg, "/nonexistent/kubeconfig"}, ExitError},
		{[]string{cmdVersion, flagOutput, "yaml"}, ExitError},
	} {
		var out, errOut bytes.Buffer
		a := &app{stdout: &out, stderr: &errOut, now: func() time.Time { return testNow }}
		if got := a.run(context.Background(), tc.args); got != tc.want {
			t.Errorf("%v: exit %d, want %d (stderr %q)", tc.args, got, tc.want, errOut.String())
		}
	}
}
