// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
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

// The URLs mcp-prometheus v0.17.0 exits on at its start are refused at
// render time, by a message that never holds the URL. So is a $, which
// Kubernetes would expand in the server's environment. A percent sign in the path is refused whatever it
// encodes: the server takes some (%20) and not others (%2F).
func TestPrometheusURLChecked(t *testing.T) {
	const refusal = "addons.prometheus.url (not shown here) must be http:// or https://"
	for url, taken := range map[string]bool{
		"http://prom:9090":                  true,
		"https://prom.example/prometheus/":  true,
		"HTTP://prom":                       true,
		"http://prom_1:9090/a//b":           true,
		"http://[::1]:9090/x":               true,
		"http://prom:":                      true,
		"http://10.0.0.1:9090":              true,
		"http://[fd00::a:1]":                true,
		"http://[::]":                       true,
		"http://[1:2:3:4:5:6:7:8]:9090/":    true,
		"http://[1:2:3:4:5:6:7::]":          true,
		"http://[1:2:3:4:5:6:7::8]":         false,
		"http://[1:2:3:4:5:6:7]":            false,
		"http://[1:2:3:4:5:6:7:8:9]":        false,
		"http://[1::2::3]":                  false,
		"http://[:::]":                      false,
		"http://[12345::]":                  false,
		"http://[abc]":                      false,
		"http://[1.2.3.4]":                  false,
		"http://[fe80::1%25eth0]":           false,
		"http://$(KUBERNETES_SERVICE_HOST)": false,
		"http://prom/$(HOSTNAME)":           false,
		"http://prom/$x":                    false,
		"http://pro{m}":                     false,
		"http://pro\x7fm":                   false,
		"http://prоm":                       false, // a Cyrillic о
		"http://prom/?":                     true,
		"http://prom/#":                     true,
		"http://prom/a b":                   true,
		"http://someone:hidden-part@prom":   false,
		"http://someone@prom":               false,
		"http://@prom":                      false,
		"http://prom/?hidden-part=b":        false,
		"http://prom?hidden-part":           false,
		"http://prom/#hidden-part":          false,
		"http://prom/a%2Fb":                 false,
		"http://prom/a%20b":                 false,
		"http://prom/%2e%2e/x":              false,
		"http://pro%6d":                     false,
		"http://prom/a/../b":                false,
		"http://prom/..":                    false,
		"http://prom/./b":                   false,
		`http://prom/a\b`:                   false,
		"ftp://prom":                        false,
		"prom:9090":                         false,
		"http://:9090":                      false,
		"http://prom:abc":                   false,
		" http://prom":                      false,
		"http://prom ":                      false,
		"http://prom\n":                     false,
	} {
		t.Run(url, func(t *testing.T) {
			value, err := json.Marshal(url)
			if err != nil {
				t.Fatal(err)
			}
			cmd := helmTemplate(t, releaseName, releaseNamespace, append(profileArgs(profileDemo), "--set-json", "addons.prometheus.url="+string(value))...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err = cmd.Run()
			if taken && err != nil || !taken && (err == nil || !strings.Contains(stderr.String(), refusal)) {
				t.Errorf("taken %t: err %v, stderr %q", taken, err, stderr.String())
			}
			if strings.Contains(stderr.String(), "someone") || strings.Contains(stderr.String(), "hidden-part") {
				t.Errorf("the message repeats the URL: %q", stderr.String())
			}
		})
	}
}
