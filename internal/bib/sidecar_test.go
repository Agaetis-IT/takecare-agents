// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/internal/golden"
)

const testUpstream = "agentgateway-proxy.takecare-system.svc.cluster.local:80"

func testSidecar() Sidecar {
	return Sidecar{
		Image:         "cr.agentgateway.dev/agentgateway:v1.7.0@sha256:60216aafb03d37f94e952ff3d51d2f630a65b10ecaebdc0a864882f92610c45b",
		CPURequest:    resource.MustParse("10m"),
		MemoryRequest: resource.MustParse("32Mi"),
		MemoryLimit:   resource.MustParse("128Mi"),
		ReadinessPort: 15021,
	}
}

// ADR 0030, acceptance 9: the sidecar's configuration, by golden file. Its
// route listens on loopback only; it holds no mcp backend (no MCP session,
// nothing to encrypt, the session key disabled); the readiness server is
// the only address on the pod's interface, and it carries no route.
func TestSidecarConfigGolden(t *testing.T) {
	raw := testSidecar().Config(testUpstream)
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("the configuration is not JSON: %v", err)
	}
	pretty, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "sidecar-config.yaml", pretty)

	if strings.Contains(raw, `"mcp"`) || strings.Contains(raw, `"ai"`) || strings.Contains(raw, `"binds"`) {
		t.Errorf("the configuration holds an mcp, ai or binds key: %s", raw)
	}
	gateways, _ := cfg["gateways"].(map[string]any)
	if len(gateways) != 1 {
		t.Fatalf("gateways = %v, want exactly one", gateways)
	}
	for name, g := range gateways {
		if m, _ := g.(map[string]any); m["bindAddress"] != "127.0.0.1" {
			t.Errorf("gateway %s binds %v, want 127.0.0.1 only", name, m["bindAddress"])
		}
	}
	top, _ := cfg["config"].(map[string]any)
	for _, k := range []string{"adminAddr", "statsAddr"} {
		if v, _ := top[k].(string); !strings.HasPrefix(v, "127.0.0.1:") {
			t.Errorf("config.%s = %q, want a loopback address", k, v)
		}
	}
	ready, _ := top["readinessAddr"].(string)
	for _, r := range cfg["routes"].([]any) {
		if gw, _ := r.(map[string]any)["gateways"].(string); gw != "bib" {
			t.Errorf("a route attaches to %q, want the loopback gateway only", gw)
		}
	}
	if ready != "0.0.0.0:15021" {
		t.Errorf("config.readinessAddr = %q, want the readiness port on the pod's address", ready)
	}
	if s, _ := top["session"].(map[string]any); s["key"] != "disabled" {
		t.Errorf("config.session = %v, want key disabled", s)
	}
	hosts, other, err := ConfigUpstreams(raw)
	if err != nil || other || len(hosts) != 1 || hosts[0] != testUpstream {
		t.Errorf("ConfigUpstreams = %v, %t, %v; want the gateway alone", hosts, other, err)
	}
	if raw != testSidecar().Config(testUpstream) {
		t.Error("the configuration is not deterministic: the render hash would roll the agent")
	}
}

// The container and the token volume, by golden file: the pinned image,
// the configuration inline (ADR 0034), the token read-only in the sidecar,
// the readiness probe, the gateway proxy's own security context, the
// projected token's audience and lifetime.
func TestSidecarContainerGolden(t *testing.T) {
	c := testSidecar().Container(testUpstream)
	v := Volume()
	out := map[string]any{}
	for k, obj := range map[string]any{"container": &c, "volume": &v} {
		m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
		if err != nil {
			t.Fatal(err)
		}
		out[k] = m
	}
	raw, err := yaml.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "sidecar-container.yaml", raw)
	if c.ReadinessProbe == nil || c.ReadinessProbe.HTTPGet == nil || c.ReadinessProbe.HTTPGet.Path != "/healthz/ready" || c.ReadinessProbe.HTTPGet.Port.IntValue() != 15021 {
		t.Errorf("readinessProbe = %+v, want GET /healthz/ready on 15021", c.ReadinessProbe)
	}
	if p := v.Projected.Sources[0].ServiceAccountToken; p.Audience != Audience || *p.ExpirationSeconds != 600 {
		t.Errorf("token = %+v, want audience %s and 600 seconds", p, Audience)
	}
	if len(c.VolumeMounts) != 1 || !c.VolumeMounts[0].ReadOnly {
		t.Errorf("volumeMounts = %+v, want the token read-only", c.VolumeMounts)
	}
}

func TestSidecarValidate(t *testing.T) {
	ok := testSidecar()
	if err := ok.Validate(); err != nil {
		t.Fatalf("Validate = %v on the chart's values", err)
	}
	for name, mutate := range map[string]func(*Sidecar){
		"no image":        func(s *Sidecar) { s.Image = "" },
		"no digest":       func(s *Sidecar) { s.Image = "cr.agentgateway.dev/agentgateway:v1.7.0" },
		"port 0":          func(s *Sidecar) { s.ReadinessPort = 0 },
		"admin port":      func(s *Sidecar) { s.ReadinessPort = 15000 },
		"loopback port":   func(s *Sidecar) { s.ReadinessPort = LoopbackPort },
		"limit < request": func(s *Sidecar) { s.MemoryLimit = resource.MustParse("16Mi") },
	} {
		s := testSidecar()
		mutate(&s)
		if s.Validate() == nil {
			t.Errorf("%s: Validate = nil, want a refusal", name)
		}
	}
}

func TestUpstream(t *testing.T) {
	for in, want := range map[string]string{
		"http://agentgateway-proxy.takecare-system.svc.cluster.local:80": testUpstream,
		"http://agentgateway-proxy.takecare-system.svc":                  "agentgateway-proxy.takecare-system.svc:80",
		"http://10.0.0.1:8080": "10.0.0.1:8080",
	} {
		if got, err := Upstream(in); err != nil || got != want {
			t.Errorf("Upstream(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "https://gw:443", "http://user@gw:80", "gw:80"} {
		if _, err := Upstream(in); err == nil {
			t.Errorf("Upstream(%q) = nil error, want a refusal", in)
		}
	}
}

// The Pisteur reads a hand-edited configuration with a second upstream,
// or a backend that is not a plain host, as not the operator's.
func TestConfigUpstreams(t *testing.T) {
	for name, tt := range map[string]struct {
		cfg   string
		hosts int
		other bool
		err   bool
	}{
		"two routes":  {`{"routes":[{"backends":[{"host":"a:80"}]},{"backends":[{"host":"b:80"}]}]}`, 2, false, false},
		"mcp backend": {`{"routes":[{"backends":[{"mcp":{"targets":[]}}]}]}`, 0, true, false},
		"host+weight": {`{"routes":[{"backends":[{"host":"a:80","weight":2}]}]}`, 0, true, false},
		"binds":       {`{"binds":[{}],"routes":[{"backends":[{"host":"a:80"}]}]}`, 1, true, false},
		"not JSON":    {`routes: []`, 0, false, true},
	} {
		hosts, other, err := ConfigUpstreams(tt.cfg)
		if len(hosts) != tt.hosts || other != tt.other || (err != nil) != tt.err {
			t.Errorf("%s: ConfigUpstreams = %v, %t, %v", name, hosts, other, err)
		}
	}
}

// The operator's configuration binds its one gateway to loopback; a
// gateway on any other address, or none, is not the operator's.
func TestLoopbackOnly(t *testing.T) {
	if !LoopbackOnly(testSidecar().Config("gw:80")) {
		t.Error("the operator's own configuration is not loopback only")
	}
	for name, cfg := range map[string]string{
		"pod address":    `{"gateways":{"bib":{"port":15080,"bindAddress":"0.0.0.0"}}}`,
		"no bindAddress": `{"gateways":{"bib":{"port":15080}}}`,
		"a second one":   `{"gateways":{"bib":{"bindAddress":"127.0.0.1"},"open":{"bindAddress":"::"}}}`,
		"no gateway":     `{"routes":[]}`,
		"YAML, not JSON": `gateways: {}`,
	} {
		if LoopbackOnly(cfg) {
			t.Errorf("%s: read as loopback only", name)
		}
	}
}
