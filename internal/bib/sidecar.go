// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package bib

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// The Bib of TakeCare's own agents (ADR 0030): a projected ServiceAccount
// token of the audience Audience, presented by an agentgateway sidecar
// bound to loopback, checked by the central gateway at every call.
const (
	// Audience is the only audience the gateway accepts on a role's routes:
	// the API server's and kagent's are refused (401).
	Audience = "takecare-gateway"
	// TokenSeconds is the token's lifetime: Kubernetes' minimum, refreshed
	// by the kubelet past 80% of it (ADR 0030, decision 1).
	TokenSeconds = 600
	// SidecarName names the sidecar in the agent's pod.
	SidecarName = "takecare-bib"
	// TokenVolume names the projected token's volume, mounted in the
	// sidecar only, never in the agent's container.
	TokenVolume = "takecare-bib-token"
	tokenDir    = "/var/run/secrets/takecare.agaetis.fr/bib" //nolint:gosec // a mount path, not a credential
	tokenFile   = "token"
	// LoopbackPort is the sidecar's one route's port, on 127.0.0.1 only.
	LoopbackPort = 15080
	loopbackHost = "127.0.0.1"
	// The admin and stats servers stay on loopback (ADR 0030, decision 2);
	// the readiness server, on the pod's address, serves /healthz/ready
	// only (agentgateway v1.7.0, management/readiness_server.rs).
	adminAddr      = loopbackHost + ":15000"
	statsAddr      = loopbackHost + ":15020"
	readinessPath  = "/healthz/ready"
	gatewayName    = "bib"
	routeName      = "gateway"
	sessionDisable = "disabled"
	// runAsUser is the gateway proxy's own user (agentgateway v1.7.0's
	// deployer: runAsUser 10101).
	runAsUser = 10101
)

// TokenPath is where the sidecar reads the agent's token, and where the
// operator reads its own (the chart mounts it there, TokenSource).
const TokenPath = tokenDir + "/" + tokenFile

// LoopbackURL is the base the agent reaches the gateway through: the
// sidecar's route, on the same paths as the gateway's.
func LoopbackURL() string { return "http://" + loopbackHost + ":" + strconv.Itoa(LoopbackPort) }

// Sidecar is the chart's bibSidecar values, passed as the operator's flags.
type Sidecar struct {
	// Image is the agentgateway data-plane image, pinned by digest
	// (hack/versions.env AGENTGATEWAY_IMAGE).
	Image         string
	CPURequest    resource.Quantity
	MemoryRequest resource.Quantity
	MemoryLimit   resource.Quantity
	// ReadinessPort is the readiness server's port on the pod's address.
	ReadinessPort int32
}

// Validate refuses values the sidecar cannot run with: an image without a
// digest, a port outside 1-65535 or one the sidecar already uses.
func (s Sidecar) Validate() error {
	switch {
	case s.Image == "" || !strings.Contains(s.Image, "@sha256:"):
		return errors.New("the Bib sidecar's image must be pinned by digest (<image>:<tag>@sha256:<digest>)")
	case s.ReadinessPort < 1 || s.ReadinessPort > 65535:
		return errors.New("the Bib sidecar's readiness port must be from 1 to 65535")
	case ownPort(s.ReadinessPort):
		return fmt.Errorf("the Bib sidecar's readiness port %d is one of its own loopback ports (15000, 15020, %d)", s.ReadinessPort, LoopbackPort)
	case s.MemoryLimit.Cmp(s.MemoryRequest) < 0:
		return errors.New("the Bib sidecar's memory limit is below its request")
	}
	return nil
}

func ownPort(p int32) bool { return p == 15000 || p == 15020 || p == LoopbackPort }

// Upstream is the gateway's host and port as the sidecar dials them, from
// the platform's gateway URL (status.gatewayURL): an http URL with a host,
// port 80 when it names none.
func Upstream(gatewayURL string) (string, error) {
	u, err := url.Parse(gatewayURL)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.User != nil {
		return "", errors.New("the gateway URL is not an http URL with a host")
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

// Config is the sidecar's standalone configuration (agentgateway v1.7.0,
// schema/config.md), as JSON, which its YAML reader takes as is:
//
//   - one gateway on 127.0.0.1 only, with one route whose one backend is
//     the central gateway, whose backendAuth key is the projected token
//     file, watched and reloaded when the kubelet rotates it; the key sets
//     the Authorization header, replacing the agent's dummy one;
//   - no mcp backend, so the sidecar issues no MCP session, and the
//     session key disabled: nothing to encrypt, no key to write back;
//   - the admin and stats servers on 127.0.0.1, the readiness server on
//     the pod's address, which serves /healthz/ready and no route.
//
// encoding/json sorts a map's keys: the same input gives the same bytes,
// and the render hash rolls the agent only when the configuration changes.
func (s Sidecar) Config(upstream string) string {
	cfg := map[string]any{
		"config": map[string]any{
			"adminAddr":     adminAddr,
			"statsAddr":     statsAddr,
			"readinessAddr": "0.0.0.0:" + strconv.Itoa(int(s.ReadinessPort)),
			"session":       map[string]any{keyKey: sessionDisable},
		},
		"gateways": map[string]any{gatewayName: map[string]any{keyPort: LoopbackPort, "bindAddress": loopbackHost}},
		"routes": []any{map[string]any{
			"name":     routeName,
			"gateways": gatewayName,
			"backends": []any{map[string]any{"host": upstream}},
			"policies": map[string]any{"backendAuth": map[string]any{keyKey: map[string]any{"file": TokenPath}}},
		}},
	}
	raw, _ := json.Marshal(cfg) // plain data: cannot fail
	return string(raw)
}

// ConfigUpstreams reads a sidecar configuration back: the hosts of every
// backend of every route, and whether any backend is something other than
// a plain host (an mcp, ai or service backend). The Pisteur reads the
// sidecar's one upstream from the Agent with it (ADR 0030, decision 9).
func ConfigUpstreams(config string) (hosts []string, other bool, err error) {
	var cfg struct {
		Routes []struct {
			Backends []map[string]any `json:"backends"`
		} `json:"routes"`
		Binds []any `json:"binds"`
	}
	if err := json.Unmarshal([]byte(config), &cfg); err != nil {
		return nil, false, errors.New("the sidecar's configuration is not JSON")
	}
	if len(cfg.Binds) > 0 {
		other = true
	}
	for _, r := range cfg.Routes {
		for _, b := range r.Backends {
			h, ok := b["host"].(string)
			if !ok || len(b) != 1 {
				other = true
				continue
			}
			hosts = append(hosts, h)
		}
	}
	return hosts, other, nil
}

// LoopbackOnly says whether every gateway of a sidecar configuration is
// bound to 127.0.0.1, with at least one gateway: a sidecar listening on
// the pod's address would lend the agent's token to any pod that reaches
// it. A configuration that cannot be read is not loopback only.
func LoopbackOnly(config string) bool {
	var cfg struct {
		Gateways map[string]struct {
			BindAddress string `json:"bindAddress"`
		} `json:"gateways"`
	}
	if err := json.Unmarshal([]byte(config), &cfg); err != nil || len(cfg.Gateways) == 0 {
		return false
	}
	for _, g := range cfg.Gateways {
		if g.BindAddress != loopbackHost {
			return false
		}
	}
	return true
}

// Container is the sidecar container rendered into the agent's pod: the
// pinned image, the configuration inline in its arguments (ADR 0034), the
// token mounted read-only, the readiness probe on its readiness server,
// and the gateway proxy's own security context.
func (s Sidecar) Container(upstream string) corev1.Container {
	return corev1.Container{
		Name:  SidecarName,
		Image: s.Image,
		Args:  []string{"--config", s.Config(upstream)},
		Ports: []corev1.ContainerPort{{Name: "bib-ready", ContainerPort: s.ReadinessPort, Protocol: corev1.ProtocolTCP}},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: s.CPURequest, corev1.ResourceMemory: s.MemoryRequest},
			Limits:   corev1.ResourceList{corev1.ResourceMemory: s.MemoryLimit},
		},
		VolumeMounts: []corev1.VolumeMount{{Name: TokenVolume, MountPath: tokenDir, ReadOnly: true}},
		ReadinessProbe: &corev1.Probe{
			HTTPGet:       &corev1.HTTPGetAction{Path: readinessPath, Port: intstr.FromInt32(s.ReadinessPort)},
			PeriodSeconds: 10,
		},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			ReadOnlyRootFilesystem:   new(true),
			RunAsNonRoot:             new(true),
			RunAsUser:                new(int64(runAsUser)),
			SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
	}
}

// Volume is the projected token: the pod's ServiceAccount, the one kagent
// creates for the Agent, with the audience Audience and TokenSeconds.
func Volume() corev1.Volume {
	return corev1.Volume{
		Name: TokenVolume,
		Projected: &corev1.ProjectedVolumeSource{
			Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
				Audience: Audience, ExpirationSeconds: new(int64(TokenSeconds)), Path: tokenFile,
			}}},
		},
	}
}
