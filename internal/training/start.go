// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/client-go/rest"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Run is a run of a demo role a command may start, by its record's
// resource.
type Run string

// The runs a command starts: maintenance the Mécano's, survey --new the
// Intendant's (spec 13 §13.1's rows).
const (
	RunMaintenance Run = "takecaremaintenances"
	RunSurvey      Run = "takecaresurveys"
)

// Starter starts one kind of run: it creates its record, and nothing else.
type Starter interface {
	// Start creates the record and returns its name.
	Start(ctx context.Context) (string, error)
}

// path is where the run's record is created.
func (r Run) path() string {
	return "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + Namespace + "/" + string(r)
}

// record is the run's record: on demand, for the demo's own role, its
// name generated as make demo-maintenance's.
func (r Run) record() (any, error) {
	meta := metav1.ObjectMeta{GenerateName: "demo-", Namespace: Namespace}
	switch r {
	case RunMaintenance:
		return &v1alpha1.TakeCareMaintenance{
			TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "TakeCareMaintenance"}, ObjectMeta: meta,
			Spec: v1alpha1.TakeCareMaintenanceSpec{MecanoRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareMecano, Name: demoMecano},
				Trigger: v1alpha1.MaintenanceTriggerOnDemand}}, nil
	case RunSurvey:
		return &v1alpha1.TakeCareSurvey{
			TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "TakeCareSurvey"}, ObjectMeta: meta,
			Spec: v1alpha1.TakeCareSurveySpec{IntendantRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareIntendant, Name: demoIntendant},
				Trigger: v1alpha1.TriggerOnDemand}}, nil
	}
	return nil, fmt.Errorf("no run %q", r)
}

type kubeStarter struct {
	rc  rest.Interface
	run Run
}

// NewStarter opens the training cluster the guard proved, to create the
// record of run and nothing else: its transport refuses any other request.
func NewStarter(cluster *Cluster, run Run) (Starter, error) {
	cfg, host, err := cluster.config()
	if err != nil {
		return nil, err
	}
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	cfg.ContentType = runtime.ContentTypeJSON
	cfg.AcceptContentTypes = runtime.ContentTypeJSON
	cfg.NegotiatedSerializer = serializer.NewCodecFactory(scheme).WithoutConversion()
	cfg.Wrap(startOnly(run)(host))
	rc, err := rest.UnversionedRESTClientFor(cfg)
	if err != nil {
		return nil, fmt.Errorf("open the training cluster: %w", err)
	}
	return &kubeStarter{rc: rc, run: run}, nil
}

func (s *kubeStarter) Start(ctx context.Context) (string, error) {
	obj, err := s.run.record()
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	raw, err := s.rc.Post().AbsPath(s.run.path()).Body(body).Do(ctx).Raw()
	if err != nil {
		return "", fmt.Errorf("create one of the %s: %w", s.run, err)
	}
	var got metav1.PartialObjectMetadata
	if err := json.Unmarshal(raw, &got); err != nil || got.Name == "" {
		return "", fmt.Errorf("create one of the %s: the API server returned no name", s.run)
	}
	return got.Name, nil
}

// startOnly refuses, before it leaves the process, any request but the
// creation of run's record in the demo's namespace, on the training
// cluster's API server.
func startOnly(run Run) func(host string) func(http.RoundTripper) http.RoundTripper {
	return func(host string) func(http.RoundTripper) http.RoundTripper {
		return fence(host, "takecare training only creates one of the "+string(run)+" here, in its own cluster's "+Namespace+" namespace", func(req *http.Request) bool {
			return req.Method == http.MethodPost && req.URL.Path == run.path()
		})
	}
}

// surveyPath is what the survey's view may read: discovery, the surveys
// of the demo's namespace, and the ConfigMaps of proposals the operator
// writes for a survey.
var surveyPath = regexp.MustCompile(discoveryPath + `|` +
	inGround + `/takecaresurveys(/[a-z0-9.-]+)?$|` +
	`^/api/v1/namespaces/` + Namespace + `/configmaps/survey-[a-z0-9.-]+-(proposals|equipment)$`)

// NewSurveyView opens the training cluster the guard proved, to read the
// surveys and their proposals only.
func NewSurveyView(cluster *Cluster) (Reader, error) {
	cfg, host, err := cluster.config()
	if err != nil {
		return nil, err
	}
	cfg.Wrap(surveyOnly(host))
	c, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	return kubeReader{c}, nil
}

// surveyOnly refuses, before it leaves the process, any request but a GET
// within surveyPath on the training cluster's API server.
func surveyOnly(host string) func(http.RoundTripper) http.RoundTripper {
	return fence(host, "takecare training only reads its own cluster's surveys here", func(req *http.Request) bool {
		return req.Method == http.MethodGet && surveyPath.MatchString(req.URL.Path)
	})
}
