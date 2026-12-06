// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/demo/manifests"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Spec 17 §13: the demo profile is a healthy platform. Its rendered
// NetworkPolicies, platform and Ranger, with the demo's Doc's agent as the
// operator renders it on kagent 0.10.6 (the dummy key kagent puts in the
// pod as OPENAI_API_KEY, the OTEL_* the controller copies in, the
// collector's rule of lot NP), give the Pisteur's agent and gateway checks
// no finding.
func TestPisteurFindsNothingOnTheDemoProfile(t *testing.T) {
	objs := render(t, releaseName, profileArgs(profileDemo)...)
	from := func(o *unstructured.Unstructured, into any) {
		t.Helper()
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, into); err != nil {
			t.Fatal(err)
		}
	}
	var pl v1alpha1.TakeCarePlatform
	from(ofKind(objs, "TakeCarePlatform")[0], &pl)
	var rg v1alpha1.TakeCareRanger
	from(ofKind(objs, "TakeCareRanger")[0], &rg)
	// The chart renders no Doc: the demo applies its own, from the
	// manifests make demo-up and takecare training up apply.
	raw, err := manifests.FS.ReadFile("doc.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc v1alpha1.TakeCareDoc
	if err := sigsyaml.UnmarshalStrict(raw, &doc); err != nil {
		t.Fatal(err)
	}
	gw := pl.Spec.Gateway.GatewayRef.Name
	gatewayURL := "http://" + gw + "." + releaseNamespace + ".svc"
	inv := &pisteur.Inventory{
		OperatorNamespace: releaseNamespace, EngineNamespace: engineNamespace, DummyKeySecret: platform.DummyKeySecretName,
		Platform:     &pisteur.Platform{GatewayURL: gatewayURL, Gateway: gw, OTLPEndpoint: pl.Spec.Observability.OTLP.Endpoint},
		Ranger:       &rg,
		ModelConfigs: map[pisteur.NamespacedName]pisteur.ModelConfig{},
		Connectors:   map[string]*v1alpha1.TakeCareConnector{},
		AllowLists:   map[string][]string{},
		ServicePorts: map[string]map[int32]int32{},
	}
	for _, o := range ofKind(objs, "NetworkPolicy") {
		var np networkingv1.NetworkPolicy
		from(o, &np)
		if np.Namespace == "" {
			np.Namespace = releaseNamespace
		}
		inv.NetworkPolicies = append(inv.NetworkPolicies, np)
	}
	for _, o := range ofKind(objs, "Service") {
		var s corev1.Service
		from(o, &s)
		ports := map[int32]int32{}
		for _, p := range s.Spec.Ports {
			ports[p.Port] = p.TargetPort.IntVal
		}
		inv.ServicePorts[s.Name] = ports
	}
	agent := v1alpha1.DocAgentPrefix + doc.Name
	role := routes.Role{Kind: "doc", Name: doc.Name, Namespace: releaseNamespace}
	inv.ModelConfigs[pisteur.NamespacedName{Namespace: engineNamespace, Name: agent}] = pisteur.ModelConfig{
		Provider: "OpenAI", BaseURL: gatewayURL + routes.ModelPath(role, pl.Spec.Models[0].Name) + "/v1", Field: "spec.openAI.baseUrl",
		APIKeySecret: platform.DummyKeySecretName,
	}
	inv.Agents = []pisteur.Agent{{
		Ref:         v1alpha1.ObjectReference{Group: kagentGroup, Kind: "Agent", Namespace: engineNamespace, Name: agent},
		ModelConfig: agent,
		Role:        &pisteur.Role{Kind: "doc", Name: doc.Name, Namespace: releaseNamespace, Level: doc.Spec.Level},
		Pods: []pisteur.Pod{{Name: agent + "-1", Labels: map[string]string{agentSelectorKey: agentLabel, "kagent": agent}, Env: []pisteur.EnvName{
			{Container: "spec.containers[kagent]", Name: "OPENAI_API_KEY", Secret: platform.DummyKeySecretName},
			{Container: "spec.containers[kagent]", Name: "OTEL_EXPORTER_OTLP_ENDPOINT"},
		}}},
	}}
	res := pisteur.Sweep(inv, nil)
	for _, f := range res.Findings {
		t.Errorf("finding on the demo profile: %s %v on %s", f.Check, f.Evidence, f.Object.Name)
	}
	for _, c := range res.Checks {
		if c.State == v1alpha1.CheckBlindSpot && c.Check != v1alpha1.CheckAGT02 {
			t.Errorf("%s is a blind spot on the demo profile: %v", c.Check, c.Reasons)
		}
	}
}
