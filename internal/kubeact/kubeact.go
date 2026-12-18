// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package kubeact is the takecare command's write client (ADR 0023, spec
// 13 §14): it creates a TakeCareVerdict, sets or removes the annotation
// takecare.agaetis.fr/paused-until on a TakeCareDoc, TakeCareIntendant,
// TakeCareKine, TakeCareMecano or TakeCareCoach, and creates the SelfSubjectReview that
// names the verdict's actor. No other write, kind or field is reachable
// from it: its method set holds these operations only, and its transport
// refuses any other request before it leaves the process.
package kubeact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// requestTimeout bounds every request to the API server.
const requestTimeout = 30 * time.Second

// MaxPause bounds a pause, as the operator does (ADR 0023).
const MaxPause = 24 * time.Hour

// The ClusterRoles a person needs, shipped by the chart (ADR 0023).
const (
	RoleVerdict = "takecare-verdict"
	RolePause   = "takecare-pause"
	RoleActions = "takecare-actions"
)

// ssrPath is where a SelfSubjectReview is created; the API stores none.
const ssrPath = "/apis/authentication.k8s.io/v1/selfsubjectreviews"

// Pausable are the role kinds a person may pause, by their resource. The
// Ranger and the Pisteur are not: a guardrail is never paused by a person.
var Pausable = map[string]string{
	v1alpha1.KindTakeCareDoc:       "takecaredocs",
	v1alpha1.KindTakeCareIntendant: "takecareintendants",
	v1alpha1.KindTakeCareKine:      "takecarekines",
	v1alpha1.KindTakeCareMecano:    "takecaremecanos",
	v1alpha1.KindTakeCareCoach:     "takecarecoaches",
}

// ErrNotPausable is the refusal of a kind outside Pausable, the Ranger's
// and the Pisteur's included, before any request.
var ErrNotPausable = errors.New("only a TakeCareDoc, TakeCareIntendant, TakeCareKine, TakeCareMecano or TakeCareCoach is paused: a guardrail (the Ranger, the Pisteur) never is")

// Role names a role to pause or resume, in its namespace.
type Role struct {
	Kind, Namespace, Name string
}

// Verdict is what a person judged; its actor is not an input.
type Verdict struct {
	Namespace string
	Target    v1alpha1.VerdictTargetRef
	Value     v1alpha1.VerdictValue
	Items     []v1alpha1.VerdictItem
	Note      string
}

// requester is the part of a REST client the writer calls.
type requester interface {
	Post() *rest.Request
	Patch(pt types.PatchType) *rest.Request
}

// Writer makes a person's actions with the person's own identity.
type Writer struct {
	rc requester
}

// New returns a Writer on cfg, the person's own kubeconfig.
func New(cfg *rest.Config) (*Writer, error) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	if err := authnv1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	cfg = rest.CopyConfig(cfg)
	cfg.Timeout = requestTimeout
	cfg.ContentType = runtime.ContentTypeJSON
	cfg.AcceptContentTypes = runtime.ContentTypeJSON
	cfg.NegotiatedSerializer = serializer.NewCodecFactory(scheme).WithoutConversion()
	cfg.Wrap(actionsOnly)
	rc, err := rest.UnversionedRESTClientFor(cfg)
	if err != nil {
		return nil, fmt.Errorf("create the cluster client: %w", err)
	}
	return &Writer{rc: rc}, nil
}

// CreateVerdict asks the API who the person is (a SelfSubjectReview),
// writes that username into spec.actor and creates the verdict. It
// returns the verdict as created.
func (w *Writer) CreateVerdict(ctx context.Context, v Verdict) (*v1alpha1.TakeCareVerdict, error) {
	actor, err := w.whoami(ctx)
	if err != nil {
		return nil, err
	}
	return w.createVerdict(ctx, v, actor)
}

// SetPause sets the role's pause annotation to until, in UTC with whole
// seconds; until must be in the future and at most MaxPause after now.
func (w *Writer) SetPause(ctx context.Context, r Role, until, now time.Time) error {
	if !until.After(now) || until.Sub(now) > MaxPause {
		return fmt.Errorf("a pause ends after now and within %s, got %s", MaxPause, until.UTC().Format(time.RFC3339))
	}
	value := FormatUntil(until)
	return w.patchPause(ctx, r, &value)
}

// RemovePause removes the role's pause annotation.
func (w *Writer) RemovePause(ctx context.Context, r Role) error {
	return w.patchPause(ctx, r, nil)
}

// FormatUntil is the annotation's form: RFC 3339 in UTC, Z suffix, whole
// seconds, the only form the admission policy and the operator accept.
func FormatUntil(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// whoami is the person's Kubernetes username, as the API authenticates
// them (what kubectl auth whoami reads).
func (w *Writer) whoami(ctx context.Context) (string, error) {
	body, err := json.Marshal(&authnv1.SelfSubjectReview{APIVersion: authnv1.SchemeGroupVersion.String(), Kind: "SelfSubjectReview"})
	if err != nil {
		return "", err
	}
	var got authnv1.SelfSubjectReview
	if err := w.rc.Post().AbsPath(ssrPath).Body(body).Do(ctx).Into(&got); err != nil {
		return "", fmt.Errorf("ask the API who you are (SelfSubjectReview): %w", err)
	}
	if got.Status.UserInfo.Username == "" {
		return "", errors.New("the API returned no username for you (SelfSubjectReview)")
	}
	return got.Status.UserInfo.Username, nil
}

// createVerdict creates v with actor; the admission policy checks it.
func (w *Writer) createVerdict(ctx context.Context, v Verdict, actor string) (*v1alpha1.TakeCareVerdict, error) {
	obj := &v1alpha1.TakeCareVerdict{
		APIVersion: v1alpha1.GroupVersion.String(), Kind: v1alpha1.KindTakeCareVerdict,
		// The API cuts a long generateName to fit its suffix.
		GenerateName: "verdict-" + v.Target.Name + "-", Namespace: v.Namespace,
		Spec: v1alpha1.TakeCareVerdictSpec{
			TargetRef: v.Target, Value: v.Value, Items: v.Items, Note: v.Note, Actor: actor,
		},
	}
	body, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	var got v1alpha1.TakeCareVerdict
	err = w.rc.Post().AbsPath(groupPath, "namespaces", v.Namespace, "takecareverdicts").Body(body).Do(ctx).Into(&got)
	if err != nil {
		return nil, Explain(err, RoleVerdict)
	}
	return &got, nil
}

// patchPause sends the JSON merge patch that sets (value non-nil) or
// removes the one annotation, and nothing else.
func (w *Writer) patchPause(ctx context.Context, r Role, value *string) error {
	body, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"annotations": map[string]*string{v1alpha1.AnnotationPausedUntil: value}},
	})
	if err != nil {
		return err
	}
	return w.patch(ctx, r, body)
}

// patch sends a merge patch to a pausable role. Its body comes from
// patchPause only; the tests reach it with another body to prove the
// admission policy refuses it.
func (w *Writer) patch(ctx context.Context, r Role, body []byte) error {
	resource, ok := Pausable[r.Kind]
	if !ok {
		return ErrNotPausable
	}
	err := w.rc.Patch(types.MergePatchType).AbsPath(groupPath, "namespaces", r.Namespace, resource, r.Name).Body(body).Do(ctx).Error()
	if err != nil {
		return Explain(err, RolePause)
	}
	return nil
}

// Explain adds to an API refusal what the person can do about it. RBAC's
// refusal names the ClusterRole they need; an admission policy's is the
// rule they broke, which it names already. The API's own words are kept.
func Explain(err error, clusterRole string) error {
	if !apierrors.IsForbidden(err) && !apierrors.IsInvalid(err) {
		return err
	}
	if strings.Contains(err.Error(), "ValidatingAdmissionPolicy") {
		return &RefusedError{err: err, Hint: "refused by the admission policy (ADR 0023): the cluster allows this action only in the form above"}
	}
	if apierrors.IsForbidden(err) {
		return &RefusedError{err: err, Hint: fmt.Sprintf(
			"you need the ClusterRole %s (or %s), bound to you by a RoleBinding in the operator's namespace", clusterRole, RoleActions)}
	}
	return err
}

// RefusedError is the API's refusal with a hint.
type RefusedError struct {
	err  error
	Hint string
}

func (e *RefusedError) Error() string { return e.err.Error() + "\n  " + e.Hint }
func (e *RefusedError) Unwrap() error { return e.err }

// groupPath is the root of TakeCare's API.
var groupPath = "/apis/" + v1alpha1.GroupVersion.String()

// Paths the transport lets through: the verdict's creation, the merge
// patch of one pausable role, the SelfSubjectReview.
var (
	verdictPath = regexp.MustCompile(`^/apis/takecare\.agaetis\.fr/v1alpha1/namespaces/[a-z0-9-]+/takecareverdicts$`)
	rolePath    = regexp.MustCompile(`^/apis/takecare\.agaetis\.fr/v1alpha1/namespaces/[a-z0-9-]+/(takecaredocs|takecareintendants|takecarekines|takecaremecanos|takecarecoaches)/[a-z0-9.-]+$`)
)

// actionsOnly refuses, before it leaves the process, every request but
// the three the writer makes, a second fence behind the method set.
func actionsOnly(next http.RoundTripper) http.RoundTripper {
	return roundTripper(func(req *http.Request) (*http.Response, error) {
		if !allowed(req) {
			return nil, fmt.Errorf("takecare writes only a verdict or a pause: %s %s refused", req.Method, req.URL.Path)
		}
		return next.RoundTrip(req)
	})
}

func allowed(req *http.Request) bool {
	// The client's timeout is the one parameter: no dryRun, no field
	// manager, no subresource reached by a query.
	for k := range req.URL.Query() {
		if k != "timeout" {
			return false
		}
	}
	p := req.URL.Path
	switch req.Method {
	case http.MethodPost:
		return p == ssrPath || verdictPath.MatchString(p)
	case http.MethodPatch:
		return rolePath.MatchString(p) && req.Header.Get("Content-Type") == string(types.MergePatchType)
	}
	return false
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
