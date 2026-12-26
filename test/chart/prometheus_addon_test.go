// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// mcp-prometheus v0.17.0 serves /readyz on its MCP port and ignores
// --metrics-addr: a probe on a port of its own would never pass. It also
// pushes its own metrics to the OTLP endpoint unless told not to.
func TestPrometheusAddonServesItsProbeOnTheMCPPort(t *testing.T) {
	deploy := byName(render(t, releaseName, profileArgs("demo")...), "Deployment", "takecare-addon-prometheus")
	if deploy == nil {
		t.Fatal("no Deployment takecare-addon-prometheus in the demo")
	}
	containers, _, _ := unstructured.NestedSlice(deploy.Object, "spec", "template", "spec", "containers")
	if len(containers) != 1 {
		t.Fatalf("%d containers, want 1", len(containers))
	}
	server := containers[0].(map[string]any)
	if port, _, _ := unstructured.NestedString(server, "readinessProbe", "httpGet", "port"); port != "http" {
		t.Errorf("the readiness probe is on port %q, want http", port)
	}
	args, _, _ := unstructured.NestedStringSlice(server, "args")
	if !slices.Contains(args, "--http-addr=:8080") || slices.Contains(args, "--metrics-addr=:9091") {
		t.Errorf("args %v, want the MCP port 8080 and no metrics address", args)
	}
	env, _, _ := unstructured.NestedSlice(server, "env")
	exporter := ""
	for _, e := range env {
		if v := e.(map[string]any); v["name"] == "OTEL_METRICS_EXPORTER" {
			exporter, _ = v["value"].(string)
		}
	}
	if exporter != "none" {
		t.Errorf("OTEL_METRICS_EXPORTER = %q with an OTLP endpoint, want none", exporter)
	}
}
